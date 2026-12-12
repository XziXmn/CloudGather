"""v0.8.1 一致性与可复核清理测试。

覆盖：
1. WebDAV 路径/重定向/MKCOL 405/412/MOVE 响应丢失；
2. OpenList 分页失败、STRM 扫描不完整与保护阈值、额外文件复用扫描结果；
3. 可复核清理记录、删除复核器、/api/deletions 接口。

全部使用临时目录，不接触项目 config/ 与真实网络。
"""

import io
import json
import os
import sys
import tempfile
import unittest
from datetime import datetime, timedelta
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import requests

import api.settings as settings_api
from api.tasks import init_tasks_bp, tasks_bp
from core.database import Database
from core.delete_verifier import (
    ALLOW,
    DEFER,
    INVALIDATE,
    KEEP,
    compute_target_identity,
    execute_verified_deletions,
    preview_deletions,
    sha256_file,
    verify_record,
)
from core.models import RunState, StrmTask, SyncTask
from core.openlist_client import OpenListClient, OpenListFile
from core.scheduler import TaskScheduler
from core.strm_generator import StrmGenerator
from core.strm_protection import StrmProtectionManager
from core.webdav_client import WebDavClient, WebDavUncertainCommitError
from core.worker import FileSyncer, WebDavSyncer


# ==================== 公共工具 ====================

def multistatus(entries) -> str:
    """构造 207 响应体；entries 为 (href, props_xml) 列表。"""
    body = "".join(
        f"<d:response><d:href>{href}</d:href><d:propstat>"
        f"<d:prop>{props}</d:prop><d:status>HTTP/1.1 200 OK</d:status>"
        f"</d:propstat></d:response>"
        for href, props in entries
    )
    return f'<?xml version="1.0" encoding="utf-8"?><d:multistatus xmlns:d="DAV:">{body}</d:multistatus>'


def file_props(size: int) -> str:
    return f"<d:resourcetype/><d:getcontentlength>{size}</d:getcontentlength>"


COLLECTION_PROPS = "<d:resourcetype><d:collection/></d:resourcetype>"


class FakeRequest:
    def __init__(self, method):
        self.method = method


class FakeResponse:
    def __init__(self, method, url, status_code=207, text="", headers=None, content=None):
        self.request = FakeRequest(method)
        self.url = url
        self.status_code = status_code
        self.text = text
        self.headers = headers or {}
        self.content = content if content is not None else text.encode("utf-8")


class FakeSession:
    """按 (method, 路径后缀) 路由的假会话。"""

    def __init__(self, routes):
        self.routes = routes
        self.calls = []

    def request(self, method, url, **kwargs):
        self.calls.append((method, url, kwargs))
        for matcher, producer in self.routes:
            if matcher(method, url, kwargs):
                return producer(method, url, kwargs)
        raise AssertionError(f"未预期的请求: {method} {url}")


def calls_matching(session, method, needle):
    return [call for call in session.calls if call[0] == method and needle in call[1]]


# ==================== WebDAV 客户端 ====================

class WebDavClientTests(unittest.TestCase):
    def test_multistatus_mixed_propstat_keeps_success_page(self):
        body = """<?xml version="1.0" encoding="utf-8"?>
<d:multistatus xmlns:d="DAV:">
  <d:response>
    <d:href>/dav/mixed/</d:href>
    <d:propstat>
      <d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop>
      <d:status>HTTP/1.1 200 OK</d:status>
    </d:propstat>
    <d:propstat>
      <d:prop><d:getcontentlength/></d:prop>
      <d:status>HTTP/1.1 404 Not Found</d:status>
    </d:propstat>
  </d:response>
  <d:response>
    <d:href>/dav/mixed/gone.txt</d:href>
    <d:propstat>
      <d:prop><d:getcontentlength>9</d:getcontentlength></d:prop>
      <d:status>HTTP/1.1 404 Not Found</d:status>
    </d:propstat>
  </d:response>
</d:multistatus>"""
        items = WebDavClient._parse_multistatus(body)
        self.assertEqual(len(items), 1, "纯 404 的 response 必须被跳过")
        self.assertEqual(items[0]["href"], "/dav/mixed/")
        self.assertTrue(items[0]["is_dir"])
        self.assertIsNone(items[0]["size"])

    def test_multistatus_without_status_treated_as_success(self):
        body = multistatus([("/dav/root/Movies/a.mkv", file_props(5))])
        items = WebDavClient._parse_multistatus(body)
        self.assertEqual(len(items), 1)
        self.assertEqual(items[0]["size"], 5)
        self.assertFalse(items[0]["is_dir"])

    def test_connection_requires_collection(self):
        client = WebDavClient("https://example.test/dav", root_path="/root")

        def collection(method, url, kwargs):
            return FakeResponse(method, url, text=multistatus([
                ("/dav/root/", COLLECTION_PROPS),
            ]))

        def plain_file(method, url, kwargs):
            return FakeResponse(method, url, text=multistatus([
                ("/dav/root/", file_props(3)),
            ]))

        client.session = FakeSession([(lambda m, u, k: True, collection)])
        self.assertTrue(client.test_connection())

        client.session = FakeSession([(lambda m, u, k: True, plain_file)])
        self.assertFalse(client.test_connection())

    def test_nested_root_and_special_characters(self):
        special = "测试 电影 100%.mkv"
        encoded_root = "/%E5%AA%92%E4%BD%93%E5%BA%93"
        encoded_name = "/Movies/%E6%B5%8B%E8%AF%95%20%E7%94%B5%E5%BD%B1%20100%25.mkv"
        expected_remote = "/dav" + encoded_root + encoded_name

        def propfind(method, url, kwargs):
            depth = kwargs.get("headers", {}).get("Depth")
            if depth == "1":
                return FakeResponse(method, url, text=multistatus([
                    ("/dav" + encoded_root + "/Movies/", COLLECTION_PROPS),
                    ("/dav" + encoded_root + encoded_name, file_props(5)),
                ]))
            return FakeResponse(method, url, text=multistatus([
                ("/dav" + encoded_root + encoded_name, file_props(5)),
            ]))

        def mkcol(method, url, kwargs):
            return FakeResponse(method, url, status_code=201)

        def put(method, url, kwargs):
            self.assertIn(".cg_part_", url)
            return FakeResponse(method, url, status_code=201)

        def move(method, url, kwargs):
            self.assertEqual(kwargs["headers"]["Destination"], "https://example.test" + expected_remote)
            return FakeResponse(method, url, status_code=201)

        client = WebDavClient("https://example.test/dav", root_path="/媒体库")
        client.session = FakeSession([
            (lambda m, u, k: m == "PROPFIND", propfind),
            (lambda m, u, k: m == "MKCOL", mkcol),
            (lambda m, u, k: m == "PUT", put),
            (lambda m, u, k: m == "MOVE", move),
        ])

        self.assertIn("%E6%B5%8B%E8%AF%95", client._url("/Movies/" + special))

        entries = client.list_dir_entries("/Movies")
        self.assertIn(special, entries)
        self.assertEqual(entries[special]["size"], 5)

        info = client.info("/Movies/" + special)
        self.assertEqual(info["size"], 5)

        with tempfile.TemporaryDirectory() as temp_dir:
            local_file = Path(temp_dir) / special
            local_file.write_text("media", encoding="utf-8")
            result = client.upload_file(local_file, "/Movies/" + special, op_id="op1")

        self.assertEqual(result["status"], "uploaded")
        self.assertEqual(result["op_id"], "op1")
        self.assertEqual(result["size"], 5)

    def test_path_escape_rejected(self):
        client = WebDavClient("https://example.test/dav", root_path="/root")
        for bad in ("../secret", "a/../../b", "..\\x"):
            with self.assertRaises(ValueError, msg=bad):
                client._url(bad)

    def test_cross_origin_redirect_rejected(self):
        def redirect(method, url, kwargs):
            return FakeResponse(
                method, url, status_code=302,
                headers={"Location": "https://evil.test/steal"},
            )

        client = WebDavClient("https://example.test/dav", root_path="/root")
        session = FakeSession([(lambda m, u, k: True, redirect)])
        client.session = session

        with self.assertRaises(requests.HTTPError) as ctx:
            client.info("/a.mkv")
        self.assertIn("跨主机", str(ctx.exception))
        self.assertEqual(len(session.calls), 1, "跨 origin 重定向绝不能发出第二次请求")
        self.assertNotIn("evil.test", session.calls[0][1])

    def test_same_origin_redirect_followed(self):
        def first(method, url, kwargs):
            return FakeResponse(
                method, url, status_code=302,
                headers={"Location": "/dav/root/real.mkv"},
            )

        def second(method, url, kwargs):
            return FakeResponse(method, url, text=multistatus([
                ("/dav/root/real.mkv", file_props(5)),
            ]))

        client = WebDavClient("https://example.test/dav", root_path="/root")
        session = FakeSession([
            (lambda m, u, k: u.endswith("/dav/root/a.mkv"), first),
            (lambda m, u, k: u.endswith("/dav/root/real.mkv"), second),
        ])
        client.session = session

        info = client.info("/a.mkv")
        self.assertEqual(info["size"], 5)
        self.assertEqual(len(session.calls), 2)

    def test_mkcol_405_checks_resource_type(self):
        def mkcol(method, url, kwargs):
            return FakeResponse(method, url, status_code=405)

        def propfind_dir(method, url, kwargs):
            return FakeResponse(method, url, text=multistatus([
                (url, COLLECTION_PROPS),
            ]))

        def propfind_file(method, url, kwargs):
            return FakeResponse(method, url, text=multistatus([
                (url, file_props(4)),
            ]))

        client = WebDavClient("https://example.test/dav", root_path="/root")
        client.session = FakeSession([
            (lambda m, u, k: m == "MKCOL", mkcol),
            (lambda m, u, k: m == "PROPFIND", propfind_dir),
        ])
        client.ensure_dir("/Movies")  # 405 + 目录：放行

        client.session = FakeSession([
            (lambda m, u, k: m == "MKCOL", mkcol),
            (lambda m, u, k: m == "PROPFIND", propfind_file),
        ])
        with self.assertRaises(IOError):
            client.ensure_dir("/Movies")

    def test_move_412_cleans_part_and_raises(self):
        deleted = []

        def propfind(method, url, kwargs):
            return FakeResponse(method, url, text=multistatus([(url, file_props(5))]))

        def mkcol(method, url, kwargs):
            return FakeResponse(method, url, status_code=201)

        def put(method, url, kwargs):
            return FakeResponse(method, url, status_code=201)

        def move(method, url, kwargs):
            self.assertEqual(kwargs["headers"]["Overwrite"], "F")
            return FakeResponse(method, url, status_code=412)

        def delete(method, url, kwargs):
            deleted.append(url)
            return FakeResponse(method, url, status_code=204)

        client = WebDavClient("https://example.test/dav", root_path="/root")
        session = FakeSession([
            (lambda m, u, k: m == "PROPFIND", propfind),
            (lambda m, u, k: m == "MKCOL", mkcol),
            (lambda m, u, k: m == "PUT", put),
            (lambda m, u, k: m == "MOVE", move),
            (lambda m, u, k: m == "DELETE", delete),
        ])
        client.session = session

        with tempfile.TemporaryDirectory() as temp_dir:
            local_file = Path(temp_dir) / "a.mkv"
            local_file.write_text("media", encoding="utf-8")
            with self.assertRaises(FileExistsError):
                client.upload_file(local_file, "/a.mkv", op_id="op412")

        self.assertEqual(len(deleted), 1)
        self.assertIn("/a.mkv.cg_part_op412", deleted[0])

    def test_lost_move_reconciled_for_new_file(self):
        def propfind_final(method, url, kwargs):
            return FakeResponse(method, url, text=multistatus([(url, file_props(5))]))

        def propfind_missing(method, url, kwargs):
            return FakeResponse(method, url, status_code=404)

        def mkcol(method, url, kwargs):
            return FakeResponse(method, url, status_code=201)

        def put(method, url, kwargs):
            return FakeResponse(method, url, status_code=201)

        def move(method, url, kwargs):
            raise requests.ConnectionError("connection reset during MOVE")

        client = WebDavClient("https://example.test/dav", root_path="/root")
        client.session = FakeSession([
            (lambda m, u, k: m == "PROPFIND" and ".cg_part_" in u, propfind_missing),
            (lambda m, u, k: m == "PROPFIND", propfind_final),
            (lambda m, u, k: m == "MKCOL", mkcol),
            (lambda m, u, k: m == "PUT", put),
            (lambda m, u, k: m == "MOVE", move),
        ])

        with tempfile.TemporaryDirectory() as temp_dir:
            local_file = Path(temp_dir) / "a.mkv"
            local_file.write_text("media", encoding="utf-8")
            result = client.upload_file(local_file, "/a.mkv", overwrite=False, op_id="opok")

        self.assertEqual(result["status"], "reconciled")
        self.assertEqual(result["op_id"], "opok")

    def test_lost_move_uncertain_on_overwrite(self):
        def propfind_final(method, url, kwargs):
            return FakeResponse(method, url, text=multistatus([(url, file_props(5))]))

        def propfind_missing(method, url, kwargs):
            return FakeResponse(method, url, status_code=404)

        def mkcol(method, url, kwargs):
            return FakeResponse(method, url, status_code=201)

        def put(method, url, kwargs):
            return FakeResponse(method, url, status_code=201)

        def move(method, url, kwargs):
            raise requests.ConnectionError("connection reset during MOVE")

        client = WebDavClient("https://example.test/dav", root_path="/root")
        client.session = FakeSession([
            (lambda m, u, k: m == "PROPFIND" and ".cg_part_" in u, propfind_missing),
            (lambda m, u, k: m == "PROPFIND", propfind_final),
            (lambda m, u, k: m == "MKCOL", mkcol),
            (lambda m, u, k: m == "PUT", put),
            (lambda m, u, k: m == "MOVE", move),
        ])

        with tempfile.TemporaryDirectory() as temp_dir:
            local_file = Path(temp_dir) / "a.mkv"
            local_file.write_text("media", encoding="utf-8")
            with self.assertRaises(WebDavUncertainCommitError):
                client.upload_file(local_file, "/a.mkv", overwrite=True, op_id="opunc")


# ==================== WebDavSyncer 与运行收敛 ====================

class SchedulerHarness(unittest.TestCase):
    def setUp(self):
        self._temp = tempfile.TemporaryDirectory()
        self.temp_dir = Path(self._temp.name)
        self.scheduler = TaskScheduler(
            config_path=str(self.temp_dir / "config" / "tasks.json"),
            strm_config_path=str(self.temp_dir / "config" / "strm_tasks.json"),
        )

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


class WebDavSyncerTests(SchedulerHarness):
    def test_uncertain_commit_marks_needs_reconcile_and_is_not_retried(self):
        source_dir = self.temp_dir / "source"
        source_dir.mkdir()
        source_file = source_dir / "a.mkv"
        source_file.write_text("media", encoding="utf-8")

        client = mock.Mock()
        client.upload_file.side_effect = WebDavUncertainCommitError("lost MOVE")
        syncer = WebDavSyncer(str(source_dir), "/remote", client)

        stats = {
            "success": 0, "failed": 0, "total": 0,
            "skipped_ignored": 0, "skipped_active": 0,
            "skipped_unchanged": 0, "skipped_filtered": 0,
            "uncertain": 0, "needs_reconcile": False,
        }
        result = syncer.sync_file(
            source_file=source_file,
            remote_path="/remote/a.mkv",
            rule_not_exists=True,
            retry_count=3,
            skip_stability_check=True,
            skip_remote_check=True,
            allow_overwrite=False,
        )
        FileSyncer._update_stats(stats, result)

        self.assertEqual(result, "Uncertain")
        self.assertEqual(stats["uncertain"], 1)
        self.assertTrue(stats["needs_reconcile"])
        self.assertEqual(client.upload_file.call_count, 1, "不确定提交绝不能重传")

        run_id = "run_uncertain"
        self.scheduler.db.enqueue_run_atomic(run_id, "task_uncertain", "sync", "manual")
        self.scheduler._finish_run(run_id, stats, 0)
        run = self.scheduler.db.get_run(run_id)
        self.assertEqual(run["state"], RunState.NEEDS_RECONCILE.value)
        self.assertEqual(run["error_code"], "UNCERTAIN_COMMIT")
        self.assertFalse(run["retryable"])

    def test_target_exists_sets_overwrite_flag(self):
        source_dir = self.temp_dir / "source2"
        source_dir.mkdir()
        source_file = source_dir / "b.mkv"
        source_file.write_text("media", encoding="utf-8")

        client = mock.Mock()
        client.upload_file.return_value = {"status": "uploaded"}
        syncer = WebDavSyncer(str(source_dir), "/remote", client)

        syncer.sync_file(
            source_file=source_file,
            remote_path="/remote/b.mkv",
            overwrite_existing=True,
            rule_size_diff=True,
            skip_stability_check=True,
            skip_remote_check=True,
            allow_overwrite=True,
        )
        _, kwargs = client.upload_file.call_args
        self.assertTrue(kwargs["overwrite"])

        client.upload_file.reset_mock()
        syncer.sync_file(
            source_file=source_file,
            remote_path="/remote/b.mkv",
            rule_not_exists=True,
            skip_stability_check=True,
            skip_remote_check=True,
            allow_overwrite=False,
        )
        _, kwargs = client.upload_file.call_args
        self.assertFalse(kwargs["overwrite"], "新增文件必须使用禁止覆盖语义")

    def test_put_disconnect_retries_only_failed_file(self):
        source_dir = self.temp_dir / "source3"
        source_dir.mkdir()
        (source_dir / "a.mkv").write_text("media-a", encoding="utf-8")
        (source_dir / "b.mkv").write_text("media-b", encoding="utf-8")

        uploaded = []
        state = {"a_attempts": 0}

        def upload_file(local_file, remote_path, overwrite=False, op_id=None):
            uploaded.append(Path(local_file).name)
            if Path(local_file).name == "a.mkv":
                state["a_attempts"] += 1
                if state["a_attempts"] == 1:
                    raise requests.ConnectionError("PUT 断开")
            return {"status": "uploaded"}

        client = mock.Mock()
        client.upload_file.side_effect = upload_file
        client.info.return_value = None  # 目标不存在
        client.list_dir_entries.return_value = {}

        syncer = WebDavSyncer(str(source_dir), "/remote", client)
        syncer.STABILITY_CHECK_DELAY = 0.01

        with mock.patch("core.worker.time.sleep", return_value=None):
            stats = syncer.sync_directory(
                rule_not_exists=True,
                retry_count=1,
            )

        self.assertEqual(stats["success"], 2, stats)
        self.assertEqual(stats["failed"], 0, stats)
        self.assertEqual(uploaded.count("a.mkv"), 2, "失败文件重试一次")
        self.assertEqual(uploaded.count("b.mkv"), 1, "已成功文件不得重传")


# ==================== OpenList / STRM ====================

class FakeJsonResponse:
    def __init__(self, status_code=200, payload=None):
        self.status_code = status_code
        self._payload = payload if payload is not None else {}

    def json(self):
        return self._payload


class FakeStreamResponse:
    def __init__(self, status_code=200, body=b""):
        self.status_code = status_code
        self._body = body

    def iter_content(self, chunk_size=65536):
        for start in range(0, len(self._body), chunk_size):
            yield self._body[start:start + chunk_size]

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, tb):
        return False


class FakeOpenListSession:
    """最小 OpenList 会话：/api/me、/api/fs/list 分页、/d/ 下载。"""

    def __init__(self, pages, download_body=b"", fail_download=False):
        self.pages = pages
        self.download_body = download_body
        self.fail_download = fail_download
        self.calls = []

    def post(self, url, json=None, headers=None, timeout=None):
        self.calls.append(("POST", url, json or {}))
        if url.endswith("/api/fs/list"):
            path = (json or {}).get("path")
            page = int((json or {}).get("page") or 1)
            per_page = int((json or {}).get("per_page") or 100)
            script = self.pages.get(path)
            if script is None:
                return FakeJsonResponse(200, {"code": 200, "data": {"content": [], "total": 0}})
            if isinstance(script, int):
                return FakeJsonResponse(script, {})
            if isinstance(script, list):
                index = page - 1
                if index >= len(script):
                    return FakeJsonResponse(200, {"code": 200, "data": {"content": [], "total": 0}})
                payload = script[index]
                return FakeJsonResponse(200, {"code": 200, "data": payload})
            return FakeJsonResponse(500, {})
        if url.endswith("/api/fs/get"):
            return FakeJsonResponse(200, {"code": 200, "data": {}})
        return FakeJsonResponse(404, {})

    def get(self, url, headers=None, timeout=None, stream=False):
        self.calls.append(("GET", url, {}))
        if url.endswith("/api/me"):
            return FakeJsonResponse(200, {"code": 200, "data": {"name": "tester"}})
        if self.fail_download:
            return FakeStreamResponse(500, b"")
        return FakeStreamResponse(200, self.download_body)


def make_openlist_client(pages, download_body=b"", fail_download=False) -> OpenListClient:
    client = OpenListClient("https://openlist.test")
    client._session = FakeOpenListSession(pages, download_body, fail_download)
    return client


class OpenListScanTests(unittest.TestCase):
    def test_middle_page_failure_marks_scan_incomplete(self):
        pages = {
            "/Movies": [{
                "content": [
                    {"name": "A", "is_dir": True},
                    {"name": "B", "is_dir": True},
                ],
                "total": 2,
            }],
            "/Movies/A": [{
                "content": [
                    {"name": "a.mp4", "is_dir": False, "size": 10, "sign": "sign-a"},
                ],
                "total": 1,
            }],
            "/Movies/B": 500,
        }
        client = make_openlist_client(pages)

        files, scan_complete, errors, dir_entries = client.scan_all_files("/Movies")

        self.assertFalse(scan_complete)
        self.assertTrue(errors)
        self.assertIn("/Movies/B", errors[0])
        self.assertEqual([item.name for item in files], ["a.mp4"])
        self.assertEqual(len(dir_entries["/Movies"]), 2)
        self.assertEqual(dir_entries["/Movies/A"][0]["name"], "a.mp4")

    def test_empty_page_with_total_gap_marks_incomplete(self):
        pages = {
            "/Movies": [{"content": [], "total": 5}],
        }
        client = make_openlist_client(pages)

        files, scan_complete, errors, _ = client.scan_all_files("/Movies")

        self.assertEqual(files, [])
        self.assertFalse(scan_complete)
        self.assertIn("分页提前结束", errors[0])


class StrmGeneratorConsistencyTests(SchedulerHarness):
    def _make_task(self, target_dir: Path, **kwargs) -> StrmTask:
        params = {
            "name": "strm-test",
            "source_dir": "/Movies",
            "target_dir": str(target_dir),
            "sync_server": True,
            "smart_protection": {"threshold": 100, "grace_scans": 3},
        }
        params.update(kwargs)
        return StrmTask(**params)

    def test_scan_incomplete_generates_but_never_deletes(self):
        target_dir = self.temp_dir / "strm-incomplete"
        target_dir.mkdir(parents=True)
        stale = target_dir / "Stale.strm"
        stale.write_text("old", encoding="utf-8")

        pages = {
            "/Movies": [{
                "content": [
                    {"name": "New.mp4", "is_dir": False, "size": 10, "sign": "s1"},
                    {"name": "Broken", "is_dir": True},
                ],
                "total": 2,
            }],
            "/Movies/Broken": 500,
        }
        client = make_openlist_client(pages)

        task = self._make_task(target_dir, flatten_mode=True)
        generator = StrmGenerator(task, log_callback=lambda message: None, db=self.scheduler.db)

        with mock.patch.object(generator, "_create_client", return_value=client):
            stats = generator.run()

        self.assertTrue(stats["scan_incomplete"])
        self.assertEqual(stats["deletion_skipped_reason"], "scan_incomplete")
        self.assertTrue((target_dir / "New.strm").exists())
        self.assertTrue(stale.exists(), "扫描不完整时不得删除任何既有 .strm")
        self.assertFalse(generator.protection.state_file.exists(), "不得推进保护计数")

        run_id = "run_scan_incomplete"
        self.scheduler.db.enqueue_run_atomic(run_id, "task_strm", "strm", "manual")
        self.scheduler._finish_run(run_id, stats, 0)
        run = self.scheduler.db.get_run(run_id)
        self.assertEqual(run["state"], RunState.PARTIAL_FAILED.value)
        self.assertEqual(run["error_code"], "SCAN_INCOMPLETE")

    def test_flatten_collision_skips_deletion(self):
        target_dir = self.temp_dir / "strm-collision"
        target_dir.mkdir(parents=True)
        stale = target_dir / "Old.strm"
        stale.write_text("old", encoding="utf-8")

        pages = {
            "/Movies": [{
                "content": [
                    {"name": "Same.mp4", "is_dir": False, "size": 1, "sign": "s1"},
                    {"name": "Sub", "is_dir": True},
                ],
                "total": 2,
            }],
            "/Movies/Sub": [{
                "content": [
                    {"name": "Same.mp4", "is_dir": False, "size": 2, "sign": "s2"},
                ],
                "total": 1,
            }],
        }
        client = make_openlist_client(pages)

        task = self._make_task(target_dir, flatten_mode=True, overwrite=True)
        generator = StrmGenerator(task, log_callback=lambda message: None, db=self.scheduler.db)

        with mock.patch.object(generator, "_create_client", return_value=client):
            stats = generator.run()

        self.assertEqual(stats["deletion_skipped_reason"], "flatten_collision")
        self.assertTrue(stale.exists())
        self.assertTrue((target_dir / "Same.strm").exists())

    def test_extra_files_reuse_dir_entries_without_listing(self):
        target_dir = self.temp_dir / "strm-extra"
        target_dir.mkdir(parents=True)

        entries = {
            "/Movies": [
                {"name": "Movie.mp4", "is_dir": False, "size": 10, "sign": "s1"},
                {"name": "Movie.srt", "is_dir": False, "size": 8, "sign": "s2"},
                {"name": "Movie.nfo", "is_dir": False, "size": 4, "sign": "s3"},
                {"name": "Other.srt", "is_dir": False, "size": 8, "sign": "s4"},
            ]
        }
        client = make_openlist_client({}, download_body=b"subtitle")
        task = self._make_task(target_dir, subtitle=True, nfo=True, overwrite=True)
        generator = StrmGenerator(task, log_callback=lambda message: None, db=self.scheduler.db)
        generator._dir_entries = entries

        video = OpenListFile(
            name="Movie.mp4", path="/Movies", full_path="/Movies/Movie.mp4",
            is_dir=False, size=10, modified="", sign="s1",
        )
        generator._sync_extra_files(client, video, target_dir, dir_entries=entries)

        list_calls = [
            call for call in client._session.calls
            if call[1].endswith("/api/fs/list")
        ]
        self.assertEqual(list_calls, [], "命中 dir_entries 时不得再列目录")
        self.assertEqual(generator.stats["extra_synced"], 2)
        self.assertEqual((target_dir / "Movie.srt").read_bytes(), b"subtitle")
        self.assertEqual((target_dir / "Movie.nfo").read_bytes(), b"subtitle")
        self.assertFalse((target_dir / "Other.srt").exists())

    def test_sync_local_delete_stays_frozen(self):
        target_dir = self.temp_dir / "strm-frozen"
        target_dir.mkdir(parents=True)
        task = self._make_task(target_dir, sync_local_delete=True)
        generator = StrmGenerator(task, log_callback=lambda message: None, db=self.scheduler.db)

        fake_client = mock.Mock()
        fake_client.test_connection.return_value = True
        fake_client.iter_all_files.return_value = []
        fake_client.is_video_file.return_value = True

        with mock.patch.object(generator, "_create_client", return_value=fake_client), \
                mock.patch.object(generator, "_sync_local_deletions_to_server") as local_delete:
            generator.run()

        local_delete.assert_not_called()


class StrmProtectionTests(unittest.TestCase):
    def setUp(self):
        self._temp = tempfile.TemporaryDirectory()
        self.target_dir = Path(self._temp.name) / "strm"
        self.target_dir.mkdir(parents=True)

    def tearDown(self):
        self._temp.cleanup()

    def _paths(self, names):
        return {self.target_dir / name for name in names}

    def test_ratio_threshold_blocks_immediate_deletion(self):
        manager = StrmProtectionManager(
            self.target_dir, threshold=100, grace_scans=3, max_delete_ratio=0.3
        )
        to_delete = self._paths([f"d{i}.strm" for i in range(4)])
        present = self._paths([f"p{i}.strm" for i in range(6)])

        ready = manager.process(to_delete, present, total_existing=10)

        self.assertEqual(ready, set())
        self.assertEqual(len(manager.protected), 4)
        self.assertTrue(all(count == 1 for count in manager.protected.values()))

    def test_regression_resets_counter(self):
        manager = StrmProtectionManager(
            self.target_dir, threshold=1, grace_scans=3, max_delete_ratio=0.9
        )
        target = self.target_dir / "regress.strm"
        manager.process({target}, set(), total_existing=10)
        self.assertEqual(manager.protected, {os.path.basename(str(target)): 1})

        manager.process(set(), {target}, total_existing=10)
        self.assertEqual(manager.protected, {}, "文件回归必须清空计数")

    def test_deletes_after_grace_scans(self):
        manager = StrmProtectionManager(
            self.target_dir, threshold=1, grace_scans=3, max_delete_ratio=0.9
        )
        target = self.target_dir / "delete-me.strm"
        present = {self.target_dir / "keep.strm"}

        self.assertEqual(manager.process({target}, present, total_existing=10), set())
        self.assertEqual(manager.process({target}, present, total_existing=10), set())
        ready = manager.process({target}, present, total_existing=10)

        self.assertEqual(ready, {target})
        self.assertEqual(manager.protected, {})

    def test_incomplete_scan_never_advances(self):
        manager = StrmProtectionManager(
            self.target_dir, threshold=1, grace_scans=1, max_delete_ratio=0.1
        )
        target = self.target_dir / "x.strm"
        ready = manager.process(
            {target}, set(), total_existing=10, scan_complete=False
        )
        self.assertEqual(ready, set())
        self.assertEqual(manager.protected, {})
        self.assertFalse(manager.state_file.exists())


# ==================== 可复核清理 ====================

class DeleteVerifierTests(SchedulerHarness):
    def setUp(self):
        super().setUp()
        self.now = datetime.now()

    def _make_task(self, name="cleanup", source_name="src", target_name="dst", **kwargs):
        source = self.temp_dir / name / source_name
        target = self.temp_dir / name / target_name
        source.mkdir(parents=True, exist_ok=True)
        target.mkdir(parents=True, exist_ok=True)
        params = {
            "name": name,
            "source_path": str(source),
            "target_path": str(target),
            "delete_source": True,
            "delete_delay_days": 0,
            "copy_mode": "COPY",
            "target_type": "LOCAL",
        }
        params.update(kwargs)
        task = SyncTask(**params)
        self.scheduler.tasks[task.id] = task
        return task, source, target

    def _copy_pair(self, source: Path, target: Path, name="a.mkv", content=b"media"):
        (source / name).parent.mkdir(parents=True, exist_ok=True)
        (target / name).parent.mkdir(parents=True, exist_ok=True)
        (source / name).write_bytes(content)
        (target / name).write_bytes(content)
        return source / name, target / name

    def _record(self, task, source_file, target_file, delete_at=None, state="PENDING_VERIFIED"):
        record_id = self.scheduler.db.add_delete_record_v2(
            task_id=task.id,
            run_id=None,
            source_path=str(source_file),
            source_size=os.lstat(str(source_file)).st_size,
            source_mtime_ns=os.lstat(str(source_file)).st_mtime_ns,
            source_inode=os.lstat(str(source_file)).st_ino,
            source_hash=sha256_file(source_file),
            target_path=str(target_file),
            target_identity=compute_target_identity(Path(task.target_path), task),
            target_hash=sha256_file(target_file),
            delete_at=(delete_at or self.now).isoformat(),
            delete_parent=task.delete_parent,
            state=state,
            reason="测试记录",
        )
        return record_id

    def test_copy_success_registers_verified_record(self):
        task, source, target = self._make_task()
        source_file, target_file = self._copy_pair(source, target)

        self.scheduler._schedule_file_deletion(task, source_file, target_file)

        records = self.scheduler.db.list_delete_records_v2(
            task.id, states=["PENDING_VERIFIED"]
        )
        self.assertEqual(len(records), 1)
        record = records[0]
        self.assertEqual(record["source_path"], str(source_file))
        self.assertEqual(record["target_path"], str(target_file))
        self.assertEqual(record["source_hash"], sha256_file(source_file))
        self.assertEqual(record["target_hash"], record["source_hash"])
        self.assertEqual(record["source_size"], source_file.stat().st_size)
        self.assertTrue(record["source_mtime_ns"])
        self.assertTrue(record["target_identity"])

    def test_disabled_switch_keeps_source(self):
        task, source, target = self._make_task()
        source_file, target_file = self._copy_pair(source, target)
        self._record(task, source_file, target_file)

        self.scheduler._process_delete_queue_for_task(task)

        self.assertTrue(source_file.exists(), "开关关闭时绝不能删除源文件")

    def test_same_length_replacement_invalidated(self):
        task, source, target = self._make_task()
        source_file, target_file = self._copy_pair(source, target)
        before = os.lstat(str(source_file))
        record_id = self._record(task, source_file, target_file)

        # 同长度不同内容，并把 mtime 恢复成记录时的值，只剩内容哈希不同
        source_file.write_bytes(b"MEDIA")
        os.utime(str(source_file), ns=(before.st_atime_ns, before.st_mtime_ns))
        self.assertEqual(source_file.stat().st_size, before.st_size)

        stats = execute_verified_deletions(
            self.scheduler.db, task, self.scheduler.tasks, now=self.now
        )

        self.assertEqual(stats["deleted"], 0)
        self.assertEqual(stats["invalidated"], 1)
        self.assertTrue(source_file.exists())
        self.assertEqual(
            self.scheduler.db.get_delete_record_v2(record_id)["state"], "INVALIDATED"
        )

    def test_target_tampered_or_missing_keeps_source(self):
        task, source, target = self._make_task()
        source_file, target_file = self._copy_pair(source, target)
        self._record(task, source_file, target_file)

        target_file.write_bytes(b"tampered")
        stats = execute_verified_deletions(
            self.scheduler.db, task, self.scheduler.tasks, now=self.now
        )
        self.assertEqual(stats["deleted"], 0)
        self.assertEqual(stats["kept"], 1)
        self.assertTrue(source_file.exists())

        target_file.unlink()
        stats = execute_verified_deletions(
            self.scheduler.db, task, self.scheduler.tasks, now=self.now
        )
        self.assertEqual(stats["deleted"], 0)
        self.assertTrue(source_file.exists())

    def test_source_symlink_kept(self):
        task, source, target = self._make_task()
        source_file, target_file = self._copy_pair(source, target)
        record = self.scheduler.db.get_delete_record_v2(
            self._record(task, source_file, target_file)
        )

        with mock.patch("core.delete_verifier.os.path.islink", return_value=True):
            result = verify_record(record, task, self.scheduler.tasks, now=self.now)

        self.assertEqual(result["decision"], KEEP)
        self.assertEqual(result["code"], "SOURCE_IS_SYMLINK")

    def test_cross_task_conflict_kept(self):
        task, source, target = self._make_task()
        source_file, target_file = self._copy_pair(source, target)
        record = self.scheduler.db.get_delete_record_v2(
            self._record(task, source_file, target_file)
        )

        other = SyncTask(
            name="other",
            source_path=str(source),
            target_path=str(self.temp_dir / "other-dst"),
        )
        self.scheduler.tasks[other.id] = other

        result = verify_record(record, task, self.scheduler.tasks, now=self.now)

        self.assertEqual(result["decision"], KEEP)
        self.assertEqual(result["code"], "CROSS_TASK_CONFLICT")

    def test_not_due_defers(self):
        task, source, target = self._make_task()
        source_file, target_file = self._copy_pair(source, target)
        future = self.now + timedelta(days=7)
        record = self.scheduler.db.get_delete_record_v2(
            self._record(task, source_file, target_file, delete_at=future)
        )

        result = verify_record(record, task, self.scheduler.tasks, now=self.now)
        self.assertEqual(result["decision"], DEFER)
        self.assertEqual(result["code"], "NOT_DUE")

        preview = preview_deletions(
            self.scheduler.db, self.scheduler.tasks, task_id=task.id, now=self.now
        )
        self.assertEqual(preview["summary"]["defer"], 1)
        self.assertEqual(preview["summary"]["allow"], 0)

        stats = execute_verified_deletions(
            self.scheduler.db, task, self.scheduler.tasks, now=self.now
        )
        self.assertEqual(stats["deleted"], 0)
        self.assertTrue(source_file.exists())

    def test_mount_identity_change_kept(self):
        task, source, target = self._make_task()
        source_file, target_file = self._copy_pair(source, target)
        record_id = self._record(task, source_file, target_file)

        with self.scheduler.db.get_connection() as conn:
            conn.execute(
                "UPDATE delete_queue_v2 SET target_identity = ? WHERE id = ?",
                ("bogus-identity", record_id),
            )
            conn.commit()

        record = self.scheduler.db.get_delete_record_v2(record_id)
        result = verify_record(record, task, self.scheduler.tasks, now=self.now)
        self.assertEqual(result["decision"], KEEP)
        self.assertEqual(result["code"], "MOUNT_IDENTITY_CHANGED")

    def test_frozen_legacy_kept_and_previewed(self):
        task, source, target = self._make_task()
        source_file, target_file = self._copy_pair(source, target)
        self._record(task, source_file, target_file, state="FROZEN_LEGACY")

        preview = preview_deletions(
            self.scheduler.db, self.scheduler.tasks, task_id=task.id, now=self.now
        )
        self.assertEqual(preview["summary"]["legacy_frozen"], 1)
        self.assertEqual(preview["summary"]["allow"], 0)

        stats = execute_verified_deletions(
            self.scheduler.db, task, self.scheduler.tasks, now=self.now
        )
        self.assertEqual(stats["deleted"], 0)
        self.assertTrue(source_file.exists())

    def test_execute_deletes_source_and_only_empty_parents(self):
        task, source, target = self._make_task(
            delete_parent=True, delete_parent_levels=3
        )
        nested_source = source / "sub" / "deep"
        nested_target = target / "sub" / "deep"
        source_file, target_file = self._copy_pair(nested_source, nested_target)
        (source / "keep").mkdir(parents=True)
        (source / "keep" / "other.txt").write_text("keep", encoding="utf-8")
        (source / "sub" / "stay.txt").write_text("stay", encoding="utf-8")
        self._record(task, source_file, target_file)

        stats = execute_verified_deletions(
            self.scheduler.db,
            task,
            self.scheduler.tasks,
            now=self.now,
            cleanup_parent_fn=self.scheduler._cleanup_parent_dirs_for_deleted,
        )

        self.assertEqual(stats["deleted"], 1)
        self.assertFalse(source_file.exists())
        self.assertFalse(nested_source.exists(), "空上级目录应被删除")
        self.assertTrue((source / "sub" / "stay.txt").exists(), "非空上级目录必须保留")
        self.assertTrue((source / "sub").exists())
        self.assertTrue((source / "keep" / "other.txt").exists())
        self.assertTrue(source.exists(), "任务源根目录本身永不删除")

    def test_manual_execute_deletes_when_switch_on(self):
        task, source, target = self._make_task()
        source_file, target_file = self._copy_pair(source, target)
        self._record(task, source_file, target_file)

        system_config = Path(self.scheduler.config_path).parent / "system.json"
        system_config.parent.mkdir(parents=True, exist_ok=True)
        system_config.write_text(
            json.dumps({"enable_verified_delete": True}), encoding="utf-8"
        )

        self.scheduler._process_delete_queue_for_task(task)

        self.assertFalse(source_file.exists(), "开关开启且复核通过后应删除源文件")

    def test_has_pending_delete_v2_strict_subtree(self):
        task, source, target = self._make_task()
        nested = source / "sub" / "deep"
        source_file, _ = self._copy_pair(nested, target)
        self._record(
            task, source_file, target / "a.mkv",
            delete_at=self.now + timedelta(days=1),
        )

        now_text = self.now.isoformat()
        self.assertTrue(
            self.scheduler.db.has_pending_delete_v2(task.id, str(source), now_text)
        )
        self.assertTrue(
            self.scheduler.db.has_pending_delete_v2(task.id, str(nested), now_text)
        )
        # 前缀相似但不是同一子树
        self.assertFalse(
            self.scheduler.db.has_pending_delete_v2(
                task.id, str(source / "su"), now_text
            )
        )
        self.assertFalse(
            self.scheduler.db.has_pending_delete_v2(
                task.id, str(source), (self.now + timedelta(days=2)).isoformat()
            )
        )

    def test_subprocess_isolation_records_target(self):
        task, source, target = self._make_task(rule_not_exists=True)
        (source / "sub").mkdir(parents=True)
        (source / "sub" / "a.mkv").write_bytes(b"media")
        (target / "sub").mkdir(parents=True)

        system_config = self.scheduler._load_system_config()
        stats = self.scheduler._run_sync_in_subprocess_for_task(
            task,
            False,
            {"stability_check_delay": 0.01},
            system_config,
            None,
        )

        self.assertEqual(stats["success"], 1, stats)
        records = self.scheduler.db.list_delete_records_v2(
            task.id, states=["PENDING_VERIFIED"]
        )
        self.assertEqual(len(records), 1, "子进程模式必须透传目标路径")
        self.assertTrue(records[0]["target_path"])
        self.assertEqual(Path(records[0]["target_path"]).name, "a.mkv")


# ==================== /api/deletions 端到端 ====================

class ZDeletionApiTests(SchedulerHarness):
    def setUp(self):
        super().setUp()
        self._saved_paths = {
            name: getattr(settings_api, name)
            for name in (
                "OPENLIST_CONFIG_PATH",
                "WEBDAV_CONFIG_PATH",
                "EXTENSIONS_CONFIG_PATH",
                "SYSTEM_CONFIG_PATH",
            )
        }
        import main as main_module
        self.config_dir = self.temp_dir / "app-config"
        self.config_dir.mkdir(parents=True, exist_ok=True)
        self.app = main_module.create_app(
            config_dir=str(self.config_dir),
            log_dir=str(self.temp_dir / "logs"),
            start_scheduler=False,
        )
        self.store = self.app.extensions["cloudgather"]
        self.app_scheduler = self.store["scheduler"]
        self.client = self.app.test_client()

    def tearDown(self):
        try:
            self.store["cleanup"]()
        finally:
            for name, value in self._saved_paths.items():
                setattr(settings_api, name, value)
            super().tearDown()

    def _make_task(self):
        source = self.temp_dir / "api-src"
        target = self.temp_dir / "api-dst"
        source.mkdir(parents=True, exist_ok=True)
        target.mkdir(parents=True, exist_ok=True)
        (source / "a.mkv").write_bytes(b"media")
        (target / "a.mkv").write_bytes(b"media")
        task = SyncTask(
            name="API 任务",
            source_path=str(source),
            target_path=str(target),
            delete_source=True,
            delete_delay_days=0,
        )
        self.app_scheduler.tasks[task.id] = task
        self.app_scheduler._schedule_file_deletion(
            task, source / "a.mkv", target / "a.mkv"
        )
        return task, source, target

    def test_preview_and_dismiss(self):
        task, source, target = self._make_task()

        response = self.client.get("/api/deletions/preview")
        self.assertEqual(response.status_code, 200)
        payload = response.get_json()
        self.assertTrue(payload["success"])
        self.assertFalse(payload["enable_verified_delete"])
        self.assertEqual(payload["summary"]["allow"], 1)
        self.assertEqual(len(payload["items"]), 1)
        self.assertEqual(payload["items"][0]["task_name"], "API 任务")

        record_id = payload["items"][0]["record_id"]
        response = self.client.post(f"/api/deletions/{record_id}/dismiss")
        self.assertEqual(response.status_code, 200)
        self.assertTrue(response.get_json()["success"])
        self.assertEqual(
            self.app_scheduler.db.get_delete_record_v2(record_id)["state"], "DISMISSED"
        )
        self.assertTrue((source / "a.mkv").exists())

        response = self.client.post("/api/deletions/999999/dismiss")
        self.assertEqual(response.status_code, 404)

    def test_system_settings_toggle_persists(self):
        response = self.client.post(
            "/api/settings/system", json={"enable_verified_delete": True}
        )
        self.assertEqual(response.status_code, 200)
        self.assertTrue(response.get_json()["config"]["enable_verified_delete"])

        saved = json.loads(
            (self.config_dir / "system.json").read_text(encoding="utf-8")
        )
        self.assertTrue(saved["enable_verified_delete"])

        response = self.client.post(
            "/api/settings/system", json={"enable_verified_delete": "false"}
        )
        self.assertFalse(response.get_json()["config"]["enable_verified_delete"])

    def test_execute_requires_switch_and_deletes_when_enabled(self):
        task, source, target = self._make_task()

        response = self.client.post("/api/deletions/execute", json={})
        self.assertEqual(response.status_code, 409)
        body = response.get_json()
        self.assertFalse(body["success"])
        self.assertEqual(body["code"], "VERIFIED_DELETE_DISABLED")
        self.assertTrue((source / "a.mkv").exists())

        self.client.post("/api/settings/system", json={"enable_verified_delete": True})
        response = self.client.post(
            "/api/deletions/execute", json={"task_id": task.id}
        )
        self.assertEqual(response.status_code, 200)
        body = response.get_json()
        self.assertEqual(body["stats"]["deleted"], 1, body)
        self.assertFalse((source / "a.mkv").exists())

        response = self.client.post(
            "/api/deletions/execute", json={"task_id": "missing-task"}
        )
        self.assertEqual(response.status_code, 404)

if __name__ == "__main__":
    unittest.main(verbosity=2)