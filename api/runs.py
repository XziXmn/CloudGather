"""
运行记录（run）API 蓝图（v0.7.0）

提供运行历史查询、单条详情与取消操作。运行记录由 core.database 持久化，
调度器只负责状态流转，因此这里保持只读为主 + 取消这一个动作。
"""
from flask import Blueprint, jsonify, request

from api.context import get_scheduler
from core.models import RunState

runs_bp = Blueprint('runs', __name__)

MAX_LIMIT = 200
VALID_STATES = {state.value for state in RunState}


def init_runs_bp(scheduler):
    """初始化运行记录蓝图，注入依赖"""
    runs_bp.scheduler = scheduler


def _task_name(scheduler, run: dict) -> str:
    """补全任务名称，任务已删除时回退为空字符串。"""
    task_id = run.get('task_id')
    task_type = run.get('task_type', 'sync')
    tasks = getattr(scheduler, 'tasks', {}) if task_type == 'sync' else getattr(scheduler, 'strm_tasks', {})
    task = (tasks or {}).get(task_id)
    return getattr(task, 'name', '') or ''


def public_run_dict(run: dict, task_name: str = None) -> dict:
    """对外暴露的运行记录：移除内部快照等以下划线开头的选项。"""
    if not run:
        return {}
    data = dict(run)
    options = data.get('options')
    if isinstance(options, dict):
        data['options'] = {k: v for k, v in options.items() if not str(k).startswith('_')}
    else:
        data['options'] = {}
    if task_name is not None:
        data['task_name'] = task_name
    return data


def _parse_limit(raw) -> int:
    try:
        value = int(raw)
    except (TypeError, ValueError):
        return 50
    return max(1, min(value, MAX_LIMIT))


def _parse_offset(raw) -> int:
    try:
        value = int(raw)
    except (TypeError, ValueError):
        return 0
    return max(0, value)


def enqueue_via_scheduler(scheduler, task_id: str, task_type: str = 'sync',
                          trigger_source: str = 'manual', options: dict = None):
    """优先走运行记录入口；调度器未运行或替身不支持时回退旧接口。

    Returns:
        (是否受理, 原因, run 字典或 None)
    """
    if hasattr(scheduler, 'enqueue_run') and getattr(scheduler, 'is_running', False):
        ok, reason, run = scheduler.enqueue_run(
            task_id, task_type, trigger_source=trigger_source, options=options
        )
        return ok, reason, run

    if options is not None:
        ok, reason = scheduler.enqueue_task(
            task_id, task_type, trigger_source=trigger_source, options=options
        )
    else:
        ok, reason = scheduler.enqueue_task(
            task_id, task_type, trigger_source=trigger_source
        )
    return ok, reason, None


def serialize_last_run(scheduler, task_id: str, task_type: str = 'sync'):
    """任务卡片使用的上轮运行摘要（不含 options，避免泄露内部快照）。"""
    db = getattr(scheduler, 'db', None)
    if db is None or not hasattr(db, 'get_latest_run'):
        return None
    try:
        run = db.get_latest_run(task_id, task_type)
    except Exception:
        return None
    if not run:
        return None
    fields = (
        'run_id', 'state', 'trigger_source', 'created_at', 'started_at',
        'finished_at', 'stats', 'error_code', 'error_message',
    )
    return {key: run.get(key) for key in fields}


@runs_bp.route('/runs', methods=['GET'])
def api_list_runs():
    """列出运行记录（按创建时间倒序）。"""
    scheduler = get_scheduler(runs_bp)
    db = getattr(scheduler, 'db', None)
    if db is None or not hasattr(db, 'list_runs'):
        return jsonify({'success': False, 'error': '当前调度器不支持运行记录'}), 503

    task_id = (request.args.get('task_id') or '').strip() or None
    task_type = (request.args.get('task_type') or '').strip() or None
    if task_type and task_type not in ('sync', 'strm'):
        return jsonify({'success': False, 'error': 'task_type 仅支持 sync 或 strm'}), 400

    state = (request.args.get('state') or '').strip().upper() or None
    if state and state not in VALID_STATES:
        return jsonify({'success': False, 'error': f'未知的运行状态: {state}'}), 400

    limit = _parse_limit(request.args.get('limit'))
    offset = _parse_offset(request.args.get('offset'))

    runs = db.list_runs(
        task_id=task_id, task_type=task_type, state=state,
        limit=limit, offset=offset,
    )
    return jsonify({
        'success': True,
        'runs': [public_run_dict(run, _task_name(scheduler, run)) for run in runs],
        'limit': limit,
        'offset': offset,
    })


@runs_bp.route('/runs/<run_id>', methods=['GET'])
def api_get_run(run_id: str):
    """获取单条运行记录。"""
    scheduler = get_scheduler(runs_bp)
    db = getattr(scheduler, 'db', None)
    if db is None or not hasattr(db, 'get_run'):
        return jsonify({'success': False, 'error': '当前调度器不支持运行记录'}), 503

    run = db.get_run(run_id)
    if run is None:
        return jsonify({'success': False, 'error': '运行记录不存在'}), 404
    return jsonify({'success': True, 'run': public_run_dict(run, _task_name(scheduler, run))})


@runs_bp.route('/tasks/<task_id>/runs', methods=['GET'])
def api_task_runs(task_id: str):
    """列出某个任务的运行记录。"""
    scheduler = get_scheduler(runs_bp)
    db = getattr(scheduler, 'db', None)
    if db is None or not hasattr(db, 'list_runs'):
        return jsonify({'success': False, 'error': '当前调度器不支持运行记录'}), 503

    task_type = (request.args.get('task_type') or '').strip() or None
    if task_type and task_type not in ('sync', 'strm'):
        return jsonify({'success': False, 'error': 'task_type 仅支持 sync 或 strm'}), 400
    state = (request.args.get('state') or '').strip().upper() or None
    if state and state not in VALID_STATES:
        return jsonify({'success': False, 'error': f'未知的运行状态: {state}'}), 400

    limit = _parse_limit(request.args.get('limit'))
    offset = _parse_offset(request.args.get('offset'))

    runs = db.list_runs(
        task_id=task_id, task_type=task_type, state=state,
        limit=limit, offset=offset,
    )
    return jsonify({
        'success': True,
        'runs': [public_run_dict(run, _task_name(scheduler, run)) for run in runs],
        'limit': limit,
        'offset': offset,
    })


@runs_bp.route('/runs/<run_id>/cancel', methods=['POST'])
def api_cancel_run(run_id: str):
    """取消排队中或等待恢复的运行。"""
    scheduler = get_scheduler(runs_bp)
    if not hasattr(scheduler, 'cancel_run'):
        return jsonify({'success': False, 'error': '当前调度器不支持取消运行'}), 503

    payload = request.get_json(silent=True) or {}
    reason = str(payload.get('reason') or '用户取消')[:200]
    ok, message, run = scheduler.cancel_run(run_id, reason)
    if not ok:
        status = 404 if '不存在' in (message or '') else 409
        return jsonify({'success': False, 'error': message}), status
    return jsonify({'success': True, 'run': public_run_dict(run or {})})
