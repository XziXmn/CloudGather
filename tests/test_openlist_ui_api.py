"""OpenList 连接中心接口、Token 规范化与新版 UI 完整性测试。"""

import shutil
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from core.openlist_client import OpenListClient
from main import create_app


class _FakeResp:
    def __init__(self, status_code=200, payload=None):
        self.status_code = status_code
        self._payload = payload or {}

    def json(self):
        return self._payload


class OpenListUiAndApiTests(unittest.TestCase):
    def setUp(self):
        self.temp_dir = Path(tempfile.mkdtemp(prefix="cg_ol_ui_"))
        self.app = create_app(
            config_dir=str(self.temp_dir / "config"),
            log_dir=str(self.temp_dir / "logs"),
            start_scheduler=False,
            enable_scheduler_lock=False,
        )
        self.store = self.app.extensions["cloudgather"]
        self.client = self.app.test_client()

    def tearDown(self):
        try:
            self.store["cleanup"]()
        finally:
            shutil.rmtree(self.temp_dir, ignore_errors=True)

    def test_openlist_client_sends_raw_token_without_bearer(self):
        client = OpenListClient("http://127.0.0.1:5244", token="Bearer  alist-secret-123 ")
        headers = client._get_headers()
        self.assertEqual(headers["Authorization"], "alist-secret-123")

    def test_test_endpoint_rejects_guest_fallback_and_returns_user_info(self):
        with mock.patch("api.settings.requests.get") as mock_get:
            mock_get.return_value = _FakeResp(
                200, {"code": 200, "data": {"username": "guest", "role": 1}}
            )
            resp = self.client.post(
                "/api/settings/openlist/test",
                json={"url": "http://127.0.0.1:5244", "token": "bad-token"},
            )
            self.assertEqual(resp.status_code, 200)
            data = resp.get_json()
            self.assertFalse(data["success"])
            self.assertIn("游客", data["error"])
            self.assertEqual(mock_get.call_args.kwargs["headers"]["Authorization"], "bad-token")

            mock_get.return_value = _FakeResp(
                200,
                {"code": 200, "data": {"username": "admin", "base_path": "/", "role": 2, "permission": 255}},
            )
            resp2 = self.client.post(
                "/api/settings/openlist/test",
                json={"url": "http://127.0.0.1:5244", "token": "Bearer valid-tok"},
            )
            data2 = resp2.get_json()
            self.assertTrue(data2["success"])
            self.assertEqual(data2["user"]["username"], "admin")
            self.assertIsInstance(data2["latency_ms"], int)
            self.assertEqual(mock_get.call_args.kwargs["headers"]["Authorization"], "valid-tok")

    def test_openlist_browse_states_and_security(self):
        # 未配置时返回 configured=False
        resp = self.client.get("/api/openlist/browse")
        self.assertEqual(resp.status_code, 200)
        data = resp.get_json()
        self.assertTrue(data["success"])
        self.assertFalse(data["configured"])

        # 路径越界拒绝
        bad = self.client.get("/api/openlist/browse?path=/foo/../etc")
        self.assertEqual(bad.status_code, 400)

        # 保存配置并验证目录优先排序
        self.client.post(
            "/api/settings/openlist",
            json={"url": "http://127.0.0.1:5244", "token": "tok-1"},
        )
        fake_payload = {
            "total": 3,
            "content": [
                {"name": "readme.txt", "is_dir": False, "size": 12, "modified": "2026-12-01T00:00:00Z"},
                {"name": "光鸭网盘", "is_dir": True, "size": 0, "modified": ""},
                {"name": "123网盘", "is_dir": True, "size": 0, "modified": ""},
            ],
        }
        with mock.patch.object(OpenListClient, "list_dir_strict", return_value=(fake_payload, None)) as mock_list:
            ok_resp = self.client.get("/api/openlist/browse?path=/&refresh=true")
            self.assertEqual(ok_resp.status_code, 200)
            ok_data = ok_resp.get_json()
            self.assertTrue(ok_data["configured"])
            self.assertTrue(ok_data["connected"])
            self.assertEqual([item["name"] for item in ok_data["items"]], ["123网盘", "光鸭网盘", "readme.txt"])
            mock_list.assert_called_once_with("/", page=1, per_page=200, refresh=True)

        # Bot 凭据禁止访问管理浏览路由
        forbidden = self.client.get(
            "/api/openlist/browse",
            headers={"Authorization": "Bearer cgbot_invalid"},
        )
        self.assertEqual(forbidden.status_code, 403)

    def test_index_html_serves_v4_assets_and_no_cdn(self):
        resp = self.client.get("/")
        self.assertEqual(resp.status_code, 200)
        html = resp.get_data(as_text=True)
        assets = (
            "/static/v4-base.css",
            "/static/v4-themes.css",
            "/static/v4-views.css",
            "/static/v4-scenes.js",
            "/static/v4-pages.js",
            "/static/v4-app.js",
        )
        for token in (*assets, "<dialog", "CloudGather"):
            self.assertIn(token, html, f"missing token in index.html: {token}")

        self.assertNotIn("cdn.tailwindcss.com", html)
        self.assertNotIn("font-awesome", html)

        for asset in assets:
            asset_resp = self.client.get(asset)
            self.assertEqual(asset_resp.status_code, 200, f"failed to serve {asset}")
            asset_resp.close()

    def test_update_task_schedule_type_and_cron(self):
        src_dir = self.temp_dir / "src"
        dst_dir = self.temp_dir / "dst"
        src_dir.mkdir(parents=True, exist_ok=True)
        dst_dir.mkdir(parents=True, exist_ok=True)

        create_resp = self.client.post(
            "/api/tasks",
            json={
                "name": "测试调度切换",
                "source_path": str(src_dir),
                "target_path": str(dst_dir),
                "schedule_type": "INTERVAL",
                "interval": 3600,
                "sync_mode": "INCREMENTAL",
            },
        )
        self.assertIn(create_resp.status_code, (200, 201))
        task_id = create_resp.get_json()["task"]["id"]

        update_resp = self.client.put(
            f"/api/tasks/{task_id}",
            json={
                "schedule_type": "CRON",
                "cron_expression": "15 3 * * *",
            },
        )
        self.assertEqual(update_resp.status_code, 200)
        updated = update_resp.get_json()["task"]
        self.assertEqual(updated["schedule_type"], "CRON")
        self.assertEqual(updated["cron_expression"], "15 3 * * *")

        bad_resp = self.client.put(
            f"/api/tasks/{task_id}",
            json={
                "schedule_type": "CRON",
                "cron_expression": "invalid cron",
            },
        )
        self.assertEqual(bad_resp.status_code, 400)


if __name__ == "__main__":
    unittest.main(verbosity=2)
