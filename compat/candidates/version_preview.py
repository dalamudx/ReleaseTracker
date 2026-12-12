"""Read-only version preview vectors from the released handler; no DB, keys or upstream."""

import asyncio
import json

from fastapi import HTTPException
from releasetracker.routers.trackers import VersionPreviewPayload, preview_version_order


async def run():
    out = []
    for name, channel, tags in [
        ("default", {}, ["2.0", "1.0", "latest", "2.0"]),
        ("disabled", {"enabled": False}, ["1.0", "latest"]),
        ("prerelease", {"type": "prerelease"}, ["2.0", "2.0-rc.1"]),
        ("pinned", {"include_pattern": "^latest$"}, ["latest", "2.0"]),
        ("backref", {"exclude_pattern": r"^2\.(\d)\1$"}, ["2.00", "1.0"]),
        ("assertion", {"include_pattern": r"^v(?=1)(?<version>[\d.]+)$"}, ["v2.0", "v1.9", "v1.11"]),
        ("incomparable", {}, ["1.0-alpine", "1.0-slim"]),
        ("empty", {"include_pattern": "never"}, ["1.0"]),
        ("nonmatching", {"exclude_pattern": "never"}, ["1.0", "2.00"]),
        ("integers", {}, ["1", "0.9", "v1.2"]),
        ("invalid", {"exclude_pattern": "["}, ["1.0"]),
        ("limit", {"include_pattern": "a{300}"}, []),
    ]:
        payload = {"channel": {"name": "stable", **channel}, "tags": tags}
        try:
            result = await preview_version_order(VersionPreviewPayload(**payload), None)
            status = 200
        except HTTPException as exc:
            result, status = None, exc.status_code
        out.append(dict(name=name, payload=payload, status=status, result=result))
    print(json.dumps(out, indent=2, sort_keys=True))


asyncio.run(run())
