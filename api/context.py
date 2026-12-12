"""蓝图运行期依赖获取。

优先从 ``current_app.extensions['cloudgather']`` 读取由 ``create_app`` 注入的
依赖；没有应用上下文时回退到蓝图自身的属性。这样既能消除 import 副作用，
又保持旧测试中 ``init_xxx_bp(FakeScheduler(), ...)`` 的用法兼容。
"""

from __future__ import annotations

from typing import Any, Optional


def _extension_store() -> Optional[dict]:
    try:
        from flask import current_app

        store = current_app.extensions.get("cloudgather")
        return store if isinstance(store, dict) else None
    except Exception:
        return None


def get_scheduler(bp: Any):
    store = _extension_store()
    if store and store.get("scheduler") is not None:
        return store["scheduler"]
    return getattr(bp, "scheduler", None)


def get_log_manager(bp: Any):
    store = _extension_store()
    if store and store.get("log_manager") is not None:
        return store["log_manager"]
    return getattr(bp, "log_manager", None)


def get_log_handler(bp: Any):
    store = _extension_store()
    if store and store.get("log_handler") is not None:
        return store["log_handler"]
    return getattr(bp, "log_handler", None)


def get_task_logs(bp: Any):
    store = _extension_store()
    if store and store.get("log_manager") is not None:
        return store["log_manager"]
    return getattr(bp, "task_logs", None)


def get_is_docker(bp: Any, default: bool = False) -> bool:
    store = _extension_store()
    if store and "is_docker" in store:
        return bool(store["is_docker"])
    return bool(getattr(bp, "is_docker", default))


def get_bot_auth(bp: Any):
    store = _extension_store()
    if store and store.get("bot_auth") is not None:
        return store["bot_auth"]
    return getattr(bp, "bot_auth", None)
