"""Call the 1.1.19 controller readiness predicate without a client or cluster."""

import copy
import json
import releasetracker.executors  # Match application import order.
from releasetracker.services.deployment_readiness_probes import _workload_status

rows = []
for kind in ("Deployment", "StatefulSet", "DaemonSet"):
    meta = {"uid": "fixture", "generation": 3}
    base = {
        "kind": kind,
        "metadata": meta,
        "spec": {"replicas": 2},
        "containers": [{"name": "web", "image": "nginx:1"}],
        "status": {
            "observedGeneration": 3,
            "replicas": 2,
            "updatedReplicas": 2,
            "availableReplicas": 2,
            "readyReplicas": 2,
            "conditions": [
                {
                    "type": "Progressing",
                    "status": "True",
                    "reason": "NewReplicaSetAvailable",
                }
            ],
            "currentRevision": "r2",
            "updateRevision": "r2",
            "desiredNumberScheduled": 2,
            "updatedNumberScheduled": 2,
            "numberReady": 2,
            "numberAvailable": 2,
        },
    }
    cases = [("complete", {}, {}), ("not-observed", {}, {"observedGeneration": 2})]
    if kind == "Deployment":
        cases += [
            (
                "stale-deadline",
                {},
                {
                    "conditions": [
                        {
                            "type": "Progressing",
                            "status": "False",
                            "reason": "ProgressDeadlineExceeded",
                        }
                    ]
                },
            ),
            ("lagging", {}, {"updatedReplicas": 1}),
            ("not-available", {}, {"availableReplicas": 1}),
            ("no-condition", {}, {"conditions": []}),
        ]
    else:
        cases += [
            ("on-delete", {"updateStrategy": {"type": "OnDelete"}}, {}),
            (
                "partition",
                {
                    "updateStrategy": {
                        "type": "RollingUpdate",
                        "rollingUpdate": {"partition": 1},
                    }
                },
                {},
            ),
        ]
    if kind == "StatefulSet":
        cases += [
            ("revision-changed", {}, {"currentRevision": "r1"}),
            ("missing-revision", {}, {"updateRevision": ""}),
            ("rollout-in-progress", {}, {"updatedReplicas": 1}),
        ]
    if kind == "DaemonSet":
        cases += [
            ("misscheduled", {}, {"numberMisscheduled": 1}),
            ("unavailable", {}, {"numberUnavailable": 1}),
            ("no-nodes", {}, {"desiredNumberScheduled": 0}),
            ("rollout-in-progress", {}, {"updatedNumberScheduled": 1}),
        ]
    for label, spec, status in cases:
        w = copy.deepcopy(base)
        w["spec"].update(spec)
        w["status"].update(status)
        verdict, _ = _workload_status(w, {"metadata": meta}, {"web": "nginx:1"})
        rows.append({"name": kind + "/" + label, "object": w, "state": verdict})
print(json.dumps(rows))
