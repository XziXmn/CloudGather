"""v1.0.0-rc1 故障注入矩阵。

覆盖 docs/roadmap.md 第 5 节的 10 个注入时点，全部在隔离临时目录内执行：
1. 到期删除前断挂：冻结清理并阻止写入；
2. 挂回另一账号：身份不匹配告警并拒绝继续写；
3. 已替换目标但写库前断电：重启核对为 NEEDS_RECONCILE；
4. 延迟期内换入同名文件：旧删除授权失效；
5. 同秒 Cron/人工/Bot 并发：最多一个活动写入者；
6. A 盘 I/O 挂死：控制端与 B 盘仍可用；
7. WebDAV MOVE 已成功但连接中断：核对正式对象，不盲目重传；
8. OpenList 中间页失败：标记部分失败且保护计数不变；
9. Bot 排队后被撤权/开启清源：执行前拒绝并保留审计；
10. SQLite 只读或事务失败：明确报错并停止高风险操作。
"""

import os
import shutil
import socket
import sqlite3
import sys
import tempfile
import threading
import time
import unittest
import uuid
from datetime import datetime, timedelta
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from unittest import mock
from urllib.parse import unquote, urlsplit

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from api.bot import bot_start_run
from core.bot_auth import READ_SCOPES
from core.config_store import atomic_write_json
from core.database import BufferedDbWriter, Database
from core.delete_verifier import (
    INVALIDATE,
    KEEP,
    compute_target_identity,
    execute_verified_deletions,
    sha256_file,
    verify_record,
)
from core.models import RunState, SyncTask, TaskStatus
from core.openlist_client import OpenListClient
from core.storage_health import ErrorCode, StorageHealthManager
from core.strm_protection import StrmProtectionManager
from core.webdav_client import WebDavClient, WebDavUncertainCommitError
from core.worker import FILE_RESULT_STATUS, FileSyncer, WebDavSyncer
from main import create_app


def write_bytes(path: Path, data: bytes) -> Path:
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(data)
    return path


def escape_mountinfo_path(path) -> str:
    """按 mountinfo 规则转义反斜杠、空格、制表与换行。"""
    text = str(path)
    return (
        text.replace("\\", "\\134")
        .replace(" ", "\\040")
        .replace("\t", "\\011")
        .replace("\n", "\\012")
    )


def tree_snapshot(root: Path) -> dict:
    """目录树的相对路径 -> (大小, 内容哈希)，用于断言“零新增/零改写”。"""
    snapshot = {}
    root = Path(root)
    if not root.exists():
        return snapshot
    for dirpath, _dirnames, filenames in os.walk(root):
        for name in filenames:
            path = Path(dirpath) / name
            try:
                snapshot[str(path.relative_to(root))] = (
                    path.stat().st_size,
                    sha256_file(path),
                )
            except OSError:
                snapshot[str(path.relative_to(root))] = (-1, "")
    return snapshot


class FaultMatrixBase(unittest.TestCase):
    """每个用例独立配置目录、独立数据库与独立应用实例。"""

    def setUp(self):
        self.temp_dir = Path(tempfile.mkdtemp(prefix="cg_fault_"))
        self.config_dir = self.temp_dir / "config"
        self.config_dir.mkdir(parents=True, exist_ok=True)
        self.app = None
        self.store = None
        self.scheduler = None
        self.db = None
        self.client = None
        self._release_events = []

    def tearDown(self):
        for event in self._release_events:
            try:
                event.set()
            except Exception:
                pass
        try:
            if self.store is not None:
                self.store["cleanup"]()
        finally:
            shutil.rmtree(self.temp_dir, ignore_errors=True)

    def build_app(self, start_scheduler: bool = False):
        self.app = create_app(
            config_dir=str(self.config_dir),
            log_dir=str(self.temp_dir / "logs"),
            start_scheduler=start_scheduler,
            enable_scheduler_lock=False,
        )
        self.store = self.app.extensions["cloudgather"]
        self.scheduler = self.store["scheduler"]
        self.db = self.scheduler.db
        self.client = self.app.test_client()
        return self.scheduler

    def make_task(self, name: str, source: Path, target: Path, **kwargs) -> SyncTask:
        task = SyncTask(
            name=name,
            source_path=str(source),
            target_path=str(target),
            task_id=f"task_{uuid.uuid4().hex[:10]}",
            interval=86400,
            **kwargs,
        )
        self.scheduler.tasks[task.id] = task
        return task

    def add_delete_record(self, task: SyncTask, source_path: Path, target_path: Path,
                          *, delete_at: str = None, target_identity: str = None,
                          state: str = "PENDING_VERIFIED", source_hash: str = None,
                          source_size: int = None, source_mtime_ns: int = None) -> int:
        stat = source_path.stat()
        evidence = source_hash or sha256_file(source_path)
        identity = (
            target_identity
            if target_identity is not None
            else compute_target_identity(Path(task.target_path), task)
        )
        return self.db.add_delete_record_v2(
            task.id,
            None,
            str(source_path),
            source_size if source_size is not None else stat.st_size,
            source_mtime_ns if source_mtime_ns is not None else stat.st_mtime_ns,
            int(getattr(stat, "st_ino", 0) or 0),
            evidence,
            str(target_path),
            identity,
            evidence,
            delete_at or (datetime.now() - timedelta(minutes=5)).isoformat(),
            delete_parent=False,
            time_base="SYNC_COMPLETE",
            state=state,
        )

    def write_system_config(self, **values):
        atomic_write_json(self.config_dir / "system.json", dict(values))


class FaultMatrixTests(FaultMatrixBase):

    # ------------------------------------------------------------------ 1
    def test_01_unmounted_before_due_delete_freezes_cleanup_and_blocks_write(self):
        """到期删除前断挂：裸目录仍可写，但清理必须冻结且不得写入。"""
        self.build_app()
        source_dir = self.temp_dir / "source_01"
        target_dir = self.temp_dir / "target_01"
        source_file = write_bytes(source_dir / "movie.mkv", b"movie-bytes-01")
        target_file = write_bytes(target_dir / "movie.mkv", b"movie-bytes-01")

        task = self.make_task(
            "断挂冻结清理",
            source_dir,
            target_dir,
            delete_source=True,
            require_mount_check=True,
            mount_check_target="TARGET",
            rule_not_exists=True,
        )

        # 注入“仅根文件系统”的 mountinfo：目标路径回落到 /，判定挂载点未挂载
        manager = StorageHealthManager(
            mountinfo_reader=lambda: "1 0 0:1 / / rw - ext4 /dev/root rw\n"
        )
        self.scheduler.storage_health = manager

        probe = manager.probe_task(task)
        self.assertEqual(probe.code, ErrorCode.MOUNT_DISCONNECTED)
        self.assertTrue(probe.recoverable)

        self.add_delete_record(task, source_file, target_file)

        before_target = tree_snapshot(target_dir)
        before_source = tree_snapshot(source_dir)

        stats = execute_verified_deletions(
            self.db,
            task,
            {task.id: task},
            storage_health=manager,
        )
        self.assertGreaterEqual(stats["kept"], 1)
        self.assertEqual(stats["files_deleted"], 0)
        self.assertTrue(source_file.exists())

        self.scheduler._execute_sync_task(task)

        self.assertEqual(task.status, TaskStatus.WAITING_RECOVERY)
        self.assertEqual(tree_snapshot(target_dir), before_target)
        self.assertEqual(tree_snapshot(source_dir), before_source)

    # ------------------------------------------------------------------ 2
    def test_02_remount_different_account_identity_mismatch_blocks(self):
        """挂回另一账号：挂载身份不匹配，拒绝写入并保留源文件。"""
        self.build_app()
        source_dir = self.temp_dir / "source_02"
        target_dir = self.temp_dir / "target_02"
        source_file = write_bytes(source_dir / "episode.mkv", b"episode-bytes-02")
        target_file = write_bytes(target_dir / "episode.mkv", b"episode-bytes-02")

        task = self.make_task(
            "身份不匹配",
            source_dir,
            target_dir,
            delete_source=True,
            require_mount_check=True,
            mount_check_target="TARGET",
            expected_mount_source="nas-a",
            rule_not_exists=True,
        )

        escaped = escape_mountinfo_path(target_dir)
        mountinfo = f"2 1 0:2 / {escaped} rw - fuse.cd2 nas-b rw\n"
        manager = StorageHealthManager(mountinfo_reader=lambda: mountinfo)
        self.scheduler.storage_health = manager

        probe = manager.probe_task(task)
        self.assertEqual(probe.code, ErrorCode.MOUNT_IDENTITY_MISMATCH)

        # 记录保存的是挂载 nas-a 时的目标身份；挂回 nas-b 后必须拒绝删除
        good_identity = compute_target_identity(target_dir, task)
        self.assertIn("src=nas-a", good_identity)
        record_id = self.add_delete_record(
            task, source_file, target_file, target_identity=good_identity
        )

        task.expected_mount_source = "nas-b"
        result = verify_record(
            self.db.get_delete_record_v2(record_id),
            task,
            {task.id: task},
        )
        self.assertEqual(result["decision"], KEEP)
        self.assertEqual(result["code"], "MOUNT_IDENTITY_CHANGED")
        self.assertTrue(source_file.exists())

        # 恢复为原预期来源，模拟“实际挂回另一账号而任务仍要求 nas-a”
        task.expected_mount_source = "nas-a"
        before_target = tree_snapshot(target_dir)
        self.scheduler._execute_sync_task(task)
        self.assertEqual(task.status, TaskStatus.WAITING_RECOVERY)
        self.assertEqual(tree_snapshot(target_dir), before_target)
        self.assertTrue(source_file.exists())

    # ------------------------------------------------------------------ 3
    def test_03_crash_after_target_replace_before_db_commit_reconciles(self):
        """已替换目标但写库前断电：重启核对为先补记录，禁止自动清源。"""
        self.build_app()
        source_dir = self.temp_dir / "source_03"
        target_dir = self.temp_dir / "target_03"
        source_file = write_bytes(source_dir / "video.mkv", b"source-03-bytes")
        target_file = write_bytes(target_dir / "video.mkv", b"target-03-bytes")

        task = self.make_task("写库前断电", source_dir, target_dir, rule_not_exists=True)

        run_id = "run_reconcile_03"
        ok, code, _run = self.db.enqueue_run_atomic(
            run_id=run_id,
            task_id=task.id,
            task_type="sync",
            trigger_source="manual",
        )
        self.assertTrue(ok, code)
        self.db.update_run_state(run_id, RunState.RUNNING)
        self.db.record_operation_intent(
            op_id="op_03",
            run_id=run_id,
            task_id=task.id,
            source_path=str(source_file),
            target_path=str(target_file),
            temp_path=str(target_dir / ".video.mkv.tmp"),
            expected_size=target_file.stat().st_size,
            status="WRITING",
        )

        result = self.db.reconcile_on_startup()
        self.assertGreaterEqual(result["needs_reconcile"], 1)

        run = self.db.get_run(run_id)
        self.assertEqual(run["state"], "NEEDS_RECONCILE")
        self.assertEqual(run["error_code"], "UNFINISHED_OPERATION")
        self.assertFalse(run["retryable"])

        intents = self.db.list_pending_intents(run_id=run_id)
        self.assertEqual(len(intents), 1)
        self.assertEqual(intents[0]["status"], "NEEDS_RECONCILE")

        # 证据完整但本轮“不确定提交”时，到期清理仍必须冻结
        self.write_system_config(enable_verified_delete=True)
        source_dir2 = self.temp_dir / "source_03b"
        target_dir2 = self.temp_dir / "target_03b"
        source2 = write_bytes(source_dir2 / "keep.mkv", b"keep-03-bytes")
        target2 = write_bytes(target_dir2 / "keep.mkv", b"keep-03-bytes")
        task2 = self.make_task(
            "不确定提交冻结清理", source_dir2, target_dir2, delete_source=True
        )
        self.add_delete_record(task2, source2, target2)

        fake_stats = {
            "total": 0,
            "success": 0,
            "skipped": 0,
            "failed": 0,
            "needs_reconcile": True,
        }
        with mock.patch.object(FileSyncer, "sync_directory", return_value=fake_stats):
            self.scheduler._execute_sync_task(task2)

        self.assertTrue(source2.exists())
        self.assertEqual((target_dir2 / "keep.mkv").read_bytes(), target2.read_bytes())

    # ------------------------------------------------------------------ 4
    def test_04_source_replaced_during_delay_invalidates_delete(self):
        """延迟期内换入同名新文件：旧删除授权必须失效。"""
        self.build_app()
        source_dir = self.temp_dir / "source_04"
        target_dir = self.temp_dir / "target_04"
        source_file = write_bytes(source_dir / "replace.mkv", b"original-content-04")
        target_file = write_bytes(target_dir / "replace.mkv", b"original-content-04")

        task = self.make_task("延迟期替换", source_dir, target_dir, delete_source=True)
        record_id = self.add_delete_record(task, source_file, target_file)

        write_bytes(source_file, b"user-replaced-brand-new-content-04")

        record = self.db.get_delete_record_v2(record_id)
        result = verify_record(record, task, {task.id: task})
        self.assertEqual(result["decision"], INVALIDATE)
        self.assertIn(result["code"], ("SOURCE_MODIFIED", "SOURCE_HASH_MISMATCH"))

        stats = execute_verified_deletions(self.db, task, {task.id: task})
        self.assertGreaterEqual(stats["invalidated"], 1)
        self.assertEqual(stats["files_deleted"], 0)
        self.assertTrue(source_file.exists())
        self.assertEqual(
            source_file.read_bytes(), b"user-replaced-brand-new-content-04"
        )
        self.assertEqual(
            self.db.get_delete_record_v2(record_id)["state"], "INVALIDATED"
        )

    # ------------------------------------------------------------------ 5
    def test_05_concurrent_cron_manual_bot_single_active_writer(self):
        """同秒 Cron/人工/Bot 并发：最多一个活动写入者，覆写选项不得串轮次。"""
        self.build_app(start_scheduler=True)
        self.scheduler._worker_executor = None

        source_dir = self.temp_dir / "source_05"
        target_dir = self.temp_dir / "target_05"
        write_bytes(source_dir / "movie.mkv", b"movie-05")

        task = self.make_task("并发单写者", source_dir, target_dir, rule_not_exists=True)

        barrier = threading.Barrier(4)
        results = []
        results_lock = threading.Lock()

        def enqueue(kind: str):
            barrier.wait()
            if kind == "cron":
                outcome = self.scheduler.enqueue_run(
                    task.id, "sync", trigger_source="schedule"
                )
            elif kind == "manual":
                outcome = self.scheduler.enqueue_run(
                    task.id, "sync", trigger_source="manual"
                )
            elif kind == "bot":
                outcome = self.scheduler.enqueue_run(
                    task.id,
                    "sync",
                    trigger_source="bot",
                    idempotency_key="concurrent-05",
                    principal="bot_concurrent",
                    request_hash="hash-05",
                )
            else:
                outcome = self.scheduler.enqueue_run(
                    task.id,
                    "sync",
                    trigger_source="manual",
                    options={"overwrite_existing": True},
                )
            with results_lock:
                results.append((kind, outcome))

        threads = [
            threading.Thread(target=enqueue, args=(kind,), daemon=True)
            for kind in ("cron", "manual", "bot", "overwrite")
        ]
        for thread in threads:
            thread.start()
        for thread in threads:
            thread.join(timeout=10)

        self.assertEqual(len(results), 4)
        accepted = [
            (kind, outcome) for kind, outcome in results if outcome[0]
        ]
        self.assertEqual(len(accepted), 1, results)
        winner_kind, (ok, code, run) = accepted[0]
        self.assertTrue(ok)
        self.assertEqual(code, "CREATED")
        self.assertIsInstance(run, dict)

        for kind, outcome in results:
            if kind == winner_kind:
                continue
            self.assertFalse(outcome[0], results)
            self.assertEqual(outcome[1], "ALREADY_ACTIVE", results)

        options = (run or {}).get("options") or {}
        if winner_kind == "overwrite":
            self.assertTrue(options.get("overwrite_existing"))
        else:
            self.assertFalse(options.get("overwrite_existing"), options)

        # 幂等重放：同键同请求返回原 run，绝不重复投递
        source_dir_idem = self.temp_dir / "source_05_idem"
        target_dir_idem = self.temp_dir / "target_05_idem"
        write_bytes(source_dir_idem / "a.mkv", b"idem-05")
        idem_task = self.make_task(
            "幂等重放", source_dir_idem, target_dir_idem, rule_not_exists=True
        )

        first = self.scheduler.enqueue_run(
            idem_task.id,
            "sync",
            trigger_source="bot",
            idempotency_key="replay-key-05",
            principal="bot_replay",
            request_hash="same-request",
        )
        second = self.scheduler.enqueue_run(
            idem_task.id,
            "sync",
            trigger_source="bot",
            idempotency_key="replay-key-05",
            principal="bot_replay",
            request_hash="same-request",
        )
        self.assertTrue(first[0], first)
        self.assertEqual(first[1], "CREATED")
        self.assertTrue(second[0], second)
        self.assertEqual(second[1], "IDEMPOTENT_REPLAY")
        self.assertEqual(first[2]["run_id"], second[2]["run_id"])

    # ------------------------------------------------------------------ 6
    def test_06_storage_a_hangs_storage_b_and_api_stay_responsive(self):
        """A 盘 I/O 挂死：控制端仍响应，B 盘任务独立完成。"""
        self.build_app(start_scheduler=True)

        source_a = self.temp_dir / "source_06_a"
        target_a = self.temp_dir / "target_06_a"
        source_b = self.temp_dir / "source_06_b"
        target_b = self.temp_dir / "target_06_b"
        write_bytes(source_a / "a.mkv", b"disk-a")
        source_b_file = write_bytes(source_b / "b.mkv", b"disk-b")
        target_a.mkdir(parents=True, exist_ok=True)
        target_b.mkdir(parents=True, exist_ok=True)

        task_a = self.make_task(
            "A 盘挂死", source_a, target_a,
            rule_not_exists=True, storage_id="disk_a_06",
        )
        task_b = self.make_task(
            "B 盘就绪", source_b, target_b,
            rule_not_exists=True, storage_id="disk_b_06",
        )

        a_started = threading.Event()
        release_a = threading.Event()
        self._release_events.append(release_a)

        def fake_subprocess(task, run_overwrite, options, system_config, run_id):
            if task.id == task_a.id:
                a_started.set()
                release_a.wait(timeout=20)
                return {"total": 1, "success": 0, "skipped": 1, "failed": 0}
            target_file = Path(task.target_path) / source_b_file.name
            write_bytes(target_file, source_b_file.read_bytes())
            return {"total": 1, "success": 1, "skipped": 0, "failed": 0}

        self.scheduler._run_sync_in_subprocess_for_task = fake_subprocess

        ok_a, code_a, run_a = self.scheduler.enqueue_run(
            task_a.id, "sync", trigger_source="manual",
            options={"isolate_worker_process": True},
        )
        self.assertTrue(ok_a, code_a)
        self.assertTrue(a_started.wait(10), "A 任务未进入阻塞状态")

        ok_b, code_b, run_b = self.scheduler.enqueue_run(
            task_b.id, "sync", trigger_source="manual",
            options={"isolate_worker_process": True},
        )
        self.assertTrue(ok_b, code_b)

        started = time.monotonic()
        response = self.client.get("/api/status")
        elapsed = time.monotonic() - started
        self.assertEqual(response.status_code, 200)
        self.assertLess(elapsed, 1.5, f"/api/status 耗时 {elapsed:.2f}s")

        deadline = time.monotonic() + 10
        state_b = None
        while time.monotonic() < deadline:
            runs = self.db.list_runs(task_id=task_b.id, limit=5)
            if runs:
                state_b = runs[0]["state"]
                if state_b in ("SUCCEEDED", "FAILED", "PARTIAL_FAILED", "NEEDS_RECONCILE"):
                    break
            time.sleep(0.1)

        self.assertEqual(state_b, "SUCCEEDED")
        self.assertTrue((target_b / "b.mkv").exists())

        release_a.set()
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline and task_a.status == TaskStatus.RUNNING:
            time.sleep(0.05)

    # ------------------------------------------------------------------ 7
    def test_07_webdav_move_connection_lost_reconciles_or_marks_uncertain(self):
        """WebDAV MOVE 已成功但响应丢失：核对正式对象，不盲目重传。"""
        self.build_app()

        class FaultyWebDavHandler(BaseHTTPRequestHandler):
            root_dir: Path = Path()

            def log_message(self, format, *args):
                return

            def do_PROPFIND(self):
                path = self._local_path()
                if not path.exists():
                    self.send_error(404)
                    return
                depth = self.headers.get("Depth", "0")
                items = [path]
                if depth == "1" and path.is_dir():
                    items.extend(sorted(path.iterdir(), key=lambda item: item.name.lower()))
                body = self._multistatus(items).encode("utf-8")
                self.send_response(207)
                self.send_header("Content-Type", "application/xml; charset=utf-8")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def do_MKCOL(self):
                path = self._local_path()
                if path.exists():
                    self.send_response(405)
                    self.end_headers()
                    return
                path.mkdir(parents=True, exist_ok=True)
                self.send_response(201)
                self.end_headers()

            def do_PUT(self):
                path = self._local_path()
                path.parent.mkdir(parents=True, exist_ok=True)
                length = int(self.headers.get("Content-Length", "0"))
                path.write_bytes(self.rfile.read(length))
                self.send_response(201)
                self.end_headers()

            def do_MOVE(self):
                source = self._local_path()
                destination_header = self.headers.get("Destination")
                if not destination_header:
                    self.send_error(400)
                    return
                destination = self._local_path(destination_header)
                destination.parent.mkdir(parents=True, exist_ok=True)
                if destination.exists():
                    destination.unlink()
                shutil.move(str(source), str(destination))
                # 服务端已经落盘，但客户端连接在收到响应前被切断
                try:
                    self.wfile.flush()
                except Exception:
                    pass
                try:
                    self.connection.shutdown(socket.SHUT_RDWR)
                except OSError:
                    pass
                try:
                    self.connection.close()
                except OSError:
                    pass
                self.close_connection = True

            def _local_path(self, raw_url=None) -> Path:
                parsed_path = urlsplit(raw_url or self.path).path
                rel_path = unquote(parsed_path).lstrip("/")
                return (self.root_dir / rel_path).resolve()

            def _multistatus(self, items):
                responses = []
                for item in items:
                    href = "/" + item.relative_to(self.root_dir).as_posix()
                    if item.is_dir() and not href.endswith("/"):
                        href += "/"
                    collection = "<d:collection/>" if item.is_dir() else ""
                    size = (
                        ""
                        if item.is_dir()
                        else f"<d:getcontentlength>{item.stat().st_size}</d:getcontentlength>"
                    )
                    responses.append(
                        f"""
<d:response>
  <d:href>{href}</d:href>
  <d:propstat>
    <d:prop>
      <d:resourcetype>{collection}</d:resourcetype>
      {size}
      <d:getlastmodified>Fri, 01 Jan 2021 00:00:00 GMT</d:getlastmodified>
    </d:prop>
  </d:propstat>
</d:response>"""
                    )
                return (
                    '<?xml version="1.0" encoding="utf-8"?>'
                    '<d:multistatus xmlns:d="DAV:">'
                    + "".join(responses)
                    + "</d:multistatus>"
                )

        dav_root = self.temp_dir / "dav_07"
        dav_root.mkdir(parents=True, exist_ok=True)
        source_a = self.temp_dir / "source_07a"
        source_b = self.temp_dir / "source_07b"
        source_a_file = write_bytes(source_a / "a.bin", b"reconcile-content-07")
        source_b_file = write_bytes(source_b / "b.bin", b"new-content-07b")

        FaultyWebDavHandler.root_dir = dav_root
        server = ThreadingHTTPServer(("127.0.0.1", 0), FaultyWebDavHandler)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()

        try:
            url = f"http://127.0.0.1:{server.server_port}"
            client = WebDavClient(url, root_path="/")

            # 7a：目标不存在，MOVE 已落盘但响应丢失 -> reconciled
            result = client.upload_file(
                source_a_file, "/reconcile/a.bin", overwrite=False
            )
            self.assertEqual(result["status"], "reconciled")
            reconciled = dav_root / "reconcile" / "a.bin"
            self.assertTrue(reconciled.exists())
            self.assertEqual(reconciled.read_bytes(), b"reconcile-content-07")

            # 7b：目标已存在且显式允许覆盖 -> 结果不确定，必须人工核对
            old_target = write_bytes(dav_root / "uncertain" / "b.bin", b"old-content-07b")
            with self.assertRaises(WebDavUncertainCommitError):
                client.upload_file(source_b_file, "/uncertain/b.bin", overwrite=True)
            self.assertEqual(old_target.read_bytes(), b"new-content-07b")

            task = self.make_task(
                "WebDAV 不确定提交", source_b, self.temp_dir / "unused_07",
                rule_not_exists=True,
            )
            syncer = WebDavSyncer(
                str(source_b), "/uncertain", client, db=self.db, task_id=task.id
            )
            syncer.STABILITY_CHECK_DELAY = 0
            stats = syncer.sync_directory(
                overwrite_existing=True,
                rule_not_exists=True,
                retry_count=1,
            )
            self.assertEqual(stats["uncertain"], 1, stats)
            self.assertEqual(stats["failed"], 1, stats)
            self.assertTrue(stats["needs_reconcile"], stats)
            self.assertEqual(FILE_RESULT_STATUS["Uncertain"], "FAILED")

            run_id = "run_uncertain_07"
            ok, code, _run = self.db.enqueue_run_atomic(
                run_id=run_id,
                task_id=task.id,
                task_type="sync",
                trigger_source="manual",
            )
            self.assertTrue(ok, code)
            self.db.update_run_state(run_id, RunState.RUNNING)
            self.scheduler._finish_run(run_id, stats)

            run = self.db.get_run(run_id)
            self.assertEqual(run["state"], "NEEDS_RECONCILE")
            self.assertEqual(run["error_code"], "UNCERTAIN_COMMIT")
            self.assertTrue(source_b_file.exists())
        finally:
            server.shutdown()
            server.server_close()

    # ------------------------------------------------------------------ 8
    def test_08_openlist_mid_page_failure_keeps_protection_counters(self):
        """OpenList 中间页失败：标记部分失败，保护计数与状态文件不变。"""
        self.build_app()
        client = OpenListClient("http://example.test")

        def fake_list_dir(path, page=1, per_page=100, refresh=False):
            if path == "/root":
                return (
                    {
                        "content": [
                            {"name": "ok_dir", "is_dir": True},
                            {"name": "bad_dir", "is_dir": True},
                        ],
                        "total": 2,
                    },
                    None,
                )
            if path == "/root/ok_dir":
                return (
                    {
                        "content": [
                            {
                                "name": "video.mkv",
                                "is_dir": False,
                                "size": 123,
                                "modified": "2026-01-01T00:00:00+08:00",
                            }
                        ],
                        "total": 1,
                    },
                    None,
                )
            if path == "/root/bad_dir":
                return None, "page 2 failed"
            return {"content": [], "total": 0}, None

        client.list_dir_strict = fake_list_dir
        files, scan_complete, errors, _dir_entries = client.scan_all_files("/root")
        self.assertFalse(scan_complete)
        self.assertTrue(errors, errors)
        self.assertTrue(any(file.name == "video.mkv" for file in files), files)

        protection_dir = self.temp_dir / "strm_protection_08"
        protection_dir.mkdir(parents=True, exist_ok=True)
        manager = StrmProtectionManager(
            protection_dir,
            threshold=100,
            grace_scans=1,
            state_file="prot.json",
        )
        f1 = protection_dir / "a.strm"
        f2 = protection_dir / "b.strm"
        f3 = protection_dir / "c.strm"
        ready = manager.process({f1, f2}, {f3}, total_existing=10, scan_complete=False)
        self.assertEqual(ready, set())
        self.assertEqual(manager.protected, {})
        self.assertFalse((protection_dir / "prot.json").exists())

    # ------------------------------------------------------------------ 9
    def test_09_bot_revoked_or_delete_source_enabled_after_enqueue(self):
        """Bot 排队后被撤权或任务改为清源：执行前拒绝并保留审计。"""
        self.build_app()
        source_dir = self.temp_dir / "source_09"
        target_dir = self.temp_dir / "target_09"
        write_bytes(source_dir / "movie.mkv", b"bot-09")
        target_dir.mkdir(parents=True, exist_ok=True)

        task = self.make_task(
            "Bot 消费前复核", source_dir, target_dir,
            delete_source=False, rule_not_exists=True,
        )
        bot_auth = self.store["bot_auth"]
        bot_auth.update_settings(enabled=True, write_enabled=True)

        principal, _token = bot_auth.create_principal(
            "fault-bot-09",
            scopes=list(READ_SCOPES) + ["runs:start"],
            allowed_task_ids=[task.id],
        )

        ok, code, _run = self.db.enqueue_run_atomic(
            run_id="run_pre_09a",
            task_id=task.id,
            task_type="sync",
            trigger_source="bot",
            config_revision=task.revision,
            options={"_idempotency_key": "bot-key-09a"},
            requested_by=principal["id"],
        )
        self.assertTrue(ok, code)
        bot_auth.revoke_principal(principal["id"])

        before_target = tree_snapshot(target_dir)
        proceed, effective = self.scheduler._prepare_run(task, "run_pre_09a")
        self.assertFalse(proceed)
        self.assertIsNone(effective)
        run_a = self.db.get_run("run_pre_09a")
        self.assertEqual(run_a["state"], "CANCELLED")
        self.assertEqual(run_a["error_code"], "TOKEN_REVOKED")

        principal2, _token2 = bot_auth.create_principal(
            "fault-bot-09b",
            scopes=list(READ_SCOPES) + ["runs:start"],
            allowed_task_ids=[task.id],
        )
        ok, code, _run = self.db.enqueue_run_atomic(
            run_id="run_pre_09b",
            task_id=task.id,
            task_type="sync",
            trigger_source="bot",
            config_revision=task.revision,
            options={"_idempotency_key": "bot-key-09b"},
            requested_by=principal2["id"],
        )
        self.assertTrue(ok, code)
        task.delete_source = True

        proceed, effective = self.scheduler._prepare_run(task, "run_pre_09b")
        self.assertFalse(proceed)
        self.assertIsNone(effective)
        run_b = self.db.get_run("run_pre_09b")
        self.assertEqual(run_b["state"], "CANCELLED")
        self.assertEqual(run_b["error_code"], "HIGH_RISK_TASK")

        self.assertEqual(tree_snapshot(target_dir), before_target)

        audits = self.db.list_bot_audits(action="start_run_precheck", limit=20)
        result_codes = {audit.get("result_code") for audit in audits}
        self.assertIn("TOKEN_REVOKED", result_codes)
        self.assertIn("HIGH_RISK_TASK", result_codes)

    # ------------------------------------------------------------------ 10
    def test_10_sqlite_readonly_or_failure_stops_high_risk_ops(self):
        """SQLite 只读或事务失败：明确报错，停止删除等高风险操作。"""
        self.build_app()
        source_dir = self.temp_dir / "source_10"
        target_dir = self.temp_dir / "target_10"
        source_file = write_bytes(source_dir / "movie.mkv", b"readonly-10")
        target_file = write_bytes(target_dir / "movie.mkv", b"readonly-10")
        task = self.make_task(
            "只读数据库", source_dir, target_dir,
            delete_source=True, rule_not_exists=True,
        )

        bot_auth = self.store["bot_auth"]
        bot_auth.update_settings(enabled=True, write_enabled=True)
        principal = {
            "id": "bot_readonly_10",
            "name": "readonly-bot",
            "scopes": list(READ_SCOPES) + ["runs:start"],
            "allowed_task_ids": ["*"],
        }

        readonly_error = sqlite3.OperationalError(
            "attempt to write a readonly database"
        )
        self.scheduler.is_running = True
        try:
            with mock.patch.object(
                Database, "get_connection", side_effect=readonly_error
            ):
                ok, code, run = self.db.enqueue_run_atomic(
                    run_id="run_readonly_10",
                    task_id=task.id,
                    task_type="sync",
                    trigger_source="manual",
                )
                self.assertFalse(ok)
                self.assertTrue(str(code).startswith("DB_ERROR:"), code)
                self.assertIsNone(run)

                payload, status, _headers = bot_start_run(
                    self.scheduler,
                    principal,
                    bot_auth,
                    task.id,
                    idempotency_key="readonly-key-10",
                    body={},
                )
                self.assertEqual(status, 503)
                self.assertEqual(payload["error"]["code"], "STORAGE_ERROR")

                writer = BufferedDbWriter(self.db, flush_count=100)
                writer.add_history(task.id, str(source_file), "SUCCESS")
                self.assertFalse(writer.flush())
                self.assertTrue(writer.write_failed)
                self.assertTrue(writer.last_error)
        finally:
            self.scheduler.is_running = False

        # 本次运行的写库失败必须让到期清理保持关闭
        self.write_system_config(enable_verified_delete=True)
        self.add_delete_record(task, source_file, target_file)
        fake_stats = {
            "total": 0,
            "success": 0,
            "skipped": 0,
            "failed": 0,
            "db_write_failed": True,
        }
        with mock.patch.object(FileSyncer, "sync_directory", return_value=fake_stats):
            self.scheduler._execute_sync_task(task)

        self.assertTrue(source_file.exists())
        self.assertEqual(source_file.read_bytes(), b"readonly-10")


if __name__ == "__main__":
    unittest.main(verbosity=2)
