"""Rehearse lifecycle management on disposable native Garage with both CLIs."""

from datetime import datetime, timedelta, timezone
from functools import partial
import json
import os
from pathlib import Path
import secrets
import shutil
import subprocess
import tempfile
import time
from urllib.error import URLError

import boto3
from botocore.config import Config
from botocore.exceptions import BotoCoreError, ClientError

from check_bucket_cors import admin_api, admin_with_dropped_response, fixture_cli
from check_migration import fixture_config, read_resources, require
from check_write_only_key import http_json, ports, run_server


APPLY = ("apply", "-auto-approve", "-input=false")
PLAN = ("plan", "-detailed-exitcode", "-input=false")
ADDRESS = "garage_bucket.test"
BUCKET_WRITES = {"CreateBucket", "UpdateBucket"}
EXTERNAL = {"ID": "external", "Status": "Enabled", "Filter": {"Prefix": "external/"},
            "Expiration": {"Days": 45}}
ABORT = {"ID": "uploads", "Status": "Enabled", "Filter": {"Prefix": "upload/"},
         "AbortIncompleteMultipartUpload": {"DaysAfterInitiation": 7}}
CORS = [{"AllowedOrigin": ["https://example.test"], "AllowedMethod": ["GET"]}]


def configure(directory, alias, quota, rules=None):
    bucket = {"global_alias": alias, "website_access": True, "index_document": "index.html",
              "max_objects": quota}
    if rules is not None:
        bucket["lifecycle_rules"] = rules
    (directory / "main.tf.json").write_text(json.dumps({
        "terraform": {"required_providers": {
            "garage": {"source": "vhco-pro/garage", "version": "0.0.1"},
        }},
        "resource": {"garage_bucket": {"test": bucket}},
    }))


def provision_layout(env):
    node = next(node for node in admin_api(env, "GetClusterStatus")["nodes"] if node["isUp"])
    admin_api(env, "UpdateClusterLayout", {
        "roles": [{"id": node["id"], "zone": "zone", "capacity": 1073741824, "tags": []}],
    })
    admin_api(env, "ApplyClusterLayout", {"version": 1})
    return node["id"]


def s3_for_bucket(env, endpoint, bucket_id):
    key = admin_api(env, "CreateKey", {"name": "lifecycle-fixture"})
    admin_api(env, "AllowBucketKey", {
        "bucketId": bucket_id, "accessKeyId": key["accessKeyId"],
        "permissions": {"read": True, "write": True, "owner": True},
    })
    return boto3.client(
        "s3", endpoint_url=endpoint, region_name="garage",
        aws_access_key_id=key["accessKeyId"], aws_secret_access_key=key["secretAccessKey"],
        config=Config(
            signature_version="s3v4", s3={"addressing_style": "path"},
            connect_timeout=3, read_timeout=3, retries={"max_attempts": 1}, proxies={},
            request_checksum_calculation="when_required", response_checksum_validation="when_required",
        ),
    )


def bucket_settings(env, bucket_id):
    return admin_api(env, "GetBucketInfo", query=f"?id={bucket_id}")


def set_rules(env, bucket_id, rules):
    admin_api(env, "UpdateBucket", {"lifecycleRules": rules}, query=f"?id={bucket_id}")


def policy(env, bucket_id):
    return bucket_settings(env, bucket_id).get("lifecycleRules") or []


def verify_invalid_rules(run, proxy, directory, alias):
    for rule, diagnostic in (
        ({"expiration": {"days": 0}}, b"Invalid lifecycle age"),
        ({"expiration": {"days": 2147483648}}, b"Invalid lifecycle age"),
        ({"expiration": {"date": "2025-02-29"}}, b"Invalid lifecycle date"),
        ({"expiration": {"date": "2026-03-01T12:00:00Z"}}, b"Invalid lifecycle date"),
        ({"expiration": {"days": 9, "date": "2026-03-01"}}, b"Invalid lifecycle expiration"),
        ({"expiration": {}}, b"Invalid lifecycle expiration"),
        ({}, b"Missing lifecycle action"),
        ({"expiration": {"days": 1}, "filter": {"object_size_less_than": -1}}, b"Invalid object size bounds"),
        ({"expiration": {"days": 1}, "filter": {
            "object_size_greater_than": 7, "object_size_less_than": 8,
        }}, b"Invalid object size bounds"),
        ({"abort_incomplete_multipart_upload": {"days_after_initiation": 0}}, b"Invalid multipart upload age"),
        ({"abort_incomplete_multipart_upload": {"days_after_initiation": 7}, "filter": {
            "object_size_greater_than": 1,
        }}, b"Invalid multipart upload filter"),
    ):
        configure(directory, alias, 40, [{"enabled": True, **rule}])
        proxy.requests.clear()
        run("invalid lifecycle configuration", *PLAN, expected=1, diagnostic=diagnostic)
        require(not any(operation in BUCKET_WRITES for operation, _ in proxy.requests),
                "invalid lifecycle configuration reached a bucket write")


def exercise_modern(name, executable, directory, binary, env, s3_endpoint):
    directory.mkdir()
    alias = f"lifecycle-{name}-{secrets.token_hex(4)}"
    bucket = admin_api(env, "CreateBucket", {"globalAlias": alias})
    bucket_id = bucket["id"]
    admin_api(env, "UpdateBucket", {
        "corsRules": CORS, "lifecycleRules": [EXTERNAL], "quotas": {"maxObjects": 40},
        "websiteAccess": {"enabled": True, "indexDocument": "index.html"},
    }, query=f"?id={bucket_id}")
    original = bucket_settings(env, bucket_id)
    s3 = s3_for_bucket(env, s3_endpoint, bucket_id)
    for key, payload in (("expire/match", b"match"), ("expire/lower-boundary", b"123"),
                         ("expire/upper-boundary", b"123456789"), ("unrelated/prefix", b"match")):
        s3.put_object(Bucket=alias, Key=key, Body=payload)
    upload = s3.create_multipart_upload(Bucket=alias, Key="upload/fresh")["UploadId"]
    past = (datetime.now(timezone.utc).date() - timedelta(days=1)).isoformat()

    rules = [
        {"id": "expire", "enabled": True, "expiration": {"date": past + "T00:00:00Z"},
         "filter": {"prefix": "expire/", "object_size_greater_than": 3, "object_size_less_than": 9}},
        {"id": "disabled", "enabled": False, "expiration": {"days": 30}, "filter": {}},
        {"id": "uploads", "enabled": True, "filter": {"prefix": "upload/"},
         "abort_incomplete_multipart_upload": {"days_after_initiation": 7}},
    ]
    expected = [
        {"ID": "expire", "Status": "Enabled", "Expiration": {"Date": past},
         "Filter": {"And": {"Prefix": "expire/", "ObjectSizeGreaterThan": 3, "ObjectSizeLessThan": 9}}},
        {"ID": "disabled", "Status": "Disabled", "Expiration": {"Days": 30}},
        ABORT,
    ]
    configure(directory, alias, 49)
    with admin_with_dropped_response(env["GARAGE_ENDPOINT"]) as (endpoint, proxy):
        run = fixture_cli(executable, name, directory, binary, {**env, "GARAGE_ENDPOINT": endpoint})
        verify_invalid_rules(run, proxy, directory, alias)

        configure(directory, alias, 49)
        run("import an unmanaged lifecycle policy", "import", "-input=false", ADDRESS, bucket_id)
        require(read_resources(directory)["garage_bucket"]["lifecycle_rules"] is None,
                f"{name}: imported lifecycle policy became managed")
        run("change quota on unmanaged lifecycle", *APPLY)
        require(policy(env, bucket_id) == [EXTERNAL], f"{name}: omitted policy was overwritten")

        configure(directory, alias, 49, [
            {"id": "external", "enabled": True, "filter": {"prefix": "external/"}, "expiration": {"days": 45}},
        ])
        proxy.requests.clear()
        run("adopt an identical external policy", *APPLY)
        require(not any(operation in BUCKET_WRITES for operation, _ in proxy.requests),
                f"{name}: adopting an identical policy issued a write")

        configure(directory, alias, 55, rules)
        proxy.requests.clear()
        run("replace lifecycle policy and change quota", *APPLY)
        writes = [json.loads(body) for operation, body in proxy.requests if operation == "UpdateBucket"]
        require(writes == [{"lifecycleRules": expected, "quotas": {"maxObjects": 55}}],
                f"{name}: combined apply sent the wrong fields")
        stored = bucket_settings(env, bucket_id)
        require(stored.get("lifecycleRules") == expected and stored["quotas"]["maxObjects"] == 55 and
                stored["corsRules"] == original["corsRules"] and stored["websiteConfig"] == original["websiteConfig"],
                f"{name}: policy order, combined quota or untouched settings differ")

        rules[0]["expiration"]["date"] = past
        configure(directory, alias, 55, rules)
        proxy.requests.clear()
        run("change equivalent date spelling", *APPLY)
        require(not any(operation in BUCKET_WRITES for operation, _ in proxy.requests),
                f"{name}: changing only the date spelling wrote to Garage")
        run("first no-change plan after date edit", *PLAN)
        run("second no-change plan after date edit", *PLAN)

        configure(directory, alias, 55, [])
        proxy.requests.clear()
        proxy.drop_next = True
        run("clear lifecycle after losing the write response", *APPLY)
        require(proxy.dropped == 1 and not policy(env, bucket_id), f"{name}: clear was not confirmed")
        require([json.loads(body) for operation, body in proxy.requests if operation == "UpdateBucket"] ==
                [{"lifecycleRules": []}], f"{name}: lifecycle-only clear rewrote another setting or sent a second write")

        unsafe = {**ABORT, "Filter": {"And": {"Prefix": "upload/", "ObjectSizeGreaterThan": 3}}}
        set_rules(env, bucket_id, [unsafe])
        run("show managed-empty drift", *PLAN, expected=2)
        run("read external legacy filter into managed state", "apply", "-refresh-only", "-auto-approve", "-input=false")
        observed = read_resources(directory)["garage_bucket"]["lifecycle_rules"][0]
        require(observed["filter"]["object_size_greater_than"] == 3 and
                observed["abort_incomplete_multipart_upload"]["days_after_initiation"] == 7,
                f"{name}: refresh lost an external rule's fields")
        run("reapply the same explicit empty policy", *APPLY)
        require(not policy(env, bucket_id), f"{name}: managed-empty drift was not repaired")
        run("no-change plan after repairing managed-empty drift", *PLAN)

        configure(directory, alias, 55, rules)
        run("set policy before relinquishing control", *APPLY)
        configure(directory, alias, 55)
        run("relinquish ownership", *APPLY)
        require(policy(env, bucket_id) == expected, f"{name}: relinquishing ownership cleared stored policy")
        set_rules(env, bucket_id, expected + [EXTERNAL])
        run("no change with an unmanaged external rule", *PLAN)
        require(policy(env, bucket_id) == expected + [EXTERNAL], f"{name}: external rule was not preserved")
        configure(directory, alias, 55, rules)
        run("apply retention rules to worker fixture", *APPLY)
        require(read_resources(directory)["garage_bucket"]["id"] == bucket_id,
                f"{name}: lifecycle operations changed the bucket ID")

    print(f"{name}: ordered policy, scoped writes, drift repair and lost update response passed", flush=True)
    return alias, s3, upload


def exercise_lost_create(name, executable, directory, binary, env):
    directory.mkdir()
    alias = f"lifecycle-recover-{name}-{secrets.token_hex(4)}"
    configure(directory, alias, 40, [{"enabled": True, "expiration": {"days": 30}}])
    with admin_with_dropped_response(env["GARAGE_ENDPOINT"]) as (endpoint, proxy):
        run = fixture_cli(executable, name, directory, binary, {**env, "GARAGE_ENDPOINT": endpoint})
        proxy.drop_next = True
        run("create a bucket after losing the settings response", *APPLY)
        require(proxy.dropped == 1, f"{name}: the proxy did not drop the initial settings response")
        require([op for op, _ in proxy.requests if op in BUCKET_WRITES] == ["CreateBucket", "UpdateBucket"],
                f"{name}: recovery repeated a write")
        bucket_id = read_resources(directory)["garage_bucket"]["id"]
        live = bucket_settings(env, bucket_id)
        require(live["id"] == bucket_id and live["lifecycleRules"] == [{"Status": "Enabled", "Expiration": {"Days": 30}}],
                f"{name}: lost create follow-up did not recover the bucket and policy")
        run("no replacement after lost create follow-up", *PLAN)
    print(f"{name}: lost settings response after bucket creation recovered the original ID", flush=True)


def exercise_old(name, executable, directory, binary, env, s3_endpoint):
    directory.mkdir()
    alias = f"lifecycle-legacy-{name}-{secrets.token_hex(4)}"
    token = admin_api(env, "CreateAdminToken", {
        "name": f"lifecycle-{name}", "scope": sorted(BUCKET_WRITES | {"GetBucketInfo", "DeleteBucket"}),
    })["secretToken"]
    configure(directory, alias, 40)
    with admin_with_dropped_response(env["GARAGE_ENDPOINT"]) as (endpoint, proxy):
        http_json(endpoint + "/v2/GetClusterStatus", headers={"Authorization": f"Bearer {token}"}, status=403)
        scoped_run = fixture_cli(executable, name, directory, binary,
                                 {**env, "GARAGE_ENDPOINT": endpoint, "GARAGE_TOKEN": token})
        configure(directory, alias, 40)
        proxy.requests.clear()
        scoped_run("create on old Garage without cluster-status permission", *APPLY)
        configure(directory, alias, 42)
        scoped_run("update on old Garage without cluster-status permission", *APPLY)
        scoped_run("legacy no-change plan", *PLAN)
        require(not any(operation == "GetClusterStatus" for operation, _ in proxy.requests),
                f"{name}: omitted lifecycle requested cluster status")
        bucket_id = read_resources(directory)["garage_bucket"]["id"]

        run = partial(scoped_run, env_overrides={"GARAGE_TOKEN": env["GARAGE_TOKEN"]})
        create_dir = directory / "uncreated"
        create_dir.mkdir()
        configure(create_dir, f"{alias}-uncreated", 65)
        create_run = fixture_cli(executable, name, create_dir, binary, {**env, "GARAGE_ENDPOINT": endpoint})
        for rules in ([], [{"enabled": True, "expiration": {"days": 30}}]):
            for root, target, cli in ((create_dir, f"{alias}-uncreated", create_run), (directory, alias, run)):
                configure(root, target, 65, rules)
                proxy.requests.clear()
                cli("reject explicit lifecycle on Garage 2.0", *APPLY, expected=1, diagnostic=b"Garage 2.6.0")
                require(not any(operation in BUCKET_WRITES for operation, _ in proxy.requests),
                        f"{name}: unsupported lifecycle allowed a bucket write")
        require(bucket_settings(env, bucket_id)["quotas"]["maxObjects"] == 42,
                f"{name}: unsupported update changed the existing bucket")

        s3 = s3_for_bucket(env, s3_endpoint, bucket_id)
        s3.put_bucket_lifecycle_configuration(Bucket=alias, LifecycleConfiguration={"Rules": [ABORT]})
        require(not policy(env, bucket_id), f"{name}: legacy Admin API unexpectedly reported S3 lifecycle")
        # Simulate previously managed state pointing at an older node after a rollback.
        state_file = directory / "terraform.tfstate"
        state = json.loads(state_file.read_bytes())
        state["resources"][0]["instances"][0]["attributes"]["lifecycle_rules"] = []
        state_file.write_text(json.dumps(state))
        configure(directory, alias, 42, [])
        proxy.requests.clear()
        run("refuse managed-empty refresh after rollback", *PLAN, expected=1,
            diagnostic=b"Cannot read bucket lifecycle policy")
        require(not any(operation in BUCKET_WRITES for operation, _ in proxy.requests) and
                s3.get_bucket_lifecycle_configuration(Bucket=alias)["Rules"] == [ABORT],
                f"{name}: prior S3 policy was affected by legacy readback")
    print(f"{name}: scoped legacy create/update, unsupported writes and rollback refresh passed", flush=True)


def wait_for_scan(env, node_id):
    date = datetime.now(timezone.utc).date().isoformat()
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        completed = admin_api(env, "GetWorkerVariable", {"variable": "lifecycle-last-completed"},
                              "?node=self")["success"][node_id]["lifecycle-last-completed"]
        workers = admin_api(env, "ListWorkers", {}, "?node=self")["success"][node_id]
        queue = next(worker for worker in workers if worker["name"] == "object queue")
        if completed == date and queue["queueLength"] == 0 and queue["consecutiveErrors"] == 0:
            return
        time.sleep(0.2)
    raise RuntimeError("the native lifecycle scan and object insertion queue did not settle")


def verify_worker(fixture):
    alias, s3, upload = fixture
    try:
        s3.head_object(Bucket=alias, Key="expire/match")
    except ClientError as error:
        require(error.response["ResponseMetadata"]["HTTPStatusCode"] == 404, "expiry did not return 404")
    else:
        raise RuntimeError("the existing object matching the due rule was not expired")
    for key in ("expire/lower-boundary", "expire/upper-boundary", "unrelated/prefix"):
        s3.head_object(Bucket=alias, Key=key)
    uploads = s3.list_multipart_uploads(Bucket=alias, Prefix="upload/").get("Uploads", [])
    require(any(item["UploadId"] == upload for item in uploads), "the fresh multipart upload was aborted")
    print(f"{alias}: scan settled, matching object expired, control objects and fresh upload remained", flush=True)


def main():
    modern = shutil.which(os.environ.get("GARAGE_BIN", "garage"))
    old = shutil.which(os.environ.get("GARAGE_OLD_BIN", "garage-2.0.0"))
    require(modern and old, "Set GARAGE_BIN to Garage 2.6.0 and GARAGE_OLD_BIN to Garage 2.0.0")
    clis = [(name, shutil.which(name)) for name in ("terraform", "tofu")]
    require(all(executable for _, executable in clis), "Install both Terraform and OpenTofu on PATH")
    binary = Path("terraform-provider-garage").resolve()
    require(binary.is_file(), "Build the provider with make build before running the fixture")
    os.umask(0o077)

    with tempfile.TemporaryDirectory(prefix="garage-lifecycle-") as directory:
        for version, garage in (("2.6.0", modern), ("2.0.0", old)):
            work = Path(directory) / version
            work.mkdir()
            admin, rpc, s3, _ = ports()
            token = secrets.token_hex(32)
            config = work / "garage.toml"
            config.write_text(fixture_config(str(work), admin, rpc, s3, token))
            env = {"PATH": os.environ["PATH"], "TZ": "UTC", "LANG": "C.UTF-8",
                   "GARAGE_ENDPOINT": f"http://127.0.0.1:{admin}", "GARAGE_TOKEN": token,
                   "TF_IN_AUTOMATION": "1", "CHECKPOINT_DISABLE": "1", "AWS_EC2_METADATA_DISABLED": "true"}
            args = [garage, "-c", str(config), "server"]
            s3_endpoint = f"http://127.0.0.1:{s3}"
            fixtures = []
            with run_server(args, env, work, "Garage", lambda: admin_api(env, "GetClusterStatus")["nodes"]):
                node_id = provision_layout(env)
                if version == "2.6.0":
                    wait_for_scan(env, node_id)
                    for name, executable in clis:
                        fixtures.append(exercise_modern(name, executable, work / name, binary, env, s3_endpoint))
                        exercise_lost_create(name, executable, work / f"{name}-recover", binary, env)
                else:
                    for name, executable in clis:
                        exercise_old(name, executable, work / name, binary, env, s3_endpoint)
            if fixtures:
                checkpoint = work / "meta" / "lifecycle_worker_state"
                checkpoint.rename(work / "saved-worker-checkpoint")
                with run_server(args, env, work, "Garage restart",
                                lambda: admin_api(env, "GetClusterHealth")["status"] == "healthy"):
                    wait_for_scan(env, node_id)
                    for fixture in fixtures:
                        verify_worker(fixture)


if __name__ == "__main__":
    try:
        main()
    except RuntimeError as err:
        raise SystemExit(f"Lifecycle rehearsal failed: {err}") from None
    except (OSError, ValueError, KeyError, BotoCoreError, ClientError, URLError, subprocess.TimeoutExpired) as err:
        raise SystemExit(f"Lifecycle rehearsal failed: {type(err).__name__}") from None
