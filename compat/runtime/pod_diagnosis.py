"""Read the released Pod waiting-state diagnosis; do not contact a registry or cluster."""

import json

from releasetracker.services.kubernetes_pod_diagnostics import waiting_diagnosis

cases = (
    [
        (reason, "")
        for reason in (
            "InvalidImageName",
            "ErrImageNeverPull",
            "CreateContainerConfigError",
            "CreateContainerError",
            "RunContainerError",
            "CrashLoopBackOff",
            "PodInitializing",
        )
    ]
    + [
        ("ErrImagePull", message)
        for message in (
            "authentication required",
            "DENIED; blob unknown",
            "manifest unknown",
            "image not found",
            "GET /manifests/example: status 404",
            "GET /blobs/example: status 404",
            "failed to resolve reference: content descriptor not found",
            "failed to resolve image: not found",
            "deadline exceeded",
            "bad response code: 503",
            "unexpected EOF",
            "unrecognized failure",
            "",
        )
    ]
    + [("ImagePullBackOff", "connection refused")]
)
print(json.dumps([[r, m, waiting_diagnosis(r, m) or ""] for r, m in cases]))
