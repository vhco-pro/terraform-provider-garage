"""Exercise write-only Garage keys with real Vault, Garage, Terraform and OpenTofu."""
import base64
from contextlib import contextmanager, ExitStack
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import socket
import subprocess
import tempfile
import time
from urllib.error import HTTPError, URLError
from urllib.parse import urlencode
from urllib.request import ProxyHandler, Request, build_opener
import zipfile

import boto3
from botocore.config import Config


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def ports():
    with ExitStack() as stack:
        sockets = [stack.enter_context(socket.socket()) for _ in range(4)]
        for sock in sockets:
            sock.bind(("127.0.0.1", 0))
        return [sock.getsockname()[1] for sock in sockets]


def http_json(url, *, headers=None, value=None, method=None, status=200, timeout=4):
    body = json.dumps(value).encode() if value is not None else None
    request = Request(url, data=body, headers=headers or {}, method=method)
    if body is not None:
        request.add_header("Content-Type", "application/json")
    try:
        response = build_opener(ProxyHandler({})).open(request, timeout=timeout)
    except HTTPError as err:
        response = err
    with response:
        require(response.code == status, f"fixture request expected HTTP {status}, got {response.code}")
        data = response.read()
        return json.loads(data) if data else None


@contextmanager
def run_server(args, env, work, name, ready):
    with (work / f"{name}.log").open("wb") as log:
        process = subprocess.Popen(args, env=env, cwd=work, stdout=log, stderr=subprocess.STDOUT)
        try:
            deadline = time.monotonic() + 30
            while time.monotonic() < deadline:
                require(process.poll() is None, f"{name} exited during startup")
                try:
                    if ready():
                        break
                except (URLError, TimeoutError, RuntimeError):
                    pass
                time.sleep(0.25)
            else:
                raise RuntimeError(f"{name} did not become ready")
            yield
        finally:
            process.terminate()
            try:
                process.wait(timeout=10)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()


def new_pair():
    return "GK" + secrets.token_hex(12), secrets.token_hex(32)


def write_vault_pair(vault, token, name, pair):
    http_json(
        f"{vault}/v1/secret/data/{name}", headers={"X-Vault-Token": token},
        value={"data": {"access_key_id": pair[0], "secret_access_key": pair[1]}},
    )


def cli_config(work, binary, registry):
    target = subprocess.check_output(
        ["go", "env", "GOOS", "GOARCH"], text=True,
    ).splitlines()
    mirror = work / "mirror"
    package = mirror / registry / "vhco-pro" / "garage" / "0.0.1" / "_".join(target)
    package.mkdir(parents=True)
    shutil.copy2(binary, package / "terraform-provider-garage_v0.0.1")
    path = work / f"{registry}.rc"
    path.write_text(f"""provider_installation {{
  filesystem_mirror {{
    path    = "{mirror}"
    include = ["{registry}/vhco-pro/garage"]
  }}
  direct {{
    exclude = ["{registry}/vhco-pro/garage"]
  }}
}}
""")
    return str(path)


def configuration(alias, name="", extra=""):
    return f"""terraform {{
  required_providers {{
    garage = {{
      source  = "vhco-pro/garage"
      version = "0.0.1"
    }}
    vault = {{
      source  = "hashicorp/vault"
      version = "5.13.0"
    }}
  }}
}}
provider "vault" {{
  skip_child_token = true
}}
ephemeral "vault_kv_secret_v2" "pair" {{
  mount = "secret"
  name  = "{alias}"
}}
variable "key_id" {{
  type      = string
  ephemeral = true
}}
variable "key_secret" {{
  type      = string
  sensitive = true
  ephemeral = true
}}
resource "garage_key_write_only" "vault" {{
  access_key_id_wo     = ephemeral.vault_kv_secret_v2.pair.data["access_key_id"]
  secret_access_key_wo = ephemeral.vault_kv_secret_v2.pair.data["secret_access_key"]
  {name}
}}
resource "garage_key_write_only" "direct" {{
  access_key_id_wo     = var.key_id
  secret_access_key_wo = var.key_secret
}}
resource "garage_bucket" "fixture" {{
  global_alias = "{alias}"
}}
resource "garage_bucket_permission" "vault" {{
  bucket_id     = garage_bucket.fixture.id
  access_key_id = garage_key_write_only.vault.id
  read          = true
  write         = true
}}
resource "garage_bucket_permission" "direct" {{
  bucket_id     = garage_bucket.fixture.id
  access_key_id = garage_key_write_only.direct.id
  read          = true
  write         = true
}}
{extra}
"""


def inspect_payload(data, expected_absent, label):
    secrets_as_bytes = [secret.encode() for secret in expected_absent]
    require(not any(secret in data for secret in secrets_as_bytes), f"credential leaked into {label}")
    for encoded in re.findall(rb"[A-Za-z0-9+/]{32,}={0,2}", data):
        if len(encoded) % 4:
            continue
        decoded = base64.b64decode(encoded)
        require(not any(secret in decoded for secret in secrets_as_bytes), f"encoded credential leaked into {label}")


def inspect_state(directory, expected_absent):
    for path in directory.glob("terraform.tfstate*"):
        inspect_payload(path.read_bytes(), expected_absent, path.name)
    state = json.loads((directory / "terraform.tfstate").read_bytes())
    return {
        item["name"]: item["instances"][0]["attributes"]
        for item in state["resources"] if item["type"] == "garage_key_write_only"
    }


def assert_access(endpoint, alias, pair):
    client = boto3.client(
        "s3", endpoint_url=endpoint, region_name="garage",
        aws_access_key_id=pair[0], aws_secret_access_key=pair[1],
        config=Config(
            signature_version="s3v4", s3={"addressing_style": "path"},
            connect_timeout=3, read_timeout=3, retries={"max_attempts": 1},
            proxies={}, request_checksum_calculation="when_required",
            response_checksum_validation="when_required",
        ),
    )
    object_name = "witness-" + secrets.token_hex(4)
    payload = b"write-only Garage key access"
    client.put_object(Bucket=alias, Key=object_name, Body=payload)
    with client.get_object(Bucket=alias, Key=object_name)["Body"] as body:
        require(body.read() == payload, "credential could not read its private bucket object")


def check_cli(cli, work, binary, env, s3):
    registry = "registry.terraform.io" if cli == "terraform" else "registry.opentofu.org"
    env = env.copy()
    cli_settings = cli_config(work, binary, registry)
    env.update(TF_CLI_CONFIG_FILE=cli_settings, TOFU_CLI_CONFIG_FILE=cli_settings)
    directory = work / cli
    directory.mkdir()
    module = directory / "main.tf"
    alias = f"write-only-{cli}-{secrets.token_hex(4)}"
    plan_secrets = [new_pair(), new_pair()]
    vault_pair, direct_pair = [(key_id, secrets.token_hex(32)) for key_id, _ in plan_secrets]
    expected_absent = [secret for _, secret in [*plan_secrets, vault_pair, direct_pair]]
    admin = env["GARAGE_ENDPOINT"]
    admin_headers = {"Authorization": f"Bearer {env['GARAGE_TOKEN']}"}

    def run(label, *args, status=0):
        result = subprocess.run(
            [cli, *args], cwd=directory, env=env, capture_output=True, timeout=180, check=False,
        )
        inspect_payload(result.stdout, expected_absent, f"{cli} {label} stdout")
        inspect_payload(result.stderr, expected_absent, f"{cli} {label} diagnostics")
        summary = result.stderr.decode(errors="replace")[-1200:]
        require(result.returncode == status, f"{cli} {label} exited {result.returncode}: {summary}")
        return result.stdout + result.stderr

    def seed(vault_value, direct_value):
        write_vault_pair(env["VAULT_ADDR"], env["VAULT_TOKEN"], alias, vault_value)
        env.update(TF_VAR_key_id=direct_value[0], TF_VAR_key_secret=direct_value[1])

    module.write_text(configuration(alias))
    seed(*plan_secrets)
    run("init", "init", "-backend=false", "-input=false", "-no-color")
    run("saved plan", "plan", "-detailed-exitcode", "-out=key.plan", "-input=false", "-no-color", status=2)
    run("JSON saved plan", "show", "-json", "key.plan")
    with zipfile.ZipFile(directory / "key.plan") as archive:
        for entry in archive.namelist():
            inspect_payload(archive.read(entry), expected_absent, f"{cli} saved plan {entry}")

    seed(vault_pair, direct_pair)
    run("apply saved plan with current ephemeral inputs", "apply", "-input=false", "-no-color", "key.plan")
    resources = inspect_state(directory, expected_absent)
    for name, pair in (("vault", vault_pair), ("direct", direct_pair)):
        require(resources[name]["id"] == pair[0], f"{cli} {name} resource identity changed")
        require(resources[name]["name"] == "Imported key", f"{cli} did not preserve the server default name")
        assert_access(s3, alias, pair)

    module.write_text(configuration(alias, 'name = "Updated name"'))
    run("change name", "apply", "-auto-approve", "-input=false", "-no-color")
    run("refresh", "apply", "-refresh-only", "-auto-approve", "-input=false", "-no-color")
    require(inspect_state(directory, expected_absent)["vault"]["name"] == "Updated name", "wrong key name")
    for run_number in (1, 2):
        run(f"no-op plan {run_number}", "plan", "-detailed-exitcode", "-input=false", "-no-color")

    module.write_text(configuration(alias, 'name = "Updated name"', '''
resource "garage_key_write_only" "duplicate" {
  access_key_id_wo     = ephemeral.vault_kv_secret_v2.pair.data["access_key_id"]
  secret_access_key_wo = var.key_secret
}
resource "garage_key_write_only" "invalid" {
  access_key_id_wo     = "short"
  secret_access_key_wo = var.key_secret
}
'''))
    require(b"Invalid predefined key pair" in run(
        "invalid pair", "apply", "-target=garage_key_write_only.invalid",
        "-auto-approve", "-input=false", "-no-color", status=1,
    ), "missing invalid pair diagnostic")
    require(b"Key ID is already in use or retired" in run(
        "occupied ID", "apply", "-target=garage_key_write_only.duplicate",
        "-auto-approve", "-input=false", "-no-color", status=1,
    ), "missing occupied-key diagnostic")
    assert_access(s3, alias, vault_pair)

    module.write_text(configuration(alias, 'name = "Updated name"'))
    http_json(f"{admin}/v2/DeleteKey?{urlencode({'id': vault_pair[0]})}", headers=admin_headers, method="POST")
    require(b"Key ID is already in use or retired" in run(
        "retired ID", "apply", "-target=garage_key_write_only.vault",
        "-auto-approve", "-input=false", "-no-color", status=1,
    ), "missing retired-key diagnostic")
    replacement = new_pair()
    expected_absent.append(replacement[1])
    seed(replacement, direct_pair)
    run("restore grant with a fresh key", "apply", "-auto-approve", "-input=false", "-no-color")
    require(inspect_state(directory, expected_absent)["vault"]["id"] == replacement[0], "fresh key was not adopted")
    assert_access(s3, alias, replacement)
    http_json(f"{admin}/v2/DeleteKey?{urlencode({'id': direct_pair[0]})}", headers=admin_headers, method="POST")
    run(
        "destroy with an already-missing key", "destroy", "-refresh=false",
        "-target=garage_key_write_only.direct", "-target=garage_bucket_permission.direct",
        "-auto-approve", "-input=false", "-no-color",
    )
    require("direct" not in inspect_state(directory, expected_absent), "missing key not removed from state")
    print(f"{cli}: ephemeral Vault and variable inputs, saved plans, state, S3 grants and recovery passed")


def main():
    binaries = {name: shutil.which(os.environ.get(f"{name.upper()}_BIN", name)) for name in ("vault", "garage")}
    require(all(binaries.values()), "set GARAGE_BIN and VAULT_BIN to local executables")
    require(shutil.which("terraform") and shutil.which("tofu"), "install Terraform and OpenTofu on PATH")
    binary = Path(__file__).resolve().parents[1] / "terraform-provider-garage"
    require(binary.is_file(), "build the local provider with make build")
    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix="garage-write-only-") as directory:
        work = Path(directory)
        admin_port, rpc_port, s3_port, vault_port = ports()
        admin_token = secrets.token_hex(32)
        admin = f"http://127.0.0.1:{admin_port}"
        vault = f"http://127.0.0.1:{vault_port}"
        vault_token = secrets.token_hex(32)
        garage_config = work / "garage.toml"
        garage_config.write_text(f"""metadata_dir = "{work}/meta"
data_dir = "{work}/data"
db_engine = "sqlite"
replication_factor = 1
rpc_bind_addr = "127.0.0.1:{rpc_port}"
rpc_public_addr = "127.0.0.1:{rpc_port}"
rpc_secret = "{secrets.token_hex(32)}"

[s3_api]
api_bind_addr = "127.0.0.1:{s3_port}"
s3_region = "garage"

[admin]
api_bind_addr = "127.0.0.1:{admin_port}"
admin_token = "{admin_token}"
""")
        env = {
            "PATH": os.environ["PATH"],
            "LANG": "C.UTF-8",
            "GARAGE_ENDPOINT": admin,
            "GARAGE_TOKEN": admin_token,
            "VAULT_ADDR": vault,
            "VAULT_TOKEN": vault_token,
            "TF_IN_AUTOMATION": "1",
            "CHECKPOINT_DISABLE": "1",
            "AWS_EC2_METADATA_DISABLED": "true",
        }
        def garage_ready():
            response = http_json(
                admin + "/v2/GetClusterHealth", headers={"Authorization": f"Bearer {admin_token}"},
            )
            return response["status"] == "healthy"

        garage_args = [str(Path(binaries["garage"]).resolve()), "-c", str(garage_config), "server", "--single-node"]
        vault_args = [
            str(Path(binaries["vault"]).resolve()), "server", "-dev", "-dev-no-store-token",
            f"-dev-listen-address=127.0.0.1:{vault_port}",
        ]
        vault_env = {**env, "VAULT_DEV_ROOT_TOKEN_ID": vault_token}
        with run_server(garage_args, env, work, "Garage", garage_ready), run_server(
            vault_args, vault_env, work, "Vault", lambda: http_json(vault + "/v1/sys/health"),
        ):
            for cli in ("terraform", "tofu"):
                check_cli(cli, work, binary, env, f"http://127.0.0.1:{s3_port}")


if __name__ == "__main__":
    try:
        main()
    except RuntimeError as err:
        raise SystemExit(f"Write-only key check failed: {err}") from None
