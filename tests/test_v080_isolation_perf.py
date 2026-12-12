"""v0.8.0 跨存储并发隔离、子进程心跳与流式批处理测试。

运行方式：
    .\\.venv\\Scripts\\python.exe tests/test_v080_isolation_perf.py
"""

import json
import os
import posixpath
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

import requests

from core.database import BufferedDbWriter, Database
from core.execution_pool import ExecutionPool, paths_overlap
from core.models import RunState, SyncTask, TaskStatus
from core.scheduler import TaskScheduler
from core.worker import (
    FileSyncer,
    REMOTE_LIST_ERROR,
    WebDavSyncer,
    iter_source_files,
)


def cache_record(task_id, path, size, mtime, file_hash=None, hash_at=None,
                 sync_status="SYNCED"):
    return {
        "task_id": task_id,
        "path": path,
        "size": size,
        "mtime": mtime,
        "hash": file_hash,
        "hash_at": hash_at,
        "sync_status": sync_status,
        "synced_at": None,
        "deleted_at": None,
        "last_seen_at": None,
        "last_error": None,
        "metadata": None,
    }


def wait_for(predicate, timeout: float = 10.0, interval: float = 0.05) -> bool:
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


# ==================== 1. hash 失效 ====================

class HashInvalidationTests(TempDirTestCase):
    def setUp(self):
        super().setUp()
        self.db = Database(str(self.temp_dir / "cache.db"))

    def tearDown(self):
        try:
            self.db.close()
        finally:
            super().tearDown()

    def test_single_upsert_invalidates_hash_on_size_or_mtime_change(self):
        self.db.upsert_file_cache("t1", "/a.mkv", 10, 1.0, file_hash="old", hash_at="2020-01-01")

        # 元数据未变且未提供新 hash：保留旧 hash
        self.db.upsert_file_cache("t1", "/a.mkv", 10, 1.0)
        record = self.db.get_file_cache("t1", "/a.mkv")
        self.assertEqual(record["hash"], "old")
        self.assertEqual(record["hash_at"], "2020-01-01")

        # 大小变化且未提供新 hash：旧 hash 必须失效
        self.db.upsert_file_cache("t1", "/a.mkv", 20, 1.0)
        record = self.db.get_file_cache("t1", "/a.mkv")
        self.assertIsNone(record["hash"])
        self.assertIsNone(record["hash_at"])

        # 新 hash 写入
        self.db.upsert_file_cache("t1", "/a.mkv", 20, 2.0, file_hash="new", hash_at="2021-01-01")
        record = self.db.get_file_cache("t1", "/a.mkv")
        self.assertEqual(record["hash"], "new")
        self.assertEqual(record["hash_at"], "2021-01-01")

    def test_batch_upsert_invalidates_and_keeps_hash(self):
        self.db.batch_upsert_file_cache([
            cache_record("t1", "/b.mkv", 5, 2.0, file_hash="h1", hash_at="a"),
        ])
        # mtime 变化
        self.db.batch_upsert_file_cache([
            cache_record("t1", "/b.mkv", 5, 3.0, file_hash=None, hash_at=None),
        ])
        record = self.db.get_file_cache("t1", "/b.mkv")
        self.assertIsNone(record["hash"])
        self.assertIsNone(record["hash_at"])

        self.db.batch_upsert_file_cache([
            cache_record("t1", "/b.mkv", 5, 3.0, file_hash="h2", hash_at="b"),
        ])
        self.db.batch_upsert_file_cache([
            cache_record("t1", "/b.mkv", 5, 3.0, file_hash=None, hash_at=None),
        ])
        record = self.db.get_file_cache("t1", "/b.mkv")
        self.assertEqual(record["hash"], "h2")
        self.assertEqual(record["hash_at"], "b")


# ==================== 2. BufferedDbWriter ====================

class BufferedDbWriterTests(TempDirTestCase):
    def setUp(self):
        super().setUp()
        self.db = Database(str(self.temp_dir / "buffer.db"))

    def tearDown(self):
        try:
            self.db.close()
        finally:
            super().tearDown()

    def test_auto_flush_and_final_drain(self):
        writer = BufferedDbWriter(self.db, flush_count=100, flush_interval=3600)
        for index in range(105):
            writer.add_cache(cache_record("t1", f"/f{index}.txt", index, 1.0))

        self.assertEqual(writer.pending_count(), 5, "满 100 条应立即 flush")
        self.assertEqual(self.db.get_task_cache_count("t1"), 100)

        self.assertTrue(writer.flush())
        self.assertEqual(writer.pending_count(), 0)
        self.assertEqual(self.db.get_task_cache_count("t1"), 105)
        self.assertFalse(writer.write_failed)

    def test_history_dedup_via_buffer(self):
        writer = BufferedDbWriter(self.db, flush_count=100, flush_interval=3600)
        writer.add_history("t1", "/f0.txt", "SYNCED")
        writer.flush()
        writer.add_history("t1", "/f0.txt", "SYNCED")
        writer.flush()

        rows = self.db.get_file_history("t1", "/f0.txt")
        self.assertEqual(len(rows), 1)
        self.assertEqual(rows[0]["count"], 2)

        writer.add_history("t1", "/f0.txt", "FAILED", "boom")
        writer.flush()
        rows = self.db.get_file_history("t1", "/f0.txt")
        self.assertEqual(len(rows), 2)
        self.assertEqual(rows[0]["status"], "FAILED")


# ==================== 3. 流式扫描与防御 ====================

class _FakeDirEntry:
    def __init__(self, name, path, is_dir=False, is_file=False,
                 is_symlink=False, stat_result=None):
        self.name = name
        self.path = path
        self._is_dir = is_dir
        self._is_file = is_file
        self._is_symlink = is_symlink
        self._stat = stat_result

    def is_symlink(self):
        return self._is_symlink

    def is_dir(self, follow_symlinks=True):
        return self._is_dir

    def is_file(self, follow_symlinks=True):
        return self._is_file

    def stat(self, follow_symlinks=True):
        if self._stat is None:
            raise OSError("fake stat unavailable")
        return self._stat


class _FakeScandir:
    def __init__(self, entries):
        self._entries = entries

    def __enter__(self):
        return iter(self._entries)

    def __exit__(self, exc_type, exc, tb):
        return False


class StreamingScanTests(TempDirTestCase):
    def test_over_300_files_stream_and_scanning_progress(self):
        source = self.temp_dir / "source"
        target = self.temp_dir / "target"
        source.mkdir()
        target.mkdir()
        for index in range(320):
            (source / f"f{index:03d}.txt").write_text(f"data-{index}", encoding="utf-8")

        syncer = FileSyncer(str(source), str(target))
        syncer.STABILITY_CHECK_DELAY = 0
        progress = []

        stats = syncer.sync_directory(
            rule_not_exists=True,
            thread_count=4,
            progress_callback=lambda value: progress.append(dict(value)),
        )

        self.assertEqual(stats["total"], 320, stats)
        self.assertEqual(stats["success"], 320, stats)
        self.assertFalse(stats["scanning"])
        self.assertFalse(stats["scan_incomplete"])
        self.assertEqual(len(list(target.glob("*.txt"))), 320)

        # 扫描阶段必须有 scanning=True 且总量未知（total == 0）
        self.assertTrue(any(s.get("scanning") for s in progress))
        self.assertTrue(any(s.get("scanning") and s.get("total") == 0 for s in progress))

    def test_symlink_escape_directory_loop_and_unreadable_subtree(self):
        root = self.temp_dir / "scan"
        root.mkdir()
        (root / "good.txt").write_text("ok", encoding="utf-8")
        denied = root / "denied"
        denied.mkdir()

        root_stat = root.stat()
        denied_stat = denied.stat()
        root_path = str(root)
        denied_path = str(denied)
        drive = os.path.splitdrive(root_path)[0] + os.sep
        outside = os.path.join(drive, "Windows")

        entries = {
            root_path: [
                _FakeDirEntry("good.txt", str(root / "good.txt"), is_file=True),
                # 与根目录相同 (dev, ino)：目录环
                _FakeDirEntry("loop", str(root / "loop"), is_dir=True, stat_result=root_stat),
                _FakeDirEntry("denied", denied_path, is_dir=True, stat_result=denied_stat),
                # 越界软链
                _FakeDirEntry("escape", str(root / "escape"), is_symlink=True),
            ],
            denied_path: PermissionError("denied"),
        }

        def fake_scandir(path):
            value = entries.get(str(path), [])
            if isinstance(value, PermissionError):
                raise value
            return _FakeScandir(value)

        real_stat = os.stat

        def fake_stat(path, *args, **kwargs):
            if str(path).endswith("loop"):
                return root_stat
            return real_stat(path, *args, **kwargs)

        real_realpath = os.path.realpath

        def fake_realpath(path):
            if str(path).endswith("escape"):
                return outside
            return real_realpath(path)

        logs = []
        scan_state = {}
        found = []
        with mock.patch("core.worker.os.scandir", side_effect=fake_scandir), \
                mock.patch("core.worker.os.stat", side_effect=fake_stat), \
                mock.patch("core.worker.os.path.realpath", side_effect=fake_realpath):
            for source_file, relative_path in iter_source_files(
                root, scan_state, logs.append
            ):
                found.append((source_file, relative_path))

        self.assertEqual([path.name for path, _ in found], ["good.txt"])
        self.assertEqual(scan_state.get("discovered"), 1)
        self.assertTrue(scan_state.get("scan_incomplete"))
        self.assertEqual(len(scan_state.get("errors") or []), 1)
        joined = "\n".join(logs)
        self.assertIn("越界软链接", joined)
        self.assertIn("目录环", joined)


# ==================== 4. 批量静默窗口与下载器标志 ====================

class BatchStabilityTests(TempDirTestCase):
    def test_eight_files_share_one_stability_window(self):
        source = self.temp_dir / "source"
        target = self.temp_dir / "target"
        source.mkdir()
        target.mkdir()
        for index in range(8):
            (source / f"f{index}.txt").write_text("x", encoding="utf-8")

        syncer = FileSyncer(str(source), str(target))
        syncer.STABILITY_CHECK_DELAY = 5

        with mock.patch("core.worker.time.sleep") as sleep_mock:
            stats = syncer.sync_directory(rule_not_exists=True)

        self.assertEqual(sleep_mock.call_count, 1, stats)
        self.assertEqual(stats["success"], 8, stats)
        self.assertEqual(len(list(target.glob("*.txt"))), 8)

    def test_downloader_temp_and_companion_files_are_active(self):
        source = self.temp_dir / "source"
        target = self.temp_dir / "target"
        source.mkdir()
        target.mkdir()
        (source / "movie.mkv.part").write_bytes(b"partial")
        (source / "show.mkv").write_bytes(b"video")
        (source / "show.mkv.aria2").write_bytes(b"meta")
        (source / "other.!qb").write_bytes(b"qb")

        syncer = FileSyncer(str(source), str(target))
        syncer.STABILITY_CHECK_DELAY = 0

        with mock.patch("core.worker.time.sleep"):
            stats = syncer.sync_directory(rule_not_exists=True)

        self.assertEqual(stats["skipped_active"], 4, stats)
        self.assertEqual(stats["success"], 0, stats)
        for name in ("movie.mkv.part", "show.mkv", "show.mkv.aria2", "other.!qb"):
            self.assertFalse((target / name).exists(), name)


# ==================== 5. WebDAV Depth 1 ====================

class FakeWebDavClient:
    def __init__(self, dirs=None, list_error=None, big=False):
        self.dirs = dirs or {}
        self.list_error = list_error
        self.big = big
        self.list_calls = []
        self.info_calls = []
        self.uploads = []

    def list_dir_entries(self, path="/", max_bytes=8 * 1024 * 1024):
        self.list_calls.append(path)
        if self.list_error is not None:
            raise self.list_error
        if self.big:
            return None
        return self.dirs.get(path, {})

    def info(self, path):
        self.info_calls.append(path)
        name = posixpath.basename(path)
        for entries in self.dirs.values():
            if name in entries:
                entry = entries[name]
                return {
                    "is_dir": entry.get("is_dir", False),
                    "size": entry.get("size"),
                    "modified": entry.get("modified"),
                }
        return None

    def upload_file(self, local_file, remote_path):
        self.uploads.append(remote_path)


class WebDavDepthOneTests(TempDirTestCase):
    def _make_source(self, count=5):
        source = self.temp_dir / "source"
        source.mkdir(exist_ok=True)
        for index in range(count):
            (source / f"f{index}.txt").write_text("abc", encoding="utf-8")
        return source

    def _remote_dirs(self, source):
        return {
            "/Movies": {
                path.name: {"size": path.stat().st_size, "modified": None}
                for path in source.glob("*.txt")
            }
        }

    def test_same_directory_uses_single_propfind_depth_one(self):
        source = self._make_source(5)
        client = FakeWebDavClient(dirs=self._remote_dirs(source))
        syncer = WebDavSyncer(str(source), "/Movies", client)
        syncer.STABILITY_CHECK_DELAY = 0

        stats = syncer.sync_directory()

        self.assertEqual(stats["total"], 5, stats)
        self.assertEqual(stats["skipped_unchanged"], 5, stats)
        self.assertEqual(client.list_calls, ["/Movies"])
        self.assertEqual(client.info_calls, [])
        self.assertEqual(client.uploads, [])

    def test_remote_listing_error_marks_files_failed(self):
        source = self._make_source(5)
        client = FakeWebDavClient(list_error=requests.HTTPError("403 Forbidden"))
        syncer = WebDavSyncer(str(source), "/Movies", client)
        syncer.STABILITY_CHECK_DELAY = 0

        stats = syncer.sync_directory()

        self.assertEqual(stats["failed"], 5, stats)
        self.assertEqual(stats["success"], 0, stats)
        self.assertEqual(client.uploads, [])
        self.assertEqual(len(client.list_calls), 1)

    def test_oversized_listing_falls_back_to_info(self):
        source = self._make_source(5)
        client = FakeWebDavClient(dirs=self._remote_dirs(source), big=True)
        syncer = WebDavSyncer(str(source), "/Movies", client)
        syncer.STABILITY_CHECK_DELAY = 0

        stats = syncer.sync_directory()

        self.assertEqual(stats["skipped_unchanged"], 5, stats)
        self.assertEqual(len(client.list_calls), 1)
        self.assertEqual(len(client.info_calls), 5)
        self.assertEqual(client.uploads, [])


# ==================== 6. ExecutionPool 并发规则 ====================

class ExecutionPoolTests(TempDirTestCase):
    def test_paths_overlap_local_and_remote(self):
        base = Path(self.temp_dir).resolve()
        a = base / "data" / "out"
        b = base / "data" / "out" / "sub"
        c = base / "data" / "other"

        self.assertTrue(paths_overlap(str(a), str(b)))
        self.assertTrue(paths_overlap(str(b), str(a)))
        self.assertFalse(paths_overlap(str(a), str(c)))
        self.assertFalse(paths_overlap("", str(a)))

        self.assertTrue(paths_overlap("/Movies", "/Movies/sub", is_remote=True))
        self.assertFalse(paths_overlap("/Movies", "/Music", is_remote=True))
        self.assertTrue(paths_overlap("/", "/Music", is_remote=True))

    def test_pool_isolation_conflict_and_busy_rules(self):
        pool = ExecutionPool(max_workers=2)
        base = Path(self.temp_dir).resolve()

        self.assertEqual(pool.try_acquire("a", "disk1", [str(base / "a")]), (True, "OK"))
        self.assertEqual(
            pool.try_acquire("b", "disk1", [str(base / "b")]),
            (False, "STORAGE_BUSY"),
        )
        self.assertEqual(
            pool.try_acquire("b", "disk2", [str(base / "a" / "child")]),
            (False, "PATH_CONFLICT"),
        )
        self.assertEqual(
            pool.try_acquire("c", "disk2", [str(base / "c")],
                             read_paths=[str(base / "shared")]),
            (True, "OK"),
        )
        pool.release("a")
        self.assertEqual(
            pool.try_acquire("x", "disk4", [str(base / "shared")]),
            (False, "PATH_CONFLICT"),
        )
        self.assertEqual(pool.try_acquire("d", "disk3", [str(base / "d")]), (True, "OK"))
        self.assertEqual(
            pool.try_acquire("e", "disk5", [str(base / "e")]),
            (False, "POOL_BUSY"),
        )

        pool.isolate_storage("disk1", "worker stuck")
        self.assertEqual(
            pool.try_acquire("f", "disk1", [str(base / "f")]),
            (False, "STORAGE_ISOLATED"),
        )
        snapshot = pool.get_snapshot()
        self.assertEqual(snapshot["max_workers"], 2)
        self.assertEqual(snapshot["active_count"], 2)
        self.assertIn("disk1", snapshot["isolated_storages"])
        self.assertEqual(pool.stuck_process_count(), 0)

    def test_pick_next_index_rotates_storage(self):
        pool = ExecutionPool(max_workers=2)
        self.assertIsNone(pool.pick_next_index([]))
        candidates = [{"storage_id": "d1"}, {"storage_id": "d2"}]
        self.assertEqual(pool.pick_next_index(candidates), 0)

        base = Path(self.temp_dir).resolve()
        self.assertEqual(pool.try_acquire("a", "d1", [str(base / "p1")]), (True, "OK"))
        self.assertEqual(pool.pick_next_index(candidates), 1)

    def test_stuck_process_cap(self):
        pool = ExecutionPool(max_workers=2, max_stuck_processes=2)
        self.assertTrue(pool.can_spawn_process())
        pool.record_stuck_process("d1", 100, "timeout")
        pool.record_stuck_process("d2", 200, "timeout")
        self.assertEqual(pool.stuck_process_count(), 2)
        self.assertFalse(pool.can_spawn_process())


# ==================== 7. 跨存储隔离端到端 ====================

class CrossStorageIsolationTests(TempDirTestCase):
    def setUp(self):
        super().setUp()
        import main as main_module

        self.config_dir = self.temp_dir / "config"
        self.config_dir.mkdir(parents=True)
        (self.config_dir / "system.json").write_text(json.dumps({
            "sync_retry_count": 0,
            "max_concurrent_storages": 2,
            "isolate_worker_process": True,
            "worker_heartbeat_timeout": 1.5,
        }), encoding="utf-8")

        self.app = main_module.create_app(
            config_dir=str(self.config_dir),
            log_dir=str(self.temp_dir / "logs"),
            start_scheduler=True,
            enable_scheduler_lock=False,
        )
        self.store = self.app.extensions["cloudgather"]
        self.scheduler = self.store["scheduler"]
        self.client = self.app.test_client()

    def tearDown(self):
        try:
            self.store["cleanup"]()
        finally:
            super().tearDown()

    def _make_task(self, name, storage_id, files):
        source = self.temp_dir / f"src_{name}"
        target = self.temp_dir / f"dst_{name}"
        source.mkdir()
        target.mkdir()
        for filename, content in files.items():
            (source / filename).write_text(content, encoding="utf-8")
        return SyncTask(
            name=name,
            source_path=str(source),
            target_path=str(target),
            interval=3600,
            rule_not_exists=True,
            storage_id=storage_id,
        )

    def test_stuck_storage_does_not_block_other_storage(self):
        task_a = self._make_task("a", "disk_a", {"a.txt": "a"})
        task_b = self._make_task("b", "disk_b", {"b1.txt": "b1", "b2.txt": "b2"})
        for task in (task_a, task_b):
            self.scheduler.tasks[task.id] = task
        self.scheduler.save_tasks()

        ok_a, code_a, run_a = self.scheduler.enqueue_run(
            task_a.id, "sync", trigger_source="manual",
            options={"debug_hang_seconds": 20, "stability_check_delay": 0},
        )
        self.assertTrue(ok_a, code_a)
        ok_b, code_b, run_b = self.scheduler.enqueue_run(
            task_b.id, "sync", trigger_source="manual",
            options={"stability_check_delay": 0},
        )
        self.assertTrue(ok_b, code_b)

        started = time.monotonic()
        finished_b = wait_for(
            lambda: (self.scheduler.db.get_run(run_b["run_id"]) or {}).get("state")
            == RunState.SUCCEEDED.value,
            timeout=10.0,
        )
        elapsed_b = time.monotonic() - started
        self.assertTrue(finished_b, self.scheduler.db.get_run(run_b["run_id"]))
        self.assertLess(elapsed_b, 10.0, "B 盘应在 10 秒内完成")
        self.assertEqual(
            (Path(task_b.target_path) / "b1.txt").read_text(encoding="utf-8"), "b1"
        )
        self.assertEqual(
            (Path(task_b.target_path) / "b2.txt").read_text(encoding="utf-8"), "b2"
        )

        finished_a = wait_for(
            lambda: (self.scheduler.db.get_run(run_a["run_id"]) or {}).get("state")
            == RunState.NEEDS_RECONCILE.value,
            timeout=10.0,
        )
        self.assertTrue(finished_a, self.scheduler.db.get_run(run_a["run_id"]))
        run_a_meta = self.scheduler.db.get_run(run_a["run_id"])
        self.assertEqual(run_a_meta["error_code"], "WORKER_STUCK")
        self.assertEqual(run_a_meta["error_operation"], "subprocess")

        status = self.client.get("/api/status")
        self.assertEqual(status.status_code, 200)
        payload = status.get_json()
        self.assertIn("execution_pool", payload)
        self.assertIn("disk_a", payload["execution_pool"]["isolated_storages"])
        self.assertGreaterEqual(payload["execution_pool"]["stuck_process_count"], 1)

        # 被隔离的存储不再接受新的排队任务
        task_c = self._make_task("c", "disk_a", {"c.txt": "c"})
        self.scheduler.tasks[task_c.id] = task_c
        ok_c, code_c, run_c = self.scheduler.enqueue_run(
            task_c.id, "sync", trigger_source="manual",
        )
        self.assertTrue(ok_c, code_c)
        self.assertTrue(wait_for(
            lambda: task_c.status == TaskStatus.ERROR,
            timeout=5.0,
        ), task_c.status)
        self.assertIn("STORAGE_ISOLATED", task_c.last_error or "")
        self.assertEqual(
            (self.scheduler.db.get_run(run_c["run_id"]) or {}).get("state"),
            RunState.FAILED.value,
        )


if __name__ == "__main__":
    unittest.main(verbosity=2)
