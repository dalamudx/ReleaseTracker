"""Compare selected Compose image edits; no Portainer server is contacted."""

import json
import yaml
from releasetracker.executors.portainer import PortainerRuntimeAdapter as Adapter

rows = []
compose = "services:\n  web:\n    image: nginx:1\n    environment: {TOKEN: fixture-only}\n  proxy: {image: haproxy:2}\nvolumes: {data: {}}\n"
for label, raw, targets in [
    ("empty", compose, {}),
    ("noop", compose, {"web": "nginx:1"}),
    ("one", compose, {"proxy": "haproxy:3"}),
    ("both", compose, {"web": "nginx:2", "proxy": "haproxy:3"}),
    ("missing", compose, {"absent": "nginx:2"}),
    ("bad-target", compose, {"web": "  "}),
    ("misconfigured", "services: {web: null}", {"web": "nginx:2"}),
    ("no-services", "volumes: {data: {}}", {"web": "nginx:2"}),
    (
        "inherited",
        "x-base: &base {image: nginx:1, restart: always}\nservices: {web: {<<: *base}, other: {<<: *base}}",
        {"web": "nginx:2"},
    ),
]:
    try:
        patched, changed = Adapter._patch_stack_file_service_images(raw, targets)
        body = yaml.safe_load(patched)
        same = patched == raw
    except ValueError:
        changed = None
        body = None
        same = False
    rows.append(
        dict(
            label=label, raw=raw, targets=targets, changed=changed, body=body, same=same
        )
    )
print(json.dumps(rows))
