"""v0.7.0 运行记录与一致性测试。

运行方式：
    .\\.venv\\Scripts\\python.exe tests/test_v070_runs_consistency.py
"""

import json
import queue
import sqlite3
import sys
import tempfile
import time
import unittest
from pathlib import Path

PROJECT_ROOT = Path(__file__).resolve().parents[1]
if str(PROJECT_ROOT) not in sys.path:
    sys.path.insert(0, str(PROJECT_ROOT))

from flask import Flask

from api.runs import init_runs_bp, runs_bp
from api.strm import init_strm_bp, strm_bp
from api.tasks import init_tasks_bp, tasks_bp
from core.database import Database
from core.models import RunState, StrmTask, SyncTask, TaskStatus
from core.scheduler import TaskScheduler


def make_scheduler(temp_dir: Path) -> TaskScheduler:
    config_dir = temp_dir / "config"
    config_dir.mkdir(parents=True, exist_ok=True)
    return TaskScheduler(
        config_path=str(config_dir / "tasks.json"),
        strm_config_path=str(config_dir / "strm_tasks.json"),
    )


def make_task(temp_dir: Path, name: str = "task", with_file: bool = False) -> SyncTask:
    suffix = name.replace(" ", "_")
    source = temp_dir / f"source_{suffix}"
    target = temp_dir / f"target_{suffix}"
    source.mkdir(parents=True, exist_ok=True)
    target.mkdir(parents=True, exist_ok=True)
    if with_file:
        (source / "a.txt").write_text("cloudgather", encoding="utf-8")
    return SyncTask(
        name=name,
        source_path=str(source),
        target_path=str(target),
        interval=3600,
        rule_not_exists=True,
    )


def drain_queue(scheduler: TaskScheduler):
    while True:
        try:
            scheduler.task_queue.get_nowait()
        except queue.Empty:
            return
        else:
            scheduler.task_queue.task_done()


def wait_for(predicate, timeout: float = 20.0, interval: float = 0.1) -> bool:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if predicate():
            return True
        time.sleep(interval)
    return False


class TempDirTestCase(unittest.TestCase):
    def setUp(self):
        self._temp = tempfile.TemporaryDirectory()
        self.temp_dir = Path(self._temp.name)

    def tearDown(self):
        self._temp.cleanup()


class SchedulerTestCase(TempDirTestCase):
    def setUp(self):
        super().setUp()
        self.scheduler = make_scheduler(self.temp_dir)

    def tearDown(self):
        self.cleanup_scheduler()
        super().tearDown()

    def cleanup_scheduler(self):
        drain_queue(self.scheduler)
        try:
            if getattr(self.scheduler, "is_running", False):
                self.scheduler.stop()
        except Exception:
            pass
        try:
            self.scheduler.db.close()
        except Exception:
            pass


class MigrationTests(TempDirTestCase):
    def _create_legacy_db(self, db_path: Path):
        conn = sqlite3.connect(str(db_path))
        try:
            conn.execute(
                """
                CREATE TABLE delete_queue (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    task_id TEXT NOT NULL,
                    source_path TEXT NOT NULL UNIQUE,
                    delete_at TEXT NOT NULL,
                    delete_parent INTEGER DEFAULT 0,
                    time_base TEXT DEFAULT 'SYNC_COMPLETE',
                    created_at TEXT DEFAULT CURRENT_TIMESTAMP,
                    updated_at TEXT DEFAULT CURRENT_TIMESTAMP
                )
                """
            )
            conn.execute(
                "INSERT INTO delete_queue (task_id, source_path, delete_at) "
                "VALUES ('legacy-task', '/mnt/nas/old.mkv', '2026-01-01T00:00:00')"
            )
            conn.commit()
        finally:
            conn.close()

    def test_legacy_database_backed_up_and_upgraded(self):
        config_dir = self.temp_dir / "config"
        config_dir.mkdir(parents=True, exist_ok=True)
        db_path = config_dir / "cloudgather.db"
        self._create_legacy_db(db_path)
        (config_dir / "tasks.json").write_text(
            json.dumps({"schema_version": 1, "tasks": []}), encoding="utf-8"
        )
        (config_dir / "strm_protection_state.json").write_text("{}", encoding="utf-8")

        db = Database(str(db_path))
        try:
            result = db.migration_result
            self.assertEqual(result["from_version"], 1)
            self.assertEqual(result["to_version"], 2)
            self.assertIsNotNone(result["backup_dir"])

            backup_dir = Path(result["backup_dir"])
            self.assertTrue(backup_dir.is_dir())
            self.assertTrue((backup_dir / "cloudgather.db").is_file())
            self.assertTrue((backup_dir / "tasks.json").is_file())
            self.assertTrue((backup_dir / "strm_protection_state.json").is_file())

            with db.get_connection() as conn:
                legacy_rows = conn.execute("SELECT COUNT(*) FROM delete_queue").fetchone()[0]
                frozen = conn.execute(
                    "SELECT state, reason FROM delete_queue_v2"
                ).fetchall()
                version = conn.execute(
                    "SELECT MAX(version) FROM db_schema_version"
                ).fetchone()[0]

            self.assertEqual(legacy_rows, 1)
            self.assertEqual(len(frozen), 1)
            self.assertEqual(frozen[0]["state"], "FROZEN_LEGACY")
            self.assertIn("v0.6.x", frozen[0]["reason"])
            self.assertEqual(version, 2)
        finally:
            db.close()


class AtomicAcceptanceTests(TempDirTestCase):
    def setUp(self):
        super().setUp()
        self.db = Database(str(self.temp_dir / "config" / "cloudgather.db"))
        self.task = make_task(self.temp_dir, "atomic")

    def tearDown(self):
        self.db.close()
        super().tearDown()

    def test_duplicate_active_run_is_rejected(self):
        ok, code, run = self.db.enqueue_run_atomic(
            run_id="run_a", task_id=self.task.id, task_type="sync",
            trigger_source="manual",
        )
        self.assertTrue(ok, code)
        self.assertEqual(code, "CREATED")

        ok2, code2, run2 = self.db.enqueue_run_atomic(
            run_id="run_b", task_id=self.task.id, task_type="sync",
            trigger_source="schedule",
        )
        self.assertFalse(ok2)
        self.assertEqual(code2, "ALREADY_ACTIVE")
        self.assertEqual(run2["run_id"], "run_a")
        self.assertEqual(len(self.db.list_runs(task_id=self.task.id)), 1)

    def test_idempotency_replay_and_conflict(self):
        ok, code, run = self.db.enqueue_run_atomic(
            run_id="run_key", task_id=self.task.id, task_type="sync",
            trigger_source="manual", idempotency_key="k-1",
            principal="tester", request_hash="hash-a",
        )
        self.assertTrue(ok, code)
        self.assertEqual(code, "CREATED")

        ok2, code2, run2 = self.db.enqueue_run_atomic(
            run_id="run_key_dup", task_id=self.task.id, task_type="sync",
            trigger_source="manual", idempotency_key="k-1",
            principal="tester", request_hash="hash-a",
        )
        self.assertTrue(ok2)
        self.assertEqual(code2, "IDEMPOTENT_REPLAY")
        self.assertEqual(run2["run_id"], "run_key")

        ok3, code3, _ = self.db.enqueue_run_atomic(
            run_id="run_key_other", task_id=self.task.id, task_type="sync",
            trigger_source="manual", idempotency_key="k-1",
            principal="tester", request_hash="hash-b",
        )
        self.assertFalse(ok3)
        self.assertEqual(code3, "IDEMPOTENCY_CONFLICT")

        ok4, code4, _ = self.db.enqueue_run_atomic(
            run_id="run_other_principal", task_id=self.task.id, task_type="sync",
            trigger_source="manual", idempotency_key="k-1",
            principal="someone-else", request_hash="hash-a",
        )
        # 不同主体使用相同键互不影响，但同任务已有活动运行
        self.assertFalse(ok4)
        self.assertEqual(code4, "ALREADY_ACTIVE")


class WaitingRecoveryMergeTests(SchedulerTestCase):
    def test_schedule_trigger_merged_while_waiting_recovery(self):
        task = make_task(self.temp_dir, "waiting")
        self.scheduler.tasks[task.id] = task
        task.update_status(TaskStatus.WAITING_RECOVERY)
        self.scheduler.is_running = True

        ok, reason, run = self.scheduler.enqueue_run(
            task.id, "sync", trigger_source="schedule"
        )
        self.assertFalse(ok)
        self.assertIn("等待存储恢复", reason)
        self.assertIsNone(run)
        self.assertEqual(self.scheduler.task_queue.qsize(), 0)

        ok2, code2, run2 = self.scheduler.enqueue_run(
            task.id, "sync", trigger_source="manual"
        )
        self.assertTrue(ok2, code2)
        self.assertEqual(code2, "CREATED")
        self.assertIsNotNone(run2)
        self.assertEqual(task.status, TaskStatus.QUEUED)
        self.assertEqual(self.scheduler.task_queue.qsize(), 1)


class ReconcileTests(SchedulerTestCase):
    def test_running_runs_converged_on_startup(self):
        task_a = make_task(self.temp_dir, "rec_a")
        task_b = make_task(self.temp_dir, "rec_b")
        task_c = make_task(self.temp_dir, "rec_c")
        for task in (task_a, task_b, task_c):
            self.scheduler.tasks[task.id] = task

        self.assertTrue(self.scheduler.db.enqueue_run_atomic(
            run_id="run_a", task_id=task_a.id, task_type="sync", trigger_source="manual",
        )[0])
        self.scheduler.db.update_run_state("run_a", RunState.RUNNING)

        self.assertTrue(self.scheduler.db.enqueue_run_atomic(
            run_id="run_b", task_id=task_b.id, task_type="sync", trigger_source="manual",
        )[0])
        self.scheduler.db.update_run_state("run_b", RunState.RUNNING)
        self.assertTrue(self.scheduler.db.record_operation_intent(
            op_id="op_b", run_id="run_b", task_id=task_b.id,
            source_path="/src/b", target_path="/dst/b", status="WRITING",
        ))

        self.assertTrue(self.scheduler.db.enqueue_run_atomic(
            run_id="run_c", task_id=task_c.id, task_type="sync", trigger_source="manual",
        )[0])

        result = self.scheduler.db.reconcile_on_startup()

        self.assertEqual(self.scheduler.db.get_run("run_a")["state"], "INTERRUPTED")
        self.assertEqual(self.scheduler.db.get_run("run_b")["state"], "NEEDS_RECONCILE")
        self.assertEqual(self.scheduler.db.get_run("run_c")["state"], "QUEUED")
        self.assertIn("run_c", result["queued_runs"])
        self.assertEqual(result["interrupted"], 1)
        self.assertEqual(result["needs_reconcile"], 1)

    def test_queued_run_redelivered_after_start(self):
        task = make_task(self.temp_dir, "restart", with_file=True)
        self.scheduler.tasks[task.id] = task

        ok, code, _ = self.scheduler.db.enqueue_run_atomic(
            run_id="run_restart", task_id=task.id, task_type="sync",
            trigger_source="manual",
        )
        self.assertTrue(ok, code)

        self.scheduler.start()
        try:
            finished = wait_for(
                lambda: self.scheduler.db.get_run("run_restart")["state"] == "SUCCEEDED",
                timeout=20.0,
            )
            self.assertTrue(
                finished,
                self.scheduler.db.get_run("run_restart"),
            )
            self.assertTrue((Path(task.target_path) / "a.txt").is_file())
            stats = self.scheduler.db.get_run("run_restart")["stats"]
            self.assertEqual(stats["success"], 1)
        finally:
            self.scheduler.stop()


class SnapshotAndRevisionTests(SchedulerTestCase):
    def test_full_overwrite_option_is_frozen_in_run(self):
        task = make_task(self.temp_dir, "overwrite")
        self.scheduler.tasks[task.id] = task
        self.scheduler.is_running = True

        init_tasks_bp(self.scheduler, lambda message: None, False, {}, None)
        app = Flask(__name__)
        app.register_blueprint(tasks_bp, url_prefix="/api")

        response = app.test_client().post(f"/api/tasks/{task.id}/full-overwrite")
        self.assertEqual(response.status_code, 200, response.get_json())
        payload = response.get_json()
        self.assertTrue(payload.get("run_id"))

        run = self.scheduler.db.get_run(payload["run_id"])
        self.assertTrue(run["options"].get("overwrite_existing"))
        self.assertFalse(task.overwrite_existing)
        self.assertIn("_snapshot", run["options"])

    def test_update_task_bumps_revision(self):
        task = make_task(self.temp_dir, "revision")
        self.scheduler.tasks[task.id] = task
        original = task.revision

        self.assertTrue(self.scheduler.update_task(task.id, name="revision-renamed"))
        self.assertEqual(task.revision, original + 1)

    def test_strm_put_bumps_revision(self):
        task = StrmTask(
            name="strm-rev",
            source_dir="/Movies",
            target_dir=str(self.temp_dir / "strm"),
        )
        self.scheduler.strm_tasks[task.id] = task
        self.scheduler.is_running = False

        init_strm_bp(self.scheduler, lambda message: None)
        app = Flask(__name__)
        app.register_blueprint(strm_bp, url_prefix="/api")

        original = task.revision
        response = app.test_client().put(
            f"/api/strm/tasks/{task.id}", json={"name": "strm-renamed"}
        )
        self.assertEqual(response.status_code, 200, response.get_json())
        self.assertEqual(task.revision, original + 1)

    def test_snapshot_change_cancels_run_before_write(self):
        task = make_task(self.temp_dir, "snapshot")
        self.scheduler.tasks[task.id] = task
        options = {"_snapshot": self.scheduler._security_snapshot(task)}

        ok, code, _ = self.scheduler.db.enqueue_run_atomic(
            run_id="run_cfg", task_id=task.id, task_type="sync",
            trigger_source="manual", options=options,
        )
        self.assertTrue(ok, code)
        task.update_status(TaskStatus.QUEUED)

        # 排队期间目标路径被修改：本次运行必须取消而不是写到新路径
        task.target_path = str(self.temp_dir / "other_target")
        Path(task.target_path).mkdir(parents=True, exist_ok=True)

        self.scheduler._execute_sync_task(
            task, options=dict(options), run_id="run_cfg"
        )

        run = self.scheduler.db.get_run("run_cfg")
        self.assertEqual(run["state"], "CANCELLED")
        self.assertEqual(run["error_code"], "CONFIG_CHANGED")
        self.assertEqual(task.status, TaskStatus.IDLE)
        self.assertFalse((Path(task.target_path) / "a.txt").exists())


class CancelAndOutcomeTests(SchedulerTestCase):
    def test_cancelled_run_is_skipped_by_consumer(self):
        task = make_task(self.temp_dir, "cancel", with_file=True)
        self.scheduler.tasks[task.id] = task

        ok, code, _ = self.scheduler.db.enqueue_run_atomic(
            run_id="run_cancel", task_id=task.id, task_type="sync",
            trigger_source="manual",
        )
        self.assertTrue(ok, code)
        task.update_status(TaskStatus.QUEUED)

        ok2, message, _ = self.scheduler.cancel_run("run_cancel", "测试取消")
        self.assertTrue(ok2, message)
        self.assertEqual(self.scheduler.db.get_run("run_cancel")["state"], "CANCELLED")
        self.assertEqual(task.status, TaskStatus.IDLE)

        self.scheduler._execute_sync_task(task, options={}, run_id="run_cancel")
        self.assertFalse((Path(task.target_path) / "a.txt").exists())

    def test_partial_and_total_failure_states(self):
        task_a = make_task(self.temp_dir, "partial")
        task_b = make_task(self.temp_dir, "failed")
        self.scheduler.tasks[task_a.id] = task_a
        self.scheduler.tasks[task_b.id] = task_b

        self.assertTrue(self.scheduler.db.enqueue_run_atomic(
            run_id="run_partial", task_id=task_a.id, task_type="sync",
            trigger_source="manual",
        )[0])
        self.scheduler._finish_run(
            "run_partial", {"total": 2, "success": 1, "skipped": 0, "failed": 1}, 0
        )
        partial = self.scheduler.db.get_run("run_partial")
        self.assertEqual(partial["state"], "PARTIAL_FAILED")
        self.assertEqual(partial["error_code"], "PARTIAL_FAILURE")

        self.assertTrue(self.scheduler.db.enqueue_run_atomic(
            run_id="run_all_failed", task_id=task_b.id, task_type="sync",
            trigger_source="manual",
        )[0])
        self.scheduler._finish_run(
            "run_all_failed", {"total": 1, "success": 0, "skipped": 0, "failed": 1}, 0
        )
        failed = self.scheduler.db.get_run("run_all_failed")
        self.assertEqual(failed["state"], "FAILED")
        self.assertEqual(failed["error_code"], "ALL_FILES_FAILED")
        self.assertEqual(failed["retryable"], 1)


class RunsApiTests(SchedulerTestCase):
    def setUp(self):
        super().setUp()
        self.task = make_task(self.temp_dir, "api")
        self.scheduler.tasks[self.task.id] = self.task
        self.scheduler.is_running = True

        init_tasks_bp(self.scheduler, lambda message: None, False, {}, None)
        init_runs_bp(self.scheduler)
        app = Flask(__name__)
        app.register_blueprint(tasks_bp, url_prefix="/api")
        app.register_blueprint(runs_bp, url_prefix="/api")
        self.client = app.test_client()

        ok, code, _ = self.scheduler.db.enqueue_run_atomic(
            run_id="run_done", task_id=self.task.id, task_type="sync",
            trigger_source="manual",
        )
        self.assertTrue(ok, code)
        self.scheduler._finish_run(
            "run_done", {"total": 1, "success": 1, "skipped": 0, "failed": 0}, 0
        )
        ok, code, _ = self.scheduler.db.enqueue_run_atomic(
            run_id="run_waiting", task_id=self.task.id, task_type="sync",
            trigger_source="schedule",
        )
        self.assertTrue(ok, code)

    def test_list_and_detail(self):
        response = self.client.get("/api/runs")
        self.assertEqual(response.status_code, 200)
        data = response.get_json()
        self.assertTrue(data["success"])
        ids = {run["run_id"] for run in data["runs"]}
        self.assertEqual(ids, {"run_done", "run_waiting"})
        for run in data["runs"]:
            self.assertNotIn("_snapshot", run.get("options") or {})
            self.assertEqual(run["task_name"], self.task.name)

        detail = self.client.get("/api/runs/run_done")
        self.assertEqual(detail.status_code, 200)
        self.assertEqual(detail.get_json()["run"]["state"], "SUCCEEDED")

        missing = self.client.get("/api/runs/not-exist")
        self.assertEqual(missing.status_code, 404)

        by_task = self.client.get(f"/api/tasks/{self.task.id}/runs")
        self.assertEqual(by_task.status_code, 200)
        self.assertEqual(len(by_task.get_json()["runs"]), 2)

    def test_invalid_filters(self):
        self.assertEqual(self.client.get("/api/runs?task_type=bad").status_code, 400)
        self.assertEqual(self.client.get("/api/runs?state=BAD").status_code, 400)
        self.assertEqual(
            self.client.get(f"/api/tasks/{self.task.id}/runs?state=BAD").status_code, 400
        )

    def test_cancel_endpoint(self):
        ok_response = self.client.post("/api/runs/run_waiting/cancel", json={"reason": "test"})
        self.assertEqual(ok_response.status_code, 200, ok_response.get_json())
        self.assertEqual(self.scheduler.db.get_run("run_waiting")["state"], "CANCELLED")

        conflict = self.client.post("/api/runs/run_done/cancel", json={"reason": "late"})
        self.assertEqual(conflict.status_code, 409)

        missing = self.client.post("/api/runs/not-exist/cancel", json={})
        self.assertEqual(missing.status_code, 404)

    def test_trigger_returns_run_id_and_task_list_has_last_run(self):
        # 释放 setUp 里预置的排队运行，避免 ALREADY_ACTIVE
        self.scheduler.cancel_run("run_waiting", "cleanup")

        response = self.client.post(f"/api/tasks/{self.task.id}/trigger")
        self.assertEqual(response.status_code, 200, response.get_json())
        payload = response.get_json()
        self.assertTrue(payload.get("run_id"))
        self.assertEqual(
            self.scheduler.db.get_run(payload["run_id"])["state"], "QUEUED"
        )

        listing = self.client.get("/api/tasks")
        self.assertEqual(listing.status_code, 200)
        tasks = listing.get_json()["tasks"]
        target = next(item for item in tasks if item["id"] == self.task.id)
        self.assertIn("last_run", target)
        self.assertEqual(target["last_run"]["run_id"], payload["run_id"])
        self.assertIn("created_at", target["last_run"])
        self.assertNotIn("_snapshot", json.dumps(listing.get_json()))

    def test_finish_run_persists_skipped_count(self):
        self.scheduler.cancel_run("run_waiting", "cleanup")
        ok, code, _ = self.scheduler.db.enqueue_run_atomic(
            run_id="run_skip_count", task_id=self.task.id, task_type="sync",
            trigger_source="manual",
        )
        self.assertTrue(ok, code)
        self.scheduler._finish_run(
            "run_skip_count",
            {"total": 16, "success": 0, "skipped_unchanged": 16, "failed": 0},
            total_skipped=16,
        )
        run = self.scheduler.db.get_run("run_skip_count")
        self.assertEqual(run["stats"]["skipped"], 16)


if __name__ == "__main__":
    unittest.main(verbosity=2)
