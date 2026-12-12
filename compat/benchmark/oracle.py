"""Reproducible fixed-resource baseline; this only runs in a fresh isolated container."""

import asyncio
import json
import os
from pathlib import Path
import sqlite3
from statistics import median
import sys
import threading
from time import monotonic, sleep
from urllib.error import URLError
from urllib.request import urlopen

from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage


def ready(start):
    for _ in range(3600):
        try:
            with urlopen("http://127.0.0.1:8000/api/health/ready", timeout=0.5) as r:
                if json.load(r) == {"status": "ok"}:
                    break
        except (URLError, TimeoutError):
            pass
        sleep(0.025)
    else:
        raise RuntimeError("did not become ready")
    elapsed = round((monotonic() - start) * 1000, 2)
    sleep(2)
    rss = (
        int(
            next(
                line
                for line in Path("/proc/1/status").read_text().splitlines()
                if line.startswith("VmRSS:")
            ).split()[1]
        )
        * 1024
    )
    return {"to_ready_ms": elapsed, "idle_rss_bytes": rss}


async def tasks():
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    storage = SQLiteStorage(str(database_path()), keys)
    times = {"page": [], "claim": []}
    try:
        await storage.initialize()
        for n in range(512):
            await storage.tasks.enqueue(
                kind="fetch",
                resource_key=f"fetch:{n}",
                dedupe_key=f"fetch:{n}",
                target_label=f"benchmark-{n}",
                payload={"n": n},
                trigger_mode="manual",
                now=100,
            )
        for _ in range(30):
            t = monotonic()
            args = {"state": "queued", "kind": "fetch", "search": "benchmark"}
            page = await storage.tasks.list(limit=25, offset=50, **args)
            count = await storage.tasks.count(**args)
            times["page"].append((monotonic() - t) * 1000)
            assert len(page) == 25 and count == 512
        for _ in range(30):
            t = monotonic()
            row = await storage.tasks.claim("fetch", now=101)
            times["claim"].append((monotonic() - t) * 1000)
            assert row and row["state"] == "running"
    finally:
        await storage.close()
    return {
        f"{name}_ms": {
            "median": round(median(xs), 3),
            "max": round(max(xs), 3),
            "samples": len(xs),
        }
        for name, xs in times.items()
    }


def lock_wait():
    held = threading.Event()
    acquired = []

    def held_writer():
        with sqlite3.connect(database_path(), timeout=0.5) as c:
            c.execute("BEGIN IMMEDIATE")
            held.set()
            sleep(0.05)
            c.commit()

    for _ in range(8):
        held.clear()
        thread = threading.Thread(target=held_writer)
        thread.start()
        try:
            assert held.wait(2)
            with sqlite3.connect(database_path(), timeout=1) as c:
                t = monotonic()
                c.execute("BEGIN IMMEDIATE")
                acquired.append((monotonic() - t) * 1000)
                c.rollback()
        finally:
            thread.join()
    return {
        "artificial_hold_ms": 50,
        "median_wait_ms": round(median(acquired), 3),
        "samples": len(acquired),
    }


if sys.argv[1] == "ready":
    print(json.dumps(ready(float(sys.argv[2]))))
else:
    assert sys.argv[1:] == ["workload"] and database_path().is_file()
    report = {
        "platform": os.uname().machine,
        "image": os.environ["IMAGE"],
        "image_bytes": int(os.environ["IMAGE_SIZE"]),
        "cpu_max": Path("/sys/fs/cgroup/cpu.max").read_text().strip(),
        "memory_max": int(Path("/sys/fs/cgroup/memory.max").read_text()),
    }
    assert report["memory_max"] == 512 * 1024**2 and (lambda q, p: int(q) == int(p))(
        *report["cpu_max"].split()
    )
    report["tasks"] = asyncio.run(tasks())
    report["lock"] = lock_wait()
    print(json.dumps(report))
