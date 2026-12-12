"""Record manual enqueue with persisted window configurations; no runtime is contacted."""

import asyncio
import json
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.services.deploy_tasks import DeployTasks
from releasetracker.storage.sqlite import SQLiteStorage


async def main():
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    try:
        await store.initialize()
        db = await store._get_connection()
        await db.execute("VACUUM INTO ?", (str(database_path().with_name("manual-window-base.db")),))
        deploy = DeployTasks(store, None)
        window = {"start_time": "23:00", "end_time": "02:00"}
        explicit = {**window, "timezone": "Asia/Shanghai", "days_of_week": [0, 4]}
        cases = []
        for mode, saved in [
            ("manual", None),
            ("maintenance_window", None),
            ("maintenance_window", window),
            ("maintenance_window", explicit),
            ("immediate", explicit),
            ("manual", explicit),
            ("manual", explicit),
        ]:
            raw = json.dumps(saved) if saved is not None else None
            await db.execute("UPDATE executors SET update_mode=?,maintenance_window=? WHERE id=1", (mode, raw))
            await db.commit()
            executor = await store.get_executor_config(1)
            receipt = await deploy.enqueue(1, manual=True)
            row = await (await db.execute("SELECT payload,state FROM tasks WHERE id=?", (receipt["task_id"],))).fetchone()
            cases.append(dict(mode=mode, window=raw, config=executor.model_dump(mode="json", exclude={"health_check"}), identity=await deploy.identity(executor), task=receipt["task_id"], payload=json.loads(row[0]), state=row[1]))
        database_path().with_name("manual-windows.json").write_text(json.dumps(cases))
        print(f"{len(cases)} released manual window requests; no runtime calls")
    finally:
        await store.close()


asyncio.run(main())
