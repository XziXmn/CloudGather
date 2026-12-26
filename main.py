"""
CloudGather（云集）- 媒体文件同步工具
使用 Flask + HTML 前端

设计约束：
* 导入本模块不得启动调度器、不得创建/修改 config 目录下的文件；
* 只有在显式调用 create_app(start_scheduler=True) 时才获取单实例锁并启动后台线程。
"""

import atexit
import glob
import logging
import os
import sys
import time
from datetime import datetime
from logging.handlers import RotatingFileHandler
from pathlib import Path
from typing import Optional

import requests
from flask import Flask, jsonify, render_template, request

from core.bot_auth import BotAuthManager
from core.log_manager import LogManager
from core.scheduler import TaskScheduler
from version import __version__

# 版本信息
VERSION = __version__

# 环境适配：判断是否在 Docker 环境中
IS_DOCKER = os.getenv('IS_DOCKER', 'false').lower() == 'true'

# 从环境变量读取日志级别配置
LOG_LEVEL = os.getenv('LOG_LEVEL', 'INFO').upper()
CONSOLE_LEVEL = os.getenv('CONSOLE_LEVEL', 'WARNING').upper()
LOG_SAVE_DAYS = int(os.getenv('LOG_SAVE_DAYS', '7'))

MAX_LOGS = 500

# 日志初始化状态：重复调用 create_app 时不重复添加 handler
_LOGGING_STATE = {"configured": False, "file_handler": None, "console_handler": None, "log_dir": None}


def _build_file_handler(log_dir: Path) -> RotatingFileHandler:
    handler = RotatingFileHandler(
        log_dir / 'cloudgather.log',
        maxBytes=10 * 1024 * 1024,
        backupCount=5,
        encoding='utf-8',
    )
    handler.setLevel(getattr(logging, LOG_LEVEL, logging.INFO))
    handler.setFormatter(logging.Formatter(
        '[%(asctime)s] %(levelname)s: %(message)s',
        datefmt='%Y-%m-%d %H:%M:%S',
    ))
    return handler


def _setup_logging(log_dir: Path) -> RotatingFileHandler:
    """配置 root logger（幂等）。返回文件 handler 供日志管理器复用。"""
    global _LOGGING_STATE
    log_dir = Path(log_dir).resolve()

    if (
        _LOGGING_STATE["configured"]
        and _LOGGING_STATE["log_dir"] == log_dir
        and _LOGGING_STATE["file_handler"] is not None
    ):
        return _LOGGING_STATE["file_handler"]

    # 日志目录变化时替换旧 handler，避免占用已失效的日志文件
    if _LOGGING_STATE["configured"]:
        root_logger = logging.getLogger()
        for key in ("file_handler", "console_handler"):
            handler = _LOGGING_STATE.get(key)
            if handler is not None:
                try:
                    root_logger.removeHandler(handler)
                    handler.close()
                except Exception:
                    pass

    log_dir.mkdir(parents=True, exist_ok=True)

    root_logger = logging.getLogger()
    root_logger.setLevel(logging.DEBUG)

    file_handler = _build_file_handler(log_dir)
    root_logger.addHandler(file_handler)

    console_handler = logging.StreamHandler(sys.stdout)
    console_handler.setLevel(getattr(logging, CONSOLE_LEVEL, logging.WARNING))
    console_handler.setFormatter(logging.Formatter(
        '[%(asctime)s] %(levelname)s: %(message)s',
        datefmt='%Y-%m-%d %H:%M:%S',
    ))
    root_logger.addHandler(console_handler)

    # Docker 环境下强制刷新输出
    if IS_DOCKER:
        try:
            sys.stdout.reconfigure(line_buffering=True)
            sys.stderr.reconfigure(line_buffering=True)
        except Exception:
            pass

    _LOGGING_STATE = {
        "configured": True,
        "file_handler": file_handler,
        "console_handler": console_handler,
        "log_dir": log_dir,
    }

    cleanup_old_logs(log_dir, file_handler)
    return file_handler


def cleanup_old_logs(log_dir: Path = None, file_handler: logging.Handler = None):
    """清理过期日志文件"""
    log_dir = Path(log_dir or (_LOGGING_STATE.get("log_dir") or Path('logs')))
    file_handler = file_handler or _LOGGING_STATE.get("file_handler")
    if file_handler is None:
        return
    try:
        cutoff_time = time.time() - (LOG_SAVE_DAYS * 86400)
        log_files = glob.glob(str(log_dir / 'cloudgather.log.*'))
        removed_count = 0
        for log_file in log_files:
            try:
                file_path = Path(log_file)
                if file_path.stat().st_mtime < cutoff_time:
                    file_path.unlink()
                    removed_count += 1
            except Exception as exc:
                file_handler.handle(logging.LogRecord(
                    name='cloudgather', level=logging.WARNING, pathname='', lineno=0,
                    msg=f"删除过期日志失败: {log_file} - {exc}", args=(), exc_info=None,
                ))
        if removed_count > 0:
            file_handler.handle(logging.LogRecord(
                name='cloudgather', level=logging.INFO, pathname='', lineno=0,
                msg=f"✅ 已清理 {removed_count} 个过期日志文件", args=(), exc_info=None,
            ))
    except Exception as exc:
        file_handler.handle(logging.LogRecord(
            name='cloudgather', level=logging.ERROR, pathname='', lineno=0,
            msg=f"清理日志失败: {exc}", args=(), exc_info=None,
        ))


# ==================== 单实例文件锁 ====================

def acquire_scheduler_lock(lock_path: Path):
    """获取调度器单实例文件锁，失败抛 RuntimeError。返回文件句柄。"""
    lock_path = Path(lock_path)
    lock_path.parent.mkdir(parents=True, exist_ok=True)
    handle = open(lock_path, "a+b")
    try:
        if os.name == "nt":
            import msvcrt
            handle.seek(0)
            msvcrt.locking(handle.fileno(), msvcrt.LK_NBLCK, 1)
        else:
            import fcntl
            fcntl.flock(handle.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
        handle.seek(0)
        handle.truncate()
        handle.write(str(os.getpid()).encode("ascii", errors="ignore"))
        handle.flush()
        return handle
    except OSError:
        handle.close()
        raise RuntimeError(f"另一个 CloudGather 实例正在运行（锁文件: {lock_path}）")


def release_scheduler_lock(handle):
    """释放单实例文件锁。"""
    if handle is None:
        return
    try:
        if os.name == "nt":
            import msvcrt
            handle.seek(0)
            msvcrt.locking(handle.fileno(), msvcrt.LK_UNLCK, 1)
        else:
            import fcntl
            fcntl.flock(handle.fileno(), fcntl.LOCK_UN)
    except Exception:
        pass
    finally:
        try:
            handle.close()
        except Exception:
            pass


# ==================== 应用工厂 ====================

def _resolve_config_paths(config_path=None, strm_config_path=None, config_dir=None):
    if config_dir:
        base = Path(config_dir)
        config_path = config_path or str(base / "tasks.json")
        strm_config_path = strm_config_path or str(base / "strm_tasks.json")
    if not config_path:
        config_path = '/app/config/tasks.json' if IS_DOCKER else 'config/tasks.json'
    if not strm_config_path:
        strm_config_path = '/app/config/strm_tasks.json' if IS_DOCKER else 'config/strm_tasks.json'
    return config_path, strm_config_path


def create_app(config_path: Optional[str] = None,
               strm_config_path: Optional[str] = None,
               start_scheduler: bool = False,
               config_dir: Optional[str] = None,
               log_dir: Optional[str] = None,
               enable_scheduler_lock: bool = True) -> Flask:
    """构建 Flask 应用。

    Args:
        config_path: 同步任务配置路径
        strm_config_path: STRM 任务配置路径
        start_scheduler: 是否启动后台调度器（默认 False，便于测试隔离）
        config_dir: 配置目录（提供时覆盖上面两个路径的目录部分）
        log_dir: 日志目录
        enable_scheduler_lock: start_scheduler 时是否获取单实例锁
    """
    config_path, strm_config_path = _resolve_config_paths(
        config_path, strm_config_path, config_dir
    )

    file_handler = _setup_logging(Path(log_dir) if log_dir else Path('logs'))

    log_manager = LogManager(MAX_LOGS)
    log_manager.attach_file_handler(file_handler)

    scheduler = TaskScheduler(
        config_path=config_path,
        strm_config_path=strm_config_path,
    )
    scheduler.set_log_callback(log_manager.log)
    scheduler.set_task_context_callback(log_manager.set_context)

    app = Flask(__name__, static_folder='static', template_folder='html')

    bot_auth = BotAuthManager(str(Path(config_path).parent / "bot_config.json"))
    if hasattr(scheduler, 'set_bot_auth'):
        scheduler.set_bot_auth(bot_auth)

    store = {
        "scheduler": scheduler,
        "bot_auth": bot_auth,
        "log_manager": log_manager,
        "log_handler": log_manager.log,
        "config_path": config_path,
        "strm_config_path": strm_config_path,
        "is_docker": IS_DOCKER,
        "version": VERSION,
        "file_handler": file_handler,
        "lock_handle": None,
    }
    app.extensions['cloudgather'] = store

    # 注册 API 蓝图
    from api.status import status_bp, init_status_bp
    from api.tasks import tasks_bp, init_tasks_bp
    from api.settings import settings_bp, init_settings_bp
    from api.strm import strm_bp, init_strm_bp
    from api.runs import runs_bp, init_runs_bp
    from api.bot import bot_bp, init_bot_bp

    init_status_bp(scheduler, config_path, IS_DOCKER, VERSION)
    init_tasks_bp(
        scheduler, log_manager.log, IS_DOCKER, {}, None, log_manager=log_manager
    )
    init_settings_bp(
        IS_DOCKER, config_dir=str(Path(config_path).parent), bot_auth=bot_auth
    )
    init_strm_bp(scheduler, log_manager.log)
    init_runs_bp(scheduler)
    init_bot_bp(scheduler, bot_auth)

    app.register_blueprint(status_bp, url_prefix='/api')
    app.register_blueprint(tasks_bp, url_prefix='/api')
    app.register_blueprint(settings_bp, url_prefix='/api')
    app.register_blueprint(strm_bp, url_prefix='/api')
    app.register_blueprint(runs_bp, url_prefix='/api')
    app.register_blueprint(bot_bp, url_prefix='/api/bot/v1')

    @app.before_request
    def _block_bot_token_on_admin_routes():
        """Bot 凭据只能访问 Bot 入口，禁止越权管理接口。"""
        path = request.path or ''
        if path.startswith('/api/bot/v1/'):
            return None
        header = request.headers.get('Authorization', '')
        if header.lower().startswith('bearer '):
            token = header[7:].strip()
            if token.startswith('cgbot_'):
                return jsonify({
                    'success': False,
                    'error': 'BOT_TOKEN_NOT_ALLOWED_ON_ADMIN_ROUTE',
                }), 403
        return None

    @app.route('/')
    def index():
        return render_template('index.html')

    def cleanup():
        """释放调度器、数据库、单实例锁与当前日志 handler。"""
        global _LOGGING_STATE
        try:
            if scheduler.is_running:
                scheduler.stop()
        except Exception:
            pass
        try:
            scheduler.db.close()
        except Exception:
            pass
        release_scheduler_lock(store.get("lock_handle"))
        store["lock_handle"] = None

        # 仅当当前全局 handler 属于本 app 时才关闭，避免影响其他实例
        if _LOGGING_STATE.get("file_handler") is store.get("file_handler"):
            root_logger = logging.getLogger()
            for key in ("file_handler", "console_handler"):
                handler = _LOGGING_STATE.get(key)
                if handler is not None:
                    try:
                        root_logger.removeHandler(handler)
                        handler.close()
                    except Exception:
                        pass
            _LOGGING_STATE = {
                "configured": False,
                "file_handler": None,
                "console_handler": None,
                "log_dir": None,
            }

    store["cleanup"] = cleanup

    if start_scheduler:
        if enable_scheduler_lock:
            lock_path = Path(config_path).parent / ".scheduler.lock"
            store["lock_handle"] = acquire_scheduler_lock(lock_path)
        scheduler.start()

    return app


def create_bot_app(scheduler, bot_auth, log_handler=None, version: str = None) -> Flask:
    """构建只注册 Bot 蓝图的独立应用（不含任何管理路由）。"""
    app = Flask(__name__, static_folder='static', template_folder='html')
    app.extensions['cloudgather'] = {
        'scheduler': scheduler,
        'bot_auth': bot_auth,
        'log_handler': log_handler,
        'version': version or VERSION,
    }

    from api.bot import bot_bp, init_bot_bp
    if (getattr(scheduler, 'bot_auth', None) is None
            and hasattr(scheduler, 'set_bot_auth')):
        scheduler.set_bot_auth(bot_auth)
    init_bot_bp(scheduler, bot_auth)
    app.register_blueprint(bot_bp, url_prefix='/api/bot/v1')
    return app


def fetch_hitokoto():
    """获取一言"""
    try:
        response = requests.get('https://v1.hitokoto.cn/', timeout=5)
        data = response.json()
        text = data.get('hitokoto', '今天也要加油哦！')
        from_who = data.get('from', '')
        return f"{text} —— {from_who}" if from_who else text
    except Exception:
        return '保持热爱，奔赴山海'


if __name__ == '__main__':
    # 获取一言
    hitokoto = fetch_hitokoto()

    debug_env = os.getenv('FLASK_DEBUG')
    debug_mode = (not IS_DOCKER) if debug_env is None else (debug_env.lower() in ('1', 'true', 'yes'))
    host = os.getenv('HOST', '0.0.0.0' if IS_DOCKER else '127.0.0.1')
    port = int(os.getenv('PORT', '3602'))
    config_dir = os.getenv('CONFIG_DIR') or None
    log_dir = os.getenv('LOG_DIR') or None

    is_reloader_child = os.environ.get('WERKZEUG_RUN_MAIN') == 'true'
    should_start_scheduler = (not debug_mode) or is_reloader_child

    app = create_app(
        start_scheduler=should_start_scheduler,
        config_dir=config_dir,
        log_dir=log_dir,
    )
    atexit.register(app.extensions['cloudgather']['cleanup'])

    if IS_DOCKER or (not debug_mode) or is_reloader_child:
        print(f'\n✅ CloudGather v{VERSION} 启动成功')
        print(f'⏰ 时区: {os.getenv("TZ", "UTC")}')
        print(f'🌐 访问地址: http://{host}:{port}')
        print(f'💬 一言: {hitokoto}')
        print('▶️  服务运行中... (按 CTRL+C 停止)\n')

    app.run(
        host=host,
        port=port,
        debug=debug_mode,
    )
