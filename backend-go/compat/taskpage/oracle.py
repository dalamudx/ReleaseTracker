"""GET-only harness for the shipped SPA, original API, and loopback Go preview."""

import asyncio
from contextlib import asynccontextmanager
import http.client
from pathlib import Path
import subprocess
import sys

import aiosqlite
from fastapi import FastAPI, Request, Response
import uvicorn
from releasetracker.main import configure_static_frontend, static_dir
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import auth, releases, tasks, trackers
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage

original = sys.argv[1] == "left"


class FrozenStorage(SQLiteStorage):
    async def _open_connection(self):
        # 1.1.19 reads issue a DELETE of blank tracker names. Exercise it without mutating the copy.
        db = await aiosqlite.connect(":memory:")
        try:
            async with aiosqlite.connect(database_path().as_uri() + "?mode=ro&immutable=1", uri=True) as source:
                await source.backup(db)
            db.row_factory = aiosqlite.Row
            self.open_reads.add(db)
            close = db.close

            async def counted_close():
                if db in self.open_reads:
                    self.closed_changes += db.total_changes
                    self.open_reads.remove(db)
                await close()

            db.close = counted_close
            return db
        except BaseException:
            await db.close()
            raise

    def __init__(self, *args):
        super().__init__(*args)
        self.open_reads = set()
        self.closed_changes = 0


@asynccontextmanager
async def lifespan(app):
    if original:
        keys = SystemKeyManager(system_secrets_path())
        await keys.initialize()
        store = FrozenStorage(str(database_path()), keys)
        app.state.storage, app.state.system_key_manager = store, keys
        try:
            yield
        finally:
            await store.close()
    else:
        proc = subprocess.Popen(["/preview", "serve"])
        try:
            for _ in range(160):
                try:
                    if forward("/api/health/ready", "").status_code == 200:
                        break
                except OSError:
                    pass
                if proc.poll() is not None:
                    raise RuntimeError("preview stopped")
                await asyncio.sleep(0.05)
            else:
                raise RuntimeError("preview not ready")
            yield
        finally:
            proc.terminate()
            proc.wait(timeout=8)


def forward(path, cookie):
    conn = http.client.HTTPConnection("127.0.0.1", 18080, timeout=5)
    try:
        conn.request("GET", path, headers={"Cookie": cookie})
        r = conn.getresponse()
        # http.client already decoded chunked framing; let ASGI frame its own response.
        headers = {
            k: v
            for k, v in r.getheaders()
            if k.lower() not in {"transfer-encoding", "content-length", "connection"}
        }
        return Response(r.read(), r.status, headers)
    finally:
        conn.close()


app = FastAPI(lifespan=lifespan)


@app.middleware("http")
async def only_get(request, next_handler):
    if original and request.method == "GET" and request.url.path == "/__test__/row-changes":
        store = app.state.storage
        return Response(str(store.closed_changes + sum(db.total_changes for db in store.open_reads)))
    if request.method != "GET":
        return Response(status_code=405)
    return await next_handler(request)


if original:
    app.include_router(tasks.router)
    app.include_router(auth.router)
    app.include_router(releases.router)
    app.include_router(trackers.router)
else:

    @app.get("/api/{path:path}")
    async def go(request: Request, path: str):
        url = request.url.path + ("?" + request.url.query if request.url.query else "")
        return await asyncio.to_thread(forward, url, request.headers.get("cookie", ""))


configure_static_frontend(app, static_dir)
socket = Path("/vectors/test.sock")
socket.unlink(missing_ok=True)
uvicorn.run(app, uds=str(socket), access_log=False)
