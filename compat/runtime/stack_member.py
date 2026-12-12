"""Released Portainer native state and override projection, without any runtime writes."""
import asyncio
import json
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch
from releasetracker.services.deployment_diff import observed_state

async def main():
    out = []
    for case in ('inherited', 'explicit', 'override', 'generated-hostname', 'declared-hostname', 'manual-hostname', 'user-labels', 'other-image', 'missing-host'):
        cid = 'a' * 64
        iid = 'sha256:' + 'b' * 64
        spec = {'image': 'nginx:1'}
        hostname = 'manual' if case == 'manual-hostname' else cid[:12]
        config = {'Image': spec['image'], 'Hostname': hostname, 'Env': ['PRIVATE=secret', 'OTHER=default'], 'Cmd': ['sleep', '30'], 'User': '1000', 'Labels': {'com.docker.compose.config-hash': 'generated', 'app': 'one', 'releasetracker.io/managed-by': 'installation'}}
        defaults = {'Env': ['PRIVATE=secret', 'OTHER=default'], 'User': '1000', 'Cmd': ['sleep', '30'], 'Labels': {'app': 'one'}}
        if case == 'explicit': spec.update(environment=['PRIVATE=secret'], command=config['Cmd'])
        if case == 'override': config['User'] = '1001'
        if 'hostname' in case: config['Env'].append('HOSTNAME=' + hostname)
        if case == 'declared-hostname': spec['environment'] = {'HOSTNAME': hostname}
        if case == 'user-labels': spec['labels'] = ['app=one']
        inspected = {'Id': cid, 'Image': iid, 'Config': config, 'HostConfig': {'Memory': 9007199254740993}, 'Mounts': [], 'NetworkSettings': {'Networks': {'fixture': {'Aliases': [cid, 'z', cid[:12], 'a']}}}}
        if case == 'missing-host': del inspected['HostConfig']
        image = {'Id': iid if case != 'other-image' else 'sha256:' + 'c' * 64, 'Config': defaults}
        adapter = SimpleNamespace(_request_json=AsyncMock(return_value=inspected), inspect_local_image=AsyncMock(return_value=image))
        overrides = {}
        with patch('releasetracker.executors.portainer_recovery.containers', AsyncMock(return_value={'web':[{'id':cid}]})):
            try:
                state = await observed_state(adapter, {'endpoint_id':1}, {'stack_file':'fixture'}, {'compose':{'services':{'web':spec}}}, configuration_projection=overrides)
                live, override = state['native_configuration'][cid], overrides['web'][0]
            except ValueError:
                live = override = None
        out.append(dict(label=case, spec=spec, inspect=inspected, image=image, live=live, override=override))
    print(json.dumps(out))

asyncio.run(main())
