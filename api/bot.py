"""Bot HTTP API（v0.7.1 只读，v0.9.0 受限写入）。

- 默认关闭：`bot_config.json` 的 enabled=False 时一律返回 403；
- 写接口另有独立开关 write_enabled，且只允许启动非破坏性复制任务；
- 仅接受 `Authorization: Bearer cgbot_...`，禁止 URL 参数传递凭据；
- 只返回白名单字段：不返回绝对路径、密码、token、原始日志、远端响应正文；
- 所有查询函数均为纯读内存/SQLite，不在此同步访问挂载；
- 写接口强制 `Idempotency-Key`，并在消费前对凭据/任务/配置版本做二次复核。
"""

from __future__ import annotations

import hashlib
import json
import sqlite3
from datetime import datetime
from typing import Any, Dict, List, Optional, Tuple

from flask import Blueprint, jsonify, request

from api.context import get_bot_auth, get_log_handler, get_scheduler
from core.bot_auth import READ_SCOPES, WRITE_SCOPES

bot_bp = Blueprint('bot', __name__)

FORBIDDEN_QUERY_TOKEN_KEYS = {
    "token", "access_token", "api_key", "apikey", "bearer", "authorization",
}

MAX_TASK_RUNS = 5
STALE_SECONDS = 300.0

# v0.9.0 受限写入：请求体只接受以下字段，任何破坏性参数一律 400
ALLOWED_START_RUN_FIELDS = {"reason", "expected_revision"}
IDEMPOTENCY_KEY_MAX_LEN = 128
MAX_REASON_LEN = 200
START_RUN_BODY = "请求体必须是 JSON 对象"


def init_bot_bp(scheduler=None, bot_auth=None):
    """初始化 Bot 蓝图，注入依赖（兼容仅传 scheduler 的旧用法）。"""
    bot_bp.scheduler = scheduler
    bot_bp.bot_auth = bot_auth


# ==================== 响应与认证 ====================

def _error(code: str, message: str, status: int):
    return jsonify({"error": {"code": code, "message": message}}), status


def _audit(action: str, principal: Optional[str] = None, status: int = 200,
           task_id: Optional[str] = None, run_id: Optional[str] = None,
           result_code: Optional[str] = None,
           idempotency_key: Optional[str] = None,
           detail: Optional[str] = None,
           scheduler=None,
           principal_name: Optional[str] = None):
    """记录 Bot 动作：日志 + 持久化审计（失败静默，绝不影响主流程）。"""
    handler = get_log_handler(bot_bp)
    if handler is not None:
        try:
            handler(
                f"[bot] principal={principal or '-'} action={action} status={status} "
                f"task={task_id or '-'} run={run_id or '-'} code={result_code or '-'}"
            )
        except Exception:
            pass

    try:
        target = scheduler if scheduler is not None else get_scheduler(bot_bp)
        db = getattr(target, 'db', None)
        if db is not None and hasattr(db, 'add_bot_audit'):
            db.add_bot_audit(
                action=action,
                principal_id=principal,
                principal_name=principal_name,
                task_id=task_id,
                run_id=run_id,
                idempotency_key=idempotency_key,
                status_code=status,
                result_code=result_code,
                detail=detail,
            )
    except Exception:
        pass


def _authenticate_request(required_scope: Optional[str], action: str):
    """返回 (principal, None) 或 (None, (response, status))。"""
    bot_auth = get_bot_auth(bot_bp)
    if bot_auth is None:
        _audit(action, status=403, result_code="BOT_DISABLED")
        return None, _error("BOT_DISABLED", "Bot 接口已关闭", 403)

    lower_keys = {str(key).lower() for key in request.args.keys()}
    if lower_keys & FORBIDDEN_QUERY_TOKEN_KEYS:
        _audit(action, status=401, result_code="TOKEN_IN_QUERY_FORBIDDEN")
        return None, _error(
            "TOKEN_IN_QUERY_FORBIDDEN", "禁止在 URL 参数中传递凭据", 401
        )

    if not bot_auth.is_enabled():
        _audit(action, status=403, result_code="BOT_DISABLED")
        return None, _error("BOT_DISABLED", "Bot 接口已关闭", 403)

    header = request.headers.get("Authorization", "")
    token = header[7:].strip() if header.lower().startswith("bearer ") else ""
    if not token:
        _audit(action, status=401, result_code="MISSING_TOKEN")
        return None, _error("MISSING_TOKEN", "缺少 Bearer 凭据", 401)

    principal, code = bot_auth.authenticate(token)
    if principal is None:
        message = {
            "TOKEN_REVOKED": "凭据已撤销",
            "BOT_DISABLED": "Bot 接口已关闭",
        }.get(code, "凭据无效")
        status = 403 if code == "BOT_DISABLED" else 401
        _audit(action, status=status, result_code=code)
        return None, _error(code, message, status)

    allowed, retry_after = bot_auth.check_rate_limit(principal["id"])
    if not allowed:
        _audit(action, principal["id"], 429, result_code="RATE_LIMITED",
               principal_name=principal.get("name"))
        response, status = _error("RATE_LIMITED", "请求过于频繁，请稍后重试", 429)
        response.headers["Retry-After"] = str(retry_after)
        return None, (response, status)

    # 写权限优先级高于 scope：关闭写开关时统一返回 BOT_WRITE_DISABLED
    if (required_scope in WRITE_SCOPES
            and not (hasattr(bot_auth, 'is_write_enabled') and bot_auth.is_write_enabled())):
        _audit(action, principal["id"], 403, result_code="BOT_WRITE_DISABLED",
               principal_name=principal.get("name"))
        return None, _error("BOT_WRITE_DISABLED", "Bot 写权限未开启", 403)

    if required_scope and not bot_auth.has_scope(principal, required_scope):
        _audit(action, principal["id"], 403, result_code="INSUFFICIENT_SCOPE",
               principal_name=principal.get("name"))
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


def bot_task_risk_reason(task, task_type: str) -> Optional[str]:
    """返回不允许 Bot 启动的原因；None 表示可安全启动。"""
    if task_type != 'sync':
        return "首期写接口仅支持普通同步复制任务"
    if getattr(task, 'delete_source', False):
        return "任务开启了删除源文件，拒绝 Bot 启动"
    if getattr(task, 'overwrite_existing', False):
        return "任务开启了强制覆盖，拒绝 Bot 启动"
    if str(getattr(task, 'copy_mode', 'COPY') or 'COPY').upper() != 'COPY':
        return "仅支持普通复制（COPY）模式"
    return None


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
        high_risk = bot_task_risk_reason(task, task_type) is not None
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
        "can_retry": (
            task_type == 'sync' and enabled
            and status not in ('queued', 'running') and not high_risk
        ),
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


# ==================== 受限写入（v0.9.0） ====================

def _validate_idempotency_key(raw) -> Tuple[Optional[str], Optional[str]]:
    """返回 (键, 错误码)。缺失与格式非法分开报告，便于调用方修正。"""
    if raw is None or not str(raw).strip():
        return None, "MISSING_IDEMPOTENCY_KEY"
    key = str(raw)
    if len(key) > IDEMPOTENCY_KEY_MAX_LEN:
        return None, "INVALID_IDEMPOTENCY_KEY"
    if any(ch.isspace() or ord(ch) < 32 or ord(ch) == 127 for ch in key):
        return None, "INVALID_IDEMPOTENCY_KEY"
    return key, None


def _validate_start_run_body(body) -> Tuple[Optional[dict], Optional[str], Optional[str]]:
    """校验写请求体，返回 (规范化参数, 错误码, 错误说明)。"""
    if body is None:
        body = {}
    if not isinstance(body, dict):
        return None, "INVALID_BODY", START_RUN_BODY

    unknown = sorted(set(body.keys()) - ALLOWED_START_RUN_FIELDS)
    if unknown:
        return None, "UNKNOWN_PARAMETER", f"未知参数: {', '.join(unknown)}"

    reason = body.get("reason")
    if reason is not None:
        if not isinstance(reason, str) or isinstance(reason, bool):
            return None, "INVALID_PARAMETER", "reason 必须是字符串"
        reason = reason.strip()
        if len(reason) > MAX_REASON_LEN:
            return None, "INVALID_PARAMETER", f"reason 最长 {MAX_REASON_LEN} 字符"

    expected_revision = body.get("expected_revision")
    if expected_revision is not None:
        if isinstance(expected_revision, bool) or not isinstance(expected_revision, int):
            return None, "INVALID_PARAMETER", "expected_revision 必须是正整数"
        if expected_revision < 1:
            return None, "INVALID_PARAMETER", "expected_revision 必须是正整数"

    return {"reason": reason or "", "expected_revision": expected_revision}, None, None


def _start_run_request_hash(task_id: str, expected_revision, reason: str) -> str:
    """稳定的请求指纹：同键不同内容必须被识别为幂等冲突。"""
    payload = {
        "task_id": task_id,
        "task_type": "sync",
        "expected_revision": expected_revision,
        "reason": reason or "",
    }
    raw = json.dumps(payload, sort_keys=True, ensure_ascii=False)
    return hashlib.sha256(raw.encode("utf-8")).hexdigest()


def _start_run_accepted(task_id: str, run_id: Optional[str], replay: bool,
                        run: Optional[dict] = None):
    run_id = run_id or ""
    state = str((run or {}).get('state') or 'QUEUED').lower()
    payload = {
        "accepted": True,
        "task_id": task_id,
        "run_id": run_id or None,
        "state": state,
        "idempotent_replay": bool(replay),
        "poll_url": f"/api/bot/v1/runs/{run_id}" if run_id else None,
    }
    headers = {"Location": payload["poll_url"]} if run_id else {}
    return payload, 202, headers


def bot_start_run(scheduler, principal, bot_auth, task_id: str,
                  idempotency_key=None, body=None):
    """启动一次非破坏性复制运行；返回 (payload, status, headers)。

    安全要点：
    1. 写开关独立于 Bot 总开关，默认关闭；
    2. 强制幂等键，重放返回原 run，绝不重复投递；
    3. 只接受 reason / expected_revision，任何破坏性字段直接 400；
    4. 未授权与不存在统一 404，避免泄露任务是否存在。
    """
    principal_id = principal.get("id")
    principal_name = principal.get("name")

    def _fail(status: int, code: str, message: str, detail: Optional[str] = None, **extra):
        payload = {"error": {"code": code, "message": message}}
        payload.update(extra)
        _audit(
            "start_run", principal_id, status, task_id=task_id,
            result_code=code, idempotency_key=idempotency_key,
            detail=detail or message, scheduler=scheduler,
            principal_name=principal_name,
        )
        return payload, status, {}

    if bot_auth is None or not bot_auth.is_write_enabled():
        return _fail(403, "BOT_WRITE_DISABLED", "Bot 写权限未开启")

    idem, key_error = _validate_idempotency_key(idempotency_key)
    if key_error == "MISSING_IDEMPOTENCY_KEY":
        return _fail(400, "MISSING_IDEMPOTENCY_KEY", "必须提供 Idempotency-Key 请求头")
    if key_error:
        return _fail(400, "INVALID_IDEMPOTENCY_KEY", "Idempotency-Key 格式非法或过长")

    args, body_error, body_message = _validate_start_run_body(body)
    if body_error:
        return _fail(400, body_error, body_message or START_RUN_BODY)

    if not bot_auth.can_access_task(principal, task_id):
        return _fail(404, "NOT_FOUND", "任务不存在或未授权")
    task = (getattr(scheduler, 'tasks', {}) or {}).get(task_id)
    task_type = 'sync'
    if task is None:
        task = (getattr(scheduler, 'strm_tasks', {}) or {}).get(task_id)
        task_type = 'strm'
    if task is None:
        return _fail(404, "NOT_FOUND", "任务不存在或未授权")

    reason = args["reason"]
    expected_revision = args["expected_revision"]
    request_hash = _start_run_request_hash(task_id, expected_revision, reason)

    db = _db(scheduler)
    if db is not None and hasattr(db, 'lookup_idempotency_key'):
        try:
            existing = db.lookup_idempotency_key(principal_id, idem)
        except sqlite3.Error:
            return _fail(503, "STORAGE_ERROR", "运行记录存储不可用，请稍后重试")
        if existing:
            if (existing.get('request_hash') or '') == request_hash:
                payload, status, headers = _start_run_accepted(
                    task_id, existing.get('run_id'), replay=True, run=existing.get('run')
                )
                _audit(
                    "start_run", principal_id, status, task_id=task_id,
                    run_id=existing.get('run_id'), result_code="IDEMPOTENT_REPLAY",
                    idempotency_key=idem, detail="幂等重放，返回原运行",
                    scheduler=scheduler, principal_name=principal_name,
                )
                return payload, status, headers
            return _fail(409, "IDEMPOTENCY_CONFLICT", "同一幂等键对应了不同的请求内容")

    risk = bot_task_risk_reason(task, task_type)
    if risk:
        return _fail(403, "HIGH_RISK_TASK", risk)
    if not getattr(task, 'enabled', True):
        return _fail(403, "TASK_DISABLED", "任务已禁用")
    try:
        revision_mismatch = (
            expected_revision is not None
            and int(expected_revision) != int(getattr(task, 'revision', 1))
        )
    except (TypeError, ValueError):
        revision_mismatch = True
    if revision_mismatch:
        return _fail(409, "REVISION_MISMATCH", "任务配置版本已变化，请重新读取任务后再试")

    if not getattr(scheduler, 'is_running', False):
        return _fail(503, "SCHEDULER_UNAVAILABLE", "调度器未运行，暂时无法启动任务")

    options = {}
    if reason:
        options['_bot_reason'] = reason

    try:
        ok, code, run = scheduler.enqueue_run(
            task_id, 'sync', trigger_source='bot', options=options,
            requested_by=principal_id, idempotency_key=idem,
            principal=principal_id, request_hash=request_hash,
        )
    except Exception as exc:
        return _fail(503, "ENQUEUE_FAILED", f"入队失败: {exc}")

    if ok:
        run_id = (run or {}).get('run_id')
        replay = code == 'IDEMPOTENT_REPLAY'
        payload, status, headers = _start_run_accepted(task_id, run_id, replay, run=run)
        _audit(
            "start_run", principal_id, status, task_id=task_id, run_id=run_id,
            result_code="IDEMPOTENT_REPLAY" if replay else "ACCEPTED",
            idempotency_key=idem, detail=reason or "已受理",
            scheduler=scheduler, principal_name=principal_name,
        )
        return payload, status, headers

    if code == 'IDEMPOTENCY_CONFLICT':
        return _fail(409, "IDEMPOTENCY_CONFLICT", "同一幂等键对应了不同的请求内容")
    if code == 'ALREADY_ACTIVE':
        active_run_id = (run or {}).get('run_id') if isinstance(run, dict) else None
        return _fail(409, "ALREADY_ACTIVE", "任务已有排队或运行中的记录", active_run_id=active_run_id)
    if str(code).startswith('DB_ERROR'):
        return _fail(503, "STORAGE_ERROR", "运行记录存储不可用，请稍后重试")
    return _fail(503, "ENQUEUE_FAILED", str(code or "入队失败"))


# ==================== OpenAPI ====================

def build_openapi_spec(version: str = "0.9.0", include_write: bool = False) -> dict:
    """返回 Bot 接口的 OpenAPI 3.1 描述；写接口仅在写权限开启时暴露。"""
    error_schema = {
        "type": "object",
        "properties": {"error": {"type": "object"}},
    }
    description = "只读查询接口与受限的非破坏性运行入口。默认关闭，凭据仅通过 Bearer 头传递。"
    if not include_write:
        description = "只读查询接口。默认关闭，凭据仅通过 Bearer 头传递。"

    paths = {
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
    }

    if include_write:
        paths["/tasks/{task_id}/runs"] = {
            "post": {
                "operationId": "start_run",
                "summary": "启动一次非破坏性复制运行（需要 Idempotency-Key）",
                "parameters": [
                    {"name": "task_id", "in": "path", "required": True,
                     "schema": {"type": "string"}},
                    {"name": "Idempotency-Key", "in": "header", "required": True,
                     "schema": {"type": "string", "maxLength": IDEMPOTENCY_KEY_MAX_LEN}},
                ],
                "requestBody": {
                    "required": False,
                    "content": {
                        "application/json": {
                            "schema": {
                                "type": "object",
                                "additionalProperties": False,
                                "properties": {
                                    "reason": {"type": "string", "maxLength": MAX_REASON_LEN},
                                    "expected_revision": {"type": "integer", "minimum": 1},
                                },
                            }
                        }
                    },
                },
                "responses": {
                    "202": {"description": "已受理或幂等重放"},
                    "400": {"description": "参数或幂等键非法"},
                    "403": {"description": "写权限关闭或高风险任务"},
                    "404": {"description": "任务不存在或未授权"},
                    "409": {"description": "幂等冲突、配置版本变化或已有活动运行"},
                    "503": {"description": "调度器或存储不可用"},
                },
            }
        }

    return {
        "openapi": "3.1.0",
        "info": {
            "title": "CloudGather Bot API",
            "version": str(version),
            "description": description,
        },
        "servers": [{"url": "/api/bot/v1"}],
        "components": {
            "securitySchemes": {
                "bearerAuth": {"type": "http", "scheme": "bearer"}
            },
            "schemas": {"Error": error_schema},
        },
        "security": [{"bearerAuth": []}],
        "paths": paths,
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
    _audit("get_health", principal["id"], 200, result_code="OK",
           principal_name=principal.get("name"), scheduler=scheduler)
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
    _audit("list_tasks", principal["id"], 200, result_code="OK",
           principal_name=principal.get("name"), scheduler=scheduler)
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
        _audit("get_task", principal["id"], 404, task_id=task_id,
               result_code="NOT_FOUND", principal_name=principal.get("name"),
               scheduler=scheduler)
        return _error("NOT_FOUND", "任务不存在或未授权", 404)
    _audit("get_task", principal["id"], 200, task_id=task_id, result_code="OK",
           principal_name=principal.get("name"), scheduler=scheduler)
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
        _audit("get_run", principal["id"], 404, run_id=run_id,
               result_code="NOT_FOUND", principal_name=principal.get("name"),
               scheduler=scheduler)
        return _error("NOT_FOUND", "运行记录不存在或未授权", 404)
    _audit("get_run", principal["id"], 200, run_id=run_id, result_code="OK",
           principal_name=principal.get("name"), scheduler=scheduler)
    return jsonify(payload)


@bot_bp.route('/tasks/<task_id>/runs', methods=['POST'])
def api_bot_start_run(task_id: str):
    """启动一次非破坏性复制运行（需要 runs:start 与 Idempotency-Key）。"""
    principal, error = _authenticate_request("runs:start", "start_run")
    if error:
        return error
    unknown = _reject_unknown_query(set())
    if unknown:
        return unknown

    body = {}
    raw = request.get_data(cache=True) or b""
    if raw.strip():
        try:
            body = request.get_json(silent=False)
        except Exception:
            _audit(
                "start_run", principal["id"], 400, task_id=task_id,
                result_code="INVALID_BODY", detail=START_RUN_BODY,
                principal_name=principal.get("name"),
            )
            return _error("INVALID_BODY", START_RUN_BODY, 400)
        if body is None:
            body = {}

    scheduler = get_scheduler(bot_bp)
    payload, status, headers = bot_start_run(
        scheduler, principal, get_bot_auth(bot_bp), task_id,
        idempotency_key=request.headers.get("Idempotency-Key"),
        body=body,
    )
    response = jsonify(payload)
    for key, value in (headers or {}).items():
        response.headers[key] = value
    return response, status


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
    version = store.get('version') or "0.9.0"
    bot_auth = get_bot_auth(bot_bp)
    write_enabled = bool(
        bot_auth is not None
        and hasattr(bot_auth, 'is_write_enabled')
        and bot_auth.is_write_enabled()
    )
    _audit("openapi", principal["id"], 200, result_code="OK",
           principal_name=principal.get("name"), scheduler=store.get('scheduler'))
    return jsonify(build_openapi_spec(version, include_write=write_enabled))
