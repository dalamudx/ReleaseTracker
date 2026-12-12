"""Released Pod image proof checks on synthetic Kubernetes SDK objects, without an API client request."""
from copy import deepcopy
import json
from kubernetes import client
from releasetracker.executors.kubernetes_artifact_evidence import pod_images

image = "docker.io/library/nginx:1.27"
pin = "docker.io/library/nginx@sha256:" + "a" * 64
expected = dict(containers={"web": image}, initContainers={"setup": image, "sidecar": image})
def status(name, init=False):
    return dict(name=name, image=image, imageID=pin, ready=not init, restartCount=0, state=dict(terminated=dict(exitCode=0)) if init else dict(running={}))
pod = dict(metadata=dict(namespace="fixture", name="pod", uid="uid", resourceVersion="1"),
    spec=dict(containers=[dict(name="web", image=image)], initContainers=[dict(name="setup", image=image), dict(name="sidecar", image=image, restartPolicy="Always")]),
    status=dict(phase="Running", conditions=[dict(type="Ready", status="True")], containerStatuses=[status("web")], initContainerStatuses=[status("setup", True), status("sidecar")]))
cases = []
def add(label, change=lambda p: None, change_expected=lambda e: None):
    p, e = deepcopy(pod), deepcopy(expected)
    change(p)
    change_expected(e)
    try:
        result = pod_images(client.ApiClient()._ApiClient__deserialize(p, "V1Pod"), e, {"namespace": "fixture"})
        error = False
    except ValueError:
        result, error = None, True
    cases.append(dict(label=label, pod=p, expected=e, images=result, error=error))
def cs(p): return p["status"]["containerStatuses"][0]
add("ready")
add("pullable-prefix", lambda p: cs(p).update(imageID="docker-pullable://"+pin))
add("bare-cri-id", lambda p: cs(p).update(imageID="sha256:"+"a"*64))
add("other-repository", lambda p: cs(p).update(imageID=pin.replace("nginx", "haproxy")))
add("other-protocol", lambda p: cs(p).update(imageID="containerd://"+pin))
add("invalid-digest", lambda p: cs(p).update(imageID="docker.io/library/nginx@sha256:bad"))
add("missing-status", lambda p: p["status"].update(containerStatuses=[]))
add("duplicate-status", lambda p: p["status"]["containerStatuses"].append(deepcopy(cs(p))))
add("changed-template", lambda p: p["spec"]["containers"][0].update(image="docker.io/library/nginx:1.28"))
add("container-unready", lambda p: cs(p).update(ready=False))
add("pod-unready", lambda p: p["status"]["conditions"][0].update(status="False"))
add("deleting", lambda p: p["metadata"].update(deletionTimestamp="2025-01-01T00:00:00Z"))
add("wrong-namespace", lambda p: p["metadata"].update(namespace="other"))
add("missing-resource-version", lambda p: p["metadata"].pop("resourceVersion"))
add("failed-init", lambda p: p["status"]["initContainerStatuses"][0]["state"]["terminated"].update(exitCode=1))
add("terminated-sidecar", lambda p: p["status"]["initContainerStatuses"][1].update(state=dict(terminated=dict(exitCode=0))))
add("pinned-template", lambda p: (p["spec"]["containers"][0].update(image=pin), cs(p).update(imageID="bare-config")), lambda e: e["containers"].update(web=pin))
add("missing-running-state", lambda p: cs(p).update(state={}))
assert len(cases) == 18 and sum(not c["error"] for c in cases) == 3
print(json.dumps(cases, sort_keys=True))
