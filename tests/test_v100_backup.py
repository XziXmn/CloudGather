"""v1.0.0-rc1 备份、校验与恢复测试。

运行方式：
    .\\.venv\\Scripts\\python.exe tests/test_v100_backup.py
"""

import json
import sys
import tempfile
import unittest
from pathlib import Path

PROJECT_ROOT = Path(__file__).resolve().parents[1]
if str(PROJECT_ROOT) not in sys.path:
    sys.path.insert(0, str(PROJECT_ROOT))

import main as main_module
from core.backup import (
    BackupConflictError,
    create_backup,
    list_backups,
    restore_backup,
    verify_backup,
)
from core.models import RunState, SyncTask


def finish_run(db, run_id: str):
    """把测试用运行记录收敛为成功终态，避免触发在线恢复保护。"""
    db.update_run_state(
        run_id, RunState.SUCCEEDED, finished_at=__import__('datetime').datetime.now().isoformat()
    )


class BackupTestBase(unittest.TestCase):
    START_SCHEDULER = False

    def setUp(self):
        self._temp = tempfile.TemporaryDirectory()
        self.temp_dir = Path(self._temp.name)
        self.config_dir = self.temp_dir / "config"
        self.app = main_module.create_app(
            config_dir=str(self.config_dir),
            log_dir=str(self.temp_dir / "logs"),
            start_scheduler=self.START_SCHEDULER,
            enable_scheduler_lock=False,
        )
        self.store = self.app.extensions["cloudgather"]
        self.scheduler = self.store["scheduler"]
        self.bot_auth = self.store["bot_auth"]
        self.client = self.app.test_client()

    def tearDown(self):
        try:
            self.store["cleanup"]()
        except Exception:
            pass
        self._temp.cleanup()

    # ---------- 辅助 ----------

    def add_task(self, name: str) -> SyncTask:
        source = self.temp_dir / f"src_{name}"
        target = self.temp_dir / f"dst_{name}"
        source.mkdir(parents=True, exist_ok=True)
        target.mkdir(parents=True, exist_ok=True)
        task = SyncTask(
            name=name, source_path=str(source), target_path=str(target),
            interval=3600, rule_not_exists=True,
        )
        self.scheduler.tasks[task.id] = task
        self.scheduler.save_tasks()
        return task

    def backup_dir(self, backup_id: str) -> Path:
        return self.config_dir / "backups" / backup_id


class BackupUnitTests(BackupTestBase):
    def test_create_and_verify(self):
        task = self.add_task("alpha")
        run_id = "run_backup_1"
        ok, code, _ = self.scheduler.db.enqueue_run_atomic(
            run_id=run_id, task_id=task.id, task_type="sync", trigger_source="manual"
        )
        self.assertTrue(ok, code)
        finish_run(self.scheduler.db, run_id)

        result = create_backup(self.config_dir, note="升级前快照")
        backup_id = result["backup_id"]
        self.assertTrue((self.backup_dir(backup_id) / "manifest.json").is_file())
        self.assertIn("cloudgather.db", [item["name"] for item in result["files"]])
        self.assertIn("tasks.json", [item["name"] for item in result["files"]])
        self.assertGreaterEqual(result["schema_version"], 0)

        verification = verify_backup(self.backup_dir(backup_id))
        self.assertTrue(verification["valid"], verification["errors"])
        self.assertGreaterEqual(verification["checked_files"], 2)
        self.assertEqual(verification["backup_id"], backup_id)

        items = list_backups(self.config_dir)
        self.assertEqual(items[0]["backup_id"], backup_id)
        self.assertEqual(items[0]["note"], "升级前快照")
        self.assertTrue(items[0]["file_count"] >= 2)

        manifest = json.loads((self.backup_dir(backup_id) / "manifest.json").read_text(encoding="utf-8"))
        for entry in manifest["files"]:
            self.assertEqual(len(entry["sha256"]), 64)
            self.assertEqual(entry["size"], (self.backup_dir(backup_id) / entry["name"]).stat().st_size)

    def test_tamper_detection(self):
        self.add_task("tamper")
        backup_id = create_backup(self.config_dir)["backup_id"]
        directory = self.backup_dir(backup_id)

        # 1) JSON 被篡改
        tasks_path = directory / "tasks.json"
        original = tasks_path.read_bytes()
        tasks_path.write_bytes(original + b" ")
        verification = verify_backup(directory)
        self.assertFalse(verification["valid"])
        self.assertTrue(any("摘要不一致" in item or "大小不一致" in item
                            for item in verification["errors"]), verification["errors"])
        tasks_path.write_bytes(original)

        # 2) 数据库被篡改
        db_path = directory / "cloudgather.db"
        db_original = db_path.read_bytes()
        db_path.write_bytes(db_original + b"corrupt")
        verification = verify_backup(directory)
        self.assertFalse(verification["valid"])
        db_path.write_bytes(db_original)

        # 3) 文件被删除
        (directory / "tasks.json").unlink()
        verification = verify_backup(directory)
        self.assertFalse(verification["valid"])
        self.assertTrue(any("文件缺失" in item for item in verification["errors"]))
        self.assertTrue(verify_backup(directory.parent / "not-exist")["errors"])

    def test_rejects_bad_id_and_missing(self):
        create_backup(self.config_dir)
        with self.assertRaises(ValueError):
            restore_backup("../escape", self.config_dir)
        with self.assertRaises(ValueError):
            restore_backup("bad/../id", self.config_dir)
        with self.assertRaises(ValueError):
            restore_backup("bad id", self.config_dir)
        with self.assertRaises(FileNotFoundError):
            restore_backup("20200101-000000-abcdef", self.config_dir)

    def test_restore_roundtrip_and_safety_snapshot(self):
        task_a = self.add_task("first")
        principal, _token = self.bot_auth.create_principal(
            "backup-bot", scopes=["health:read"], allowed_task_ids=["*"]
        )
        ok, code, _ = self.scheduler.db.enqueue_run_atomic(
            run_id="run_before_backup", task_id=task_a.id, task_type="sync",
            trigger_source="manual",
        )
        self.assertTrue(ok, code)
        finish_run(self.scheduler.db, "run_before_backup")
        backup_id = create_backup(self.config_dir, note="roundtrip")["backup_id"]

        # 备份之后继续变更：新增任务、新增运行记录、删除 Bot 凭据
        task_b = self.add_task("second")
        self.scheduler.db.enqueue_run_atomic(
            run_id="run_after_backup", task_id=task_b.id, task_type="sync",
            trigger_source="manual",
        )
        finish_run(self.scheduler.db, "run_after_backup")
        self.bot_auth.delete_principal(principal["id"])
        self.assertEqual(len(self.scheduler.tasks), 2)
        self.assertTrue(self.scheduler.db.get_run("run_after_backup"))

        result = restore_backup(
            backup_id, self.config_dir, scheduler=self.scheduler, bot_auth=self.bot_auth
        )
        self.assertTrue(result["restored"])
        self.assertIn("cloudgather.db", result["restored_files"])
        self.assertIn("tasks.json", result["restored_files"])
        self.assertTrue(result["safety_backup_id"])

        # 安全快照内容为恢复前状态
        safety = list_backups(self.config_dir)
        safety_item = [item for item in safety if item["backup_id"] == result["safety_backup_id"]][0]
        self.assertTrue(safety_item["note"].startswith("pre-restore:"))
        self.assertEqual(safety_item["note"], f"pre-restore:{backup_id}")

        # 内存任务已回到备份时点
        self.assertEqual({task.id for task in self.scheduler.tasks.values()}, {task_a.id})
        self.assertNotIn(task_b.id, self.scheduler.tasks)
        # 运行记录也已回到备份时点
        self.assertIsNone(self.scheduler.db.get_run("run_after_backup"))
        self.assertIsNotNone(self.scheduler.db.get_run("run_before_backup"))
        # Bot 配置热重载：备份里存在备份时点创建的凭据
        self.assertIsNotNone(self.bot_auth.get_principal(principal["id"]))

    def test_restore_conflict_with_active_run(self):
        task = self.add_task("busy")
        ok, code, _ = self.scheduler.db.enqueue_run_atomic(
            run_id="run_active", task_id=task.id, task_type="sync", trigger_source="manual"
        )
        self.assertTrue(ok, code)
        backup_id = create_backup(self.config_dir)["backup_id"]

        with self.assertRaises(BackupConflictError):
            restore_backup(
                backup_id, self.config_dir, scheduler=self.scheduler,
                bot_auth=self.bot_auth, create_safety_backup=False,
            )
        # 数据未被改动
        self.assertTrue(self.scheduler.db.get_run("run_active"))
        self.assertIn(task.id, self.scheduler.tasks)

    def test_restore_invalid_backup_is_rejected(self):
        backup_id = create_backup(self.config_dir)["backup_id"]
        (self.backup_dir(backup_id) / "tasks.json").write_text("tampered", encoding="utf-8")
        with self.assertRaises(ValueError):
            restore_backup(backup_id, self.config_dir, create_safety_backup=False)

    def test_backup_without_database(self):
        result = create_backup(
            self.config_dir, db_path=self.temp_dir / "missing.db",
            note="仅配置",
        )
        self.assertNotIn("cloudgather.db", [item["name"] for item in result["files"]])
        self.assertEqual(result["schema_version"], 0)
        self.assertTrue(verify_backup(self.backup_dir(result["backup_id"]))["valid"])


class BackupApiTests(BackupTestBase):
    def test_api_flow(self):
        task = self.add_task("api")
        self.scheduler.db.enqueue_run_atomic(
            run_id="run_api_1", task_id=task.id, task_type="sync", trigger_source="manual"
        )
        finish_run(self.scheduler.db, "run_api_1")

        listed = self.client.get("/api/backups")
        self.assertEqual(listed.status_code, 200)
        self.assertEqual(listed.get_json()["items"], [])

        created = self.client.post("/api/backups", json={"note": "api 备份"})
        self.assertEqual(created.status_code, 200, created.get_json())
        backup_id = created.get_json()["backup"]["backup_id"]

        verified = self.client.post(f"/api/backups/{backup_id}/verify")
        self.assertEqual(verified.status_code, 200)
        self.assertTrue(verified.get_json()["result"]["valid"])

        missing = self.client.post("/api/backups/20200101-000000-abcdef/verify")
        self.assertEqual(missing.status_code, 404)

        bad_id = self.client.post("/api/backups/bad%20id/verify")
        self.assertEqual(bad_id.status_code, 400)

        # 缺少 confirm 一律 400
        refused = self.client.post(f"/api/backups/{backup_id}/restore", json={})
        self.assertEqual(refused.status_code, 400)

        self.scheduler.db.enqueue_run_atomic(
            run_id="run_api_2", task_id=task.id, task_type="sync", trigger_source="manual"
        )
        finish_run(self.scheduler.db, "run_api_2")
        restored = self.client.post(
            f"/api/backups/{backup_id}/restore", json={"confirm": True}
        )
        self.assertEqual(restored.status_code, 200, restored.get_json())
        body = restored.get_json()
        self.assertTrue(body["restored"])
        self.assertTrue(body["safety_backup_id"])
        self.assertIsNone(self.scheduler.db.get_run("run_api_2"))
        self.assertTrue(self.scheduler.db.get_run("run_api_1"))

        # 恢复后的备份列表至少包含原备份与安全快照
        items = self.client.get("/api/backups").get_json()["items"]
        notes = [item["note"] for item in items]
        self.assertIn(f"pre-restore:{backup_id}", notes)

    def test_bot_token_cannot_touch_backups(self):
        _principal, token = self.bot_auth.create_principal(
            "reader", scopes=["health:read"], allowed_task_ids=["*"]
        )
        response = self.client.get(
            "/api/backups", headers={"Authorization": f"Bearer {token}"}
        )
        self.assertEqual(response.status_code, 403)
        self.assertEqual(
            (response.get_json() or {}).get("error"),
            "BOT_TOKEN_NOT_ALLOWED_ON_ADMIN_ROUTE",
        )

    def test_restore_conflict_via_api(self):
        task = self.add_task("api-busy")
        self.scheduler.db.enqueue_run_atomic(
            run_id="run_api_busy", task_id=task.id, task_type="sync", trigger_source="manual"
        )
        backup_id = self.client.post("/api/backups", json={}).get_json()["backup"]["backup_id"]
        response = self.client.post(
            f"/api/backups/{backup_id}/restore", json={"confirm": True}
        )
        self.assertEqual(response.status_code, 409, response.get_json())


if __name__ == "__main__":
    unittest.main(verbosity=2)
