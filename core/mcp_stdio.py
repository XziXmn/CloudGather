"""本地 stdio MCP 适配（v0.7.1 只读，v0.9.0 受限写入）。

用纯标准库实现最小 JSON-RPC 2.0 服务器，复用 `api.bot` 的共享函数与
`core.bot_auth` 的凭据校验。默认只暴露 4 个只读工具；仅当 Bot 写开关
开启时，额外暴露 start_run（受 runs:start 与任务白名单约束）。

启动方式：
    set CLOUDGATHER_BOT_TOKEN=cgbot_xxx
    python -m core.mcp_stdio
"""

from __future__ import annotations

import json
import os
import queue
import sys
from pathlib import Path
from typing import Any, Dict, Optional

import version as version_module

from api.bot import (
    bot_get_health,
    bot_get_run,
    bot_get_task,
    bot_list_tasks,
    bot_start_run,
)
from core.bot_auth import BotAuthManager

PROTOCOL_VERSION = "2024-11-05"

MCP_TOOLS = [
    {
        "name": "get_health",
        "description": "查询服务与存储健康状态（不触发挂载探测）。",
        "inputSchema": {
            "type": "object",
            "properties": {},
            "additionalProperties": False,
        },
    },
    {
        "name": "list_tasks",
        "description": "列出授权范围内的任务；可用 name 模糊匹配。",
        "inputSchema": {
            "type": "object",
            "properties": {
                "name": {"type": "string"},
                "type": {"type": "string", "enum": ["sync", "strm"]},
            },
            "additionalProperties": False,
        },
    },
    {
        "name": "get_task",
        "description": "获取单个任务详情与最近运行记录。",
        "inputSchema": {
            "type": "object",
            "properties": {"task_id": {"type": "string"}},
            "required": ["task_id"],
            "additionalProperties": False,
        },
    },
    {
        "name": "get_run",
        "description": "获取单次运行的终态、计数与错误码。",
        "inputSchema": {
            "type": "object",
            "properties": {"run_id": {"type": "string"}},
            "required": ["run_id"],
            "additionalProperties": False,
        },
    },
]

WRITE_MCP_TOOLS = [
    {
        "name": "start_run",
        "description": "启动一次非破坏性复制运行；必须提供幂等键，重复调用返回原运行。",
        "inputSchema": {
            "type": "object",
            "properties": {
                "task_id": {"type": "string"},
                "idempotency_key": {"type": "string", "maxLength": 128},
                "reason": {"type": "string", "maxLength": 200},
                "expected_revision": {"type": "integer", "minimum": 1},
            },
            "required": ["task_id", "idempotency_key"],
            "additionalProperties": False,
        },
    },
]

TOOL_SCOPES = {
    "get_health": "health:read",
    "list_tasks": "tasks:read",
    "get_task": "tasks:read",
    "get_run": "runs:read",
    "start_run": "runs:start",
}


def _tool_result(payload) -> dict:
    return {
        "content": [
            {"type": "text", "text": json.dumps(payload, ensure_ascii=False)}
        ],
        "isError": False,
    }


def _tool_error(code: str, message: str = "") -> dict:
    return {
        "content": [
            {
                "type": "text",
                "text": json.dumps(
                    {"error": {"code": code, "message": message}},
                    ensure_ascii=False,
                ),
            }
        ],
        "isError": True,
    }


def visible_tools(bot_auth: BotAuthManager) -> list:
    """按写开关返回可见工具；关闭时严格保持 4 个只读工具。"""
    write_enabled = bool(
        bot_auth is not None
        and hasattr(bot_auth, 'is_write_enabled')
        and bot_auth.is_write_enabled()
    )
    return list(MCP_TOOLS) + (list(WRITE_MCP_TOOLS) if write_enabled else [])


def _tool_by_name(name: str) -> Optional[dict]:
    for tool in list(MCP_TOOLS) + list(WRITE_MCP_TOOLS):
        if tool["name"] == name:
            return tool
    return None


def _validate_arguments(tool: dict, arguments) -> Optional[str]:
    if arguments is None:
        arguments = {}
    if not isinstance(arguments, dict):
        return "arguments 必须是对象"

    schema = tool.get("inputSchema") or {}
    properties = schema.get("properties") or {}
    unknown = [key for key in arguments if key not in properties]
    if unknown:
        return f"未知参数: {', '.join(unknown)}"

    for key in schema.get("required") or []:
        if key not in arguments:
            return f"缺少必填参数: {key}"

    if "type" in arguments and arguments["type"] not in ("sync", "strm"):
        return "type 仅支持 sync 或 strm"

    if "reason" in arguments:
        reason = arguments["reason"]
        if not isinstance(reason, str) or isinstance(reason, bool):
            return "reason 必须是字符串"
        if len(reason) > 200:
            return "reason 最长 200 字符"

    if "expected_revision" in arguments:
        revision = arguments["expected_revision"]
        if isinstance(revision, bool) or not isinstance(revision, int):
            return "expected_revision 必须是正整数"
        if revision < 1:
            return "expected_revision 必须是正整数"
    return None


def _jsonrpc_error(message_id, code: int, message: str) -> dict:
    return {"jsonrpc": "2.0", "id": message_id, "error": {"code": code, "message": message}}


def handle_jsonrpc_message(message: dict, scheduler, bot_auth: BotAuthManager,
                           token: str) -> Optional[dict]:
    """处理一条 JSON-RPC 消息；通知类消息返回 None。"""
    if not isinstance(message, dict):
        return _jsonrpc_error(None, -32600, "Invalid Request")

    message_id = message.get("id")
    method = message.get("method")
    if not method:
        return _jsonrpc_error(message_id, -32600, "Invalid Request")

    if method == "initialize":
        return {
            "jsonrpc": "2.0",
            "id": message_id,
            "result": {
                "protocolVersion": PROTOCOL_VERSION,
                "capabilities": {"tools": {}},
                "serverInfo": {
                    "name": "cloudgather-bot",
                    "version": str(getattr(version_module, "__version__", "0.9.0")),
                },
            },
        }

    if method == "notifications/initialized":
        return None

    if method == "tools/list":
        return {
            "jsonrpc": "2.0",
            "id": message_id,
            "result": {"tools": visible_tools(bot_auth)},
        }

    if method != "tools/call":
        return _jsonrpc_error(message_id, -32601, f"未知方法: {method}")

    params = message.get("params") or {}
    name = params.get("name") if isinstance(params, dict) else None
    arguments = params.get("arguments") if isinstance(params, dict) else None

    tool = _tool_by_name(str(name or ""))
    if tool is None:
        return _jsonrpc_error(message_id, -32601, f"未知工具: {name}")

    problem = _validate_arguments(tool, arguments)
    if problem:
        return {"jsonrpc": "2.0", "id": message_id,
                "result": _tool_error("INVALID_ARGUMENTS", problem)}

    if not bot_auth.is_enabled():
        return {"jsonrpc": "2.0", "id": message_id,
                "result": _tool_error("BOT_DISABLED", "Bot 接口已关闭")}

    principal, code = bot_auth.authenticate(token)
    if principal is None:
        return {"jsonrpc": "2.0", "id": message_id,
                "result": _tool_error(code or "INVALID_TOKEN", "凭据无效")}

    allowed, retry_after = bot_auth.check_rate_limit(principal["id"])
    if not allowed:
        return {"jsonrpc": "2.0", "id": message_id,
                "result": _tool_error("RATE_LIMITED", f"请 {retry_after} 秒后重试")}

    if (tool["name"] == "start_run"
            and not (hasattr(bot_auth, 'is_write_enabled') and bot_auth.is_write_enabled())):
        return {"jsonrpc": "2.0", "id": message_id,
                "result": _tool_error("BOT_WRITE_DISABLED", "Bot 写权限未开启")}

    if not bot_auth.has_scope(principal, TOOL_SCOPES[tool["name"]]):
        return {"jsonrpc": "2.0", "id": message_id,
                "result": _tool_error("INSUFFICIENT_SCOPE", TOOL_SCOPES[tool["name"]])}

    arguments = arguments or {}
    if tool["name"] == "start_run":
        try:
            payload, status, _headers = bot_start_run(
                scheduler, principal, bot_auth, str(arguments["task_id"]),
                idempotency_key=str(arguments["idempotency_key"]),
                body={
                    key: arguments[key]
                    for key in ("reason", "expected_revision")
                    if key in arguments
                },
            )
        except Exception as exc:
            return {"jsonrpc": "2.0", "id": message_id,
                    "result": _tool_error("START_RUN_FAILED", str(exc))}
        if status == 202:
            return {"jsonrpc": "2.0", "id": message_id, "result": _tool_result(payload)}
        error = (payload or {}).get("error") or {}
        return {"jsonrpc": "2.0", "id": message_id,
                "result": _tool_error(
                    error.get("code") or "START_RUN_FAILED",
                    error.get("message") or "",
                )}

    if tool["name"] == "get_health":
        payload = bot_get_health(scheduler, principal, bot_auth)
    elif tool["name"] == "list_tasks":
        payload = bot_list_tasks(
            scheduler, principal, bot_auth,
            name=arguments.get("name"), task_type=arguments.get("type"),
        )
    elif tool["name"] == "get_task":
        payload = bot_get_task(
            scheduler, principal, bot_auth, str(arguments["task_id"])
        )
    else:
        payload = bot_get_run(
            scheduler, principal, bot_auth, str(arguments["run_id"])
        )

    if payload is None:
        return {"jsonrpc": "2.0", "id": message_id,
                "result": _tool_error("NOT_FOUND", "任务或运行不存在/未授权")}

    return {"jsonrpc": "2.0", "id": message_id, "result": _tool_result(payload)}


def serve_stdio(scheduler, bot_auth: BotAuthManager, token: str):
    """逐行读取 stdin、写出 stdout，直到输入结束。"""
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            message = json.loads(line)
        except json.JSONDecodeError:
            response = _jsonrpc_error(None, -32700, "Parse error")
        else:
            response = handle_jsonrpc_message(message, scheduler, bot_auth, token)

        if response is not None:
            sys.stdout.write(json.dumps(response, ensure_ascii=False) + "\n")
            sys.stdout.flush()


# ==================== 独立进程入口（只读） ====================

class _NoJobs:
    def get_job(self, _job_id):
        return None


class _ReadOnlyScheduler:
    """只读调度器替身：仅加载任务配置与数据库，不启动任何后台线程。"""

    def __init__(self, config_dir: Path):
        from core.database import Database
        from core.config_store import safe_load_json
        from core.models import StrmTask, SyncTask

        self.db = Database(str(config_dir / "cloudgather.db"))
        self.tasks: Dict[str, Any] = {}
        self.strm_tasks: Dict[str, Any] = {}
        self.is_running = False
        self.consumer_thread = None
        self.task_queue = queue.Queue()
        self.storage_health = None
        self.scheduler = _NoJobs()

        raw, _ = safe_load_json(config_dir / "tasks.json", default={})
        for item in (raw or {}).get("tasks", []):
            try:
                task = SyncTask.from_dict(item)
                self.tasks[task.id] = task
            except Exception:
                continue

        raw, _ = safe_load_json(config_dir / "strm_tasks.json", default={})
        for item in (raw or {}).get("tasks", []):
            try:
                task = StrmTask.from_dict(item)
                self.strm_tasks[task.id] = task
            except Exception:
                continue

    @staticmethod
    def _job_id(task_id: str, system_key: str = 'sync') -> str:
        return f"{system_key}_{task_id}"


def main() -> int:
    config_dir = Path(os.environ.get("CLOUDGATHER_CONFIG_DIR", "config"))
    token = os.environ.get("CLOUDGATHER_BOT_TOKEN", "")
    bot_auth = BotAuthManager(config_dir / "bot_config.json")
    scheduler = _ReadOnlyScheduler(config_dir)
    try:
        serve_stdio(scheduler, bot_auth, token)
    finally:
        try:
            scheduler.db.close()
        except Exception:
            pass
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
