"""Rehearse managed bucket CORS against native Garage and a headless browser."""
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import secrets
import shutil
import socket
import subprocess
import tempfile
import threading
from urllib.error import HTTPError, URLError
from urllib.request import ProxyHandler, Request, build_opener

import boto3
from botocore.config import Config
from botocore.exceptions import BotoCoreError, ClientError

from check_migration import fixture_config, read_resources, require
from check_write_only_key import cli_config, http_json, ports, run_server


OBJECT = b"Garage CORS fixture object"


@contextmanager
def browser_origin():
    class OriginPage(BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(200)
            self.send_header("Content-Type", "text/html")
            self.end_headers()
            self.wfile.write(self.server.page)

        def log_message(self, *_):
            pass

    with ThreadingHTTPServer(("127.0.0.1", 0), OriginPage) as server:
        server.page = b""
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield f"http://127.0.0.1:{server.server_port}", server
        finally:
            server.shutdown()
            thread.join()


def verify_preflight(browser, work, endpoint, page, url, expected):
    page.page = f"""<!doctype html><body data-result="pending">
<script>
try {{
  const request = new XMLHttpRequest();
  request.open("GET", {json.dumps(url)}, false);
  request.setRequestHeader("x-cors-fixture", "1");
  request.send();
  document.body.dataset.result =
    request.status === 200 && request.responseText === {json.dumps(OBJECT.decode())}
      ? "allowed" : "unexpected";
}} catch (err) {{
  document.body.dataset.result = err.name === "NetworkError" ? "denied" : "unexpected";
}}
</script></body>""".encode()
    with tempfile.TemporaryDirectory(prefix="chromium-", dir=work) as profile:
        proc = subprocess.run(
            [browser, "--headless", "--disable-gpu", "--disable-background-networking",
             "--no-first-run", "--no-default-browser-check", f"--user-data-dir={profile}",
             "--dump-dom", endpoint],
            capture_output=True, timeout=40, check=False,
        )
    require(
        proc.returncode == 0 and f'data-result="{expected}"'.encode() in proc.stdout,
        f"Chromium did not show the expected {expected} CORS result",
    )


@contextmanager
def admin_with_dropped_response(upstream, *, timeout=5):
    class ResponseFixture(BaseHTTPRequestHandler):
        def forward(self):
            length = int(self.headers.get("Content-Length", 0))
            data = self.rfile.read(length) if length else None
            self.server.requests.append((self.path.split("?", 1)[0].split("/")[-1], data))
            headers = {name: self.headers[name] for name in ("Authorization", "Content-Type") if name in self.headers}
            request = Request(upstream + self.path, data=data, headers=headers, method=self.command)
            try:
                result = build_opener(ProxyHandler({})).open(request, timeout=timeout)
            except HTTPError as error:
                result = error
            with result:
                body = result.read()
                if self.server.drop_next and self.path.startswith("/v2/UpdateBucket?") and result.status == 200:
                    self.server.drop_next = False
                    self.server.dropped += 1
                    self.close_connection = True
                    self.connection.shutdown(socket.SHUT_RDWR)
                    return
                self.send_response(result.status)
                self.send_header("Content-Type", result.headers.get("Content-Type", "application/json"))
                self.end_headers()
                self.wfile.write(body)

        do_GET = forward
        do_POST = forward

        def log_message(self, *_):
            pass

    with ThreadingHTTPServer(("127.0.0.1", 0), ResponseFixture) as server:
        server.drop_next = False
        server.requests = []
        server.dropped = 0
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield f"http://127.0.0.1:{server.server_port}", server
        finally:
            server.shutdown()
            thread.join()


def configure(directory, alias, max_objects, policy=None, include_key=True):
    bucket = {
        "global_alias": alias,
        "max_objects": max_objects,
        "website_access": True,
        "index_document": "index.html",
    }
    if policy is not None:
        bucket["cors_rules"] = policy
    resources = {"garage_bucket": {"test": bucket}}
    if include_key:
        resources.update({
            "garage_key": {"app": {"name": alias}},
            "garage_bucket_permission": {"app": {
                "bucket_id": "${garage_bucket.test.id}",
                "access_key_id": "${garage_key.app.id}",
                "read": True, "write": True, "owner": False,
            }},
        })
    (directory / "main.tf.json").write_text(json.dumps({
        "terraform": {"required_providers": {
            "garage": {"source": "vhco-pro/garage", "version": "0.0.1"},
        }},
        "resource": resources,
    }))


def fixture_cli(executable, name, directory, binary, env):
    registry = "registry.terraform.io" if name == "terraform" else "registry.opentofu.org"
    settings = cli_config(directory, binary, registry)
    cli_env = {**env, "TF_CLI_CONFIG_FILE": settings, "TOFU_CLI_CONFIG_FILE": settings}

    def run(label, *args, expected=0, diagnostic=None, env_overrides=None):
        try:
            proc = subprocess.run(
                [executable, *args, "-no-color"], cwd=directory, env={**cli_env, **(env_overrides or {})},
                capture_output=True, timeout=180, check=False,
            )
        except subprocess.TimeoutExpired as err:
            raise RuntimeError(f"{name}: {label} timed out") from err
        if proc.returncode != expected:
            # Print the CLI diagnostic headline, without the configuration or its values.
            diagnostic_title = next(
                (line for line in proc.stderr.decode(errors="replace").splitlines() if line.startswith("Error: ")),
                "No error title from the CLI",
            )
            raise RuntimeError(f"{name}: {label} returned {proc.returncode}, expected {expected}. {diagnostic_title}")
        if diagnostic:
            require(diagnostic in proc.stderr, f"{name}: {label} did not report the expected reason")

    run("initialise", "init", "-backend=false", "-input=false")
    return run


def admin_api(env, operation, value=None, query="", *, timeout=4):
    return http_json(
        f'{env["GARAGE_ENDPOINT"]}/v2/{operation}{query}',
        headers={"Authorization": "Bearer " + env["GARAGE_TOKEN"]},
        value=value, timeout=timeout,
    )


def normal_policy(bucket):
    return [
        {key: value for key, value in rule.items() if value is not None and value != []}
        for rule in bucket.get("corsRules", []) or []
    ]


def exercise(name, executable, work, binary, browser, env, s3, website):
    work.mkdir()
    alias = f"cors-{name}-{secrets.token_hex(4)}"
    previous = {"AllowedOrigin": ["https://legacy.example"], "AllowedMethod": ["GET"]}
    bucket_id = admin_api(env, "CreateBucket", {"globalAlias": alias})["id"]
    query = f"?id={bucket_id}"

    def bucket():
        return admin_api(env, "GetBucketInfo", query=query)

    def set_policy(rules):
        admin_api(env, "UpdateBucket", {"corsRules": rules}, query)

    def assert_policy(expected):
        require(normal_policy(bucket()) == expected, f"{name}: live CORS policy differed from the expected ordered rules")

    admin_api(env, "UpdateBucket", {
        "corsRules": [previous], "quotas": {"maxObjects": 40},
        "websiteAccess": {"enabled": True, "indexDocument": "index.html"},
    }, query)
    configure(work, alias, 40)
    run = fixture_cli(executable, name, work, binary, env)
    run("import unmanaged bucket", "import", "-input=false", "garage_bucket.test", bucket_id)
    run("create access key and grant", "apply", "-auto-approve", "-input=false")
    assert_policy([previous])

    configure(work, alias, 50)
    run("change quota on unmanaged bucket", "apply", "-auto-approve", "-input=false")
    assert_policy([previous])

    state = read_resources(work)
    require(state["garage_bucket"]["id"] == bucket_id, f"{name}: imported bucket ID changed")
    credentials = state["garage_key"]
    client = boto3.client(
        "s3", endpoint_url=s3, region_name="garage",
        aws_access_key_id=credentials["id"], aws_secret_access_key=credentials["secret_access_key"],
        config=Config(
            signature_version="s3v4", s3={"addressing_style": "path"},
            connect_timeout=3, read_timeout=3, retries={"max_attempts": 1},
            proxies={}, request_checksum_calculation="when_required",
            response_checksum_validation="when_required",
        ),
    )
    client.put_object(Bucket=alias, Key="index.html", Body=OBJECT)
    object_url = client.generate_presigned_url(
        "get_object", Params={"Bucket": alias, "Key": "index.html"}, ExpiresIn=180,
    )

    with browser_origin() as (allowed, allowed_page), browser_origin() as (denied, denied_page):
        policy = [
            {"id": "browser", "allowed_origins": [allowed], "allowed_methods": ["GET"],
             "allowed_headers": ["x-cors-fixture"], "expose_headers": ["etag"], "max_age_seconds": 1800},
            {"id": "second", "allowed_origins": ["https://other.example"], "allowed_methods": ["HEAD"]},
        ]
        expected = [
            {"ID": "browser", "AllowedOrigin": [allowed], "AllowedMethod": ["GET"],
             "AllowedHeader": ["x-cors-fixture"], "ExposeHeader": ["etag"], "MaxAgeSeconds": 1800},
            {"ID": "second", "AllowedOrigin": ["https://other.example"], "AllowedMethod": ["HEAD"]},
        ]
        configure(work, alias, 65, policy)
        run("adopt CORS and change quota together", "apply", "-auto-approve", "-input=false")
        assert_policy(expected)
        verify_preflight(browser, work, allowed, allowed_page, object_url, "allowed")
        verify_preflight(browser, work, denied, denied_page, object_url, "denied")
        run("first no-op plan", "plan", "-detailed-exitcode", "-input=false")
        run("second no-op plan", "plan", "-detailed-exitcode", "-input=false")

        set_policy(list(reversed(expected)))
        run("detect reordered rules", "plan", "-detailed-exitcode", "-input=false", expected=2)
        run("repair managed CORS", "apply", "-auto-approve", "-input=false")
        assert_policy(expected)

        configure(work, alias, 65)
        run("relinquish CORS", "apply", "-auto-approve", "-input=false")
        assert_policy(expected)
        configure(work, alias, 65, [])
        run("explicitly clear CORS", "apply", "-auto-approve", "-input=false")
        assert_policy([])
        run("no-op plan after clear", "plan", "-detailed-exitcode", "-input=false")
        set_policy([previous])
        run("detect drift while managed empty", "plan", "-detailed-exitcode", "-input=false", expected=2)
        run("repair managed empty policy", "apply", "-auto-approve", "-input=false")
        assert_policy([])
        run("no-op plan after repair", "plan", "-detailed-exitcode", "-input=false")

    latest = bucket()
    require(latest["id"] == bucket_id and latest["quotas"]["maxObjects"] == 65,
            f"{name}: a CORS update changed bucket identity or quota")
    request = Request(website + "/", headers={"Host": f"{alias}.fixture.test"})
    with build_opener(ProxyHandler({})).open(request, timeout=4) as response:
        require(response.read() == OBJECT, f"{name}: website stopped serving the original S3 object")
    with client.get_object(Bucket=alias, Key="index.html")["Body"] as body:
        require(body.read() == OBJECT, f"{name}: S3 object changed")
    print(f"{name}: imported CORS, Chromium allow and deny, drift, clear, no-op plans, quota and website passed", flush=True)


def exercise_recovery(name, executable, work, binary, env):
    work.mkdir()
    alias = f"recover-{name}-{secrets.token_hex(4)}"
    policy = [{"allowed_origins": ["https://fixture.example"], "allowed_methods": ["GET"]}]
    configure(work, alias, 40, policy, include_key=False)
    with admin_with_dropped_response(env["GARAGE_ENDPOINT"]) as (endpoint, proxy):
        run = fixture_cli(executable, name, work, binary, {**env, "GARAGE_ENDPOINT": endpoint})
        for invalid, diagnostic in (
            ({"allowed_methods": ["GET POST"]}, b"must have a valid HTTP format"),
            ({"allowed_origins": ["https://fixture.example/path"]}, b"must have a valid HTTP format"),
            ({"max_age_seconds": -1}, b"at least 0"),
        ):
            configure(work, alias, 40, [{**policy[0], **invalid}], include_key=False)
            run("reject an invalid CORS rule", "plan", "-detailed-exitcode", "-input=false",
                expected=1, diagnostic=diagnostic)
        configure(work, alias, 40, policy, include_key=False)
        proxy.drop_next = True
        run("recover CORS receipt during bucket creation", "apply", "-auto-approve", "-input=false")
        require(proxy.dropped == 1, f"{name}: the proxy did not drop the initial write response")
        bucket_id = read_resources(work)["garage_bucket"]["id"]
        run("no replacement after the lost create response", "plan", "-detailed-exitcode", "-input=false")

        configure(work, alias, 40, [], include_key=False)
        proxy.drop_next = True
        run("recover CORS receipt during bucket update", "apply", "-auto-approve", "-input=false")
        require(proxy.dropped == 2, f"{name}: the proxy did not drop the update response")
        require(read_resources(work)["garage_bucket"]["id"] == bucket_id, f"{name}: recovery changed the bucket ID")
        run("no replacement after the lost update response", "plan", "-detailed-exitcode", "-input=false")
    print(f"{name}: confirmed lost CORS responses during create and update produced zero-change plans", flush=True)


def exercise_old(name, executable, work, binary, env):
    work.mkdir()
    alias = f"legacy-{name}-{secrets.token_hex(4)}"
    configure(work, alias, 40, [], include_key=False)
    run = fixture_cli(executable, name, work, binary, env)
    before = {bucket["id"] for bucket in admin_api(env, "ListBuckets")}
    run("reject policy on older Garage", "apply", "-auto-approve", "-input=false",
        expected=1, diagnostic=b"Garage 2.6.0")
    after = {bucket["id"] for bucket in admin_api(env, "ListBuckets")}
    require(after == before, f"{name}: unsupported CORS created a bucket")
    configure(work, alias, 40, include_key=False)
    run("legacy apply with CORS omitted", "apply", "-auto-approve", "-input=false")
    run("legacy no-op plan", "plan", "-detailed-exitcode", "-input=false")
    configure(work, alias, 70, [], include_key=False)
    run("reject policy update on older Garage", "apply", "-auto-approve", "-input=false",
        expected=1, diagnostic=b"Garage 2.6.0")
    bucket_id = read_resources(work)["garage_bucket"]["id"]
    require(admin_api(env, "GetBucketInfo", query=f"?id={bucket_id}")["quotas"]["maxObjects"] == 40,
            f"{name}: unsupported CORS changed the bucket quota")
    print(f"{name}: Garage 2.0.0 rejected managed CORS and preserved legacy behavior", flush=True)


def main():
    modern = shutil.which(os.environ.get("GARAGE_BIN", "garage"))
    older = shutil.which(os.environ.get("GARAGE_OLD_BIN", "garage-2.0.0"))
    browser = shutil.which(os.environ.get("CHROMIUM_BIN", "chromium")) or shutil.which("chromium-browser")
    require(modern and older, "Set GARAGE_BIN to Garage 2.6.0 and GARAGE_OLD_BIN to Garage 2.0.0")
    require(browser, "Set CHROMIUM_BIN to a Chromium executable")
    executables = [(cli, shutil.which(cli)) for cli in ("terraform", "tofu")]
    require(all(path for _, path in executables), "Install both Terraform and OpenTofu on PATH")
    binary = Path("terraform-provider-garage").resolve()
    require(binary.is_file(), "Build the provider with make build before running the fixture")
    os.umask(0o077)

    with tempfile.TemporaryDirectory(prefix="garage-cors-") as directory:
        root = Path(directory)
        for garage, label in ((modern, "2.6.0"), (older, "2.0.0")):
            work = root / label
            work.mkdir()
            admin, rpc, s3, web = ports()
            token = secrets.token_hex(32)
            config = work / "garage.toml"
            config.write_text(fixture_config(str(work), admin, rpc, s3, token) + f'''
[s3_web]
bind_addr = "127.0.0.1:{web}"
root_domain = ".fixture.test"
''')
            env = {
                "PATH": os.environ["PATH"], "LANG": "C.UTF-8",
                "GARAGE_ENDPOINT": f"http://127.0.0.1:{admin}", "GARAGE_TOKEN": token,
                "TF_IN_AUTOMATION": "1", "CHECKPOINT_DISABLE": "1",
                "AWS_EC2_METADATA_DISABLED": "true",
            }
            args = [garage, "-c", str(config), "server"]
            with run_server(args, env, work, "Garage", lambda: admin_api(env, "GetClusterStatus")["nodes"]):
                node = next(node for node in admin_api(env, "GetClusterStatus")["nodes"] if node["isUp"])
                admin_api(env, "UpdateClusterLayout", {
                    "roles": [{"id": node["id"], "zone": "zone", "capacity": 1073741824, "tags": []}],
                })
                admin_api(env, "ApplyClusterLayout", {"version": 1})
                for name, executable in executables:
                    if label == "2.6.0":
                        exercise(name, executable, work / name, binary, browser, env,
                                 f"http://127.0.0.1:{s3}", f"http://127.0.0.1:{web}")
                        exercise_recovery(name, executable, work / (name + "-recovery"), binary, env)
                    else:
                        exercise_old(name, executable, work / name, binary, env)


if __name__ == "__main__":
    try:
        main()
    except RuntimeError as err:
        raise SystemExit(f"CORS rehearsal failed: {err}") from None
    except (OSError, ValueError, KeyError, BotoCoreError, ClientError, URLError, subprocess.TimeoutExpired) as err:
        raise SystemExit(f"CORS rehearsal failed: {type(err).__name__}") from None
