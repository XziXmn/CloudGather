"""v0.6.3 回归测试：数据保护、调度一致性与安全加固。

运行方式：
    .\\.venv\\Scripts\\python.exe tests/test_v063_regression.py
"""

import os
import subprocess
import sys
import tempfile
import time
import unittest
from datetime import datetime, timedelta
from pathlib import Path
from unittest import mock

PROJECT_ROOT = Path(__file__).resolve().parents[1]
if str(PROJECT_ROOT) not in sys.path:
    sys.path.insert(0, str(PROJECT_ROOT))

import requests
from flask import Flask

import api.settings as settings_api
from api.status import init_status_bp, status_bp
from api.strm import init_strm_bp, strm_bp
from api.tasks import init_tasks_bp, tasks_bp
from core.config_store import safe_load_json
from core.models import ScheduleType, StrmMode, StrmTask, SyncTask, TaskStatus
from core.scheduler import TaskScheduler
from core.strm_generator import StrmGenerator
from core.webdav_client import WebDavClient
from core.worker import FileSyncer, validate_source_target_relation
import main as main_module


def make_scheduler(temp_dir: Path) -> TaskScheduler:
    config_dir = temp_dir / "config"
    config_dir.mkdir(parents=True, exist_ok=True)
    return TaskScheduler(
        config_path=str(config_dir / "tasks.json"),
        strm_config_path=str(config_dir / "strm_tasks.json"),
    )


class SchedulerTestCase(unittest.TestCase):
    def setUp(self):
        self._temp = tempfile.TemporaryDirectory()
        self.temp_dir = Path(self._temp.name)
        self.scheduler = make_scheduler(self.temp_dir)

    def tearDown(self):
        try:
            if self.scheduler.is_running:
                self.scheduler.stop()
        finally:
            try:
                self.scheduler.db.close()
            except Exception:
                pass
            self._temp.cleanup()


class ConfigStoreTests(SchedulerTestCase):
    def test_corrupt_config_backed_up_and_not_overwritten(self):
        tasks_path = Path(self.scheduler.config_path)
        tasks_path.write_text("{ this is not json", encoding="utf-8")

        data, error = safe_load_json(tasks_path, default={})
        self.assertEqual(data, {})
        self.assertIsNotNone(error)
        backups = list(tasks_path.parent.glob("tasks.json.corrupt.*"))
        self.assertTrue(backups, "损坏配置必须生成 .corrupt 备份")

        corrupted_scheduler = make_scheduler(self.temp_dir)
        try:
            self.assertTrue(corrupted_scheduler._config_corrupted)
            original = tasks_path.read_text(encoding="utf-8")
            corrupted_scheduler.save_tasks()
            self.assertEqual(tasks_path.read_text(encoding="utf-8"), original)
        finally:
            corrupted_scheduler.db.close()


class DeleteQueueFreezeTests(SchedulerTestCase):
    def _make_task(self, delete_source=True, source_name="source", target_name="target"):
        source = self.temp_dir / source_name
        target = self.temp_dir / target_name
        source.mkdir(exist_ok=True)
        target.mkdir(exist_ok=True)
        task = SyncTask(
            name="freeze",
            source_path=str(source),
            target_path=str(target),
            delete_source=delete_source,
            delete_parent=True,
            delete_parent_levels=2,
            delete_parent_force=True,
        )
        self.scheduler.tasks[task.id] = task
        return task

    def test_expired_records_are_not_deleted_or_cleared(self):
        task = self._make_task()
        source_file = Path(task.source_path) / "movie.mkv"
        source_file.write_text("media", encoding="utf-8")
        expired_at = (datetime.now() - timedelta(days=1)).isoformat()
        self.scheduler.db.add_delete_record(task.id, str(source_file), expired_at, True, "SYNC_COMPLETE")

        self.scheduler._process_delete_queue_for_task(task)

        self.assertTrue(source_file.exists(), "删除队列冻结时不得删除源文件")
        self.assertEqual(len(self.scheduler.db.get_all_delete_records(task.id)), 1)

    def test_delete_source_disabled_also_keeps_records(self):
        task = self._make_task(delete_source=False)
        source_file = Path(task.source_path) / "movie.mkv"
        source_file.write_text("media", encoding="utf-8")
        self.scheduler.db.add_delete_record(
            task.id, str(source_file), (datetime.now() - timedelta(days=1)).isoformat()
        )

        self.scheduler._process_delete_queue_for_task(task)

        self.assertTrue(source_file.exists())
        self.assertEqual(len(self.scheduler.db.get_all_delete_records(task.id)), 1)

    def test_skipped_unchanged_does_not_schedule_deletion(self):
        task = self._make_task()
        source_file = Path(task.source_path) / "movie.mkv"
        source_file.write_text("media", encoding="utf-8")

        self.scheduler._on_file_synced(task, source_file, "Skipped (Unchanged)")

        self.assertEqual(self.scheduler.db.get_all_delete_records(task.id), [])

    def test_force_flag_never_removes_non_empty_directory(self):
        task = self._make_task()
        nested = Path(task.source_path) / "a" / "b"
        nested.mkdir(parents=True)
        deleted_file = nested / "movie.mkv"
        deleted_file.write_text("media", encoding="utf-8")
        (nested / "keep.mkv").write_text("other", encoding="utf-8")
        deleted_file.unlink()

        stats = {"files_deleted": 1, "dirs_deleted": 0, "files_not_exist": 0, "files_failed": 0}
        self.scheduler._cleanup_parent_dirs_for_deleted(task, [deleted_file], stats, datetime.now())

        self.assertTrue(nested.exists(), "非空目录不得被强制删除")
        self.assertEqual(stats["dirs_deleted"], 0)


class PathRelationTests(SchedulerTestCase):
    def test_relation_rejects_same_and_nested(self):
        self.assertFalse(validate_source_target_relation("/data/a", "/data/a")[0])
        self.assertFalse(validate_source_target_relation("/data/a", "/data/a/target")[0])
        self.assertFalse(validate_source_target_relation("/data/a/source", "/data/a")[0])
        self.assertTrue(validate_source_target_relation("/data/a", "/data/b")[0])

    def test_file_syncer_rejects_nested_paths(self):
        source = self.temp_dir / "source"
        source.mkdir()
        with self.assertRaises(ValueError):
            FileSyncer(str(source), str(source / "target"))
        with self.assertRaises(ValueError):
            FileSyncer(str(source), str(source))

    def test_validate_paths_failure_skips_delete_queue(self):
        task = SyncTask(
            name="missing",
            source_path=str(self.temp_dir / "not-exists"),
            target_path=str(self.temp_dir / "target"),
        )
        self.scheduler.tasks[task.id] = task
        with mock.patch.object(self.scheduler, "_process_delete_queue_for_task") as mocked:
            self.scheduler._execute_sync_task(task)
        mocked.assert_not_called()
        self.assertEqual(task.status, TaskStatus.ERROR)


class SafeWriteTests(unittest.TestCase):
    def setUp(self):
        self._temp = tempfile.TemporaryDirectory()
        self.root = Path(self._temp.name)
        self.source = self.root / "source"
        self.target = self.root / "target"
        self.source.mkdir()
        self.target.mkdir()
        self.source_file = self.source / "movie.mkv"
        self.source_file.write_text("media-content", encoding="utf-8")
        self.target_file = self.target / "movie.mkv"
        self.syncer = FileSyncer(str(self.source), str(self.target))
        self.syncer.STABILITY_CHECK_DELAY = 0

    def tearDown(self):
        self._temp.cleanup()

    def test_temp_name_is_unique_and_marked(self):
        names = []
        original = self.syncer._write_target

        def recorder(source_file, temp_file, copy_mode):
            names.append(temp_file.name)
            original(source_file, temp_file, copy_mode)

        self.syncer._write_target = recorder
        self.syncer.sync_file(self.source_file, self.target_file, rule_not_exists=True)

        second_source = self.source / "second.mkv"
        second_source.write_text("second", encoding="utf-8")
        self.syncer.sync_file(second_source, self.target / "second.mkv", rule_not_exists=True)

        self.assertEqual(len(names), 2)
        for name in names:
            self.assertTrue(name.startswith(".cg_tmp_"), name)
        self.assertNotEqual(names[0], names[1])

    def test_write_failure_keeps_original_target(self):
        self.target_file.write_text("original", encoding="utf-8")

        def failing_write(source_file, temp_file, copy_mode):
            temp_file.write_text("new", encoding="utf-8")
            raise OSError("disk full")

        self.syncer._write_target = failing_write
        result = self.syncer.sync_file(self.source_file, self.target_file, overwrite_existing=True)

        self.assertEqual(result, "Failed")
        self.assertEqual(self.target_file.read_text(encoding="utf-8"), "original")

    def test_source_changed_during_copy_is_rejected(self):
        original = self.syncer._write_target

        def modify_source(source_file, temp_file, copy_mode):
            original(source_file, temp_file, copy_mode)
            source_file.write_text("changed-content-with-different-size", encoding="utf-8")

        self.syncer._write_target = modify_source
        result = self.syncer.sync_file(self.source_file, self.target_file, rule_not_exists=True)

        self.assertEqual(result, "Failed")
        self.assertFalse(self.target_file.exists())

    def test_external_target_created_during_copy_is_preserved(self):
        original = self.syncer._write_target

        def create_target(source_file, temp_file, copy_mode):
            original(source_file, temp_file, copy_mode)
            self.target_file.write_text("external", encoding="utf-8")

        self.syncer._write_target = create_target
        result = self.syncer.sync_file(self.source_file, self.target_file, rule_not_exists=True)

        self.assertEqual(result, "Failed")
        self.assertEqual(self.target_file.read_text(encoding="utf-8"), "external")

    def test_hardlink_same_inode_is_skipped(self):
        try:
            os.link(self.source_file, self.target_file)
        except OSError as exc:
            self.skipTest(f"当前文件系统不支持硬链接: {exc}")

        result = self.syncer.sync_file(
            self.source_file, self.target_file, overwrite_existing=True, copy_mode="HARDLINK"
        )
        self.assertEqual(result, "Skipped (Unchanged)")

    def test_external_tmp_files_are_not_cleaned(self):
        external_tmp = self.target / ".tmp_keep_me"
        external_tmp.write_text("keep", encoding="utf-8")

        self.syncer.sync_directory(rule_not_exists=True)

        self.assertTrue(external_tmp.exists(), "不得清理其他程序遗留的 .tmp_* 文件")


class SchedulerConsistencyTests(SchedulerTestCase):
    def _add_interval_task(self):
        source = self.temp_dir / "source"
        target = self.temp_dir / "target"
        source.mkdir()
        target.mkdir()
        task = SyncTask(
            name="scheduled",
            source_path=str(source),
            target_path=str(target),
            interval=3600,
        )
        self.assertTrue(self.scheduler.add_task(task))
        return task

    def test_job_id_prefix_used_by_lookup_and_removal(self):
        task = self._add_interval_task()
        self.scheduler.start()
        try:
            job_id = f"sync_{task.id}"
            self.assertIsNotNone(self.scheduler.scheduler.get_job(job_id))
            self.assertIsNotNone(self.scheduler.get_next_run_time(task.id))
            self.assertTrue(self.scheduler.remove_task(task.id))
            self.assertIsNone(self.scheduler.scheduler.get_job(job_id))
        finally:
            self.scheduler.stop()

    def test_update_task_converts_schedule_type_and_reschedules(self):
        task = self._add_interval_task()
        self.scheduler.start()
        try:
            self.assertTrue(self.scheduler.update_task(
                task.id, schedule_type="CRON", cron_expression="0 2 * * *"
            ))
            self.assertEqual(task.schedule_type, ScheduleType.CRON)
            self.assertIsNotNone(self.scheduler.scheduler.get_job(f"sync_{task.id}"))
        finally:
            self.scheduler.stop()

    def test_error_status_can_be_reenqueued(self):
        task = self._add_interval_task()
        self.scheduler.is_running = True
        try:
            task.update_status(TaskStatus.ERROR)
            ok, reason = self.scheduler.enqueue_task(task.id, "sync", trigger_source="manual")
            self.assertTrue(ok, reason)
            self.assertEqual(task.status, TaskStatus.QUEUED)
            snapshot = self.scheduler.get_queue_snapshot()
            self.assertEqual(len(snapshot), 1)
            self.assertEqual(snapshot[0]["task_id"], task.id)
            self.assertEqual(self.scheduler.task_queue.unfinished_tasks, 1)
            self.scheduler.task_queue.get_nowait()
            self.scheduler.task_queue.task_done()
            self.assertEqual(self.scheduler.task_queue.unfinished_tasks, 0)
        finally:
            self.scheduler.is_running = False

    def test_full_overwrite_does_not_mutate_task(self):
        source = self.temp_dir / "source"
        target = self.temp_dir / "target"
        source.mkdir()
        target.mkdir()
        task = SyncTask(name="overwrite", source_path=str(source), target_path=str(target))
        self.scheduler.tasks[task.id] = task

        calls = []

        def fake_enqueue(task_id, system_key="sync", trigger_source="manual", options=None):
            calls.append({"task_id": task_id, "system_key": system_key, "options": options})
            return True, ""

        with mock.patch.object(self.scheduler, "enqueue_task", side_effect=fake_enqueue):
            app = Flask(__name__)
            init_tasks_bp(self.scheduler, lambda message: None, False, {}, None)
            app.register_blueprint(tasks_bp, url_prefix="/api")
            response = app.test_client().post(f"/api/tasks/{task.id}/full-overwrite")

        self.assertEqual(response.status_code, 200)
        self.assertFalse(task.overwrite_existing)
        self.assertEqual(calls[0]["options"], {"overwrite_existing": True})


class StrmSecurityTests(SchedulerTestCase):
    def _build_strm_app(self):
        self.scheduler.is_running = False
        init_strm_bp(self.scheduler, lambda message: None)
        app = Flask(__name__)
        app.register_blueprint(strm_bp, url_prefix="/api")
        return app

    def test_strm_task_dict_hides_credentials(self):
        task = StrmTask(
            name="strm",
            source_dir="/Movies",
            target_dir=str(self.temp_dir / "strm"),
            openlist_password="super-secret",
            openlist_token="token-secret",
        )
        self.scheduler.strm_tasks[task.id] = task
        client = self._build_strm_app().test_client()

        data = client.get("/api/strm/tasks").get_json()["tasks"][0]

        self.assertEqual(data["openlist_password"], "")
        self.assertEqual(data["openlist_token"], "")
        self.assertTrue(data["has_openlist_password"])
        self.assertTrue(data["has_openlist_token"])
        self.assertNotIn("super-secret", str(data))
        self.assertNotIn("token-secret", str(data))

    def test_put_converts_enums_and_clears_credentials_on_identity_change(self):
        task = StrmTask(
            name="strm",
            source_dir="/Movies",
            target_dir=str(self.temp_dir / "strm"),
            openlist_url="https://old.example",
            openlist_username="old",
            openlist_password="secret",
            openlist_token="token",
        )
        self.scheduler.strm_tasks[task.id] = task
        client = self._build_strm_app().test_client()

        response = client.put(f"/api/strm/tasks/{task.id}", json={
            "schedule_type": "CRON",
            "cron_expression": "0 3 * * *",
            "mode": "RawURL",
        })
        self.assertEqual(response.status_code, 200)
        self.assertEqual(task.schedule_type, ScheduleType.CRON)
        self.assertEqual(task.mode, StrmMode.RAW_URL)
        # 身份未变，留空应保留旧凭据
        self.assertEqual(task.openlist_password, "secret")
        self.assertEqual(task.openlist_token, "token")

        response = client.put(f"/api/strm/tasks/{task.id}", json={
            "openlist_url": "https://new.example",
            "openlist_username": "new",
        })
        self.assertEqual(response.status_code, 200)
        self.assertIsNone(task.openlist_password)
        self.assertIsNone(task.openlist_token)

    def test_connection_failure_sets_error_status(self):
        task = StrmTask(name="strm", source_dir="/Movies", target_dir=str(self.temp_dir / "strm"))
        self.scheduler.strm_tasks[task.id] = task

        with mock.patch("core.strm_generator.StrmGenerator") as generator_cls:
            generator_cls.return_value.run.side_effect = RuntimeError("connect failed")
            self.scheduler._execute_strm_task(task)

        self.assertEqual(task.status, TaskStatus.ERROR)

    def test_sync_local_delete_is_frozen(self):
        task = StrmTask(
            name="strm",
            source_dir="/Movies",
            target_dir=str(self.temp_dir / "strm"),
            sync_server=False,
            sync_local_delete=True,
        )
        generator = StrmGenerator(task, log_callback=lambda message: None)

        fake_client = mock.Mock()
        fake_client.test_connection.return_value = True
        fake_file = mock.Mock(full_path="/Movies/a.mp4")
        fake_client.iter_all_files.return_value = [fake_file]
        fake_client.is_video_file.return_value = True

        with mock.patch.object(generator, "_create_client", return_value=fake_client), \
                mock.patch.object(generator, "_process_bdmv_files", side_effect=lambda files: files), \
                mock.patch.object(generator, "_collect_existing_strm", return_value=set()), \
                mock.patch.object(generator, "_generate_strm_for_file", return_value=Path("/tmp/a.strm")), \
                mock.patch.object(generator, "_sync_local_deletions_to_server") as local_delete:
            generator.run()

        local_delete.assert_not_called()


class SettingsSecurityTests(unittest.TestCase):
    def setUp(self):
        self._temp = tempfile.TemporaryDirectory()
        self.temp_dir = Path(self._temp.name)
        self._original_paths = {
            "OPENLIST_CONFIG_PATH": settings_api.OPENLIST_CONFIG_PATH,
            "WEBDAV_CONFIG_PATH": settings_api.WEBDAV_CONFIG_PATH,
            "EXTENSIONS_CONFIG_PATH": settings_api.EXTENSIONS_CONFIG_PATH,
            "SYSTEM_CONFIG_PATH": settings_api.SYSTEM_CONFIG_PATH,
        }
        settings_api.OPENLIST_CONFIG_PATH = self.temp_dir / "openlist.json"
        settings_api.WEBDAV_CONFIG_PATH = self.temp_dir / "webdav.json"
        settings_api.EXTENSIONS_CONFIG_PATH = self.temp_dir / "extensions.json"
        settings_api.SYSTEM_CONFIG_PATH = self.temp_dir / "system.json"

        app = Flask(__name__)
        settings_api.init_settings_bp(False)
        app.register_blueprint(settings_api.settings_bp, url_prefix="/api")
        self.client = app.test_client()

    def tearDown(self):
        for name, value in self._original_paths.items():
            setattr(settings_api, name, value)
        self._temp.cleanup()

    def test_openlist_get_hides_password_and_token(self):
        self.client.post("/api/settings/openlist", json={
            "url": "https://openlist.example",
            "username": "user",
            "password": "secret",
            "token": "token",
        })
        data = self.client.get("/api/settings/openlist").get_json()["config"]

        self.assertEqual(data["password"], "")
        self.assertEqual(data["token"], "")
        self.assertTrue(data["has_password"])
        self.assertTrue(data["has_token"])

    def test_credentials_not_reused_after_identity_change(self):
        self.client.post("/api/settings/openlist", json={
            "url": "https://old.example",
            "username": "old",
            "password": "secret",
            "token": "token",
        })
        self.client.post("/api/settings/openlist", json={
            "url": "https://new.example",
            "username": "new",
            "password": "",
            "token": "",
        })
        saved = settings_api.load_openlist_config()
        self.assertEqual(saved["password"], "")
        self.assertEqual(saved["token"], "")

    def test_credentials_reused_when_identity_unchanged(self):
        self.client.post("/api/settings/openlist", json={
            "url": "https://same.example/",
            "username": "user",
            "password": "secret",
            "token": "token",
        })
        self.client.post("/api/settings/openlist", json={
            "url": "https://same.example",
            "username": "user",
            "password": "",
            "token": "",
        })
        saved = settings_api.load_openlist_config()
        self.assertEqual(saved["password"], "secret")
        self.assertEqual(saved["token"], "token")

    def test_webdav_get_hides_password(self):
        self.client.post("/api/settings/webdav", json={
            "url": "https://dav.example",
            "username": "user",
            "password": "secret",
        })
        data = self.client.get("/api/settings/webdav").get_json()["config"]
        self.assertEqual(data["password"], "")
        self.assertTrue(data["has_password"])

    def test_http_error_does_not_echo_response_body(self):
        class FakeRequest:
            method = "PUT"

        class FakeResponse:
            status_code = 500
            request = FakeRequest()
            url = "https://dav.example/file"
            text = "<html>secret-token</html>"

        with self.assertRaises(requests.HTTPError) as context:
            WebDavClient._raise_for_status(FakeResponse(), {200})

        message = str(context.exception)
        self.assertNotIn("secret-token", message)
        self.assertNotIn("<html>", message)


class QueueAndAppTests(unittest.TestCase):
    def test_queue_returns_sync_and_strm_without_credentials(self):
        class FakeScheduler:
            def __init__(self):
                self.tasks = {}
                self.strm_tasks = {}
                self.is_running = True
                self.task_progress = {}
                self.task_stats = {}

            def get_queue_size(self):
                return 2

            def get_next_run_time(self, task_id):
                return None

            def get_queue_snapshot(self):
                return [
                    {"system_key": "sync", "task_id": sync_task.id, "task": sync_task},
                    {"system_key": "strm", "task_id": strm_task.id, "task": strm_task},
                ]

        sync_task = SyncTask(name="sync", source_path="/data/source", target_path="/data/target")
        strm_task = StrmTask(
            name="strm",
            source_dir="/Movies",
            target_dir="/data/strm",
            openlist_password="secret",
            openlist_token="token",
        )
        scheduler = FakeScheduler()
        scheduler.tasks[sync_task.id] = sync_task
        scheduler.strm_tasks[strm_task.id] = strm_task

        app = Flask(__name__)
        init_status_bp(scheduler, "config/tasks.json", False, "0.6.3")
        app.register_blueprint(status_bp, url_prefix="/api")

        data = app.test_client().get("/api/queue").get_json()["queue"]
        self.assertEqual(len(data), 2)
        self.assertEqual({item["system_key"] for item in data}, {"sync", "strm"})
        self.assertNotIn("secret", str(data))
        self.assertNotIn("openlist_password", str(data))

    def test_import_main_has_no_side_effects(self):
        with tempfile.TemporaryDirectory() as temp_dir:
            code = (
                "import sys, os, threading\n"
                f"sys.path.insert(0, {str(PROJECT_ROOT)!r})\n"
                "import main\n"
                "consumers = [t for t in threading.enumerate() if t.name == 'TaskConsumer']\n"
                "print(len(consumers))\n"
                "print(os.path.exists('config'))\n"
            )
            result = subprocess.run(
                [sys.executable, "-c", code],
                cwd=temp_dir,
                capture_output=True,
                text=True,
                encoding="utf-8",
                errors="replace",
                env={**os.environ, "PYTHONIOENCODING": "utf-8", "PYTHONUTF8": "1"},
            )
        self.assertEqual(result.returncode, 0, result.stderr)
        lines = [line.strip() for line in result.stdout.strip().splitlines() if line.strip()]
        self.assertEqual(lines[-2:], ["0", "False"])

    def test_scheduler_lock_prevents_second_instance(self):
        with tempfile.TemporaryDirectory() as temp_dir:
            lock_path = Path(temp_dir) / ".scheduler.lock"
            handle = main_module.acquire_scheduler_lock(lock_path)
            try:
                with self.assertRaises(RuntimeError):
                    main_module.acquire_scheduler_lock(lock_path)
            finally:
                main_module.release_scheduler_lock(handle)
            second = main_module.acquire_scheduler_lock(lock_path)
            main_module.release_scheduler_lock(second)

    def test_create_app_and_index(self):
        with tempfile.TemporaryDirectory() as temp_dir:
            app = main_module.create_app(
                config_dir=str(Path(temp_dir) / "config"),
                log_dir=str(Path(temp_dir) / "logs"),
                start_scheduler=False,
            )
            try:
                response = app.test_client().get("/")
                self.assertEqual(response.status_code, 200)

                status = app.test_client().get("/api/status").get_json()
                self.assertIn("task_stats", status)
                self.assertIn("queue", app.test_client().get("/api/queue").get_json())
            finally:
                app.extensions["cloudgather"]["cleanup"]()


if __name__ == "__main__":
    unittest.main(verbosity=2)
