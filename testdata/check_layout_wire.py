"""Probe Garage's cluster-wide layout staging in an isolated native cluster."""
from contextlib import ExitStack
import json
import os
from pathlib import Path
import secrets
import subprocess
import shutil
import tempfile
import time
from urllib.error import HTTPError, URLError
from urllib.request import ProxyHandler, Request, build_opener

from check_migration import fixture_config, fixture_ports, require


def wait_for(check, reason):
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        try:
            result = check()
            if result:
                return result
        except (URLError, TimeoutError):
            pass
        time.sleep(0.25)
    raise RuntimeError(reason)


def stop(server):
    server.terminate()
    try:
        server.wait(timeout=10)
    except subprocess.TimeoutExpired:
        server.kill()
        server.wait()


def main():
    garage = shutil.which(os.environ.get("GARAGE_BIN", "garage"))
    require(garage, "Set GARAGE_BIN to an installed Garage executable")
    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix='garage-layout-probe-') as name, ExitStack() as owners:
        root = Path(name)
        token = secrets.token_hex(32)
        rpc_secret = secrets.token_hex(32)
        nodes = []
        for index in range(3):
            work = root / str(index)
            work.mkdir()
            admin, rpc, s3 = fixture_ports()
            config = work / 'garage.toml'
            config.write_text(fixture_config(
                str(work), admin, rpc, s3, token, replication_factor=3, rpc_secret=rpc_secret,
            ))
            log = owners.enter_context((work / 'garage.log').open('wb'))
            server = subprocess.Popen([garage, '-c', str(config), 'server'], cwd=work, stdout=log,
                                      stderr=subprocess.STDOUT, env={'PATH': os.environ['PATH']})
            owners.callback(stop, server)
            nodes.append((admin, rpc))

        headers = {'Authorization': f'Bearer {token}', 'Content-Type': 'application/json'}

        client = build_opener(ProxyHandler({}))

        def api(node, operation, body=None, method=None, valid_status=(200,)):
            data = None if body is None else json.dumps(body).encode()
            request = Request(
                f"http://127.0.0.1:{node[0]}/v2/{operation}",
                data=data, headers=headers, method=method,
            )
            try:
                result = client.open(request, timeout=3)
            except HTTPError as error:
                result = error
            with result:
                require(result.status in valid_status, f"{operation} returned {result.status}")
                return json.load(result)

        def live_nodes(node):
            return [item for item in api(node, 'GetClusterStatus')['nodes'] if item['isUp']]

        ids = []
        for node in nodes:
            own = wait_for(lambda: live_nodes(node), 'No native node became visible to its Admin API')
            ids.append(own[0]['id'])
        anchor = nodes[0]
        peers = [f'{node_id}@127.0.0.1:{node[1]}' for node_id, node in zip(ids[1:], nodes[1:])]
        api(anchor, 'ConnectClusterNodes', peers)
        wait_for(lambda: len(live_nodes(anchor)) == 3, 'Cluster could not see three live nodes')

        roles = [{'id': node_id, 'zone': 'zone' + str(index), 'capacity': 1073741824, 'tags': []}
                 for index, node_id in enumerate(ids)]
        before = api(anchor, 'GetClusterLayout')['version']
        api(anchor, 'UpdateClusterLayout', {'roles': roles[:1]})
        limited = api(anchor, 'PreviewClusterLayoutChanges', method='POST', valid_status=(200, 400, 500))
        require('error' in limited, 'An RF3 cluster accepted a single staged role')
        require(api(anchor, 'GetClusterLayout')['version'] == before, 'Preview changed the active layout')
        api(anchor, 'RevertClusterLayout', method='POST')

        api(anchor, 'UpdateClusterLayout', {'roles': roles})
        ready = api(anchor, 'PreviewClusterLayoutChanges', method='POST')
        require('newLayout' in ready, 'All three staged roles failed layout preview')
        applied = api(anchor, 'ApplyClusterLayout', {'version': before + 1})
        require(applied['layout']['version'] == before + 1, 'Expected one active layout version increment')
        for node in nodes:
            wait_for(lambda: api(node, 'GetClusterLayout')['version'] == before + 1,
                     'A node did not observe the layout version')
        require({role['id'] for role in applied['layout']['roles']} == set(ids),
                'Committed layout omitted a staged role')
        print(
            "Three native Garage nodes: one-role RF3 preview rejected, "
            "three-role batch applied once, and all nodes saw the same version"
        )


if __name__ == "__main__":
    try:
        main()
    except RuntimeError as err:
        raise SystemExit(f"Layout rehearsal failed: {err}") from None
    except (OSError, ValueError, KeyError, subprocess.TimeoutExpired) as err:
        raise SystemExit(f"Layout rehearsal failed: {type(err).__name__}") from None
