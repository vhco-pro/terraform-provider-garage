"""Rehearse a Garage provider switch on a temporary single-node cluster."""
import json
import os
from pathlib import Path
import secrets
import shutil
import socket
import subprocess
import tempfile
import time
from urllib.error import URLError
from urllib.request import ProxyHandler, Request, build_opener

import boto3
from botocore.config import Config
from botocore.exceptions import BotoCoreError, ClientError


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def command(args, directory, env, label):
    result = subprocess.run(
        args, cwd=directory, env=env, capture_output=True, timeout=180, check=False,
    )
    require(result.returncode == 0, f"{label} exited {result.returncode}")
    return result.stdout


def fixture_ports():
    with socket.socket() as admin, socket.socket() as rpc, socket.socket() as s3:
        for port in (admin, rpc, s3):
            port.bind(("127.0.0.1", 0))
        return [port.getsockname()[1] for port in (admin, rpc, s3)]


def wait_for_garage(server, endpoint, token):
    client = build_opener(ProxyHandler({}))
    request = Request(
        endpoint + "/v2/GetClusterHealth", headers={"Authorization": f"Bearer {token}"},
    )
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        require(server.poll() is None, "Garage exited during startup")
        try:
            with client.open(request, timeout=1) as response:
                if json.load(response)["status"] == "healthy":
                    return
        except (URLError, TimeoutError):
            pass
        time.sleep(0.25)
    raise RuntimeError("Garage did not become healthy within 30 seconds")


def fixture_config(work, admin, rpc, s3, token, *, replication_factor=1, rpc_secret=None):
    if rpc_secret is None:
        rpc_secret = secrets.token_hex(32)
    return f"""metadata_dir = "{work}/meta"
data_dir = "{work}/data"
db_engine = "sqlite"
replication_factor = {replication_factor}
rpc_bind_addr = "127.0.0.1:{rpc}"
rpc_public_addr = "127.0.0.1:{rpc}"
rpc_secret = "{rpc_secret}"

[s3_api]
api_bind_addr = "127.0.0.1:{s3}"
s3_region = "garage"

[admin]
api_bind_addr = "127.0.0.1:{admin}"
admin_token = "{token}"
"""


def provider_config(endpoint, alias, destination):
    provider = "vhco-pro" if destination else "jkossis"
    version = "0.1.5" if destination else "1.0.5"
    website = "website_access" if destination else "website_enabled"
    prefix = "" if destination else "website_"
    return f"""terraform {{
  required_providers {{
    garage = {{
      source  = "{provider}/garage"
      version = "{version}"
    }}
  }}
}}

provider "garage" {{
  endpoint = "{endpoint}"
}}

resource "garage_bucket" "test" {{
  global_alias = "{alias}"
  max_size     = 10485760
  max_objects  = 100
  {website}     = true
  {prefix}index_document = "index.html"
  {prefix}error_document = "error.html"
}}

resource "garage_key" "app" {{
  name = "{alias}"
}}

resource "garage_bucket_permission" "app" {{
  bucket_id     = garage_bucket.test.id
  access_key_id = garage_key.app.id
  read          = true
  write         = true
  owner         = false
}}
"""


def read_resources(directory):
    state = json.loads((directory / "terraform.tfstate").read_bytes())
    return {
        resource["type"]: resource["instances"][0]["attributes"]
        for resource in state["resources"]
    }


def check_import(source, imported):
    require(source.keys() == imported.keys(), "Imported resource types changed")
    for kind in source:
        require(source[kind]["id"] == imported[kind]["id"], f"{kind} ID changed")

    key = "garage_key"
    require(
        source[key]["secret_access_key"] == imported[key]["secret_access_key"],
        "Imported access key credentials changed",
    )
    perm = "garage_bucket_permission"
    for field in ("read", "write", "owner"):
        require(source[perm][field] == imported[perm][field], f"{field} permission changed")
    bucket = "garage_bucket"
    mappings = {
        "global_alias": "global_alias",
        "max_objects": "max_objects",
        "max_size": "max_size",
        "website_enabled": "website_access",
        "website_index_document": "index_document",
        "website_error_document": "error_document",
    }
    for old, new in mappings.items():
        require(source[bucket][old] == imported[bucket][new], f"{new} changed")


def rehearse(cli, executable, work, env, s3_endpoint):
    def run(directory, label, *args):
        return command([executable, *args], directory, env, f"{cli}: {label}")

    alias = f"migration-{cli}-{secrets.token_hex(4)}"
    source, swapped, imported = [work / f"{cli}-{kind}" for kind in ("source", "swap", "import")]
    for directory in (source, swapped, imported):
        directory.mkdir(mode=0o700)
        (directory / "main.tf").write_text(
            provider_config(env["GARAGE_ENDPOINT"], alias, directory != source),
        )
        run(directory, f"initialize {directory.name}", "init", "-backend=false", "-input=false")

    run(source, "create the lab resources", "apply", "-auto-approve", "-input=false")
    before = read_resources(source)
    bucket_id = before["garage_bucket"]["id"]
    key = before["garage_key"]
    require(key["secret_access_key"], "The source provider did not return credentials")
    s3 = boto3.client(
        "s3", endpoint_url=s3_endpoint, region_name="garage",
        aws_access_key_id=key["id"], aws_secret_access_key=key["secret_access_key"],
        config=Config(
            signature_version="s3v4", s3={"addressing_style": "path"},
            connect_timeout=3, read_timeout=3, retries={"max_attempts": 1},
            proxies={}, request_checksum_calculation="when_required",
            response_checksum_validation="when_required",
        ),
    )
    payload = b"Garage migration sentinel"
    object_key = "original-object"
    s3.put_object(Bucket=alias, Key=object_key, Body=payload)

    source_state = (source / "terraform.tfstate").read_bytes()
    (swapped / "terraform.tfstate").write_bytes(source_state)
    registry = "registry.terraform.io" if cli == "terraform" else "registry.opentofu.org"
    run(
        swapped, "replace provider address", "state", "replace-provider", "-auto-approve",
        "-backup=before-swap.tfstate", f"{registry}/jkossis/garage", f"{registry}/vhco-pro/garage",
    )
    require((swapped / "before-swap.tfstate").read_bytes() == source_state, "State backup changed")
    require(read_resources(swapped) == before, "Address replacement changed resource state")
    run(swapped, "plan after address replacement", "plan", "-detailed-exitcode", "-input=false")

    for address, identity in (
        ("garage_bucket.test", bucket_id),
        ("garage_key.app", key["id"]),
        ("garage_bucket_permission.app", f"{bucket_id}/{key['id']}"),
    ):
        run(imported, f"import {address}", "import", "-input=false", address, identity)
    check_import(before, read_resources(imported))
    for label in ("plan after importing", "repeat plan after importing"):
        run(imported, label, "plan", "-detailed-exitcode", "-input=false")
    with s3.get_object(Bucket=alias, Key=object_key)["Body"] as contents:
        require(contents.read() == payload, "The original credentials or object changed")
    print(f"{cli}: all three plans had zero changes and the original key read the same object")


def main():
    garage = shutil.which(os.environ.get("GARAGE_BIN", "garage"))
    require(garage, "Set GARAGE_BIN to an installed Garage 2.6.0 executable")
    executables = {name: shutil.which(name) for name in ("terraform", "tofu")}
    require(all(executables.values()), "Install both terraform and tofu on PATH")
    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix="garage-migration-") as directory:
        work = Path(directory)
        admin, rpc, s3 = fixture_ports()
        token = secrets.token_hex(32)
        endpoint = f"http://127.0.0.1:{admin}"
        config = work / "garage.toml"
        config.write_text(fixture_config(directory, admin, rpc, s3, token))
        cli_config = work / "cli.rc"
        cli_config.write_text("provider_installation {\n  direct {}\n}\n")
        env = {
            "PATH": os.environ["PATH"],
            "LANG": "C.UTF-8",
            "GARAGE_ENDPOINT": endpoint,
            "GARAGE_TOKEN": token,
            "TF_CLI_CONFIG_FILE": str(cli_config),
            "TOFU_CLI_CONFIG_FILE": str(cli_config),
            "TF_IN_AUTOMATION": "1",
            "CHECKPOINT_DISABLE": "1",
            "AWS_EC2_METADATA_DISABLED": "true",
        }
        with (work / "garage.log").open("wb") as log:
            server = subprocess.Popen(
                [str(Path(garage).resolve()), "-c", str(config), "server", "--single-node"],
                env=env, cwd=work, stdout=log, stderr=subprocess.STDOUT,
            )
            try:
                wait_for_garage(server, endpoint, token)
                for cli, executable in executables.items():
                    rehearse(cli, executable, work, env, f"http://127.0.0.1:{s3}")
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
        raise SystemExit(f"Migration rehearsal failed: {err}") from None
    except (OSError, ValueError, KeyError, BotoCoreError, ClientError, subprocess.TimeoutExpired) as err:
        raise SystemExit(f"Migration rehearsal failed: {type(err).__name__}") from None
