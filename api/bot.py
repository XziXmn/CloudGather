"""Bot 只读 HTTP API（v0.7.1）。

- 默认关闭：`bot_config.json` 的 enabled=False 时一律返回 403；
- 仅接受 `Authorization: Bearer cgbot_...`，禁止 URL 参数传递凭据；
- 只返回白名单字段：不返回绝对路径、密码、token、原始日志、远端响应正文；
- 所有查询函数均为纯读内存/SQLite，不在此同步访问挂载。
"""

from __future__ import annotations

import hashlib
from datetime import datetime
from typing import Any, Dict, List, Optional, Tuple

from flask import Blueprint, jsonify, request

from api.context import get_bot_auth, get_log_handler, get_scheduler
from core.bot_auth import READ_SCOPES

bot_bp = Blueprint('bot', __name__)

FORBIDDEN_QUERY_TOKEN_KEYS = {
    "token", "access_token", "api_key", "apikey", "bearer", "authorization",
}

MAX_TASK_RUNS = 5
STALE_SECONDS = 300.0


def init_bot_bp(scheduler=None, bot_auth=None):
    """初始化 Bot 蓝图，注入依赖（兼容仅传 scheduler 的旧用法）。"""
    bot_bp.scheduler = scheduler
    bot_bp.bot_auth = bot_auth


# ==================== 响应与认证 ====================

def _error(code: str, message: str, status: int):
    return jsonify({"error": {"code": code, "message": message}}), status


def _audit(action: str, principal: Optional[str] = None, status: int = 200,
           task_id: Optional[str] = None, run_id: Optional[str] = None):
    handler = get_log_handler(bot_bp)
    if handler is None:
        return
    try:
        handler(
            f"[bot] principal={principal or '-'} action={action} status={status} "
            f"task={task_id or '-'} run={run_id or '-'}"
        )
    except Exception:
        pass


def _authenticate_request(required_scope: Optional[str], action: str):
    """返回 (principal, None) 或 (None, (response, status))。"""
    bot_auth = get_bot_auth(bot_bp)
    if bot_auth is None:
        _audit(action, status=403)
        return None, _error("BOT_DISABLED", "Bot 接口已关闭", 403)

    lower_keys = {str(key).lower() for key in request.args.keys()}
    if lower_keys & FORBIDDEN_QUERY_TOKEN_KEYS:
        _audit(action, status=401)
        return None, _error(
            "TOKEN_IN_QUERY_FORBIDDEN", "禁止在 URL 参数中传递凭据", 401
        )

    if not bot_auth.is_enabled():
        _audit(action, status=403)
        return None, _error("BOT_DISABLED", "Bot 接口已关闭", 403)

    header = request.headers.get("Authorization", "")
    token = header[7:].strip() if header.lower().startswith("bearer ") else ""
    if not token:
        _audit(action, status=401)
        return None, _error("MISSING_TOKEN", "缺少 Bearer 凭据", 401)

    principal, code = bot_auth.authenticate(token)
    if principal is None:
        message = {
            "TOKEN_REVOKED": "凭据已撤销",
            "BOT_DISABLED": "Bot 接口已关闭",
        }.get(code, "凭据无效")
        status = 403 if code == "BOT_DISABLED" else 401
        _audit(action, status=status)
        return None, _error(code, message, status)

    allowed, retry_after = bot_auth.check_rate_limit(principal["id"])
    if not allowed:
        _audit(action, principal["id"], 429)
        response, status = _error("RATE_LIMITED", "请求过于频繁，请稍后重试", 429)
        response.headers["Retry-After"] = str(retry_after)
        return None, (response, status)

    if required_scope and not bot_auth.has_scope(principal, required_scope):
        _audit(action, principal["id"], 403)
        return None, _error(
            "INSUFFICIENT_SCOPE", f"缺少权限: {required_scope}", 403
        )

    return principal, None


def _reject_unknown_query(allowed: set):
    unknown = [key for key in request.args.keys() if key not in allowed]
    if unknown:
        return _error("UNKNOWN_PARAMETER", f"未知参数: {', '.join(unknown)}", 400)
    return None


# ==================== 序列化 ====================

def _status_text(task) -> str:
    status = getattr(task, 'status', None)
    value = getattr(status, 'value', None) or str(status or 'IDLE')
    return str(value).lower()


def _counts(stats) -> Optional[Dict[str, int]]:
    if not isinstance(stats, dict):
        return None
    skipped = int(stats.get('skipped', 0) or 0)
    if not skipped:
        skipped = sum(
            int(stats.get(key, 0) or 0)
            for key in ('skipped_ignored', 'skipped_active',
                        'skipped_unchanged', 'skipped_filtered')
        )
    return {
        "total": int(stats.get('total', 0) or 0),
        "success": int(stats.get('success', 0) or 0),
        "skipped": skipped,
        "failed": int(stats.get('failed', 0) or 0),
    }


def _slim_run(run: Optional[dict]) -> Optional[dict]:
    if not run:
        return None
    return {
        "run_id": run.get('run_id'),
        "state": str(run.get('state', '')).lower(),
        "trigger_source": run.get('trigger_source'),
        "started_at": run.get('started_at'),
        "finished_at": run.get('finished_at'),
        "counts": _counts(run.get('stats')),
        "error_code": run.get('error_code'),
        "next_retry_at": run.get('next_retry_at'),
    }


def _next_scheduled_at(scheduler, task_id: str, task_type: str) -> Optional[str]:
    try:
        job_id = scheduler._job_id(task_id, task_type)
        job = scheduler.scheduler.get_job(job_id)
        if job and job.next_run_time:
            return job.next_run_time.isoformat()
    except Exception:
        return None
    return None


def _db(scheduler):
    return getattr(scheduler, 'db', None)


def _task_summary(scheduler, principal, bot_auth, task, task_type: str) -> dict:
    task_id = task.id
    db = _db(scheduler)
    current_run_id = None
    last_run = None
    if db is not None:
        try:
            active = db.get_active_run(task_id, task_type)
            if active:
                current_run_id = active.get('run_id')
        except Exception:
            current_run_id = None
        try:
            last_run = _slim_run(db.get_latest_run(task_id, task_type))
        except Exception:
            last_run = None

    if task_type == 'sync':
        high_risk = bool(getattr(task, 'delete_source', False))
    else:
        high_risk = bool(getattr(task, 'sync_local_delete', False))

    status = _status_text(task)
    enabled = bool(getattr(task, 'enabled', True))
    return {
        "task_id": task_id,
        "name": getattr(task, 'name', '') or '',
        "type": task_type,
        "enabled": enabled,
        "status": status,
        "revision": int(getattr(task, 'revision', 1) or 1),
        "current_run_id": current_run_id,
        "last_run": last_run,
        "next_scheduled_at": _next_scheduled_at(scheduler, task_id, task_type),
        "high_risk": high_risk,
        "can_retry": enabled and status not in ('queued', 'running') and not high_risk,
    }


def _iter_authorized_tasks(scheduler, principal, bot_auth, task_type: Optional[str] = None):
    """按授权范围遍历任务，产出 (task, task_type)。"""
    if task_type in (None, 'sync'):
        for task in (getattr(scheduler, 'tasks', {}) or {}).values():
            if bot_auth.can_access_task(principal, task.id):
                yield task, 'sync'
    if task_type in (None, 'strm'):
        for task in (getattr(scheduler, 'strm_tasks', {}) or {}).values():
            if bot_auth.can_access_task(principal, task.id):
                yield task, 'strm'


# ==================== 只读查询（HTTP 与 MCP 共用） ====================

def bot_get_health(scheduler, principal, bot_auth) -> dict:
    """健康快照：只读内存与数据库，不做任何挂载探测。"""
    manager = getattr(scheduler, 'storage_health', None)
    visible_keys = None
    allowed = principal.get('allowed_task_ids') or []
    if '*' not in allowed:
        visible_keys = set()
        for task in (getattr(scheduler, 'tasks', {}) or {}).values():
            if task.id in allowed:
                key = getattr(task, 'storage_id', None) or getattr(task, 'source_path', '')
                if key:
                    visible_keys.add(str(key))
        for task in (getattr(scheduler, 'strm_tasks', {}) or {}).values():
            if task.id in allowed:
                key = getattr(task, 'storage_id', None) or getattr(task, 'source_dir', '')
                if key:
                    visible_keys.add(str(key))

    storage_items: List[dict] = []
    if manager is not None and hasattr(manager, 'get_snapshot'):
        try:
            raw_items = manager.get_snapshot() or []
        except Exception:
            raw_items = []
        for item in raw_items:
            raw_id = str(item.get('storage_id') or '')
            if visible_keys is not None and raw_id not in visible_keys:
                continue
            checked_at = item.get('checked_at')
            storage_items.append({
                "storage_id": "storage_" + hashlib.sha256(raw_id.encode("utf-8")).hexdigest()[:10],
                "state": item.get('state'),
                "error_code": item.get('code'),
                "consecutive_failures": int(item.get('failures', 0) or 0),
                "checked_at": checked_at,
                "stale": _is_stale(checked_at),
            })

    consumer = getattr(scheduler, 'consumer_thread', None)
    return {
        "service_alive": True,
        "scheduler_ready": bool(getattr(scheduler, 'is_running', False)),
        "consumer_alive": bool(consumer is not None and consumer.is_alive()),
        "queue_size": _queue_size(scheduler),
        "storage_health": storage_items,
        "timestamp": datetime.now().isoformat(),
    }


def _is_stale(checked_at) -> bool:
    if not checked_at:
        return True
    try:
        parsed = datetime.fromisoformat(str(checked_at))
    except (TypeError, ValueError):
        return True
    return (datetime.now() - parsed).total_seconds() > STALE_SECONDS


def _queue_size(scheduler) -> int:
    try:
        return int(scheduler.task_queue.qsize())
    except Exception:
        return 0


def bot_list_tasks(scheduler, principal, bot_auth, name: str = None,
                   task_type: str = None) -> dict:
    tasks = [
        _task_summary(scheduler, principal, bot_auth, task, kind)
        for task, kind in _iter_authorized_tasks(scheduler, principal, bot_auth, task_type)
    ]
    if name:
        needle = str(name).strip().lower()
        tasks = [item for item in tasks if needle in item["name"].lower()]

    return {
        "tasks": tasks,
        "count": len(tasks),
        "ambiguous": bool(name) and len(tasks) > 1,
    }


def bot_get_task(scheduler, principal, bot_auth, task_id: str) -> Optional[dict]:
    if not bot_auth.can_access_task(principal, task_id):
        return None

    task = (getattr(scheduler, 'tasks', {}) or {}).get(task_id)
    task_type = 'sync'
    if task is None:
        task = (getattr(scheduler, 'strm_tasks', {}) or {}).get(task_id)
        task_type = 'strm'
    if task is None:
        return None

    summary = _task_summary(scheduler, principal, bot_auth, task, task_type)
    db = _db(scheduler)
    recent: List[dict] = []
    if db is not None:
        try:
            recent = [
                _slim_run(run) for run in db.list_runs(
                    task_id=task_id, task_type=task_type, limit=MAX_TASK_RUNS
                )
            ]
        except Exception:
            recent = []
    summary["recent_runs"] = recent
    return summary


def bot_get_run(scheduler, principal, bot_auth, run_id: str) -> Optional[dict]:
    db = _db(scheduler)
    if db is None:
        return None
    try:
        run = db.get_run(run_id)
    except Exception:
        return None
    if not run:
        return None
    if not bot_auth.can_access_task(principal, run.get('task_id')):
        return None

    return {
        "run_id": run.get('run_id'),
        "task_id": run.get('task_id'),
        "task_type": run.get('task_type'),
        "state": str(run.get('state', '')).lower(),
        "trigger_source": run.get('trigger_source'),
        "config_revision": run.get('config_revision', 1),
        "attempt": run.get('attempt', 1),
        "created_at": run.get('created_at'),
        "started_at": run.get('started_at'),
        "finished_at": run.get('finished_at'),
        "last_progress_at": run.get('last_progress_at'),
        "next_retry_at": run.get('next_retry_at'),
        "counts": _counts(run.get('stats')),
        "error": {
            "code": run.get('error_code'),
            "operation": run.get('error_operation'),
            "retryable": bool(run.get('retryable')),
        } if run.get('error_code') else None,
    }


# ==================== OpenAPI ====================

def build_openapi_spec(version: str = "0.7.1") -> dict:
    """返回只读 Bot 接口的 OpenAPI 3.1 描述。"""
    error_schema = {
        "type": "object",
        "properties": {"error": {"type": "object"}},
    }
    return {
        "openapi": "3.1.0",
        "info": {
            "title": "CloudGather Bot API",
            "version": str(version),
            "description": "只读查询接口。默认关闭，凭据仅通过 Bearer 头传递。",
        },
        "servers": [{"url": "/api/bot/v1"}],
        "components": {
            "securitySchemes": {
                "bearerAuth": {"type": "http", "scheme": "bearer"}
            },
            "schemas": {"Error": error_schema},
        },
        "security": [{"bearerAuth": []}],
        "paths": {
            "/health": {
                "get": {
                    "operationId": "get_health",
                    "summary": "服务与存储健康（不触发探测）",
                    "responses": {"200": {"description": "OK"}},
                }
            },
            "/tasks": {
                "get": {
                    "operationId": "list_tasks",
                    "summary": "列出授权范围内的任务",
                    "parameters": [
                        {"name": "name", "in": "query", "schema": {"type": "string"}},
                        {"name": "type", "in": "query",
                         "schema": {"type": "string", "enum": ["sync", "strm"]}},
                    ],
                    "responses": {"200": {"description": "OK"}},
                }
            },
            "/tasks/{task_id}": {
                "get": {
                    "operationId": "get_task",
                    "summary": "获取任务详情与最近运行",
                    "parameters": [
                        {"name": "task_id", "in": "path", "required": True,
                         "schema": {"type": "string"}},
                    ],
                    "responses": {"200": {"description": "OK"}, "404": {"description": "不可见"}},
                }
            },
            "/runs/{run_id}": {
                "get": {
                    "operationId": "get_run",
                    "summary": "获取单次运行状态",
                    "parameters": [
                        {"name": "run_id", "in": "path", "required": True,
                         "schema": {"type": "string"}},
                    ],
                    "responses": {"200": {"description": "OK"}, "404": {"description": "不可见"}},
                }
            },
        },
    }


# ==================== 路由 ====================

@bot_bp.route('/health', methods=['GET'])
def api_bot_health():
    principal, error = _authenticate_request("health:read", "get_health")
    if error:
        return error
    unknown = _reject_unknown_query(set())
    if unknown:
        return unknown
    scheduler = get_scheduler(bot_bp)
    payload = bot_get_health(scheduler, principal, get_bot_auth(bot_bp))
    _audit("get_health", principal["id"], 200)
    return jsonify(payload)


@bot_bp.route('/tasks', methods=['GET'])
def api_bot_tasks():
    principal, error = _authenticate_request("tasks:read", "list_tasks")
    if error:
        return error
    unknown = _reject_unknown_query({"name", "type"})
    if unknown:
        return unknown

    task_type = (request.args.get("type") or "").strip().lower() or None
    if task_type and task_type not in ("sync", "strm"):
        return _error("UNKNOWN_PARAMETER", "type 仅支持 sync 或 strm", 400)

    scheduler = get_scheduler(bot_bp)
    payload = bot_list_tasks(
        scheduler, principal, get_bot_auth(bot_bp),
        name=request.args.get("name"), task_type=task_type,
    )
    _audit("list_tasks", principal["id"], 200)
    return jsonify(payload)


@bot_bp.route('/tasks/<task_id>', methods=['GET'])
def api_bot_task(task_id: str):
    principal, error = _authenticate_request("tasks:read", "get_task")
    if error:
        return error
    unknown = _reject_unknown_query(set())
    if unknown:
        return unknown

    scheduler = get_scheduler(bot_bp)
    payload = bot_get_task(scheduler, principal, get_bot_auth(bot_bp), task_id)
    if payload is None:
        _audit("get_task", principal["id"], 404, task_id=task_id)
        return _error("NOT_FOUND", "任务不存在或未授权", 404)
    _audit("get_task", principal["id"], 200, task_id=task_id)
    return jsonify(payload)


@bot_bp.route('/runs/<run_id>', methods=['GET'])
def api_bot_run(run_id: str):
    principal, error = _authenticate_request("runs:read", "get_run")
    if error:
        return error
    unknown = _reject_unknown_query(set())
    if unknown:
        return unknown

    scheduler = get_scheduler(bot_bp)
    payload = bot_get_run(scheduler, principal, get_bot_auth(bot_bp), run_id)
    if payload is None:
        _audit("get_run", principal["id"], 404, run_id=run_id)
        return _error("NOT_FOUND", "运行记录不存在或未授权", 404)
    _audit("get_run", principal["id"], 200, run_id=run_id)
    return jsonify(payload)


@bot_bp.route('/openapi.json', methods=['GET'])
def api_bot_openapi():
    principal, error = _authenticate_request(None, "openapi")
    if error:
        return error
    unknown = _reject_unknown_query(set())
    if unknown:
        return unknown
    store = None
    try:
        from flask import current_app
        store = current_app.extensions.get('cloudgather') or {}
    except Exception:
        store = {}
    version = store.get('version') or "0.7.1"
    _audit("openapi", principal["id"], 200)
    return jsonify(build_openapi_spec(version))
