"""Check native engine identity at the pinned release, with no engine socket."""
import json
from types import SimpleNamespace
from unittest.mock import Mock
from releasetracker.executors import docker_identity


def identity(info, version, config, credential_id):
    client = SimpleNamespace(info=lambda: info, version=Mock(return_value=version))
    connection = SimpleNamespace(type='docker', config=config, credential_id=credential_id)
    adapter = SimpleNamespace(runtime_connection=connection, _get_client=lambda: client)
    try:
        value = docker_identity.read(adapter)
    except ValueError:
        value = None
    return value, client.version.call_count


native = {'ID': 'daemon-fixture'}
podman = {**native, 'Rootless': True, 'DockerRootDir': '/storage//fixture/', 'Name': 'fixture', 'Driver': 'overlay', 'OSType': 'linux', 'Architecture': 'amd64'}
version = {'Components': [{'Name': 'Podman Engine'}]}
socket = {'socket': 'unix:///fixture.sock'}
rows = []
for name, info, ver, config, credential, ok in [
    ('native', native, {}, socket, None, True),
    ('short-id', {'ID': 'tiny'}, {}, socket, None, False),
    ('spoofed-prefix', {'ID': 'podman-compat-v1:fixture'}, {}, socket, None, False),
    ('compat', podman, version, socket, None, True),
    ('volatile-id', {**podman, 'ID': 'new-daemon-id'}, version, socket, None, True),
    ('different-socket', podman, version, {'socket': 'unix:///other.sock'}, None, True),
    ('different-credential', podman, version, socket, 2, True),
    ('unconfirmed-engine', podman, {}, socket, None, False),
    ('bad-root', {**podman, 'DockerRootDir': '/storage/../other'}, version, socket, None, False),
    ('missing-rootless', {**native, 'BuildahVersion': 'fixture'}, version, socket, None, False),
]:
    value, reads = identity(info, ver, config, credential)
    assert (value is not None) == ok, name
    rows.append(dict(name=name, info=info, version=ver, config=config, credential=credential, identity=value, version_reads=reads))
assert rows[3]['identity'] == rows[4]['identity']
assert rows[3]['identity'] not in (rows[5]['identity'], rows[6]['identity'])
print(json.dumps(rows))
