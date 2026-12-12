"""Released version comparison from captured Kubernetes manifests; no registry requests."""
import asyncio
import json
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch
from releasetracker.services.deployment_version_evidence import collect_version_evidence

async def main():
    a, b = 'sha256:'+'a'*64, 'sha256:'+'b'*64
    selected = dict(source_id=1, channel='stable', target=['1.28',a])
    rows = []
    for label, identity, membership, target in [
        ('exact','nginx@'+a,'','docker.io/library/nginx:1.28'),
        ('platform','nginx@'+b,'confirmed','nginx:1.28'),
        ('different','nginx@'+b,'mismatch','nginx:1.28'),
        ('unknown','nginx@'+b,'unknown','nginx:1.28'),
        ('different-source','haproxy@'+a,'confirmed','nginx:1.28'),
        ('different-target','nginx@'+a,'confirmed','haproxy:1.28'),
        ('bare-id',a,'confirmed','nginx:1.28'),
    ]:
        snapshot = dict(mode='kubernetes_workload', artifact_evidence=dict(status='verified',images=dict(containers=dict(web=identity))))
        adapter = SimpleNamespace(inspect_local_image=AsyncMock(return_value=None))
        executor = SimpleNamespace(target_ref=dict(mode='kubernetes_workload'))
        with patch('releasetracker.services.deployment_version_evidence.bound_channels', AsyncMock(return_value=[(selected,{},['web'])])), patch('releasetracker.services.manifest_verification.verify_running_manifest', AsyncMock(return_value=membership)):
            proofs = await collect_version_evidence(None,adapter,executor,dict(payload={}),snapshot,dict(web='nginx:1.27'),dict(web=target))
        rows.append(dict(label=label,selected=selected,identity=identity,membership=membership,target=target,proof=proofs[0]))
    print(json.dumps(rows,sort_keys=True))

asyncio.run(main())
