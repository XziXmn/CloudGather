"""
状态与系统信息 API 蓝图
"""
import psutil
from datetime import datetime
from pathlib import Path
from flask import Blueprint, jsonify

from api.context import get_scheduler

status_bp = Blueprint('status', __name__)


def init_status_bp(scheduler, config_path: str, is_docker: bool, version: str):
    """初始化状态蓝图，注入依赖"""
    status_bp.scheduler = scheduler
    status_bp.config_path = config_path
    status_bp.is_docker = is_docker
    status_bp.version = version


def _task_status_counts(tasks) -> dict:
    """统计任务状态分布"""
    return {
        'total': len(tasks),
        'enabled': sum(1 for t in tasks if t.enabled),
        'disabled': sum(1 for t in tasks if not t.enabled),
        'idle': sum(1 for t in tasks if t.status.value == 'IDLE'),
        'running': sum(1 for t in tasks if t.status.value == 'RUNNING'),
        'queued': sum(1 for t in tasks if t.status.value == 'QUEUED'),
        'error': sum(1 for t in tasks if t.status.value == 'ERROR'),
        'waiting_recovery': sum(1 for t in tasks if t.status.value == 'WAITING_RECOVERY'),
    }


def _storage_health_snapshot(scheduler) -> list:
    """存储健康快照，兼容没有该能力的旧调度器/测试替身。"""
    manager = getattr(scheduler, 'storage_health', None)
    if manager is None or not hasattr(manager, 'get_snapshot'):
        return []
    try:
        return manager.get_snapshot()
    except Exception:
        return []


def _execution_pool_snapshot(scheduler) -> dict:
    """执行池快照，兼容没有该能力的旧调度器/测试替身。"""
    pool = getattr(scheduler, 'execution_pool', None)
    if pool is None or not hasattr(pool, 'get_snapshot'):
        return {}
    try:
        return pool.get_snapshot()
    except Exception:
        return {}


def _public_task_dict(task, system_key: str) -> dict:
    """任务脱敏字典，供队列接口使用"""
    data = task.to_dict()
    data.pop('openlist_password', None)
    data.pop('openlist_token', None)
    data['system_key'] = system_key
    data['task_type'] = 'STRM' if system_key == 'strm' else 'SYNC'
    if system_key == 'strm':
        data['source_path'] = getattr(task, 'source_dir', '')
        data['target_path'] = getattr(task, 'target_dir', '')
    else:
        data.setdefault('source_path', getattr(task, 'source_path', ''))
        data.setdefault('target_path', getattr(task, 'target_path', ''))
    return data


def _get_app_value(key, fallback):
    """优先读取 create_app 注入的依赖，回退到蓝图属性。"""
    try:
        from flask import current_app

        store = current_app.extensions.get('cloudgather')
        if isinstance(store, dict) and store.get(key) is not None:
            return store[key]
    except Exception:
        pass
    return fallback


@status_bp.route('/status', methods=['GET'])
def api_status():
    """获取系统状态"""
    scheduler = get_scheduler(status_bp)
    config_path = _get_app_value('config_path', status_bp.config_path)
    is_docker = _get_app_value('is_docker', status_bp.is_docker)
    version = _get_app_value('version', status_bp.version)

    # 获取系统资源信息
    memory = psutil.virtual_memory()
    cpu_percent = psutil.cpu_percent(interval=0.1)
    disk_usage = psutil.disk_usage('/')

    sync_tasks = list(getattr(scheduler, 'tasks', {}).values())
    strm_tasks = list(getattr(scheduler, 'strm_tasks', {}).values())
    all_tasks = sync_tasks + strm_tasks

    # 统计任务状态（同步 + STRM）
    task_stats = _task_status_counts(all_tasks)
    task_stats['sync_total'] = len(sync_tasks)
    task_stats['strm_total'] = len(strm_tasks)

    # 获取最近执行任务
    recent_tasks = sorted(
        [t for t in all_tasks if t.last_run_time],
        key=lambda x: x.last_run_time or '',
        reverse=True
    )[:5]

    # 配置文件信息
    config_stat = None
    config_path_obj = Path(config_path)
    if config_path_obj.exists():
        stat = config_path_obj.stat()
        config_stat = {
            'size': stat.st_size,
            'modified': datetime.fromtimestamp(stat.st_mtime).isoformat()
        }

    strm_ids = {t.id for t in strm_tasks}

    return jsonify({
        'running': scheduler.is_running,
        'queue_size': scheduler.get_queue_size(),
        'task_count': len(sync_tasks),
        'strm_task_count': len(strm_tasks),
        'total_task_count': len(all_tasks),
        'config_path': str(config_path),
        'is_docker': is_docker,
        'version': version,

        # 配置健康状态
        'config_health': {
            'exists': config_path_obj.exists(),
            'dir_exists': config_path_obj.parent.exists(),
            'dir_writable': config_path_obj.parent.exists() and config_path_obj.parent.is_dir(),
            'file_writable': config_path_obj.is_file() if config_path_obj.exists() else None,
            'file_stat': config_stat
        },

        # 任务统计
        'task_stats': task_stats,

        # 配置自动迁移摘要
        'config_migration': getattr(scheduler, 'config_migration_result', None),

        # 存储健康快照（挂载探测结果）
        'storage_health': _storage_health_snapshot(scheduler),

        # 执行池快照（并发存储数、活动任务、隔离存储、残留进程）
        'execution_pool': _execution_pool_snapshot(scheduler),

        # 最近执行的任务（包含 STRM）
        'recent_tasks': [
            {
                'id': t.id,
                'name': t.name,
                'last_run_time': t.last_run_time,
                'status': t.status.value,
                'task_type': 'STRM' if t.id in strm_ids else 'SYNC'
            } for t in recent_tasks
        ],

        # 系统资源
        'system': {
            'cpu_percent': cpu_percent,
            'memory_total': memory.total,
            'memory_used': memory.used,
            'memory_percent': memory.percent,
            'memory_available': memory.available,
            'disk_total': disk_usage.total,
            'disk_used': disk_usage.used,
            'disk_free': disk_usage.free,
            'disk_percent': disk_usage.percent
        }
    })


@status_bp.route('/scheduler/start', methods=['POST'])
def api_start_scheduler():
    """启动调度器"""
    scheduler = get_scheduler(status_bp)
    if not scheduler.is_running:
        scheduler.start()
    return jsonify({'success': True, 'running': scheduler.is_running})


@status_bp.route('/scheduler/stop', methods=['POST'])
def api_stop_scheduler():
    """停止调度器"""
    scheduler = get_scheduler(status_bp)
    if scheduler.is_running:
        scheduler.stop()
    return jsonify({'success': True, 'running': scheduler.is_running})


@status_bp.route('/queue', methods=['GET'])
def api_queue():
    """获取当前任务队列信息（同步 + STRM）"""
    scheduler = get_scheduler(status_bp)
    queue_tasks = []

    if hasattr(scheduler, 'get_queue_snapshot'):
        for item in scheduler.get_queue_snapshot():
            task = item.get('task')
            system_key = item.get('system_key', 'sync')
            if task is None:
                continue
            data = _public_task_dict(task, system_key)
            next_run_time = scheduler.get_next_run_time(task.id) if system_key == 'sync' else None
            data['next_run_time'] = next_run_time.isoformat() if next_run_time else None
            queue_tasks.append(data)
        return jsonify({'queue': queue_tasks})

    # 回退：兼容没有快照接口的旧调度器
    with scheduler.task_queue.mutex:
        queue_list = list(scheduler.task_queue.queue)

    for item in queue_list:
        system_key = 'sync'
        task_id = item
        if isinstance(item, tuple):
            if len(item) >= 2:
                system_key, task_id = item[0], item[1]
            else:
                continue
        if system_key == 'sync':
            task = scheduler.get_task(task_id)
        else:
            task = getattr(scheduler, 'strm_tasks', {}).get(task_id)
        if not task:
            continue
        data = _public_task_dict(task, system_key)
        next_run_time = scheduler.get_next_run_time(task.id) if system_key == 'sync' else None
        data['next_run_time'] = next_run_time.isoformat() if next_run_time else None
        queue_tasks.append(data)

    return jsonify({'queue': queue_tasks})
