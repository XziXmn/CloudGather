"""v0.9.0 智能 Bot 受限写入测试。

覆盖：写开关、幂等键、字段白名单、高风险与版本校验、消费前二次复核、
真实复制执行、MCP 工具动态暴露、OpenAPI 动态暴露与审计脱敏。

运行方式：
    .\\.venv\\Scripts\\python.exe tests/test_v090_bot_write.py
"""

import json
import sys
import tempfile
import time
import unittest
import uuid
from pathlib import Path

PROJECT_ROOT = Path(__file__).resolve().parents[1]
if str(PROJECT_ROOT) not in sys.path:
    sys.path.insert(0, str(PROJECT_ROOT))

import main as main_module
from core.bot_auth import ALL_SCOPES, READ_SCOPES, WRITE_SCOPES
from core.mcp_stdio import handle_jsonrpc_message
from core.models import RunState, StrmTask, SyncTask, TaskStatus

READ_PATHS = {"/health", "/tasks", "/tasks/{task_id}", "/runs/{run_id}"}
WRITE_PATH = "/tasks/{task_id}/runs"


def wait_for(predicate, timeout: float = 30.0, interval: float = 0.1) -> bool:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if predicate():
            return True
        time.sleep(interval)
    return False


class BotWriteTestBase(unittest.TestCase):
    """共用夹具：临时目录 + 独立 app + 读写两种凭据。"""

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

        writer, self.write_token = self.bot_auth.create_principal(
            "writer", scopes=list(ALL_SCOPES), allowed_task_ids=["*"]
        )
        self.writer_id = writer["id"]
        reader, self.read_token = self.bot_auth.create_principal(
            "reader", scopes=list(READ_SCOPES), allowed_task_ids=["*"]
        )
        self.reader_id = reader["id"]

    def tearDown(self):
        try:
            self.store["cleanup"]()
        except Exception:
            pass
        self._temp.cleanup()

    # ---------- 辅助 ----------

    def enable(self, write: bool = True):
        return self.bot_auth.update_settings(
            enabled=True, write_enabled=write, rate_limit_per_minute=600
        )

    def add_sync_task(self, name: str = None, with_file: bool = False, **kwargs):
        name = name or f"task_{uuid.uuid4().hex[:6]}"
        source = self.temp_dir / f"src_{name}"
        target = self.temp_dir / f"dst_{name}"
        source.mkdir(parents=True, exist_ok=True)
        target.mkdir(parents=True, exist_ok=True)
        if with_file:
            (source / "a.txt").write_text("cloudgather-v090", encoding="utf-8")
        kwargs.setdefault("interval", 3600)
        kwargs.setdefault("rule_not_exists", True)
        task = SyncTask(
            name=name, source_path=str(source), target_path=str(target), **kwargs
        )
        self.scheduler.tasks[task.id] = task
        self.scheduler.save_tasks()
        return task, source, target

    def add_strm_task(self, name: str = None):
        name = name or f"strm_{uuid.uuid4().hex[:6]}"
        source = self.temp_dir / f"strm_src_{name}"
        target = self.temp_dir / f"strm_dst_{name}"
        source.mkdir(parents=True, exist_ok=True)
        target.mkdir(parents=True, exist_ok=True)
        task = StrmTask(name=name, source_dir=str(source), target_dir=str(target))
        self.scheduler.strm_tasks[task.id] = task
        self.scheduler.save_strm_tasks()
        return task

    def post_start(self, task_id: str, key: str = "key-1", body=None,
                   token: str = None, query: str = ""):
        headers = {"Authorization": f"Bearer {token or self.write_token}"}
        if key is not None:
            headers["Idempotency-Key"] = key
        payload = body if body is not None else {}
        return self.client.post(
            f"/api/bot/v1/tasks/{task_id}/runs{query}", json=payload, headers=headers
        )

    def post_start_raw(self, task_id: str, data: bytes, key: str = "raw-key"):
        headers = {
            "Authorization": f"Bearer {self.write_token}",
            "Idempotency-Key": key,
            "Content-Type": "application/json",
        }
        return self.client.post(
            f"/api/bot/v1/tasks/{task_id}/runs", data=data, headers=headers
        )

    def error_code(self, response) -> str:
        body = response.get_json() or {}
        return (body.get("error") or {}).get("code") or ""

    def audit_items(self, **params) -> list:
        response = self.client.get("/api/settings/bot/audit", query_string=params)
        self.assertEqual(response.status_code, 200, response.get_json())
        return response.get_json()["items"]


class BotWriteValidationTests(BotWriteTestBase):
    """写开关、参数校验、高风险拒绝与只读兼容。"""

    def test_write_switch_defaults_off(self):
        self.bot_auth.update_settings(enabled=True)
        task, _source, _target = self.add_sync_task()

        response = self.post_start(task.id, key="k-off")
        self.assertEqual(response.status_code, 403, response.get_json())
        self.assertEqual(self.error_code(response), "BOT_WRITE_DISABLED")

        # 只读凭据在写开关关闭时同样返回 BOT_WRITE_DISABLED（写开关优先于 scope）
        response = self.post_start(task.id, key="k-off", token=self.read_token)
        self.assertEqual(response.status_code, 403)
        self.assertEqual(self.error_code(response), "BOT_WRITE_DISABLED")

        # 只读接口不受影响
        self.assertEqual(
            self.client.get(
                "/api/bot/v1/health",
                headers={"Authorization": f"Bearer {self.read_token}"},
            ).status_code,
            200,
        )

    def test_read_only_principal_insufficient_scope(self):
        self.enable(write=True)
        task, _source, _target = self.add_sync_task()

        response = self.post_start(task.id, key="k-scope", token=self.read_token)
        self.assertEqual(response.status_code, 403, response.get_json())
        self.assertEqual(self.error_code(response), "INSUFFICIENT_SCOPE")

        # 写凭据缺少 runs:start 时也应被拒绝
        principal, token = self.bot_auth.create_principal(
            "tasks-only", scopes=["tasks:read"], allowed_task_ids=["*"]
        )
        response = self.post_start(task.id, key="k-scope2", token=token)
        self.assertEqual(response.status_code, 403)
        self.assertEqual(self.error_code(response), "INSUFFICIENT_SCOPE")

    def test_idempotency_key_validation(self):
        self.enable(write=True)
        task, _source, _target = self.add_sync_task()

        response = self.post_start(task.id, key=None)
        self.assertEqual(response.status_code, 400, response.get_json())
        self.assertEqual(self.error_code(response), "MISSING_IDEMPOTENCY_KEY")

        response = self.post_start(task.id, key="")
        self.assertEqual(response.status_code, 400)
        self.assertEqual(self.error_code(response), "MISSING_IDEMPOTENCY_KEY")

        response = self.post_start(task.id, key="has space")
        self.assertEqual(response.status_code, 400)
        self.assertEqual(self.error_code(response), "INVALID_IDEMPOTENCY_KEY")

        response = self.post_start(task.id, key="k" * 129)
        self.assertEqual(response.status_code, 400)
        self.assertEqual(self.error_code(response), "INVALID_IDEMPOTENCY_KEY")

        # 128 字符合法：校验通过后落到调度器不可用
        response = self.post_start(task.id, key="k" * 128)
        self.assertEqual(response.status_code, 503, response.get_json())
        self.assertEqual(self.error_code(response), "SCHEDULER_UNAVAILABLE")

    def test_body_field_whitelist(self):
        self.enable(write=True)
        task, _source, _target = self.add_sync_task()

        for payload in (
            {"overwrite_existing": True},
            {"delete_source": True},
            {"source_path": "/tmp/evil"},
            {"copy_mode": "HARDLINK"},
        ):
            response = self.post_start(task.id, key="k-body", body=payload)
            self.assertEqual(response.status_code, 400, payload)
            self.assertEqual(self.error_code(response), "UNKNOWN_PARAMETER", payload)

        for payload in (
            {"reason": 5},
            {"reason": "x" * 201},
            {"expected_revision": 0},
            {"expected_revision": True},
            {"expected_revision": "2"},
            {"expected_revision": 1.5},
        ):
            response = self.post_start(task.id, key="k-param", body=payload)
            self.assertEqual(response.status_code, 400, payload)
            self.assertEqual(self.error_code(response), "INVALID_PARAMETER", payload)

        response = self.post_start_raw(task.id, b'["not", "object"]')
        self.assertEqual(response.status_code, 400)
        self.assertEqual(self.error_code(response), "INVALID_BODY")

        response = self.post_start_raw(task.id, b"{not json")
        self.assertEqual(response.status_code, 400)
        self.assertEqual(self.error_code(response), "INVALID_BODY")

        # 合法参数通过校验
        response = self.post_start(
            task.id, key="k-ok", body={"reason": "深夜补档", "expected_revision": task.revision}
        )
        self.assertEqual(response.status_code, 503, response.get_json())
        self.assertEqual(self.error_code(response), "SCHEDULER_UNAVAILABLE")

    def test_unknown_query_and_not_found(self):
        self.enable(write=True)
        task, _source, _target = self.add_sync_task()

        response = self.post_start(task.id, key="k-q", query="?dry_run=1")
        self.assertEqual(response.status_code, 400)
        self.assertEqual(self.error_code(response), "UNKNOWN_PARAMETER")

        response = self.post_start("missing-task", key="k-404")
        self.assertEqual(response.status_code, 404)
        self.assertEqual(self.error_code(response), "NOT_FOUND")

        # 未授权的已存在任务同样 404，避免泄露存在性
        principal, token = self.bot_auth.create_principal(
            "limited", scopes=list(ALL_SCOPES), allowed_task_ids=["other-task"]
        )
        response = self.post_start(task.id, key="k-unauth", token=token)
        self.assertEqual(response.status_code, 404)
        self.assertEqual(self.error_code(response), "NOT_FOUND")

    def test_high_risk_disabled_and_revision(self):
        self.enable(write=True)

        delete_task, _s, _t = self.add_sync_task("del", delete_source=True)
        response = self.post_start(delete_task.id, key="k-del")
        self.assertEqual(response.status_code, 403, response.get_json())
        self.assertEqual(self.error_code(response), "HIGH_RISK_TASK")

        overwrite_task, _s, _t = self.add_sync_task("ovr", overwrite_existing=True)
        response = self.post_start(overwrite_task.id, key="k-ovr")
        self.assertEqual(response.status_code, 403)
        self.assertEqual(self.error_code(response), "HIGH_RISK_TASK")

        hardlink_task, _s, _t = self.add_sync_task("hard", copy_mode="HARDLINK")
        response = self.post_start(hardlink_task.id, key="k-hard")
        self.assertEqual(response.status_code, 403)
        self.assertEqual(self.error_code(response), "HIGH_RISK_TASK")

        strm_task = self.add_strm_task()
        response = self.post_start(strm_task.id, key="k-strm")
        self.assertEqual(response.status_code, 403, response.get_json())
        self.assertEqual(self.error_code(response), "HIGH_RISK_TASK")

        disabled_task, _s, _t = self.add_sync_task("disabled", enabled=False)
        response = self.post_start(disabled_task.id, key="k-dis")
        self.assertEqual(response.status_code, 403, response.get_json())
        self.assertEqual(self.error_code(response), "TASK_DISABLED")

        normal_task, _s, _t = self.add_sync_task("normal")
        response = self.post_start(
            normal_task.id, key="k-rev", body={"expected_revision": normal_task.revision + 1}
        )
        self.assertEqual(response.status_code, 409, response.get_json())
        self.assertEqual(self.error_code(response), "REVISION_MISMATCH")

    def test_openapi_dynamic_exposure(self):
        self.bot_auth.update_settings(enabled=True, write_enabled=False)
        response = self.client.get(
            "/api/bot/v1/openapi.json",
            headers={"Authorization": f"Bearer {self.read_token}"},
        )
        self.assertEqual(response.status_code, 200)
        spec = response.get_json()
        self.assertEqual(set(spec["paths"].keys()), READ_PATHS)

        self.bot_auth.update_settings(enabled=True, write_enabled=True)
        response = self.client.get(
            "/api/bot/v1/openapi.json",
            headers={"Authorization": f"Bearer {self.write_token}"},
        )
        self.assertEqual(response.status_code, 200)
        spec = response.get_json()
        self.assertEqual(set(spec["paths"].keys()), READ_PATHS | {WRITE_PATH})
        operation = spec["paths"][WRITE_PATH]["post"]
        self.assertEqual(operation["operationId"], "start_run")
        header_names = {item["name"] for item in operation["parameters"]}
        self.assertIn("Idempotency-Key", header_names)
        body_schema = operation["requestBody"]["content"]["application/json"]["schema"]
        self.assertFalse(body_schema["additionalProperties"])
        self.assertEqual(set(body_schema["properties"].keys()), {"reason", "expected_revision"})

    def test_route_isolation_and_audit_redaction(self):
        self.enable(write=True)
        task, _source, _target = self.add_sync_task()

        # Bot 凭据严禁访问管理接口
        response = self.client.get(
            "/api/settings/bot/audit",
            headers={"Authorization": f"Bearer {self.write_token}"},
        )
        self.assertEqual(response.status_code, 403)
        self.assertEqual(
            (response.get_json() or {}).get("error"), "BOT_TOKEN_NOT_ALLOWED_ON_ADMIN_ROUTE"
        )
        response = self.client.get(
            "/api/tasks", headers={"Authorization": f"Bearer {self.write_token}"}
        )
        self.assertEqual(response.status_code, 403)

        # 含 cgbot_ 的幂等键必须被整体脱敏
        raw_key = "cgbot_abcdefghijklmnop"
        response = self.post_start(task.id, key=raw_key)
        self.assertEqual(response.status_code, 503, response.get_json())

        items = self.audit_items(limit=50)
        self.assertTrue(items)
        blob = json.dumps(items, ensure_ascii=False)
        self.assertNotIn("cgbot_", blob)
        self.assertNotIn("token_hash", blob)
        self.assertNotIn(self.write_token, blob)
        self.assertNotIn(self.read_token, blob)
        redacted = [item for item in items if item.get("idempotency_key") == "[REDACTED]"]
        self.assertTrue(redacted)


class BotWritePrecheckTests(BotWriteTestBase):
    """消费前二次复核：直接驱动 _prepare_run，避免线程竞态。"""

    def setUp(self):
        super().setUp()
        self.enable(write=True)
        self.task, self.source, self.target = self.add_sync_task(with_file=True)

    def make_bot_run(self, key: str, revision: int = None) -> str:
        run_id = f"run_pre_{uuid.uuid4().hex[:10]}"
        ok, code, _run = self.scheduler.db.enqueue_run_atomic(
            run_id=run_id,
            task_id=self.task.id,
            task_type="sync",
            trigger_source="bot",
            config_revision=self.task.revision if revision is None else revision,
            options={"_idempotency_key": key},
            requested_by=self.writer_id,
            idempotency_key=key,
            principal=self.writer_id,
            request_hash=f"hash-{key}",
        )
        self.assertTrue(ok, code)
        self.task.update_status(TaskStatus.QUEUED)
        return run_id

    def assert_cancelled(self, run_id: str, expected_code: str):
        proceed, _ = self.scheduler._prepare_run(self.task, run_id)
        self.assertFalse(proceed)
        run = self.scheduler.db.get_run(run_id)
        self.assertEqual(run["state"], RunState.CANCELLED.value)
        self.assertEqual(run["error_code"], expected_code)
        self.assertEqual(self.task.status, TaskStatus.IDLE)
        # 未进入执行阶段：目标目录不应出现新文件
        self.assertEqual(list(self.target.iterdir()), [])
        audits = self.scheduler.db.list_bot_audits(action="start_run_precheck", limit=50)
        matched = [
            item for item in audits
            if item.get("run_id") == run_id and item.get("result_code") == expected_code
        ]
        self.assertTrue(matched, audits)

    def test_revoked_principal_cancels(self):
        run_id = self.make_bot_run("pre-revoked")
        self.bot_auth.revoke_principal(self.writer_id)
        self.assert_cancelled(run_id, "TOKEN_REVOKED")

    def test_task_removed_from_whitelist_cancels(self):
        run_id = self.make_bot_run("pre-unauth")
        self.bot_auth.update_principal(self.writer_id, allowed_task_ids=["other-task"])
        self.assert_cancelled(run_id, "TASK_NOT_AUTHORIZED")

    def test_write_disabled_cancels(self):
        run_id = self.make_bot_run("pre-nodisable")
        self.bot_auth.update_settings(write_enabled=False)
        self.assert_cancelled(run_id, "BOT_WRITE_DISABLED")

    def test_delete_source_cancels(self):
        run_id = self.make_bot_run("pre-risk")
        self.task.delete_source = True
        self.assert_cancelled(run_id, "HIGH_RISK_TASK")

    def test_task_disabled_cancels(self):
        run_id = self.make_bot_run("pre-disabled")
        self.task.enabled = False
        self.assert_cancelled(run_id, "TASK_DISABLED")

    def test_revision_bump_cancels(self):
        run_id = self.make_bot_run("pre-revision")
        self.task.revision += 1
        self.assert_cancelled(run_id, "CONFIG_CHANGED")

    def test_bot_auth_missing_cancels(self):
        run_id = self.make_bot_run("pre-noauth")
        self.scheduler.bot_auth = None
        self.assert_cancelled(run_id, "BOT_DISABLED")


class BotWriteExecutionTests(BotWriteTestBase):
    """真实调度器：受理、复制、幂等重放与并发冲突。"""

    START_SCHEDULER = True

    def test_start_run_copies_and_replays(self):
        self.enable(write=True)
        task, source, target = self.add_sync_task(with_file=True)

        response = self.post_start(
            task.id, key="exec-1", body={"reason": "自动补档", "expected_revision": task.revision}
        )
        self.assertEqual(response.status_code, 202, response.get_json())
        body = response.get_json()
        run_id = body["run_id"]
        self.assertEqual(body["task_id"], task.id)
        self.assertFalse(body["idempotent_replay"])
        self.assertEqual(response.headers.get("Location"), f"/api/bot/v1/runs/{run_id}")

        self.assertTrue(
            wait_for(
                lambda: (self.scheduler.db.get_run(run_id) or {}).get("state")
                in {state.value for state in (
                    RunState.SUCCEEDED, RunState.PARTIAL_FAILED,
                    RunState.FAILED, RunState.CANCELLED,
                )},
                timeout=40,
            ),
            self.scheduler.db.get_run(run_id),
        )
        run = self.scheduler.db.get_run(run_id)
        self.assertEqual(run["state"], RunState.SUCCEEDED.value, run)
        self.assertEqual(
            (target / "a.txt").read_text(encoding="utf-8"), "cloudgather-v090"
        )

        # 完成后同键同请求 → 原 run，不重复执行
        replay = self.post_start(
            task.id, key="exec-1", body={"reason": "自动补档", "expected_revision": task.revision}
        )
        self.assertEqual(replay.status_code, 202, replay.get_json())
        replay_body = replay.get_json()
        self.assertTrue(replay_body["idempotent_replay"])
        self.assertEqual(replay_body["run_id"], run_id)

        # 同键异请求 → 409
        conflict = self.post_start(task.id, key="exec-1", body={"reason": "不同理由"})
        self.assertEqual(conflict.status_code, 409, conflict.get_json())
        self.assertEqual(self.error_code(conflict), "IDEMPOTENCY_CONFLICT")

    def test_already_active_with_new_key(self):
        self.enable(write=True)
        task, _source, _target = self.add_sync_task(with_file=True)
        # 关闭派发，让运行稳定停留在 QUEUED
        self.scheduler._worker_executor = None

        first = self.post_start(task.id, key="busy-1")
        self.assertEqual(first.status_code, 202, first.get_json())
        run_id = first.get_json()["run_id"]

        self.assertTrue(
            wait_for(
                lambda: (self.scheduler.db.get_run(run_id) or {}).get("state")
                == RunState.QUEUED.value,
                timeout=15,
            ),
            self.scheduler.db.get_run(run_id),
        )

        second = self.post_start(task.id, key="busy-2")
        self.assertEqual(second.status_code, 409, second.get_json())
        self.assertEqual(self.error_code(second), "ALREADY_ACTIVE")
        self.assertEqual(second.get_json().get("active_run_id"), run_id)

        replay = self.post_start(task.id, key="busy-1")
        self.assertEqual(replay.status_code, 202, replay.get_json())
        self.assertTrue(replay.get_json()["idempotent_replay"])
        self.assertEqual(replay.get_json()["run_id"], run_id)

    def test_mcp_tools_dynamic_and_start_run(self):
        task, _source, _target = self.add_sync_task(with_file=True)
        self.bot_auth.update_settings(enabled=True, write_enabled=False, rate_limit_per_minute=600)

        listed = handle_jsonrpc_message(
            {"jsonrpc": "2.0", "id": 1, "method": "tools/list"},
            self.scheduler, self.bot_auth, self.write_token,
        )
        names = {tool["name"] for tool in listed["result"]["tools"]}
        self.assertEqual(names, {"get_health", "list_tasks", "get_task", "get_run"})

        blocked = handle_jsonrpc_message(
            {"jsonrpc": "2.0", "id": 2, "method": "tools/call",
             "params": {"name": "start_run", "arguments": {
                 "task_id": task.id, "idempotency_key": "mcp-off"}}},
            self.scheduler, self.bot_auth, self.write_token,
        )
        self.assertTrue(blocked["result"]["isError"])
        self.assertIn("BOT_WRITE_DISABLED", blocked["result"]["content"][0]["text"])

        self.bot_auth.update_settings(write_enabled=True)
        listed = handle_jsonrpc_message(
            {"jsonrpc": "2.0", "id": 3, "method": "tools/list"},
            self.scheduler, self.bot_auth, self.write_token,
        )
        names = {tool["name"] for tool in listed["result"]["tools"]}
        self.assertEqual(names, {"get_health", "list_tasks", "get_task", "get_run", "start_run"})

        invalid = handle_jsonrpc_message(
            {"jsonrpc": "2.0", "id": 4, "method": "tools/call",
             "params": {"name": "start_run", "arguments": {
                 "task_id": task.id, "idempotency_key": "mcp-bad", "overwrite_existing": True}}},
            self.scheduler, self.bot_auth, self.write_token,
        )
        self.assertTrue(invalid["result"]["isError"])
        self.assertIn("INVALID_ARGUMENTS", invalid["result"]["content"][0]["text"])

        high_risk, _s, _t = self.add_sync_task("mcp-risk", delete_source=True)
        risky = handle_jsonrpc_message(
            {"jsonrpc": "2.0", "id": 5, "method": "tools/call",
             "params": {"name": "start_run", "arguments": {
                 "task_id": high_risk.id, "idempotency_key": "mcp-risk"}}},
            self.scheduler, self.bot_auth, self.write_token,
        )
        self.assertTrue(risky["result"]["isError"])
        self.assertIn("HIGH_RISK_TASK", risky["result"]["content"][0]["text"])

        accepted = handle_jsonrpc_message(
            {"jsonrpc": "2.0", "id": 6, "method": "tools/call",
             "params": {"name": "start_run", "arguments": {
                 "task_id": task.id, "idempotency_key": "mcp-ok",
                 "reason": "mcp 调用", "expected_revision": task.revision}}},
            self.scheduler, self.bot_auth, self.write_token,
        )
        self.assertFalse(accepted["result"]["isError"], accepted)
        payload = json.loads(accepted["result"]["content"][0]["text"])
        self.assertTrue(payload["accepted"])
        self.assertTrue(payload["run_id"])
        self.assertTrue(
            wait_for(
                lambda: (self.scheduler.db.get_run(payload["run_id"]) or {}).get("state")
                in {state.value for state in (
                    RunState.SUCCEEDED, RunState.PARTIAL_FAILED,
                    RunState.FAILED, RunState.CANCELLED,
                )},
                timeout=40,
            )
        )


if __name__ == "__main__":
    unittest.main(verbosity=2)
