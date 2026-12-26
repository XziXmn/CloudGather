"""
任务管理 API 蓝图
"""
import os
import threading
import random
import requests
from datetime import datetime
from pathlib import Path
from typing import Dict, Optional
from flask import Blueprint, jsonify, request
from apscheduler.triggers.cron import CronTrigger

from api.context import get_is_docker, get_log_handler, get_log_manager, get_scheduler
from api.runs import enqueue_via_scheduler as _enqueue_via_scheduler
from api.runs import serialize_last_run as _serialize_last_run
from core.delete_verifier import execute_verified_deletions, preview_deletions
from core.models import COPY_MODES, MOUNT_CHECK_TARGETS, TARGET_TYPES, SyncTask
from core.storage_health import nearest_existing_ancestor
from core.worker import FileSyncer, validate_source_target_relation

tasks_bp = Blueprint('tasks', __name__)


def init_tasks_bp(scheduler, log_handler, is_docker: bool, task_logs, log_lock, log_manager=None):
    """初始化任务蓝图，注入依赖"""
    tasks_bp.scheduler = scheduler
    tasks_bp.log_handler = log_handler
    tasks_bp.is_docker = is_docker
    tasks_bp.task_logs = task_logs
    tasks_bp.log_lock = log_lock
    tasks_bp.log_manager = log_manager


def _task_to_dict(task: SyncTask) -> dict:
    """将任务对象转换为字典"""
    scheduler = get_scheduler(tasks_bp)
    data = task.to_dict()
    # 添加下次执行时间
    next_run_time = scheduler.get_next_run_time(task.id)
    if next_run_time:
        data['next_run_time'] = next_run_time.isoformat()
    else:
        data['next_run_time'] = None
    
    # 添加任务进度（如果正在执行）
    if task.status.value == 'RUNNING' and task.id in scheduler.task_progress:
        data['progress'] = scheduler.task_progress[task.id]
    
    # 添加最终统计信息（如果有）
    if task.id in scheduler.task_stats:
        data['stats'] = scheduler.task_stats[task.id]

    # 上轮运行事实（持久化于 task_runs，重启后仍可看到真实结果）
    last_run = _serialize_last_run(scheduler, task.id, 'sync')
    if last_run:
        data['last_run'] = last_run
    
    return data


def _parse_bool(value, default=False):
    """解析布尔值"""
    if isinstance(value, bool):
        return value
    if isinstance(value, str):
        return value.lower() in {'true', '1', 'yes', 'on'}
    return default


def _parse_copy_mode(value):
    """解析本地写入方式"""
    mode = (value or "COPY").upper()
    return mode if mode in COPY_MODES else None


def _parse_target_type(value):
    """解析目标类型"""
    target_type = (value or "LOCAL").upper()
    return target_type if target_type in TARGET_TYPES else None


def _parse_mount_check_target(value):
    """解析挂载检查对象（TARGET/SOURCE/BOTH）"""
    mode = (value or "TARGET").upper()
    return mode if mode in MOUNT_CHECK_TARGETS else "TARGET"


def _extract_mount_fields(data, base: dict) -> dict:
    """从请求体提取挂载感知字段，缺省保持 base 中的值。"""
    result = dict(base)
    if 'require_mount_check' in data:
        result['require_mount_check'] = _parse_bool(data['require_mount_check'], False)
    if 'mount_check_target' in data:
        result['mount_check_target'] = _parse_mount_check_target(data['mount_check_target'])
    if 'expected_mount_marker' in data:
        result['expected_mount_marker'] = (data.get('expected_mount_marker') or '').strip() or None
    if 'expected_mount_source' in data:
        result['expected_mount_source'] = (data.get('expected_mount_source') or '').strip() or None
    if 'storage_id' in data:
        result['storage_id'] = (data.get('storage_id') or '').strip() or None
    return result


def _validate_paths_for_request(source_path: str, target_path: str, target_type: str = "LOCAL",
                                allow_offline_target: bool = False):
    """校验源/目标路径可用性。

    allow_offline_target=True 时（开启挂载保护），允许目标当前离线：
    不做 mkdir、不要求目标存在，只校验路径关系与最近存在的上级目录。
    """
    source = Path(source_path)

    if not source.exists():
        if not allow_offline_target:
            return False, f"源目录不存在: {source}"
        if nearest_existing_ancestor(source_path) is None:
            return False, f"源目录及其上级均不存在: {source}"
    else:
        if not source.is_dir():
            return False, f"源路径不是目录: {source}"
        if not os.access(source, os.R_OK):
            return False, f"没有读取源目录的权限: {source}"

    if target_type in ("WEBDAV", "OPENLIST"):
        raw_target = str(target_path or "").strip()
        if not raw_target:
            return False, f"{'OpenList' if target_type == 'OPENLIST' else 'WebDAV'} 远端目录不能为空"
        if ".." in raw_target.replace("\\", "/").split("/"):
            return False, "远端目录路径不允许包含 .."
        return True, None

    target = Path(target_path)

    ok, reason = validate_source_target_relation(source, target)
    if not ok:
        return False, reason

    if allow_offline_target:
        # 离线保护：绝不自动创建目录，避免挂载失联时写进根分区
        if target.exists():
            if not target.is_dir():
                return False, f"目标路径不是目录: {target}"
            if not os.access(target, os.W_OK):
                return False, f"没有写入目标目录的权限: {target}"
        else:
            nearest = nearest_existing_ancestor(target_path)
            if nearest is None:
                return False, f"目标目录及其上级均不存在: {target}"
            if not os.path.isdir(nearest):
                return False, f"目标上级路径不是目录: {nearest}"
        return True, None

    try:
        if not target.exists():
            target.mkdir(parents=True, exist_ok=True)
        if not target.is_dir():
            return False, f"目标路径不是目录: {target}"
        if not os.access(target, os.W_OK):
            return False, f"没有写入目标目录的权限: {target}"
    except PermissionError as e:
        return False, f"无法创建/访问目标目录: {e}"
    except Exception as e:
        return False, f"目标目录检查失败: {e}"
    
    return True, None


@tasks_bp.route('/tasks', methods=['GET', 'POST'])
def api_tasks():
    """获取所有任务或创建新任务"""
    scheduler = get_scheduler(tasks_bp)
    
    if request.method == 'GET':
        tasks = [_task_to_dict(t) for t in scheduler.get_all_tasks()]
        return jsonify({'tasks': tasks})

    data = request.get_json(silent=True) or {}
    required_fields = ['name', 'source_path', 'target_path']
    missing = [f for f in required_fields if f not in data]
    if missing:
        return jsonify({'success': False, 'error': f"缺少字段: {', '.join(missing)}"}), 400

    source_path = data['source_path']
    target_path = data['target_path']
    target_type = _parse_target_type(data.get('target_type', 'LOCAL'))
    if not target_type:
        return jsonify({'success': False, 'error': '目标类型无效'}), 400

    mount_fields = _extract_mount_fields(data, {
        'require_mount_check': False,
        'mount_check_target': 'TARGET',
        'expected_mount_marker': None,
        'expected_mount_source': None,
        'storage_id': None,
    })
    ok, err = _validate_paths_for_request(
        source_path, target_path, target_type,
        allow_offline_target=bool(mount_fields.get('require_mount_check')),
    )
    if not ok:
        return jsonify({'success': False, 'error': err}), 400

    # 获取调度类型
    schedule_type = data.get('schedule_type', 'INTERVAL')
    
    # 删除源文件配置
    delete_source = _parse_bool(data.get('delete_source', False), False)
    delete_delay_days = None
    if 'delete_delay_days' in data and data.get('delete_delay_days') not in (None, ''):
        try:
            delete_delay_days = int(data.get('delete_delay_days'))
        except (TypeError, ValueError):
            return jsonify({'success': False, 'error': '删除延迟天数必须是整数'}), 400
        if delete_delay_days < 0:
            return jsonify({'success': False, 'error': '删除延迟天数不能为负数'}), 400
    delete_time_base = (data.get('delete_time_base', 'SYNC_COMPLETE') or 'SYNC_COMPLETE').upper()
    delete_parent = _parse_bool(data.get('delete_parent', False), False)
    # 删除目录层级：从文件所在目录向上最多尝试删除的层级数（0 表示不删目录）
    delete_parent_levels = 0
    if 'delete_parent_levels' in data and data.get('delete_parent_levels') not in (None, ''):
        try:
            delete_parent_levels = int(data.get('delete_parent_levels'))
        except (TypeError, ValueError):
            return jsonify({'success': False, 'error': '删除目录层级必须是非负整数'}), 400
        if delete_parent_levels < 0:
            return jsonify({'success': False, 'error': '删除目录层级必须是非负整数'}), 400
    # 强制删除非空目录：就算目录下有未同步的元数据或者其他文件也删除（仍会保护未到期文件）
    delete_parent_force = _parse_bool(data.get('delete_parent_force', False), False)
    copy_mode = _parse_copy_mode(data.get('copy_mode', 'COPY'))
    if not copy_mode:
        return jsonify({'success': False, 'error': '复制方式无效'}), 400
    if target_type in ('WEBDAV', 'OPENLIST') and copy_mode != 'COPY':
        label = 'OpenList' if target_type == 'OPENLIST' else 'WebDAV'
        return jsonify({'success': False, 'error': f'{label} 目标只支持复制文件'}), 400
    if copy_mode == 'SYMLINK' and delete_source:
        return jsonify({'success': False, 'error': '软链接模式不能同时删除源文件'}), 400
    
    if schedule_type == 'CRON':
        # Cron 调度
        cron_expression = data.get('cron_expression', '').strip()
        if not cron_expression:
            return jsonify({'success': False, 'error': 'Cron 表达式不能为空'}), 400
        
        # 验证 cron 表达式格式
        parts = cron_expression.split()
        if len(parts) != 5:
            return jsonify({'success': False, 'error': 'Cron 表达式格式错误，应为 5 个字段：分 时 日 月 星期'}), 400
        
        task = SyncTask(
            name=data['name'],
            source_path=source_path,
            target_path=target_path,
            schedule_type='CRON',
            cron_expression=cron_expression,
            interval=300,  # cron 模式下 interval 不使用，但需要默认值
            enabled=_parse_bool(data.get('enabled', True), True),
            overwrite_existing=_parse_bool(data.get('overwrite_existing', False), False),
            thread_count=int(data.get('thread_count', 1)),
            rule_not_exists=_parse_bool(data.get('rule_not_exists', False), False),
            rule_size_diff=_parse_bool(data.get('rule_size_diff', False), False),
            rule_mtime_newer=_parse_bool(data.get('rule_mtime_newer', False), False),
            is_slow_storage=_parse_bool(data.get('is_slow_storage', False), False),
            size_min_bytes=data.get('size_min_bytes'),
            size_max_bytes=data.get('size_max_bytes'),
            suffix_mode=data.get('suffix_mode', 'NONE'),
            suffix_list=data.get('suffix_list'),
            delete_source=delete_source,
            delete_delay_days=delete_delay_days,
            delete_time_base=delete_time_base,
            delete_parent=delete_parent,
            delete_parent_levels=delete_parent_levels,
            delete_parent_force=delete_parent_force,
            copy_mode=copy_mode,
            target_type=target_type,
            require_mount_check=mount_fields['require_mount_check'],
            mount_check_target=mount_fields['mount_check_target'],
            expected_mount_marker=mount_fields['expected_mount_marker'],
            expected_mount_source=mount_fields['expected_mount_source'],
            storage_id=mount_fields['storage_id']
        )
    else:
        # 间隔调度
        try:
            interval = int(data.get('interval', 300))
        except ValueError:
            return jsonify({'success': False, 'error': '同步间隔必须是数字'}), 400

        if interval < 5:
            return jsonify({'success': False, 'error': '同步间隔需大于等于 5 秒'}), 400

        task = SyncTask(
            name=data['name'],
            source_path=source_path,
            target_path=target_path,
            schedule_type='INTERVAL',
            interval=interval,
            enabled=_parse_bool(data.get('enabled', True), True),
            overwrite_existing=_parse_bool(data.get('overwrite_existing', False), False),
            thread_count=int(data.get('thread_count', 1)),
            rule_not_exists=_parse_bool(data.get('rule_not_exists', False), False),
            rule_size_diff=_parse_bool(data.get('rule_size_diff', False), False),
            rule_mtime_newer=_parse_bool(data.get('rule_mtime_newer', False), False),
            is_slow_storage=_parse_bool(data.get('is_slow_storage', False), False),
            size_min_bytes=data.get('size_min_bytes'),
            size_max_bytes=data.get('size_max_bytes'),
            suffix_mode=data.get('suffix_mode', 'NONE'),
            suffix_list=data.get('suffix_list'),
            delete_source=delete_source,
            delete_delay_days=delete_delay_days,
            delete_time_base=delete_time_base,
            delete_parent=delete_parent,
            delete_parent_levels=delete_parent_levels,
            delete_parent_force=delete_parent_force,
            copy_mode=copy_mode,
            target_type=target_type,
            require_mount_check=mount_fields['require_mount_check'],
            mount_check_target=mount_fields['mount_check_target'],
            expected_mount_marker=mount_fields['expected_mount_marker'],
            expected_mount_source=mount_fields['expected_mount_source'],
            storage_id=mount_fields['storage_id']
        )

    if scheduler.add_task(task):
        return jsonify({'success': True, 'task': _task_to_dict(task)})
    return jsonify({'success': False, 'error': '添加任务失败'}), 500


@tasks_bp.route('/tasks/<task_id>', methods=['PUT', 'DELETE'])
def api_task_detail(task_id: str):
    """更新或删除任务"""
    scheduler = get_scheduler(tasks_bp)
    task = scheduler.get_task(task_id)
    if not task:
        return jsonify({'success': False, 'error': '任务不存在'}), 404

    if request.method == 'DELETE':
        if scheduler.remove_task(task_id):
            return jsonify({'success': True})
        return jsonify({'success': False, 'error': '删除任务失败'}), 500

    data = request.get_json(silent=True) or {}
    updates: Dict[str, Optional[object]] = {}

    if 'name' in data:
        updates['name'] = data['name']
    if 'source_path' in data:
        updates['source_path'] = data['source_path']
    if 'target_path' in data:
        updates['target_path'] = data['target_path']
    if 'target_type' in data:
        target_type = _parse_target_type(data.get('target_type'))
        if not target_type:
            return jsonify({'success': False, 'error': '目标类型无效'}), 400
        updates['target_type'] = target_type
    if 'schedule_type' in data:
        stype = str(data.get('schedule_type') or '').strip().upper()
        if stype not in ('CRON', 'INTERVAL'):
            return jsonify({'success': False, 'error': '调度类型仅支持 CRON 或 INTERVAL'}), 400
        updates['schedule_type'] = stype
    effective_schedule_type = updates.get(
        'schedule_type',
        getattr(getattr(task, 'schedule_type', None), 'value', getattr(task, 'schedule_type', 'INTERVAL'))
    )
    if 'cron_expression' in data:
        cron_expr = str(data.get('cron_expression') or '').strip()
        if effective_schedule_type == 'CRON':
            if not cron_expr:
                return jsonify({'success': False, 'error': 'Cron 表达式不能为空'}), 400
            if len(cron_expr.split()) != 5:
                return jsonify({'success': False, 'error': 'Cron 表达式格式错误，应为 5 个字段：分 时 日 月 星期'}), 400
        updates['cron_expression'] = cron_expr or None
    if 'interval' in data:
        try:
            updates['interval'] = int(data['interval'])
        except ValueError:
            return jsonify({'success': False, 'error': '同步间隔必须是数字'}), 400
    if 'enabled' in data:
        updates['enabled'] = _parse_bool(data['enabled'], task.enabled)
    if 'overwrite_existing' in data:
        updates['overwrite_existing'] = _parse_bool(data['overwrite_existing'], task.overwrite_existing)
    if 'thread_count' in data:
        try:
            updates['thread_count'] = max(1, int(data['thread_count']))
        except ValueError:
            return jsonify({'success': False, 'error': '线程数必须是数字'}), 400
    if 'rule_not_exists' in data:
        updates['rule_not_exists'] = _parse_bool(data['rule_not_exists'], task.rule_not_exists)
    if 'rule_size_diff' in data:
        updates['rule_size_diff'] = _parse_bool(data['rule_size_diff'], task.rule_size_diff)
    if 'rule_mtime_newer' in data:
        updates['rule_mtime_newer'] = _parse_bool(data['rule_mtime_newer'], task.rule_mtime_newer)
    if 'is_slow_storage' in data:
        updates['is_slow_storage'] = _parse_bool(data['is_slow_storage'], task.is_slow_storage)
    if 'size_min_bytes' in data:
        updates['size_min_bytes'] = data['size_min_bytes']
    if 'size_max_bytes' in data:
        updates['size_max_bytes'] = data['size_max_bytes']
    if 'suffix_mode' in data:
        updates['suffix_mode'] = (data['suffix_mode'] or 'NONE').upper()
    if 'suffix_list' in data:
        updates['suffix_list'] = data['suffix_list']
    if 'delete_source' in data:
        updates['delete_source'] = _parse_bool(data['delete_source'], getattr(task, 'delete_source', False))
    if 'delete_delay_days' in data:
        raw_delay = data['delete_delay_days']
        if raw_delay in (None, ''):
            updates['delete_delay_days'] = None
        else:
            try:
                delay_val = int(raw_delay)
            except (TypeError, ValueError):
                return jsonify({'success': False, 'error': '删除延迟天数必须是整数'}), 400
            if delay_val < 0:
                return jsonify({'success': False, 'error': '删除延迟天数不能为负数'}), 400
            updates['delete_delay_days'] = delay_val
    if 'delete_time_base' in data:
        updates['delete_time_base'] = (data['delete_time_base'] or 'SYNC_COMPLETE').upper()
    if 'delete_parent' in data:
        updates['delete_parent'] = _parse_bool(data['delete_parent'], getattr(task, 'delete_parent', False))
    if 'delete_parent_levels' in data:
        raw_levels = data['delete_parent_levels']
        if raw_levels in (None, ''):
            updates['delete_parent_levels'] = 0
        else:
            try:
                levels_val = int(raw_levels)
            except (TypeError, ValueError):
                return jsonify({'success': False, 'error': '删除目录层级必须是非负整数'}), 400
            if levels_val < 0:
                return jsonify({'success': False, 'error': '删除目录层级必须是非负整数'}), 400
            updates['delete_parent_levels'] = levels_val
    if 'delete_parent_force' in data:
        updates['delete_parent_force'] = _parse_bool(data['delete_parent_force'], getattr(task, 'delete_parent_force', False))
    if 'copy_mode' in data:
        copy_mode = _parse_copy_mode(data.get('copy_mode'))
        if not copy_mode:
            return jsonify({'success': False, 'error': '复制方式无效'}), 400
        updates['copy_mode'] = copy_mode

    mount_updates = _extract_mount_fields(data, {})
    updates.update(mount_updates)

    effective_copy_mode = updates.get('copy_mode', getattr(task, 'copy_mode', 'COPY'))
    effective_delete_source = updates.get('delete_source', getattr(task, 'delete_source', False))
    effective_target_type = updates.get('target_type', getattr(task, 'target_type', 'LOCAL'))
    if effective_target_type in ('WEBDAV', 'OPENLIST') and effective_copy_mode != 'COPY':
        label = 'OpenList' if effective_target_type == 'OPENLIST' else 'WebDAV'
        return jsonify({'success': False, 'error': f'{label} 目标只支持复制文件'}), 400
    if effective_copy_mode == 'SYMLINK' and effective_delete_source:
        return jsonify({'success': False, 'error': '软链接模式不能同时删除源文件'}), 400

    # 路径更新时校验并创建目标目录
    if 'source_path' in updates or 'target_path' in updates or 'target_type' in updates:
        new_source = updates.get('source_path', task.source_path)
        new_target = updates.get('target_path', task.target_path)
        new_target_type = updates.get('target_type', getattr(task, 'target_type', 'LOCAL'))
        allow_offline = bool(updates.get(
            'require_mount_check', getattr(task, 'require_mount_check', False)
        ))
        ok, err = _validate_paths_for_request(
            new_source, new_target, new_target_type,
            allow_offline_target=allow_offline,
        )
        if not ok:
            return jsonify({'success': False, 'error': err}), 400

    if 'interval' in updates and updates['interval'] is not None and updates['interval'] < 5:
        return jsonify({'success': False, 'error': '同步间隔需大于等于 5 秒'}), 400

    if scheduler.update_task(task_id, **updates):
        updated = scheduler.get_task(task_id)
        return jsonify({'success': True, 'task': _task_to_dict(updated)})
    return jsonify({'success': False, 'error': '更新任务失败'}), 500


@tasks_bp.route('/tasks/<task_id>/trigger', methods=['POST'])
def api_trigger_task(task_id: str):
    """立即触发任务（ERROR 状态同样允许重试）"""
    scheduler = get_scheduler(tasks_bp)
    ok, reason, run = _enqueue_via_scheduler(
        scheduler, task_id, 'sync', trigger_source='manual'
    )
    if ok:
        payload = {'success': True}
        if run:
            payload['run_id'] = run.get('run_id')
        return jsonify(payload)
    return jsonify({'success': False, 'error': reason or '任务状态非空闲或不存在'}), 400


@tasks_bp.route('/tasks/<task_id>/full-overwrite', methods=['POST'])
def api_full_overwrite_task(task_id: str):
    """全量覆盖：本次运行强制覆盖已存在文件（不修改任务配置）"""
    scheduler = get_scheduler(tasks_bp)
    log_handler = get_log_handler(tasks_bp)

    task = scheduler.get_task(task_id)
    if not task:
        return jsonify({'success': False, 'error': '任务不存在'}), 404

    if log_handler:
        log_handler(f"🔥 开始执行全量覆盖: {task.name}")

    ok, reason, run = _enqueue_via_scheduler(
        scheduler,
        task_id,
        'sync',
        trigger_source='manual_overwrite',
        options={'overwrite_existing': True},
    )
    if ok:
        payload = {'success': True}
        if run:
            payload['run_id'] = run.get('run_id')
        return jsonify(payload)
    return jsonify({'success': False, 'error': reason or '触发任务失败'}), 400


@tasks_bp.route('/logs', methods=['GET'])
def api_logs():
    """获取日志（优先使用线程安全的 LogManager）"""
    task_id = request.args.get('task_id', 'general')
    log_manager = get_log_manager(tasks_bp)
    if log_manager is not None:
        return jsonify({'logs': log_manager.get_logs(task_id)})

    task_logs = getattr(tasks_bp, 'task_logs', {}) or {}
    log_lock = getattr(tasks_bp, 'log_lock', None)
    if log_lock is None:
        return jsonify({'logs': list(task_logs.get(task_id, []))})
    with log_lock:
        logs = list(task_logs.get(task_id, []))
    return jsonify({'logs': logs})


@tasks_bp.route('/logs/clear', methods=['POST'])
def api_clear_logs():
    """清除日志"""
    task_id = request.args.get('task_id', 'general')
    log_manager = get_log_manager(tasks_bp)
    if log_manager is not None:
        log_manager.clear(task_id)
        return jsonify({'success': True})

    task_logs = getattr(tasks_bp, 'task_logs', {}) or {}
    log_lock = getattr(tasks_bp, 'log_lock', None)
    if log_lock is None:
        if task_id in task_logs:
            task_logs[task_id] = []
        return jsonify({'success': True})
    with log_lock:
        if task_id in task_logs:
            task_logs[task_id] = []
    return jsonify({'success': True})


@tasks_bp.route('/directories', methods=['GET'])
def api_list_directories():
    """列出指定路径下的目录"""
    is_docker = get_is_docker(tasks_bp)
    path = request.args.get('path', '/')
    requested_path = path
    try:
        # 安全检查：确保路径存在
        target_path = Path(path)
        try:
            target_exists = target_path.exists()
        except OSError as e:
            return jsonify({
                'success': False,
                'error': f'目录状态异常，可能是挂载已断开: {e}',
                'requested_path': requested_path,
                'current_path': str(target_path),
                'directories': [],
                'mount_error': True
            })

        fallback_reason = None
        if not target_exists:
            parent = target_path.parent
            try:
                parent_available = parent.exists() and parent.is_dir()
            except OSError as e:
                parent_available = False
                fallback_reason = f'父目录状态异常，可能是挂载已断开: {e}'

            if parent_available:
                fallback_reason = f'请求目录不存在，已显示父目录: {target_path}'
                target_path = parent
            else:
                fallback_reason = fallback_reason or f'请求目录不存在: {target_path}'
                target_path = Path('/') if is_docker else Path.home()
        
        # 只列出目录
        dirs = []
        skipped_errors = []
        if target_path.is_dir():
            try:
                for item in sorted(target_path.iterdir()):
                    try:
                        if item.is_dir():
                            item.stat()
                            dirs.append({
                                'name': item.name,
                                'path': str(item),
                                'parent': str(item.parent)
                            })
                    except (PermissionError, OSError) as e:
                        skipped_errors.append(f'{item.name}: {e}')
                        continue
            except PermissionError:
                return jsonify({
                    'success': False,
                    'error': '没有权限访问此目录',
                    'requested_path': requested_path,
                    'current_path': str(target_path),
                    'directories': []
                })
            except OSError as e:
                return jsonify({
                    'success': False,
                    'error': f'读取目录失败，可能是挂载已断开: {e}',
                    'requested_path': requested_path,
                    'current_path': str(target_path),
                    'directories': [],
                    'mount_error': True
                })

        if skipped_errors and not dirs:
            return jsonify({
                'success': False,
                'error': f'目录项无法访问，可能是挂载已断开: {skipped_errors[0]}',
                'requested_path': requested_path,
                'current_path': str(target_path),
                'directories': [],
                'mount_error': True
            })
        
        return jsonify({
            'success': True,
            'requested_path': requested_path,
            'current_path': str(target_path),
            'parent_path': str(target_path.parent) if target_path.parent != target_path else None,
            'directories': dirs,
            'fallback': fallback_reason is not None,
            'warning': fallback_reason
        })
    except Exception as e:
        return jsonify({
            'success': False,
            'error': str(e),
            'requested_path': requested_path,
            'current_path': path,
            'directories': []
        })


@tasks_bp.route('/directories/mkdir', methods=['POST'])
def api_create_directory():
    """在本地目录中创建单个子文件夹（父目录必须已存在且可写）。"""
    data = request.get_json(silent=True) or {}
    raw_path = str(data.get('path') or '').strip()
    if not raw_path:
        return jsonify({'success': False, 'error': '目录路径不能为空'}), 400
    parts = raw_path.replace('\\', '/').split('/')
    if '..' in parts:
        return jsonify({'success': False, 'error': '目录路径不允许包含 ..'}), 400

    target = Path(raw_path)
    parent = target.parent
    if not parent.exists() or not parent.is_dir():
        return jsonify({'success': False, 'error': f'父目录不存在: {parent}'}), 400
    if not os.access(parent, os.W_OK):
        return jsonify({'success': False, 'error': f'父目录不可写: {parent}'}), 400
    try:
        target.mkdir(parents=False, exist_ok=True)
        return jsonify({'success': True, 'path': str(target)})
    except Exception as exc:
        return jsonify({'success': False, 'error': str(exc)}), 400


@tasks_bp.route('/cron/presets', methods=['GET'])
def api_cron_presets():
    """获取 Cron 表达式预设"""
    presets = [
        {'name': '每 5 分钟', 'expression': '*/5 * * * *', 'description': '每 5 分钟执行一次'},
        {'name': '每 10 分钟', 'expression': '*/10 * * * *', 'description': '每 10 分钟执行一次'},
        {'name': '每 15 分钟', 'expression': '*/15 * * * *', 'description': '每 15 分钟执行一次'},
        {'name': '每 30 分钟', 'expression': '*/30 * * * *', 'description': '每 30 分钟执行一次'},
        {'name': '每小时', 'expression': '0 * * * *', 'description': '每小时整点执行'},
        {'name': '每 2 小时', 'expression': '0 */2 * * *', 'description': '每 2 小时执行一次'},
        {'name': '每 6 小时', 'expression': '0 */6 * * *', 'description': '每 6 小时执行一次'},
        {'name': '每 12 小时', 'expression': '0 */12 * * *', 'description': '每 12 小时执行一次'},
        {'name': '每天凌晨 2 点', 'expression': '0 2 * * *', 'description': '每天凌晨 2:00 执行'},
        {'name': '每天凌晨 3 点', 'expression': '0 3 * * *', 'description': '每天凌晨 3:00 执行'},
        {'name': '每天早上 8 点', 'expression': '0 8 * * *', 'description': '每天早上 8:00 执行'},
        {'name': '每周一凌晨 2 点', 'expression': '0 2 * * 1', 'description': '每周一凌晨 2:00 执行'},
        {'name': '每月 1 号凌晨 2 点', 'expression': '0 2 1 * *', 'description': '每月 1 号凌晨 2:00 执行'},
        {'name': '工作日早上 9 点', 'expression': '0 9 * * 1-5', 'description': '周一到周五早上 9:00 执行'},
    ]
    return jsonify({'presets': presets})


@tasks_bp.route('/cron/random', methods=['GET'])
def api_cron_random():
    """生成随机 Cron 表达式"""
    pattern = request.args.get('pattern', 'hourly')
    
    if pattern == 'daily':
        minute = random.randint(0, 59)
        hour = random.randint(0, 23)
        expression = f"{minute} {hour} * * *"
        description = f"每天 {hour:02d}:{minute:02d} 执行"
    elif pattern == 'hourly':
        minute = random.randint(0, 59)
        expression = f"{minute} * * * *"
        description = f"每小时的第 {minute} 分钟执行"
    elif pattern == 'night':
        minute = random.randint(0, 59)
        hour = random.choice([23, 0, 1, 2, 3, 4, 5])
        expression = f"{minute} {hour} * * *"
        description = f"每天凌晨 {hour:02d}:{minute:02d} 执行"
    else:
        minute = random.randint(0, 59)
        hour = random.randint(0, 23)
        expression = f"{minute} {hour} * * *"
        description = f"每天 {hour:02d}:{minute:02d} 执行"
    
    return jsonify({
        'expression': expression,
        'description': description,
        'pattern': pattern
    })


@tasks_bp.route('/cron/validate', methods=['POST'])
def api_cron_validate():
    """验证 Cron 表达式"""
    data = request.get_json(silent=True) or {}
    expression = data.get('expression', '').strip()
    
    if not expression:
        return jsonify({'valid': False, 'error': 'Cron 表达式不能为空'})
    
    parts = expression.split()
    if len(parts) != 5:
        return jsonify({'valid': False, 'error': 'Cron 表达式应包含 5 个字段：分 时 日 月 星期'})
    
    try:
        minute, hour, day, month, day_of_week = parts
        trigger = CronTrigger(
            minute=minute,
            hour=hour,
            day=day,
            month=month,
            day_of_week=day_of_week
        )
        # 获取下次执行时间
        next_run = trigger.get_next_fire_time(None, datetime.now())
        return jsonify({
            'valid': True,
            'next_run': next_run.isoformat() if next_run else None,
            'description': f"下次执行: {next_run.strftime('%Y-%m-%d %H:%M:%S')}" if next_run else '无法计算'
        })
    except Exception as e:
        return jsonify({'valid': False, 'error': f'验证失败: {str(e)}'})


# ==================== 历史记录 API ====================

@tasks_bp.route('/history', methods=['GET'])
def api_history():
    """获取历史记录"""
    scheduler = get_scheduler(tasks_bp)
    task_id = request.args.get('task_id')
    limit = int(request.args.get('limit', 100))
    offset = int(request.args.get('offset', 0))
    
    try:
        history = scheduler.db.get_history(task_id, limit, offset)
        return jsonify({'success': True, 'history': history})
    except Exception as e:
        return jsonify({'success': False, 'error': str(e)}), 500


@tasks_bp.route('/history/file', methods=['GET'])
def api_file_history():
    """获取单个文件的审计历史"""
    scheduler = get_scheduler(tasks_bp)
    task_id = request.args.get('task_id')
    path = request.args.get('path')
    
    if not task_id or not path:
        return jsonify({'success': False, 'error': '缺少 task_id 或 path'}), 400
    
    try:
        history = scheduler.db.get_file_history(task_id, path)
        return jsonify({'success': True, 'history': history})
    except Exception as e:
        return jsonify({'success': False, 'error': str(e)}), 500


@tasks_bp.route('/tasks/<task_id>/reconstruct', methods=['POST'])
def api_reconstruct_task(task_id: str):
    """重构任务缓存（Result-driven Reconstruction）"""
    scheduler = get_scheduler(tasks_bp)
    log_handler = get_log_handler(tasks_bp)
    
    task = scheduler.get_task(task_id)
    if not task:
        return jsonify({'success': False, 'error': '任务不存在'}), 404
    
    if task.status.value != 'IDLE':
        return jsonify({'success': False, 'error': '任务状态非空闲，无法执行'}), 400
    if getattr(task, 'target_type', 'LOCAL') in ('WEBDAV', 'OPENLIST'):
        label = 'OpenList' if getattr(task, 'target_type', 'LOCAL') == 'OPENLIST' else 'WebDAV'
        return jsonify({'success': False, 'error': f'{label} 任务暂不支持缓存重构'}), 400
    
    def run_reconstruction():
        try:
            log_handler(f"🛠 开始对任务「{task.name}」执行缓存重构...")
            syncer = FileSyncer(
                source_dir=task.source_path,
                target_dir=task.target_path,
                task_id=task_id,
                db=scheduler.db
            )
            stats = syncer.reconstruct_cache_from_target(log_callback=log_handler)
            log_handler(f"✅ 任务「{task.name}」缓存重构完成")
        except Exception as e:
            log_handler(f"❌ 任务「{task.name}」缓存重构失败: {e}")
            
    threading.Thread(target=run_reconstruction, daemon=True).start()
    return jsonify({'success': True, 'message': '缓存重构已在后台启动'})

# ========== 可复核清理队列 ==========

def _verified_delete_enabled(scheduler) -> bool:
    """读取自动清源开关：优先调度器自身配置目录，回退到全局设置。"""
    loader = getattr(scheduler, '_load_system_config', None)
    if callable(loader):
        try:
            return bool(loader().get('enable_verified_delete', False))
        except Exception:
            pass
    try:
        from api.settings import load_system_config
        return bool(load_system_config().get('enable_verified_delete', False))
    except Exception:
        return False


def _scheduler_tasks(scheduler) -> dict:
    """返回 task_id -> SyncTask 映射；测试替身可能给出 list，这里统一归一化。"""
    tasks = getattr(scheduler, 'tasks', {}) or {}
    return tasks if isinstance(tasks, dict) else {}


def _decorate_deletion_items(scheduler, items):
    """补充任务名称，便于前端直接展示。"""
    tasks = _scheduler_tasks(scheduler)
    for item in items:
        task = tasks.get(item.get('task_id'))
        item['task_name'] = getattr(task, 'name', '') if task else ''
    return items


@tasks_bp.route('/deletions/preview', methods=['GET'])
def api_deletions_preview():
    """只读预览可复核清理队列（不改动文件与状态）。"""
    scheduler = get_scheduler(tasks_bp)
    task_id = (request.args.get('task_id') or '').strip() or None
    try:
        result = preview_deletions(
            scheduler.db,
            _scheduler_tasks(scheduler),
            task_id=task_id,
            storage_health=getattr(scheduler, 'storage_health', None),
        )
        items = _decorate_deletion_items(scheduler, result.get('items', []))
        return jsonify({
            'success': True,
            'enable_verified_delete': _verified_delete_enabled(scheduler),
            'summary': result.get('summary', {}),
            'items': items,
        })
    except Exception as e:
        return jsonify({'success': False, 'error': str(e)}), 500


@tasks_bp.route('/deletions/execute', methods=['POST'])
def api_deletions_execute():
    """对已到期且复核通过的记录执行真实删除。"""
    scheduler = get_scheduler(tasks_bp)
    if not _verified_delete_enabled(scheduler):
        return jsonify({
            'success': False,
            'error': '可复核自动清源开关未开启，已拒绝执行删除',
            'code': 'VERIFIED_DELETE_DISABLED',
        }), 409

    payload = request.get_json(silent=True) or {}
    task_id = (payload.get('task_id') or '').strip() or None

    tasks_map = _scheduler_tasks(scheduler)
    if task_id:
        task = tasks_map.get(task_id)
        if task is None:
            return jsonify({'success': False, 'error': '任务不存在'}), 404
        targets = [task]
    else:
        targets = [
            task for task in tasks_map.values()
            if getattr(task, 'delete_source', False)
        ]

    record_ids = None
    raw_ids = payload.get('record_ids')
    if isinstance(raw_ids, (list, tuple, set)) and raw_ids:
        try:
            record_ids = {int(value) for value in raw_ids}
        except (TypeError, ValueError):
            return jsonify({'success': False, 'error': 'record_ids 必须是整数数组'}), 400

    total = {
        'checked': 0, 'deleted': 0, 'kept': 0, 'deferred': 0,
        'invalidated': 0, 'failed': 0, 'dirs_deleted': 0,
    }
    try:
        for task in targets:
            stats = execute_verified_deletions(
                scheduler.db,
                task,
                tasks_map,
                storage_health=getattr(scheduler, 'storage_health', None),
                log_callback=getattr(tasks_bp, 'log_handler', None),
                record_ids=record_ids,
                cleanup_parent_fn=getattr(scheduler, '_cleanup_parent_dirs_for_deleted', None),
            )
            for key in total:
                total[key] += int(stats.get(key, 0) or 0)
        return jsonify({'success': True, 'stats': total})
    except Exception as e:
        return jsonify({'success': False, 'error': str(e)}), 500


@tasks_bp.route('/deletions/<int:record_id>/dismiss', methods=['POST'])
def api_deletions_dismiss(record_id: int):
    """人工忽略一条待处理清理记录。"""
    scheduler = get_scheduler(tasks_bp)
    record = scheduler.db.get_delete_record_v2(record_id)
    if not record:
        return jsonify({'success': False, 'error': '记录不存在'}), 404
    if not scheduler.db.update_delete_record_v2_state(
        record_id, 'DISMISSED', '管理员人工忽略'
    ):
        return jsonify({'success': False, 'error': '更新记录失败'}), 500
    return jsonify({'success': True})
