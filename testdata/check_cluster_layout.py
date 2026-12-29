"""Rehearse aggregate layout changes with both CLIs and disposable native Garage nodes."""
from contextlib import ExitStack
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import tempfile
import time
from urllib.error import URLError

from check_bucket_cors import admin_api, admin_with_dropped_response, fixture_cli
from check_bucket_lifecycle import s3_for_bucket
from check_migration import fixture_config, fixture_ports, require
from check_write_only_key import run_server


ADDRESS = "garage_cluster_layout.cluster"
CAPACITY = 1024**3
WRITES = {"UpdateClusterLayout", "ApplyClusterLayout", "RevertClusterLayout"}


def wait_for(check, reason):
    deadline = time.monotonic() + 60
    while time.monotonic() < deadline:
        try:
            if check():
                return
        except (URLError, TimeoutError):
            pass
        time.sleep(0.25)
    raise RuntimeError(reason)


def live_ids(env, require_version=False):
    return {node["id"] for node in admin_api(env, "GetClusterStatus")["nodes"]
            if node["isUp"] and (not require_version or node.get("garageVersion"))}


def launch_node(garage, owner, work, env, rpc_secret):
    work.mkdir()
    admin, rpc, s3 = fixture_ports()
    node_env = {**env, "GARAGE_ENDPOINT": f"http://127.0.0.1:{admin}"}
    config = work / "garage.toml"
    content = fixture_config(str(work), admin, rpc, s3, env["GARAGE_TOKEN"])
    content = re.sub(r'^rpc_secret = "[a-f0-9]+"$', f'rpc_secret = "{rpc_secret}"', content, flags=re.M)
    config.write_text(content.replace("replication_factor = 1", "replication_factor = 3"))
    owner.enter_context(run_server(
        [garage, "-c", str(config), "server"], node_env, work, "Garage", lambda: live_ids(node_env),
    ))
    node_id, = live_ids(node_env)
    return node_env, node_id, rpc, f"http://127.0.0.1:{s3}"


def configure(work, roles, removals=None):
    resource = {"roles": roles}
    if removals is not None:
        resource["remove_node_ids"] = removals
    (work / "main.tf.json").write_text(json.dumps({
        "terraform": {"required_providers": {"garage": {"source": "vhco-pro/garage", "version": "0.0.1"}}},
        "provider": {"garage": {"timeout": 90}},
        "resource": {"garage_cluster_layout": {"cluster": resource}},
    }))


def committed_roles(layout):
    return {
        role["id"]: {key: value for key, value in role.items() if key in {"zone", "capacity", "tags"}}
        for role in layout["roles"]
    }


def apply(run, proxy, label, wanted, version, expected=0, diagnostic=None):
    proxy.requests.clear()
    run(label, "apply", "-auto-approve", "-input=false", expected=expected, diagnostic=diagnostic)
    writes = [(op, json.loads(data)) for op, data in proxy.requests if op in WRITES]
    expected_ops = [] if wanted is None else ["UpdateClusterLayout"]
    if version is not None:
        expected_ops.append("ApplyClusterLayout")
    require([operation for operation, _ in writes] == expected_ops, f"{label}: wrong layout write count")
    if wanted is not None:
        stage = writes[0][1]
        require(set(stage) == {"roles"}, f"{label}: unexpected stage settings")
        require([entry["id"] for entry in stage["roles"]] == sorted(wanted), f"{label}: wrong staged node IDs")
    if version is not None:
        require(writes[-1][1] == {"version": version}, f"{label}: wrong version applied")


def manual_change(env, version, *changes):
    admin_api(env, "UpdateClusterLayout", {"roles": changes}, timeout=60)
    admin_api(env, "ApplyClusterLayout", {"version": version}, timeout=60)


def exercise(name, executable, garage, root, binary):
    env = {"PATH": os.environ["PATH"], "GARAGE_TOKEN": secrets.token_hex(32),
           "TF_IN_AUTOMATION": "1", "CHECKPOINT_DISABLE": "1"}
    secret = secrets.token_hex(32)
    work = root / "terraform"
    work.mkdir()
    with ExitStack() as owners:
        node_owners = [owners.enter_context(ExitStack()) for _ in range(4)]
        nodes = [launch_node(garage, owner, root / f"node-{index}", env, secret)
                 for index, owner in enumerate(node_owners)]
        anchor, _, _, s3_endpoint = nodes[0]
        ids = [node_id for _, node_id, _, _ in nodes]
        bootstrap, spare = ids[:3], ids[3]
        admin_api(anchor, "ConnectClusterNodes", [
            f"{node_id}@127.0.0.1:{rpc}" for _, node_id, rpc, _ in nodes[1:]
        ])
        for node_env, _, _, _ in nodes:
            wait_for(lambda: live_ids(node_env, require_version=True) == set(ids),
                     "Garage peers did not connect and announce their versions")
        before = admin_api(anchor, "GetClusterLayout")
        version = before["version"]
        parameters = before["parameters"]

        with admin_with_dropped_response(anchor["GARAGE_ENDPOINT"], timeout=60) as (endpoint, proxy):
            cli_env = {**env, "GARAGE_ENDPOINT": endpoint}
            storage = {node_id: {"zone": f"zone-{index}", "capacity": CAPACITY}
                       for index, node_id in enumerate(bootstrap)}
            configure(work, {bootstrap[0]: storage[bootstrap[0]]})
            run = fixture_cli(executable, name, work, binary, cli_env)
            config = work / "main.tf.json"
            original = json.loads(config.read_text())
            config.write_text(json.dumps({"terraform": original["terraform"]}))
            example = work / "example.tf"
            shutil.copyfile(binary.parent / "examples/resources/garage_cluster_layout/resource.tf", example)
            run("validate Registry example", "validate")
            example.unlink()
            configure(work, {bootstrap[0]: storage[bootstrap[0]]})
            apply(run, proxy, "reject a one-node RF3 preview", [bootstrap[0]], None,
                  expected=1, diagnostic=b"preview")
            require(admin_api(anchor, "GetClusterLayout")["version"] == version, "Invalid preview changed the version")
            # This stage is owned exclusively by the disposable fixture.
            admin_api(anchor, "RevertClusterLayout", {})

            configure(work, storage)
            version += 1
            apply(run, proxy, "bootstrap three storage roles", bootstrap, version)
            for node_env, _, _, _ in nodes:
                wait_for(lambda: admin_api(node_env, "GetClusterLayout")["version"] == version,
                         "A peer did not see the committed layout")
            layout = admin_api(anchor, "GetClusterLayout")
            require(set(committed_roles(layout)) == set(bootstrap), "The initial roles do not match")
            require(layout["parameters"] == parameters, "Bootstrap changed layout parameters")
            run("repeat layout plan", "plan", "-detailed-exitcode", "-input=false")

            wait_for(lambda: admin_api(anchor, "GetClusterHealth")["status"] == "healthy",
                     "Garage did not report sufficient replica availability for the S3 test")
            bucket = "layout-check"
            created = admin_api(anchor, "CreateBucket", {"globalAlias": bucket})
            s3 = s3_for_bucket(anchor, s3_endpoint, created["id"])
            payload = b"garage cluster layout rehearsal"
            s3.put_object(Bucket=bucket, Key="proof", Body=payload)
            require(s3.get_object(Bucket=bucket, Key="proof")["Body"].read() == payload, "S3 round trip differed")

            proxy.requests.clear()
            run("relinquish testing state", "state", "rm", ADDRESS)
            run("adopt active roles", "import", "-input=false", ADDRESS, "cluster-layout")
            run("check imported layout", "plan", "-detailed-exitcode", "-input=false")
            require(not any(op in WRITES for op, _ in proxy.requests), "Import wrote a layout")

            gateway = {"zone": "zone-spare", "tags": []}
            configure(work, {**storage, spare: gateway})
            version += 1
            apply(run, proxy, "assign a gateway", [spare], version)
            run("repeat plan with explicit empty tags", "plan", "-detailed-exitcode", "-input=false")
            version += 1
            manual_change(anchor, version, {"id": spare, "remove": True})
            run("detect missing gateway", "plan", "-detailed-exitcode", "-input=false", expected=2)
            version += 1
            apply(run, proxy, "restore the missing gateway", [spare], version)

            offline = bootstrap[-1]
            node_owners[2].close()
            wait_for(lambda: offline not in live_ids(anchor), "Garage still reports the stopped fixture node as up")
            replacement = {node_id: config for node_id, config in storage.items() if node_id != offline}
            replacement[spare] = storage[offline]
            configure(work, replacement, [offline])
            version += 1
            apply(run, proxy, "replace an offline storage role", [offline, spare], version)
            layout = admin_api(anchor, "GetClusterLayout")
            require(set(committed_roles(layout)) == set(replacement), "Replacement roles do not match")
            require(layout["parameters"] == parameters, "Replacement changed layout parameters")

            version += 1
            manual_change(anchor, version, {"id": offline, **gateway})
            run("detect restored removal target", "plan", "-detailed-exitcode", "-input=false", expected=2)
            version += 1
            apply(run, proxy, "remove the restored role", [offline], version)
            layout = admin_api(anchor, "GetClusterLayout")
            require(layout["version"] == version and layout["parameters"] == parameters,
                    "Explicit removal changed the wrong layout")
            require(set(committed_roles(layout)) == set(replacement), "Explicit removal changed unrelated roles")

            configure(work, {spare: replacement[spare]})
            apply(run, proxy, "relinquish unlisted roles", None, None)
            proxy.requests.clear()
            run("destroy only Terraform ownership", "destroy", "-auto-approve", "-input=false")
            require(not any(op in WRITES for op, _ in proxy.requests), "Destroy wrote a layout")
            after = admin_api(anchor, "GetClusterLayout")
            require(after["version"] == version and after["parameters"] == parameters
                    and committed_roles(after) == committed_roles(layout),
                    "Relinquishing Terraform ownership changed Garage state")
    print(f"{name}: atomic RF3 bootstrap, S3, import, gateway drift, offline replacement, and relinquishment passed",
          flush=True)


def main():
    garage = shutil.which(os.environ.get("GARAGE_BIN", "garage"))
    require(garage, "Set GARAGE_BIN to an installed Garage executable")
    binary = Path(__file__).resolve().parents[1] / "terraform-provider-garage"
    os.umask(0o077)
    for name in ("terraform", "tofu"):
        executable = shutil.which(name)
        require(executable, f"Install {name} to run both layout rehearsals")
        with tempfile.TemporaryDirectory(prefix=f"garage-layout-{name}-") as directory:
            exercise(name, executable, garage, Path(directory), binary)


if __name__ == "__main__":
    try:
        main()
    except RuntimeError as err:
        raise SystemExit(f"Layout rehearsal failed: {err}") from None
    except (OSError, ValueError, KeyError) as err:
        raise SystemExit(f"Layout rehearsal failed: {type(err).__name__}") from None
