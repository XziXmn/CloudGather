"""v0.6.4 挂载感知与离线自动恢复测试。

运行方式：
    .\\.venv\\Scripts\\python.exe tests/test_v064_mount_recovery.py
"""

import errno
import os
import sys
import tempfile
import threading
import time
import unittest
from pathlib import Path
from unittest import mock

PROJECT_ROOT = Path(__file__).resolve().parents[1]
if str(PROJECT_ROOT) not in sys.path:
    sys.path.insert(0, str(PROJECT_ROOT))

from flask import Flask

from api.status import init_status_bp, status_bp
from api.tasks import init_tasks_bp, tasks_bp
from core.models import SyncTask, TaskStatus
from core.scheduler import TaskScheduler
from core.storage_health import (
    ErrorCode,
    ProbeResult,
    StorageHealthManager,
    StorageState,
    classify_os_error,
    find_mount_point,
    nearest_existing_ancestor,
    parse_mountinfo,
)

MOUNTINFO_SAMPLE = """\
36 35 98:0 / / rw,noatime shared:1 - ext4 /dev/sda1 rw
100 36 0:50 / /mnt rw shared:2 - tmpfs tmpfs rw
200 100 0:51 / /mnt/nas rw shared:3 - fuse.sshfs nas:/volume1 rw
300 200 0:52 / /mnt/nas/media rw shared:4 - ext4 /dev/sdb1 rw
400 100 0:53 / /mnt/cd2\\040mount rw shared:5 - fuse.fnfs fnos:/vol rw
500 36 0:54 / /opt/data rw shared:6 - fuse.rclone gdrive:/media rw
"""


def make_scheduler(temp_dir: Path) -> TaskScheduler:
    config_dir = temp_dir / "config"
    config_dir.mkdir(parents=True, exist_ok=True)
    return TaskScheduler(
        config_path=str(config_dir / "tasks.json"),
        strm_config_path=str(config_dir / "strm_tasks.json"),
    )


class TempDirTestCase(unittest.TestCase):
    def setUp(self):
        self._temp = tempfile.TemporaryDirectory()
        self.temp_dir = Path(self._temp.name)

    def tearDown(self):
        self._temp.cleanup()


class MountInfoTests(TempDirTestCase):
    def test_parse_mountinfo_unescapes_octal(self):
        mounts = parse_mountinfo(MOUNTINFO_SAMPLE)
        by_point = {m["mount_point"]: m for m in mounts}
        self.assertIn("/mnt/cd2 mount", by_point)
        self.assertEqual(by_point["/mnt/cd2 mount"]["source"], "fnos:/vol")
        self.assertEqual(by_point["/mnt/nas/media"]["fstype"], "ext4")

    def test_find_mount_point_uses_longest_prefix_with_boundary(self):
        mounts = parse_mountinfo(MOUNTINFO_SAMPLE)

        found = find_mount_point("/mnt/nas/media/Movies/a.mkv", mounts)
        self.assertEqual(found["mount_point"], "/mnt/nas/media")

        # /mnt/cd20 不能被 /mnt/cd2 前缀误匹配
        found = find_mount_point("/mnt/cd20/a.mkv", mounts)
        self.assertEqual(found["mount_point"], "/mnt")

    def test_root_fallback_detected_as_disconnected(self):
        manager = StorageHealthManager(
            mountinfo_reader=lambda: "36 35 98:0 / / rw - ext4 /dev/sda1 rw\n"
        )
        target = self.temp_dir / "plain"
        target.mkdir()

        result = manager.probe_local_path(str(target), require_mount=True)
        self.assertFalse(result.healthy)
        self.assertEqual(result.code, ErrorCode.MOUNT_DISCONNECTED)
        self.assertTrue(result.recoverable)

    def test_expected_mount_source_mismatch(self):
        manager = StorageHealthManager(mountinfo_reader=lambda: MOUNTINFO_SAMPLE)
        mount_dir = Path(self._temp.name)

        with mock.patch.object(manager, "_load_mounts", return_value=parse_mountinfo(MOUNTINFO_SAMPLE)):
            result = manager.probe_local_path(
                str(mount_dir),
                require_mount=True,
                expected_mount_source="expected:/source",
                storage_id="nas",
            )
        # temp 目录在 Windows/Linux 上都可能不在样例挂载点内：
        # 若匹配到根挂载，会因为 require_mount 判断开；否则因为来源不符判身份不一致。
        self.assertIn(
            result.code,
            {ErrorCode.MOUNT_IDENTITY_MISMATCH, ErrorCode.MOUNT_DISCONNECTED},
        )
        self.assertTrue(result.recoverable)


class MarkerTests(TempDirTestCase):
    def test_missing_marker_blocks_and_never_creates(self):
        manager = StorageHealthManager(mountinfo_reader=lambda: "")
        target = self.temp_dir / "target"
        target.mkdir()

        result = manager.probe_local_path(
            str(target), require_mount=True, expected_marker=".cg_mount"
        )
        self.assertFalse(result.healthy)
        self.assertEqual(result.code, ErrorCode.MOUNT_EMPTY_ROOT)
        self.assertTrue(result.recoverable)
        self.assertFalse((target / ".cg_mount").exists(), "探测绝不能创建标识文件")

    def test_present_marker_is_healthy(self):
        manager = StorageHealthManager(mountinfo_reader=lambda: "")
        target = self.temp_dir / "target"
        target.mkdir()
        (target / ".cg_mount").write_text("nas-a", encoding="utf-8")

        result = manager.probe_local_path(
            str(target), require_mount=True, expected_marker=".cg_mount"
        )
        self.assertTrue(result.healthy)
        self.assertEqual(result.storage_id, os.path.normpath(os.path.abspath(str(target))))


class ProbeTaskTests(TempDirTestCase):
    def _task(self, **kwargs):
        source = self.temp_dir / "source"
        target = self.temp_dir / "target"
        source.mkdir(exist_ok=True)
        target.mkdir(exist_ok=True)
        params = dict(
            name="probe",
            source_path=str(source),
            target_path=str(target),
            require_mount_check=True,
            expected_mount_marker=".cg_mount",
        )
        params.update(kwargs)
        return SyncTask(**params)

    def test_target_only_check_does_not_require_marker_on_source(self):
        manager = StorageHealthManager(mountinfo_reader=lambda: "")
        task = self._task(mount_check_target="TARGET")
        (Path(task.target_path) / ".cg_mount").write_text("ok", encoding="utf-8")

        probe = manager.probe_task(task)
        self.assertTrue(probe.healthy, probe.message())
        self.assertTrue(probe.source.healthy)

    def test_both_check_requires_marker_on_source(self):
        manager = StorageHealthManager(mountinfo_reader=lambda: "")
        task = self._task(mount_check_target="BOTH")
        (Path(task.target_path) / ".cg_mount").write_text("ok", encoding="utf-8")

        probe = manager.probe_task(task)
        self.assertFalse(probe.healthy)
        self.assertEqual(probe.code, ErrorCode.MOUNT_EMPTY_ROOT)
        self.assertTrue(probe.recoverable)

    def test_missing_target_allowed_without_mount_check(self):
        manager = StorageHealthManager(mountinfo_reader=lambda: "")
        task = SyncTask(
            name="new-target",
            source_path=str(self.temp_dir),
            target_path=str(self.temp_dir / "not-created-yet"),
        )
        probe = manager.probe_task(task)
        self.assertTrue(probe.healthy, probe.message())
        self.assertFalse(Path(task.target_path).exists())

    def test_missing_target_blocked_with_mount_check(self):
        manager = StorageHealthManager(mountinfo_reader=lambda: "")
        task = SyncTask(
            name="offline-target",
            source_path=str(self.temp_dir),
            target_path=str(self.temp_dir / "not-created-yet"),
            require_mount_check=True,
            expected_mount_marker=".cg_mount",
        )
        probe = manager.probe_task(task)
        self.assertFalse(probe.healthy)
        self.assertTrue(probe.recoverable)
        self.assertIn(
            probe.code,
            {ErrorCode.MOUNT_DISCONNECTED, ErrorCode.MOUNT_EMPTY_ROOT, ErrorCode.PATH_INVALID},
        )

    def test_nearest_existing_ancestor(self):
        nested = self.temp_dir / "a" / "b" / "c"
        found = nearest_existing_ancestor(str(nested))
        self.assertEqual(os.path.normpath(found), os.path.normpath(str(self.temp_dir)))


class ClassifyErrorTests(unittest.TestCase):
    def test_recoverable_errors(self):
        cases = [
            TimeoutError("timed out"),
            OSError(errno.EIO, "io error"),
            OSError(getattr(errno, "ESTALE", errno.EIO), "stale"),
            OSError(getattr(errno, "ENOTCONN", errno.EIO), "not connected"),
        ]
        for exc in cases:
            code, recoverable = classify_os_error(exc)
            self.assertTrue(recoverable, f"{exc!r} 应可恢复，实际 {code}")
            self.assertIn(code, {ErrorCode.REMOTE_UNAVAILABLE, ErrorCode.NETWORK_TIMEOUT})

        win_exc = OSError(errno.EIO, "network path")
        win_exc.winerror = 53
        code, recoverable = classify_os_error(win_exc)
        self.assertTrue(recoverable)
        self.assertEqual(code, ErrorCode.REMOTE_UNAVAILABLE)

    def test_non_recoverable_errors(self):
        cases = [
            (PermissionError(errno.EACCES, "denied"), ErrorCode.PERMISSION_DENIED),
            (OSError(errno.EROFS, "read only"), ErrorCode.READ_ONLY_FS),
            (OSError(errno.ENOSPC, "no space"), ErrorCode.DISK_FULL),
            (FileNotFoundError(errno.ENOENT, "missing"), ErrorCode.PATH_INVALID),
        ]
        for exc, expected in cases:
            code, recoverable = classify_os_error(exc)
            self.assertFalse(recoverable, f"{exc!r} 不应可恢复")
            self.assertEqual(code, expected)


class BackoffTests(TempDirTestCase):
    def test_backoff_sequence_and_cap(self):
        manager = StorageHealthManager(jitter_fn=lambda base: base)
        self.assertEqual(manager.next_backoff_seconds(0), 0.0)
        expected = [30, 60, 300, 900, 1800]
        for index, value in enumerate(expected, start=1):
            self.assertEqual(manager.next_backoff_seconds(index), float(value))
        self.assertEqual(manager.next_backoff_seconds(8), 1800.0)

    def test_snapshot_tracks_failures_and_state(self):
        manager = StorageHealthManager(jitter_fn=lambda base: base)
        manager.record_failure("nas-1", ErrorCode.MOUNT_DISCONNECTED, "断开")
        manager.record_failure("nas-1", ErrorCode.MOUNT_DISCONNECTED, "断开")

        snapshot = {item["storage_id"]: item for item in manager.get_snapshot()}
        self.assertEqual(snapshot["nas-1"]["failures"], 2)
        self.assertEqual(snapshot["nas-1"]["state"], StorageState.OFFLINE.value)
        self.assertEqual(snapshot["nas-1"]["code"], ErrorCode.MOUNT_DISCONNECTED.value)

        manager.record_success("nas-1")
        snapshot = {item["storage_id"]: item for item in manager.get_snapshot()}
        self.assertEqual(snapshot["nas-1"]["failures"], 0)
        self.assertEqual(snapshot["nas-1"]["state"], StorageState.HEALTHY.value)
        self.assertTrue(snapshot["nas-1"]["healthy"])

    def test_non_recoverable_failure_marks_error_state(self):
        manager = StorageHealthManager(jitter_fn=lambda base: base)
        manager.record_failure("ro", ErrorCode.READ_ONLY_FS, "只读")
        snapshot = manager.get_snapshot()
        self.assertEqual(snapshot[0]["state"], StorageState.ERROR.value)

    def test_single_flight_reuses_snapshot_while_probing(self):
        manager = StorageHealthManager(
            mountinfo_reader=lambda: "", probe_lock_timeout=0.1
        )
        calls = []

        def slow_probe(*args, **kwargs):
            calls.append(1)
            time.sleep(0.5)
            return ProbeResult(healthy=True, path=str(self.temp_dir))

        with mock.patch.object(manager, "_probe_locked", side_effect=slow_probe):
            worker = threading.Thread(
                target=manager.probe_local_path,
                args=(str(self.temp_dir),),
                kwargs={"storage_id": "shared"},
            )
            worker.start()
            time.sleep(0.1)
            second = manager.probe_local_path(str(self.temp_dir), storage_id="shared")
            worker.join(timeout=5)

        self.assertEqual(len(calls), 1, "同一存储同时只应有一个探测者")
        self.assertFalse(second.healthy)
        self.assertIn("探测进行中", second.message)

        snapshot = manager.get_snapshot()
        self.assertEqual(len(snapshot), 1)
        self.assertTrue(snapshot[0]["healthy"])


class RecoveryLifecycleTests(TempDirTestCase):
    def setUp(self):
        super().setUp()
        self.scheduler = make_scheduler(self.temp_dir)
        # 固定为空挂载表，保证跨平台只看标识文件
        self.scheduler.storage_health = StorageHealthManager(mountinfo_reader=lambda: "")
        self.source = self.temp_dir / "source"
        self.target = self.temp_dir / "target"
        self.source.mkdir()
        self.target.mkdir()
        (self.source / "movie.mkv").write_text("media-bytes", encoding="utf-8")
        self.task = SyncTask(
            name="recovery",
            source_path=str(self.source),
            target_path=str(self.target),
            schedule_type="CRON",
            cron_expression="0 3 * * *",
            require_mount_check=True,
            mount_check_target="TARGET",
            expected_mount_marker=".cg_mount",
            rule_not_exists=True,
        )
        self.scheduler.add_task(self.task)

    def tearDown(self):
        try:
            if self.scheduler.is_running:
                self.scheduler.stop()
        finally:
            try:
                self.scheduler.db.close()
            except Exception:
                pass
        super().tearDown()

    def test_offline_then_recover_and_sync(self):
        self.scheduler.start()
        self.scheduler._execute_sync_task(self.task)

        self.assertEqual(self.task.status, TaskStatus.WAITING_RECOVERY)
        self.assertIn("MOUNT_", self.task.last_error or "")
        self.assertIsNotNone(self.task.next_retry_at)
        self.assertFalse((self.target / "movie.mkv").exists())
        self.assertTrue((self.source / "movie.mkv").exists(), "离线时绝不能删除源文件")
        self.assertFalse((self.target / ".cg_mount").exists(), "离线时绝不能创建标识")

        job = self.scheduler.scheduler.get_job(
            self.scheduler._recovery_job_id(self.task.id)
        )
        self.assertIsNotNone(job, "等待恢复时必须注册恢复探测任务")

        # 挂载恢复（管理员预置标识出现）
        (self.target / ".cg_mount").write_text("nas-a", encoding="utf-8")

        storage_key = os.path.normpath(os.path.abspath(str(self.target)))
        self.scheduler._attempt_recovery(self.task.id, storage_key)

        deadline = time.time() + 10
        while time.time() < deadline and self.task.status not in (
            TaskStatus.IDLE,
            TaskStatus.ERROR,
        ):
            time.sleep(0.05)

        self.assertEqual(self.task.status, TaskStatus.IDLE, self.task.last_error)
        self.assertIsNone(self.task.last_error)
        self.assertIsNone(self.task.next_retry_at)
        self.assertTrue((self.target / "movie.mkv").exists(), "恢复后必须补一轮同步")
        self.assertEqual(
            (self.target / "movie.mkv").read_text(encoding="utf-8"), "media-bytes"
        )

    def test_disabling_task_cancels_recovery_job(self):
        self.scheduler.start()
        self.scheduler._execute_sync_task(self.task)
        self.assertEqual(self.task.status, TaskStatus.WAITING_RECOVERY)

        self.scheduler.update_task(self.task.id, enabled=False)

        self.assertEqual(self.task.status, TaskStatus.IDLE)
        self.assertIsNone(self.task.next_retry_at)
        job = self.scheduler.scheduler.get_job(
            self.scheduler._recovery_job_id(self.task.id)
        )
        self.assertIsNone(job, "禁用任务必须撤销等待中的恢复探测")

    def test_scheduler_starts_with_waiting_recovery_state(self):
        self.task.update_status(TaskStatus.WAITING_RECOVERY)
        self.task.last_error = "[MOUNT_EMPTY_ROOT] 挂载标识不存在"
        self.task.next_retry_at = "2000-01-01T00:00:00"
        self.scheduler.save_tasks()

        reloaded = make_scheduler(self.temp_dir)
        try:
            self.reloaded_task = reloaded.tasks[self.task.id]
            self.assertEqual(self.reloaded_task.status, TaskStatus.WAITING_RECOVERY)
            reloaded.storage_health = StorageHealthManager(mountinfo_reader=lambda: "")
            reloaded.start()
            job = reloaded.scheduler.get_job(
                reloaded._recovery_job_id(self.task.id)
            )
            self.assertIsNotNone(job, "重启后必须重新安排恢复探测")
        finally:
            try:
                if reloaded.is_running:
                    reloaded.stop()
            finally:
                reloaded.db.close()


class TaskApiMountTests(TempDirTestCase):
    def setUp(self):
        super().setUp()
        self.scheduler = make_scheduler(self.temp_dir)
        self.app = Flask(__name__)
        init_tasks_bp(self.scheduler, None, False, {}, threading.Lock())
        self.app.register_blueprint(tasks_bp, url_prefix="/api")
        self.client = self.app.test_client()

    def tearDown(self):
        try:
            self.scheduler.db.close()
        except Exception:
            pass
        super().tearDown()

    def test_offline_target_saved_without_mkdir(self):
        source = self.temp_dir / "api-source"
        source.mkdir()
        target = self.temp_dir / "api-offline-target"

        response = self.client.post("/api/tasks", json={
            "name": "offline-api",
            "source_path": str(source),
            "target_path": str(target),
            "target_type": "LOCAL",
            "require_mount_check": True,
            "mount_check_target": "TARGET",
            "expected_mount_marker": ".cg_mount",
            "expected_mount_source": "nas:/vol",
            "storage_id": "nas-movies",
            "schedule_type": "INTERVAL",
            "interval": 120,
        })
        self.assertEqual(response.status_code, 200, response.get_data(as_text=True))
        payload = response.get_json()
        self.assertTrue(payload["success"])
        self.assertFalse(target.exists(), "离线保护开启时保存任务绝不能 mkdir")

        task = self.scheduler.get_task(payload["task"]["id"])
        self.assertIsNotNone(task)
        self.assertTrue(task.require_mount_check)
        self.assertEqual(task.mount_check_target, "TARGET")
        self.assertEqual(task.expected_mount_marker, ".cg_mount")
        self.assertEqual(task.expected_mount_source, "nas:/vol")
        self.assertEqual(task.storage_id, "nas-movies")

    def test_offline_path_still_rejects_nested_relation(self):
        source = self.temp_dir / "nest-source"
        source.mkdir()
        target = source / "child"

        response = self.client.post("/api/tasks", json={
            "name": "nested",
            "source_path": str(source),
            "target_path": str(target),
            "target_type": "LOCAL",
            "require_mount_check": True,
            "schedule_type": "INTERVAL",
            "interval": 120,
        })
        self.assertEqual(response.status_code, 400)
        self.assertFalse(response.get_json()["success"])


class StatusApiStorageHealthTests(unittest.TestCase):
    def test_status_exposes_waiting_recovery_and_snapshot(self):
        waiting = SyncTask(
            name="waiting",
            source_path="/mnt/nas/source",
            target_path="/mnt/nas/target",
            require_mount_check=True,
        )
        waiting.update_status(TaskStatus.WAITING_RECOVERY)

        class FakeScheduler:
            def __init__(self):
                self.tasks = {waiting.id: waiting}
                self.strm_tasks = {}
                self.is_running = True
                self.storage_health = StorageHealthManager(jitter_fn=lambda base: base)

            def get_queue_size(self):
                return 0

        scheduler = FakeScheduler()
        scheduler.storage_health.record_failure(
            "nas-target", ErrorCode.MOUNT_EMPTY_ROOT, "挂载标识不存在"
        )

        app = Flask(__name__)
        init_status_bp(scheduler, "config/tasks.json", False, "0.6.4")
        app.register_blueprint(status_bp, url_prefix="/api")

        payload = app.test_client().get("/api/status").get_json()
        self.assertEqual(payload["task_stats"]["waiting_recovery"], 1)
        self.assertEqual(len(payload["storage_health"]), 1)
        entry = payload["storage_health"][0]
        self.assertEqual(entry["storage_id"], "nas-target")
        self.assertEqual(entry["state"], StorageState.OFFLINE.value)
        self.assertEqual(entry["failures"], 1)


if __name__ == "__main__":
    unittest.main(verbosity=2)
