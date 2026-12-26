"""OpenList 直传客户端、同步器与全链路集成测试。"""

import hashlib
import json
import posixpath
import shutil
import sys
import tempfile
import threading
import time
import unittest
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from unittest import mock
from urllib.parse import unquote

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from core.openlist_client import OpenListClient, OpenListUncertainCommitError
from core.worker import OpenListSyncer
from main import create_app


class _FakeOpenListState:
    def __init__(self, root: Path, token: str = "raw-ol-token"):
        self.root = root
        self.token = token
        self.lock = threading.Lock()
        self.received_auth: list[str] = []
        self.put_headers: list[dict] = []
        self.fail_get_message: str | None = None
        self.fail_list_page: int | None = None
        self.drop_next_put_response: bool = False
        self.remove_payloads: list[dict] = []

    def fs_path(self, remote_path: str) -> Path:
        norm = posixpath.normpath("/" + str(remote_path or "/").strip("/"))
        if norm == "/":
            return self.root
        rel = norm.lstrip("/")
        full = (self.root / rel).resolve()
        root_resolved = self.root.resolve()
        if full != root_resolved and root_resolved not in full.parents:
            raise ValueError("path escape")
        return full


def _make_handler(state: _FakeOpenListState):
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, format, *args):
            return

        def _send_json(self, code: int, message: str = "success", data=None, http_status: int = 200):
            body = json.dumps({"code": code, "message": message, "data": data}).encode("utf-8")
            self.send_response(http_status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def _check_auth(self) -> bool:
            auth = self.headers.get("Authorization", "")
            state.received_auth.append(auth)
            if auth != state.token:
                self._send_json(401, "unauthorized")
                return False
            return True

        def do_GET(self):
            if self.path == "/api/me":
                if not self._check_auth():
                    return
                self._send_json(200, data={"username": "admin", "role": 2})
                return
            self._send_json(404, "not found", http_status=404)

        def do_POST(self):
            if not self._check_auth():
                return
            length = int(self.headers.get("Content-Length", "0"))
            payload = json.loads(self.rfile.read(length).decode("utf-8") or "{}") if length else {}

            if self.path == "/api/fs/get":
                if state.fail_get_message:
                    self._send_json(500, state.fail_get_message)
                    return
                remote = payload.get("path", "/")
                target = state.fs_path(remote)
                if not target.exists():
                    self._send_json(500, "failed get obj: object not found")
                    return
                st = target.stat()
                mod = datetime.fromtimestamp(st.st_mtime, tz=timezone.utc).isoformat()
                self._send_json(200, data={
                    "name": target.name or "",
                    "size": 0 if target.is_dir() else st.st_size,
                    "is_dir": target.is_dir(),
                    "modified": mod,
                })
                return

            if self.path == "/api/fs/list":
                page = int(payload.get("page", 1))
                per_page = int(payload.get("per_page", 200))
                if state.fail_list_page is not None and page == state.fail_list_page:
                    self._send_json(500, "upstream timeout")
                    return
                remote = payload.get("path", "/")
                target = state.fs_path(remote)
                if not target.exists() or not target.is_dir():
                    self._send_json(500, "object not found")
                    return
                entries = sorted(target.iterdir(), key=lambda p: p.name)
                start = (page - 1) * per_page
                chunk = entries[start:start + per_page]
                content = []
                for p in chunk:
                    st = p.stat()
                    mod = datetime.fromtimestamp(st.st_mtime, tz=timezone.utc).isoformat()
                    content.append({
                        "name": p.name,
                        "size": 0 if p.is_dir() else st.st_size,
                        "is_dir": p.is_dir(),
                        "modified": mod,
                    })
                self._send_json(200, data={"total": len(entries), "content": content})
                return

            if self.path == "/api/fs/mkdir":
                remote = payload.get("path", "")
                target = state.fs_path(remote)
                if target.exists() and not target.is_dir():
                    self._send_json(500, "target exists and is a file")
                    return
                target.mkdir(parents=True, exist_ok=True)
                self._send_json(200, data=None)
                return

            if self.path == "/api/fs/remove":
                state.remove_payloads.append(payload)
                parent = state.fs_path(payload.get("dir", "/"))
                names = payload.get("names") or []
                for name in names:
                    p = parent / name
                    if p.is_dir():
                        shutil.rmtree(p)
                    elif p.exists():
                        p.unlink()
                self._send_json(200, data=None)
                return

            self._send_json(404, "not found", http_status=404)

        def do_PUT(self):
            if self.path != "/api/fs/put":
                self._send_json(404, "not found", http_status=404)
                return
            if not self._check_auth():
                return
            file_path = unquote(self.headers.get("File-Path", ""))
            length = int(self.headers.get("Content-Length", "0"))
            body = self.rfile.read(length)
            state.put_headers.append({
                "File-Path": file_path,
                "As-Task": self.headers.get("As-Task"),
                "Overwrite": self.headers.get("Overwrite"),
                "Content-Type": self.headers.get("Content-Type"),
            })
            target = state.fs_path(file_path)
            target.parent.mkdir(parents=True, exist_ok=True)
            with state.lock:
                target.write_bytes(body)
                drop = state.drop_next_put_response
                state.drop_next_put_response = False
            if drop:
                self.close_connection = True
                return
            self._send_json(200, data={"task": None})

    return Handler


class OpenListDirectUploadTests(unittest.TestCase):
    def setUp(self):
        self.temp_dir = Path(tempfile.mkdtemp(prefix="cg_ol_sync_"))
        self.ol_root = self.temp_dir / "ol_root"
        self.ol_root.mkdir(parents=True, exist_ok=True)
        self.src_dir = self.temp_dir / "src"
        self.src_dir.mkdir(parents=True, exist_ok=True)

        self.state = _FakeOpenListState(self.ol_root, token="raw-ol-token")
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), _make_handler(self.state))
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()
        self.ol_url = f"http://127.0.0.1:{self.server.server_port}"
        self.client = OpenListClient(url=self.ol_url, token="Bearer raw-ol-token", timeout=5)

    def tearDown(self):
        self.client.close()
        self.server.shutdown()
        self.server.server_close()
        shutil.rmtree(self.temp_dir, ignore_errors=True)

    def test_path_escape_and_info_error_semantics(self):
        with self.assertRaises(ValueError):
            self.client.info("/123/../secret")
        with self.assertRaises(ValueError):
            self.client.ensure_dir("/a/../b")

        self.assertIsNone(self.client.info("/不存在的目录/file.mkv"))

        self.state.fail_get_message = "permission denied"
        try:
            with self.assertRaises(IOError):
                self.client.info("/123网盘/secret")
        finally:
            self.state.fail_get_message = None

        self.state.fail_list_page = 1
        try:
            with self.assertRaises(IOError):
                self.client.list_dir_entries("/")
        finally:
            self.state.fail_list_page = None

        self.assertTrue(all(a == "raw-ol-token" for a in self.state.received_auth))

    def test_ensure_dir_and_upload_overwrite_semantics(self):
        self.client.ensure_dir("/123网盘/中文 电影/2026")
        self.assertTrue((self.ol_root / "123网盘" / "中文 电影" / "2026").is_dir())

        blocker = self.ol_root / "123网盘" / "not_a_dir"
        blocker.write_bytes(b"abc")
        with self.assertRaises(IOError):
            self.client.ensure_dir("/123网盘/not_a_dir/sub")

        local = self.src_dir / "测试视频.mkv"
        local.write_bytes(b"hello openlist v1")
        res = self.client.upload_file(local, "/123网盘/中文 电影/2026/测试视频.mkv", overwrite=False)
        self.assertEqual(res["status"], "uploaded")
        self.assertEqual(res["size"], len(b"hello openlist v1"))
        self.assertEqual(self.state.put_headers[-1]["Content-Type"], "application/octet-stream")
        self.assertEqual(self.state.put_headers[-1]["As-Task"], "false")

        with self.assertRaises(FileExistsError):
            self.client.upload_file(local, "/123网盘/中文 电影/2026/测试视频.mkv", overwrite=False)

        local.write_bytes(b"hello openlist v2 longer!")
        res2 = self.client.upload_file(local, "/123网盘/中文 电影/2026/测试视频.mkv", overwrite=True)
        self.assertEqual(res2["status"], "uploaded")
        self.assertEqual(
            (self.ol_root / "123网盘" / "中文 电影" / "2026" / "测试视频.mkv").read_bytes(),
            b"hello openlist v2 longer!",
        )

        # remove_files 按父目录分组发送 {dir, names}
        ok = self.client.remove_files(["/123网盘/中文 电影/2026/测试视频.mkv", "/123网盘/not_a_dir"])
        self.assertTrue(ok)
        self.assertEqual(len(self.state.remove_payloads), 2)
        self.assertTrue(all("dir" in p and "names" in p for p in self.state.remove_payloads))

    def test_upload_lost_response_reconcile_and_uncertain(self):
        local = self.src_dir / "lost.bin"
        local.write_bytes(b"reconcile-bytes-1234")

        # 新增文件响应丢失但远端已落地 -> reconciled
        self.state.drop_next_put_response = True
        res = self.client.upload_file(local, "/123网盘/lost.bin", overwrite=False)
        self.assertEqual(res["status"], "reconciled")

        # 覆盖文件响应丢失 -> OpenListUncertainCommitError
        local.write_bytes(b"overwrite-bytes-567890")
        self.state.drop_next_put_response = True
        with self.assertRaises(OpenListUncertainCommitError):
            self.client.upload_file(local, "/123网盘/lost.bin", overwrite=True)

    def test_end_to_end_api_scheduler_and_sync(self):
        app = create_app(
            config_dir=str(self.temp_dir / "config"),
            log_dir=str(self.temp_dir / "logs"),
            start_scheduler=True,
            enable_scheduler_lock=False,
        )
        client = app.test_client()
        try:
            # 1) 保存 OpenList 配置
            save_resp = client.post(
                "/api/settings/openlist",
                json={"url": self.ol_url, "token": "raw-ol-token"},
            )
            self.assertEqual(save_resp.status_code, 200)

            # 2) 非 COPY 模式与 .. 路径均应返回 400
            bad_copy = client.post("/api/tasks", json={
                "name": "bad-copy",
                "source_path": str(self.src_dir),
                "target_path": "/123网盘/backup",
                "target_type": "OPENLIST",
                "copy_mode": "HARDLINK",
                "schedule_type": "INTERVAL",
                "interval": 3600,
            })
            self.assertEqual(bad_copy.status_code, 400)

            bad_path = client.post("/api/tasks", json={
                "name": "bad-path",
                "source_path": str(self.src_dir),
                "target_path": "/123网盘/../escape",
                "target_type": "OPENLIST",
                "schedule_type": "INTERVAL",
                "interval": 3600,
            })
            self.assertEqual(bad_path.status_code, 400)

            # 3) 准备源文件（含中文与嵌套子目录）
            f1 = self.src_dir / "电影" / "沙丘2 (2024).mkv"
            f2 = self.src_dir / "说明.txt"
            f1.parent.mkdir(parents=True, exist_ok=True)
            f1.write_bytes(b"dune2-payload-" * 1024)
            f2.write_bytes("中文说明内容".encode("utf-8"))

            create_resp = client.post("/api/tasks", json={
                "name": "OpenList直传测试",
                "source_path": str(self.src_dir),
                "target_path": "/123网盘/backup",
                "target_type": "OPENLIST",
                "copy_mode": "COPY",
                "schedule_type": "INTERVAL",
                "interval": 3600,
                "rule_not_exists": True,
                "rule_size_diff": True,
            })
            self.assertEqual(create_resp.status_code, 200)
            task_id = create_resp.get_json()["task"]["id"]

            # 4) 经真实调度器触发首轮上传（缩短静默等待加速测试）
            with mock.patch.object(OpenListSyncer, "STABILITY_CHECK_DELAY", 0.05):
                trig = client.post(f"/api/tasks/{task_id}/trigger")
                self.assertEqual(trig.status_code, 200)
                run_id = trig.get_json()["run_id"]
                run = self._wait_run(client, run_id)
                self.assertEqual(run["state"], "SUCCEEDED")
                self.assertEqual(run["stats"]["success"], 2)

                # 校验落盘 SHA-256
                for rel in ("电影/沙丘2 (2024).mkv", "说明.txt"):
                    src_hash = hashlib.sha256((self.src_dir / rel).read_bytes()).hexdigest()
                    dst_hash = hashlib.sha256((self.ol_root / "123网盘" / "backup" / rel).read_bytes()).hexdigest()
                    self.assertEqual(src_hash, dst_hash)

                # 5) 二次运行增量跳过
                trig2 = client.post(f"/api/tasks/{task_id}/trigger")
                self.assertEqual(trig2.status_code, 200)
                run2 = self._wait_run(client, trig2.get_json()["run_id"])
                self.assertEqual(run2["state"], "SUCCEEDED")
                self.assertEqual(run2["stats"]["success"], 0)
                self.assertEqual(run2["stats"]["skipped_unchanged"], 2)

                # 6) 修改文件后全量覆盖
                f2.write_bytes("更新后的说明内容 v2".encode("utf-8"))
                trig3 = client.post(f"/api/tasks/{task_id}/full-overwrite")
                self.assertEqual(trig3.status_code, 200)
                run3 = self._wait_run(client, trig3.get_json()["run_id"])
                self.assertEqual(run3["state"], "SUCCEEDED")
                self.assertEqual(
                    (self.ol_root / "123网盘" / "backup" / "说明.txt").read_bytes(),
                    "更新后的说明内容 v2".encode("utf-8"),
                )
        finally:
            app.extensions["cloudgather"]["cleanup"]()

    @staticmethod
    def _wait_run(client, run_id: str, timeout: float = 15.0) -> dict:
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            resp = client.get(f"/api/runs/{run_id}")
            if resp.status_code == 200:
                run = resp.get_json().get("run") or {}
                if run.get("state") in ("SUCCEEDED", "FAILED", "PARTIAL_FAILED", "NEEDS_RECONCILE", "CANCELLED"):
                    return run
            time.sleep(0.05)
        raise AssertionError(f"等待运行 {run_id} 完成超时")


if __name__ == "__main__":
    unittest.main(verbosity=2)
