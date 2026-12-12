"""v0.7.1 智能 Bot 只读接入测试。

运行方式：
    .\\.venv\\Scripts\\python.exe tests/test_v071_bot_readonly.py
"""

import json
import sys
import tempfile
import unittest
from datetime import datetime
from pathlib import Path

PROJECT_ROOT = Path(__file__).resolve().parents[1]
if str(PROJECT_ROOT) not in sys.path:
    sys.path.insert(0, str(PROJECT_ROOT))

import main as main_module
from core.mcp_stdio import handle_jsonrpc_message
from core.models import StrmTask, SyncTask, TaskStatus


class FakeStorageHealth:
    """记录探测调用；健康接口绝不能触发它。"""

    def __init__(self, raw_path: str):
        self.raw_path = raw_path
        self.probe_calls = 0

    def probe_task(self, task):
        self.probe_calls += 1
        raise AssertionError("health 接口不允许触发挂载探测")

    def probe_local_path(self, *args, **kwargs):
        self.probe_calls += 1
        raise AssertionError("health 接口不允许触发挂载探测")

    def get_snapshot(self):
        return [{
            "storage_id": self.raw_path,
            "state": "HEALTHY",
            "code": "OK",
            "failures": 0,
            "checked_at": datetime.now().isoformat(),
            "path": self.raw_path,
            "mount_point": "/mnt/secret-mount",
            "mount_source": "nas:/secret-source",
        }]


class BotTestCase(unittest.TestCase):
    def setUp(self):
        self._temp = tempfile.TemporaryDirectory()
        self.temp_dir = Path(self._temp.name)
        self.config_dir = self.temp_dir / "config"
        self.app = main_module.create_app(
            config_dir=str(self.config_dir),
            log_dir=str(self.temp_dir / "logs"),
            start_scheduler=False,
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

    def enable(self, rate: int = 60):
        self.bot_auth.update_settings(enabled=True, rate_limit_per_minute=rate)

    def make_principal(self, scopes=None, tasks=None):
        return self.bot_auth.create_principal(
            "tester", scopes=scopes, allowed_task_ids=tasks if tasks is not None else ["*"]
        )

    def headers(self, token: str) -> dict:
        return {"Authorization": f"Bearer {token}"}

    def add_sync_task(self, name: str, with_file: bool = False) -> SyncTask:
        source = self.temp_dir / f"src_{name}"
        target = self.temp_dir / f"dst_{name}"
        source.mkdir(parents=True, exist_ok=True)
        target.mkdir(parents=True, exist_ok=True)
        if with_file:
            (source / "a.txt").write_text("payload", encoding="utf-8")
        task = SyncTask(
            name=name, source_path=str(source), target_path=str(target),
            interval=3600, rule_not_exists=True,
        )
        self.scheduler.tasks[task.id] = task
        self.scheduler.save_tasks()
        return task

    def add_run(self, run_id: str, task: SyncTask, task_type: str = "sync", state: str = None):
        ok, code, run = self.scheduler.db.enqueue_run_atomic(
            run_id=run_id, task_id=task.id, task_type=task_type,
            trigger_source="manual",
        )
        self.assertTrue(ok, code)
        if state:
            self.scheduler.db.update_run_state(run_id, state)
        return run

    # ---------- 1. 默认关闭与凭据校验 ----------

    def test_default_disabled_and_missing_token(self):
        disabled = self.client.get("/api/bot/v1/health")
        self.assertEqual(disabled.status_code, 403)
        self.assertEqual(disabled.get_json()["error"]["code"], "BOT_DISABLED")

        self.enable()
        missing = self.client.get("/api/bot/v1/health")
        self.assertEqual(missing.status_code, 401)
        self.assertEqual(missing.get_json()["error"]["code"], "MISSING_TOKEN")

        invalid = self.client.get(
            "/api/bot/v1/health", headers=self.headers("cgbot_not-a-real-token")
        )
        self.assertEqual(invalid.status_code, 401)
        self.assertEqual(invalid.get_json()["error"]["code"], "INVALID_TOKEN")

        principal, token = self.make_principal()
        in_query = self.client.get(
            f"/api/bot/v1/health?token={token}", headers=self.headers(token)
        )
        self.assertEqual(in_query.status_code, 401)
        self.assertEqual(
            in_query.get_json()["error"]["code"], "TOKEN_IN_QUERY_FORBIDDEN"
        )

    # ---------- 2. 凭据生命周期 ----------

    def test_token_never_stored_in_plaintext_and_rotation(self):
        self.enable()
        principal, token = self.make_principal()

        raw = (self.config_dir / "bot_config.json").read_text(encoding="utf-8")
        self.assertNotIn(token, raw)
        self.assertNotIn("token_hash", json.dumps(principal))
        self.assertIn("token_hash", raw)

        ok = self.client.get("/api/bot/v1/health", headers=self.headers(token))
        self.assertEqual(ok.status_code, 200)

        rotated_principal, new_token = self.bot_auth.rotate_principal(principal["id"])
        self.assertNotEqual(new_token, token)

        old = self.client.get("/api/bot/v1/health", headers=self.headers(token))
        self.assertEqual(old.status_code, 401)
        fresh = self.client.get("/api/bot/v1/health", headers=self.headers(new_token))
        self.assertEqual(fresh.status_code, 200)

        self.bot_auth.revoke_principal(principal["id"])
        revoked = self.client.get(
            "/api/bot/v1/health", headers=self.headers(new_token)
        )
        self.assertEqual(revoked.status_code, 401)
        self.assertEqual(revoked.get_json()["error"]["code"], "TOKEN_REVOKED")

    # ---------- 3. 权限与任务白名单 ----------

    def test_scope_and_task_whitelist(self):
        self.enable()
        task_a = self.add_sync_task("alpha")
        task_b = self.add_sync_task("beta")
        run_b = self.add_run("run_beta", task_b)

        health_only, health_token = self.make_principal(scopes=["health:read"])
        no_tasks_scope = self.client.get(
            "/api/bot/v1/tasks", headers=self.headers(health_token)
        )
        self.assertEqual(no_tasks_scope.status_code, 403)
        self.assertEqual(
            no_tasks_scope.get_json()["error"]["code"], "INSUFFICIENT_SCOPE"
        )

        # 恢复限流窗口，避免上一个主体的请求影响本用例
        self.bot_auth.update_settings(rate_limit_per_minute=600)

        limited, limited_token = self.make_principal(tasks=[task_a.id])
        listing = self.client.get("/api/bot/v1/tasks", headers=self.headers(limited_token))
        self.assertEqual(listing.status_code, 200)
        ids = {item["task_id"] for item in listing.get_json()["tasks"]}
        self.assertEqual(ids, {task_a.id})

        hidden_task = self.client.get(
            f"/api/bot/v1/tasks/{task_b.id}", headers=self.headers(limited_token)
        )
        self.assertEqual(hidden_task.status_code, 404)
        hidden_run = self.client.get(
            f"/api/bot/v1/runs/{run_b['run_id']}", headers=self.headers(limited_token)
        )
        self.assertEqual(hidden_run.status_code, 404)

    # ---------- 4. 脱敏与无同步 I/O ----------

    def test_health_and_responses_are_redacted(self):
        self.enable()
        task = self.add_sync_task("redact")
        run = self.add_run("run_redact", task, state="SUCCEEDED")
        strm = StrmTask(
            name="strm-redact",
            source_dir="/Movies",
            target_dir=str(self.temp_dir / "strm-out"),
            openlist_password="super-secret-password",
            openlist_token="super-secret-token",
        )
        self.scheduler.strm_tasks[strm.id] = strm

        fake = FakeStorageHealth(str(self.temp_dir / "src_redact"))
        self.scheduler.storage_health = fake

        principal, token = self.make_principal()
        health = self.client.get("/api/bot/v1/health", headers=self.headers(token))
        self.assertEqual(health.status_code, 200)
        self.assertEqual(fake.probe_calls, 0)

        health_body = json.dumps(health.get_json(), ensure_ascii=False)
        self.assertNotIn(fake.raw_path, health_body)
        self.assertNotIn("/mnt/secret-mount", health_body)
        self.assertNotIn("nas:/secret-source", health_body)

        tasks = self.client.get("/api/bot/v1/tasks", headers=self.headers(token))
        tasks_body = json.dumps(tasks.get_json(), ensure_ascii=False)
        for secret in (
            task.source_path, task.target_path,
            "super-secret-password", "super-secret-token",
            "_snapshot", "token_hash",
        ):
            self.assertNotIn(secret, tasks_body)

        detail = self.client.get(
            f"/api/bot/v1/tasks/{task.id}", headers=self.headers(token)
        )
        detail_body = json.dumps(detail.get_json(), ensure_ascii=False)
        self.assertNotIn(task.source_path, detail_body)
        self.assertNotIn(task.target_path, detail_body)

        run_resp = self.client.get(
            f"/api/bot/v1/runs/{run['run_id']}", headers=self.headers(token)
        )
        self.assertEqual(run_resp.status_code, 200)
        run_body = json.dumps(run_resp.get_json(), ensure_ascii=False)
        self.assertNotIn(task.source_path, run_body)
        self.assertNotIn(task.target_path, run_body)
        self.assertEqual(run_resp.get_json()["state"], "succeeded")

    def test_name_ambiguity_and_unknown_parameters(self):
        self.enable()
        self.add_sync_task("同名任务")
        self.add_sync_task("同名任务")

        principal, token = self.make_principal()
        listing = self.client.get(
            "/api/bot/v1/tasks?name=同名", headers=self.headers(token)
        )
        self.assertEqual(listing.status_code, 200)
        payload = listing.get_json()
        self.assertTrue(payload["ambiguous"])
        self.assertEqual(payload["count"], 2)

        unknown = self.client.get(
            "/api/bot/v1/tasks?foo=1", headers=self.headers(token)
        )
        self.assertEqual(unknown.status_code, 400)
        self.assertEqual(unknown.get_json()["error"]["code"], "UNKNOWN_PARAMETER")

        bad_type = self.client.get(
            "/api/bot/v1/tasks?type=other", headers=self.headers(token)
        )
        self.assertEqual(bad_type.status_code, 400)

    # ---------- 5. 限流 ----------

    def test_rate_limit_returns_429_with_retry_after(self):
        self.enable(rate=2)
        principal, token = self.make_principal()

        first = self.client.get("/api/bot/v1/health", headers=self.headers(token))
        second = self.client.get("/api/bot/v1/health", headers=self.headers(token))
        third = self.client.get("/api/bot/v1/health", headers=self.headers(token))

        self.assertEqual(first.status_code, 200)
        self.assertEqual(second.status_code, 200)
        self.assertEqual(third.status_code, 429)
        self.assertEqual(third.get_json()["error"]["code"], "RATE_LIMITED")
        self.assertIn("Retry-After", third.headers)
        self.assertGreaterEqual(int(third.headers["Retry-After"]), 1)

    # ---------- 6. 路由隔离 ----------

    def test_route_isolation(self):
        self.enable()
        principal, token = self.make_principal()

        for path in ("/api/tasks", "/api/settings/openlist", "/api/directories"):
            response = self.client.get(path, headers=self.headers(token))
            self.assertEqual(response.status_code, 403, path)
            self.assertEqual(
                response.get_json()["error"], "BOT_TOKEN_NOT_ALLOWED_ON_ADMIN_ROUTE"
            )

        bot_app = main_module.create_bot_app(
            self.scheduler, self.bot_auth, version="test"
        )
        bot_client = bot_app.test_client()
        for path in ("/api/tasks", "/api/settings/openlist", "/api/directories"):
            self.assertEqual(bot_client.get(path).status_code, 404, path)

    # ---------- 7. OpenAPI ----------

    def test_openapi_document(self):
        self.enable()
        principal, token = self.make_principal()
        response = self.client.get(
            "/api/bot/v1/openapi.json", headers=self.headers(token)
        )
        self.assertEqual(response.status_code, 200)
        spec = response.get_json()
        self.assertEqual(spec["openapi"], "3.1.0")
        self.assertEqual(
            set(spec["paths"].keys()),
            {"/health", "/tasks", "/tasks/{task_id}", "/runs/{run_id}"},
        )

    # ---------- 8. MCP stdio ----------

    def test_mcp_stdio_tools(self):
        self.enable()
        task = self.add_sync_task("mcp")
        self.add_run("run_mcp", task)
        principal, token = self.make_principal(tasks=[task.id])

        init = handle_jsonrpc_message(
            {"jsonrpc": "2.0", "id": 1, "method": "initialize"},
            self.scheduler, self.bot_auth, token,
        )
        self.assertEqual(init["result"]["protocolVersion"], "2024-11-05")

        tools = handle_jsonrpc_message(
            {"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
            self.scheduler, self.bot_auth, token,
        )
        names = {tool["name"] for tool in tools["result"]["tools"]}
        self.assertEqual(names, {"get_health", "list_tasks", "get_task", "get_run"})

        health = handle_jsonrpc_message(
            {"jsonrpc": "2.0", "id": 3, "method": "tools/call",
             "params": {"name": "get_health", "arguments": {}}},
            self.scheduler, self.bot_auth, token,
        )
        self.assertFalse(health["result"]["isError"])

        hidden = handle_jsonrpc_message(
            {"jsonrpc": "2.0", "id": 4, "method": "tools/call",
             "params": {"name": "get_task", "arguments": {"task_id": "nope"}}},
            self.scheduler, self.bot_auth, token,
        )
        self.assertTrue(hidden["result"]["isError"])
        self.assertIn("NOT_FOUND", hidden["result"]["content"][0]["text"])

        invalid = handle_jsonrpc_message(
            {"jsonrpc": "2.0", "id": 5, "method": "tools/call",
             "params": {"name": "get_task", "arguments": {"task_id": task.id, "x": 1}}},
            self.scheduler, self.bot_auth, token,
        )
        self.assertTrue(invalid["result"]["isError"])
        self.assertIn("INVALID_ARGUMENTS", invalid["result"]["content"][0]["text"])

        bad_token = handle_jsonrpc_message(
            {"jsonrpc": "2.0", "id": 6, "method": "tools/call",
             "params": {"name": "get_health", "arguments": {}}},
            self.scheduler, self.bot_auth, "cgbot_wrong",
        )
        self.assertTrue(bad_token["result"]["isError"])

    # ---------- 9. 管理端设置 API ----------

    def test_admin_settings_api(self):
        listing = self.client.get("/api/settings/bot")
        self.assertEqual(listing.status_code, 200)
        self.assertNotIn("token_hash", json.dumps(listing.get_json()))

        enabled = self.client.post(
            "/api/settings/bot", json={"enabled": True, "rate_limit_per_minute": 120}
        )
        self.assertEqual(enabled.status_code, 200, enabled.get_json())
        self.assertTrue(enabled.get_json()["enabled"])
        self.assertEqual(enabled.get_json()["rate_limit_per_minute"], 120)

        bad_rate = self.client.post(
            "/api/settings/bot", json={"rate_limit_per_minute": 9999}
        )
        self.assertEqual(bad_rate.status_code, 400)

        created = self.client.post(
            "/api/settings/bot/principals",
            json={"name": "api-created", "allowed_task_ids": "*"},
        )
        self.assertEqual(created.status_code, 200, created.get_json())
        principal = created.get_json()["principal"]
        token = created.get_json()["token"]
        self.assertTrue(token.startswith("cgbot_"))
        self.assertNotIn("token_hash", json.dumps(principal))

        rotated = self.client.post(
            f"/api/settings/bot/principals/{principal['id']}/rotate"
        )
        self.assertEqual(rotated.status_code, 200, rotated.get_json())
        self.assertNotEqual(rotated.get_json()["token"], token)

        revoked = self.client.post(
            f"/api/settings/bot/principals/{principal['id']}/revoke"
        )
        self.assertEqual(revoked.status_code, 200)
        self.assertTrue(revoked.get_json()["principal"]["revoked"])

        removed = self.client.delete(
            f"/api/settings/bot/principals/{principal['id']}"
        )
        self.assertEqual(removed.status_code, 200)

        missing = self.client.delete(
            f"/api/settings/bot/principals/{principal['id']}"
        )
        self.assertEqual(missing.status_code, 404)


if __name__ == "__main__":
    unittest.main(verbosity=2)
