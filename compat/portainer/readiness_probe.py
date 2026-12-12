"""Replay the release's native observer on synthetic Portainer container records."""
import json
from copy import deepcopy

import releasetracker.executors  # initialize adapter imports before the observer
from releasetracker.services.deployment_plan import managed_markers
from releasetracker.services.deployment_readiness_probes import _probe_containers


def case(mode):
    owner = managed_markers('installation', 'stack', 42)
    old = dict(id='a'*64, image='example:1', image_id='sha256:'+'1'*64,
               state={'Running': True}, restart_count=0)
    now = dict(old, id='b'*64, markers=owner.copy())
    if not mode.startswith('skipped'):
        now.update(image='example:2', image_id='sha256:'+'2'*64)
    imgs, immutable = {'api': now['image']}, {'api': now['image_id']}
    current = dict(kind='portainer_stack', containers={'api': [now]})
    verification = dict(baseline={'containers': {'api': [old]}}, target={'containers': {}}, services=[])
    if mode.startswith('skipped'):
        verification.update(services=[{'service':'api', 'status':'skipped'}])
        verification['target']['containers']['api'] = [old]
    if mode in ('healthy','changed-after-enrollment','unhealthy'):
        verification['target']['containers']['api'] = [deepcopy(now)]
    if mode == 'old' or mode == 'skipped-await':
        current['containers']['api'] = [old]
    elif mode == 'changed-after-enrollment':
        now['id'] = 'c'*64
    elif mode == 'unhealthy':
        now['state'] = {'Running': False, 'Status':'exited'}
    elif mode in ('foreign','skipped-foreign'):
        now['markers']['releasetracker.io/deployment-id'] = '41'
    elif mode in ('missing-proof','skipped-missing-proof'):
        immutable = {}
    elif mode == 'missing-owner':
        owner = {}
    elif mode in ('wrong-image','skipped-wrong-image'):
        now['image_id'] = 'sha256:'+'3'*64
    elif mode == 'missing-replica':
        verification['readiness_context'] = {'counts': {'api':2}}
    want = _probe_containers(current, verification, imgs, immutable_images=immutable, deployment_markers=owner)
    return dict(mode=mode, current=current, verification=verification, expected=imgs, immutable=immutable, owner=owner, want=want)


print(json.dumps([case(m) for m in ('enroll','old','foreign','missing-owner','wrong-image','missing-proof','healthy','unhealthy','changed-after-enrollment','missing-replica','skipped-enroll','skipped-await','skipped-foreign','skipped-missing-proof','skipped-wrong-image')]))
