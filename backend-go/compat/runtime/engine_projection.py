"""Capture private comparison inputs from 1.1.19; no daemon or deployment."""
import json
from releasetracker.services.recovery_diff import project

cid = 'a' * 64
cases = []
for runtime in ('docker', 'podman'):
    for extra in [
        {},
        {'create_config': {'image': 'nginx:old', 'environment': ['A=one', 'B=two']}},
        {'create_config': {'image': 'nginx:old', 'env': ['A=one', 'A=two']}, 'recovery_evidence': {'image_id': 'sha256:' + 'b' * 64}},
        {'create_config': {}, 'network_config': {'network_mode': 'bridge', 'endpoints': {'net': {'Aliases': [cid, 'z', cid[:12], 'a'], 'Links': ['b', 'a'], 'IPAddress': 'ignored', 'IPAMConfig': {'IPv4Address': '192.0.2.2', 'IPv6Address': '2001:db8::2'}}, 'empty': {}}}},
    ]:
        snapshot = {'container_id': cid, 'runtime_type': runtime, 'image': 'nginx:old', **extra}
        projection, scope = project(snapshot, desired=True)
        assert scope == 'container_configuration'
        cases.append({'snapshot': snapshot, 'expected': projection})
print(json.dumps(cases))
