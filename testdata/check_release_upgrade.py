"""Rehearse release state upgrades against an isolated native Garage server."""
import json
import os
from pathlib import Path
import secrets
import shutil
import subprocess
import sys
import tempfile
import time
from urllib.request import ProxyHandler, Request, build_opener

import boto3
from botocore.config import Config
from botocore.exceptions import BotoCoreError, ClientError

import check_migration as fixture


RELEASE_VERSION = "0.1.5"
CANDIDATE_VERSION = "0.1.6"


def assert_same_resources(before, after):
    fields = {
        "garage_bucket": (
            "id", "global_alias", "max_size", "max_objects",
            "website_access", "index_document", "error_document",
        ),
        "garage_key": ("id", "name", "secret_access_key"),
        "garage_bucket_permission": ("id", "read", "write", "owner"),
    }
    for kind, names in fields.items():
        for name in names:
            fixture.require(before[kind][name] == after[kind][name], f'{kind} {name} changed')


def exercise(cli, work, endpoint, s3_url, env, candidate):
    registry = 'registry.terraform.io' if cli == 'terraform' else 'registry.opentofu.org'
    directory = work / cli
    directory.mkdir()
    config = directory / 'main.tf'
    alias = 'release-upgrade-' + cli
    source = fixture.provider_config(endpoint, alias, True)
    fixture.require(
        f'version = "{RELEASE_VERSION}"' in source,
        "Release version and migration fixture disagree",
    )
    config.write_text(source)
    rc = work / f'{cli}.rc'
    rc.write_text('provider_installation {\n  direct {}\n}\n')
    env = {**env, 'TF_CLI_CONFIG_FILE': str(rc), 'TOFU_CLI_CONFIG_FILE': str(rc)}
    executable = shutil.which(cli)

    def invoke(*args, expected=0):
        proc = subprocess.run(
            [executable, *args], cwd=directory, env=env,
            capture_output=True, timeout=180, check=False,
        )
        fixture.require(
            proc.returncode == expected,
            f"{cli}: {args[0]} returned {proc.returncode}, expected {expected}",
        )

    invoke('init', '-input=false')
    invoke('apply', '-input=false', '-auto-approve')
    before = fixture.read_resources(directory)
    key, bucket = before['garage_key'], before['garage_bucket']
    client = boto3.client(
        's3', endpoint_url=s3_url, aws_access_key_id=key['id'],
        aws_secret_access_key=key['secret_access_key'], region_name='garage',
        config=Config(
            signature_version="s3v4", s3={"addressing_style": "path"},
            connect_timeout=3, read_timeout=3, retries={"max_attempts": 1},
            request_checksum_calculation="when_required", proxies={},
        ),
    )
    payload = b'Garage v0.1.5 release upgrade verification'
    client.put_object(Bucket=alias, Key='before-upgrade', Body=payload)

    mirror = work / f"{cli}-mirror"
    cli_version = fixture.command([executable, "version", "-json"], directory, env, f"{cli} platform")
    platform = json.loads(cli_version)["platform"]
    destination = mirror / registry / "vhco-pro" / "garage" / CANDIDATE_VERSION / platform
    destination.mkdir(parents=True)
    suffix = ".exe" if platform.startswith("windows_") else ""
    shutil.copy2(candidate, destination / f"terraform-provider-garage_v{CANDIDATE_VERSION}{suffix}")
    rc.write_text(f'provider_installation {{\n  filesystem_mirror {{\n    path = "{mirror}"\n  }}\n}}\n')
    config.write_text(source.replace(f'version = "{RELEASE_VERSION}"', f'version = "{CANDIDATE_VERSION}"'))
    invoke('init', '-upgrade', '-input=false')
    invoke('plan', '-detailed-exitcode', '-input=false')
    invoke('apply', '-refresh-only', '-auto-approve', '-input=false')
    assert_same_resources(before, fixture.read_resources(directory))
    invoke('plan', '-detailed-exitcode', '-input=false')

    admin = build_opener(ProxyHandler({}))
    request = Request(
        endpoint + "/v2/UpdateBucket?id=" + bucket["id"],
        data=b'{"quotas":{"maxSize":5242880,"maxObjects":100}}',
        headers={
            "Authorization": "Bearer " + env["GARAGE_TOKEN"],
            "Content-Type": "application/json",
        },
        method="POST",
    )
    with admin.open(request, timeout=3) as reply:
        fixture.require(reply.status == 200, 'Could not introduce quota drift')
    invoke('plan', '-detailed-exitcode', '-input=false', expected=2)
    invoke('apply', '-input=false', '-auto-approve')
    invoke('plan', '-detailed-exitcode', '-input=false')
    assert_same_resources(before, fixture.read_resources(directory))
    with client.get_object(Bucket=alias, Key='before-upgrade')['Body'] as body:
        fixture.require(body.read() == payload, 'S3 object changed')
    print(
        f"{cli}: v{RELEASE_VERSION} upgrade and refresh stayed at zero changes, "
        "quota drift was repaired, and the original access key read the same object",
        flush=True,
    )


def bootstrap(garage, config, work, env, server):
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        fixture.require(server.poll() is None, "Garage exited before layout bootstrap")
        result = subprocess.run(
            [garage, "-c", str(config), "node", "id", "-q"],
            cwd=work, capture_output=True, text=True, env=env, timeout=3, check=False,
        )
        if result.returncode == 0:
            node_id = result.stdout.strip().split("@")[0]
            break
        time.sleep(0.25)
    else:
        raise RuntimeError("Garage did not report a node ID within 30 seconds")

    for args in (
        ["layout", "assign", "-z", "dc1", "-c", "1G", node_id],
        ["layout", "apply", "--version", "1"],
    ):
        fixture.command([garage, "-c", str(config), *args], work, env, "bootstrap Garage")


def main():
    garage = shutil.which(os.environ.get("GARAGE_BIN", "garage"))
    fixture.require(garage, "Set GARAGE_BIN to an installed Garage executable")
    for cli in ("terraform", "tofu"):
        fixture.require(shutil.which(cli), f"Install {cli} on PATH")
    candidate = Path(sys.argv[1]).resolve()
    fixture.require(candidate.is_file(), "Build the provider before running the upgrade check")
    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix="garage-release-upgrade-") as name:
        work = Path(name)
        admin, rpc, s3 = fixture.fixture_ports()
        token = secrets.token_hex(32)
        endpoint = f"http://127.0.0.1:{admin}"
        config = work / "garage.toml"
        config.write_text(fixture.fixture_config(name, admin, rpc, s3, token))
        env = {
            "PATH": os.environ["PATH"],
            "LANG": "C.UTF-8",
            "GARAGE_ENDPOINT": endpoint,
            "GARAGE_TOKEN": token,
            "CHECKPOINT_DISABLE": "1",
            "AWS_EC2_METADATA_DISABLED": "true",
            "TF_IN_AUTOMATION": "1",
        }
        args = [garage, "-c", str(config), "server"]
        with (work / "garage.log").open("wb") as log:
            server = subprocess.Popen(args, env=env, cwd=work, stdout=log, stderr=subprocess.STDOUT)
            try:
                bootstrap(garage, config, work, env, server)
                fixture.wait_for_garage(server, endpoint, token)
                for cli in ("terraform", "tofu"):
                    exercise(cli, work, endpoint, f"http://127.0.0.1:{s3}", env, candidate)
            finally:
                server.terminate()
                try:
                    server.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    server.kill()
                    server.wait()


if __name__ == "__main__":
    try:
        main()
    except RuntimeError as err:
        raise SystemExit(f"Release upgrade rehearsal failed: {err}") from None
    except (OSError, ValueError, KeyError, BotoCoreError, ClientError, subprocess.TimeoutExpired) as err:
        raise SystemExit(f"Release upgrade rehearsal failed: {type(err).__name__}") from None
