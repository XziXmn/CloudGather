"""旧版本配置文件兼容与自动迁移引擎。

支持从 v0.1~v0.6.x 跨级平滑升级到当前配置格式（schema_version = 2）：
- tasks.json：兼容顶层纯数组、缺失 schema_version/id、旧字段别名（source_dir/target_dir/
  interval_seconds）、废弃字段（verify_md5）、缺失 rule_* 三键自动补 rule_not_exists=True；
  原样保留 delete_queue 交由调度器迁入 SQLite delete_queue_v2（FROZEN_LEGACY）。
- strm_tasks.json：兼容顶层纯数组、旧 alist_* 键名、RawURL 大小写与别名、智能保护默认补齐。
- alist.json -> openlist.json：仅在 openlist.json 不存在时自动生成规范副本（保留原 alist.json）。
- openlist.json / webdav.json / extensions.json / system.json：兼容常见旧键名、列表扩展名、
  Bearer 前缀剥离与默认值补齐。
- 幂等性：无实际变更时不写入磁盘、不生成冗余备份；有变更前先快照到 config/backups/。
"""

from __future__ import annotations

import shutil
from datetime import datetime
from pathlib import Path
from typing import Any, Callable, Dict, List, Optional, Tuple

from core.config_store import atomic_write_json, safe_load_json
from core.models import StrmTask, SyncTask, _coerce_bool, _coerce_float, _coerce_int, _strip_bearer

CONFIG_SCHEMA_VERSION = 2

DEFAULT_EXTENSIONS: Dict[str, str] = {
    "subtitle": ".srt,.ass,.ssa,.sub,.vtt",
    "image": ".jpg,.jpeg,.png,.bmp,.gif,.webp",
    "nfo": ".nfo",
    "other": "",
}

DEFAULT_SYSTEM_CONFIG: Dict[str, Any] = {
    "sync_retry_count": 3,
    "max_concurrent_storages": 2,
    "isolate_worker_process": False,
    "worker_heartbeat_timeout": 60.0,
    "enable_verified_delete": False,
}

BACKUP_WHITELIST = (
    "alist.json",
    "openlist.json",
    "webdav.json",
    "extensions.json",
    "system.json",
    "tasks.json",
    "strm_tasks.json",
)


def _norm_ext_value(value: Any) -> str:
    items: List[str] = []
    if isinstance(value, str):
        raw_parts = value.replace(";", ",").split(",")
        items = [p.strip().lower() for p in raw_parts if p.strip()]
    elif isinstance(value, (list, tuple, set)):
        items = [str(p).strip().lower() for p in value if str(p).strip()]
    normalized: List[str] = []
    for item in items:
        ext = item if item.startswith(".") else f".{item}"
        if ext != "." and ext not in normalized:
            normalized.append(ext)
    return ",".join(normalized)


def normalize_openlist_config(data: Any) -> dict:
    """规范化 OpenList / 旧 Alist 配置。"""
    if not isinstance(data, dict) or not data:
        return {}
    url = str(data.get("url") or data.get("server_url") or data.get("alist_url") or "").strip()
    username = str(data.get("username") or "").strip()
    password = str(data.get("password") or "")
    token = _strip_bearer(data.get("token")) or ""
    public_url = str(data.get("public_url") or data.get("public_host") or "").strip()

    if not any((url, username, password, token, public_url)):
        return {}
    return {
        "url": url,
        "username": username,
        "password": password,
        "token": token,
        "public_url": public_url,
    }


def normalize_webdav_config(data: Any) -> dict:
    """规范化 WebDAV 配置。"""
    if not isinstance(data, dict) or not data:
        return {}
    url = str(data.get("url") or data.get("server_url") or "").strip()
    username = str(data.get("username") or "").strip()
    password = str(data.get("password") or "")
    root_path = str(data.get("root_path") or data.get("root") or "/").strip() or "/"
    timeout = _coerce_int(data.get("timeout", 30), 30, minimum=5)
    if timeout > 300:
        timeout = 300

    if not any((url, username, password)):
        return {}
    return {
        "url": url,
        "username": username,
        "password": password,
        "root_path": root_path,
        "timeout": timeout,
    }


def normalize_extensions_config(data: Any) -> dict:
    """规范化扩展名配置：合并默认值、兼容列表与无点后缀。"""
    config = dict(DEFAULT_EXTENSIONS)
    if not isinstance(data, dict):
        return config
    for key in ("subtitle", "image", "nfo", "other"):
        if key in data and data[key] is not None:
            config[key] = _norm_ext_value(data[key])
    return config


def normalize_system_config(data: Any) -> dict:
    """规范化系统通用配置：兼容旧键名并补齐安全默认值。"""
    config = dict(DEFAULT_SYSTEM_CONFIG)
    if not isinstance(data, dict):
        return config

    raw_retry = data.get("sync_retry_count") if "sync_retry_count" in data else data.get("retry_count")
    if raw_retry is not None:
        retry = _coerce_int(raw_retry, 3, minimum=0)
        config["sync_retry_count"] = min(retry, 10)

    raw_workers = data.get("max_concurrent_storages") if "max_concurrent_storages" in data else data.get("max_workers")
    if raw_workers is not None:
        workers = _coerce_int(raw_workers, 2, minimum=1)
        config["max_concurrent_storages"] = min(workers, 4)

    if "isolate_worker_process" in data:
        config["isolate_worker_process"] = _coerce_bool(data.get("isolate_worker_process"), False)

    raw_hb = data.get("worker_heartbeat_timeout") if "worker_heartbeat_timeout" in data else data.get("heartbeat_timeout")
    if raw_hb is not None:
        config["worker_heartbeat_timeout"] = _coerce_float(raw_hb, 60.0, minimum=5.0)

    if "enable_verified_delete" in data:
        config["enable_verified_delete"] = _coerce_bool(data.get("enable_verified_delete"), False)
    else:
        config["enable_verified_delete"] = False

    return config


def normalize_tasks_document(data: Any, kind: str = "sync") -> Tuple[dict, bool, List[str]]:
    """规范化 tasks.json / strm_tasks.json 文档。

    Returns:
        (normalized_doc, changed, warnings)
    """
    warnings: List[str] = []
    was_list = isinstance(data, list)

    if was_list:
        raw_doc: Dict[str, Any] = {"tasks": data}
        raw_version = 0
        raw_tasks: Any = data
    elif isinstance(data, dict):
        raw_doc = data
        try:
            raw_version = int(data.get("schema_version") or 0)
        except (TypeError, ValueError):
            raw_version = 0
        raw_tasks = data.get("tasks")
    else:
        warnings.append(f"{kind} 任务配置顶层结构异常（非 dict/list）")
        empty_doc: Dict[str, Any] = {
            "schema_version": CONFIG_SCHEMA_VERSION,
            "tasks": [],
            "last_saved": datetime.now().isoformat(),
        }
        if kind == "sync":
            empty_doc["delete_queue"] = []
        return empty_doc, True, warnings

    tasks_not_list = not isinstance(raw_tasks, list)
    task_items = raw_tasks if isinstance(raw_tasks, list) else []

    cls = SyncTask if kind == "sync" else StrmTask
    normalized_tasks: List[dict] = []
    task_changed = False

    for idx, item in enumerate(task_items):
        if not isinstance(item, dict):
            warnings.append(f"{kind} 任务第 {idx + 1} 项不是对象，已跳过")
            task_changed = True
            continue
        try:
            obj = cls.from_dict(item)
            dumped = obj.to_dict()
            if dumped != item:
                task_changed = True
            normalized_tasks.append(dumped)
        except Exception as exc:
            name = item.get("name") or f"#{idx + 1}"
            warnings.append(f"{kind} 任务「{name}」迁移失败，已跳过: {exc}")
            task_changed = True

    doc: Dict[str, Any] = {
        "schema_version": CONFIG_SCHEMA_VERSION,
        "tasks": normalized_tasks,
        "last_saved": raw_doc.get("last_saved") or datetime.now().isoformat(),
    }

    extra_changed = False
    if kind == "sync":
        raw_dq = raw_doc.get("delete_queue")
        if isinstance(raw_dq, list):
            # 原样保留，交由 TaskScheduler.load_tasks() 迁入 SQLite delete_queue_v2 后清空
            doc["delete_queue"] = raw_dq
        else:
            doc["delete_queue"] = []
            if "delete_queue" in raw_doc:
                extra_changed = True

    changed = was_list or raw_version < CONFIG_SCHEMA_VERSION or tasks_not_list or task_changed or extra_changed
    return doc, changed, warnings


def _backup_existing_configs(config_dir: Path) -> Path:
    stamp = datetime.now().strftime("%Y%m%d_%H%M%S_%f")
    backup_dir = config_dir / "backups" / f"pre_config_migrate_{stamp}"
    backup_dir.mkdir(parents=True, exist_ok=True)
    for name in BACKUP_WHITELIST:
        src = config_dir / name
        if src.is_file():
            try:
                shutil.copy2(src, backup_dir / name)
            except OSError:
                pass
    return backup_dir


def migrate_config_dir(
    config_dir,
    log_callback: Optional[Callable[[str], None]] = None,
) -> dict:
    """扫描并幂等迁移配置目录下的全部旧版 JSON 文件。"""
    config_path = Path(config_dir)
    config_path.mkdir(parents=True, exist_ok=True)

    warnings: List[str] = []
    pending_writes: List[Tuple[Path, dict, str]] = []

    def _log(msg: str):
        if log_callback:
            try:
                log_callback(msg)
            except Exception:
                pass

    # 1) alist.json -> openlist.json（仅当 openlist.json 不存在时迁移，保留原 alist.json）
    alist_file = config_path / "alist.json"
    openlist_file = config_path / "openlist.json"
    if openlist_file.is_file():
        raw, err = safe_load_json(openlist_file, default=None)
        if err:
            warnings.append(err)
        elif isinstance(raw, dict):
            norm = normalize_openlist_config(raw)
            if norm != raw:
                pending_writes.append((openlist_file, norm, "openlist.json"))
    elif alist_file.is_file():
        raw, err = safe_load_json(alist_file, default=None)
        if err:
            warnings.append(err)
        elif isinstance(raw, dict):
            norm = normalize_openlist_config(raw)
            if norm:
                pending_writes.append((openlist_file, norm, "openlist.json (from alist.json)"))

    # 2) webdav.json
    webdav_file = config_path / "webdav.json"
    if webdav_file.is_file():
        raw, err = safe_load_json(webdav_file, default=None)
        if err:
            warnings.append(err)
        elif isinstance(raw, dict):
            norm = normalize_webdav_config(raw)
            if norm != raw:
                pending_writes.append((webdav_file, norm, "webdav.json"))

    # 3) extensions.json
    ext_file = config_path / "extensions.json"
    if ext_file.is_file():
        raw, err = safe_load_json(ext_file, default=None)
        if err:
            warnings.append(err)
        elif isinstance(raw, dict):
            norm = normalize_extensions_config(raw)
            if norm != raw:
                pending_writes.append((ext_file, norm, "extensions.json"))

    # 4) system.json
    sys_file = config_path / "system.json"
    if sys_file.is_file():
        raw, err = safe_load_json(sys_file, default=None)
        if err:
            warnings.append(err)
        elif isinstance(raw, dict):
            norm = normalize_system_config(raw)
            if norm != raw:
                pending_writes.append((sys_file, norm, "system.json"))

    # 5) tasks.json
    tasks_file = config_path / "tasks.json"
    if tasks_file.is_file():
        raw, err = safe_load_json(tasks_file, default=None)
        if err:
            warnings.append(err)
        elif raw is not None:
            norm, changed, w = normalize_tasks_document(raw, kind="sync")
            warnings.extend(w)
            if changed:
                pending_writes.append((tasks_file, norm, "tasks.json"))

    # 6) strm_tasks.json
    strm_file = config_path / "strm_tasks.json"
    if strm_file.is_file():
        raw, err = safe_load_json(strm_file, default=None)
        if err:
            warnings.append(err)
        elif raw is not None:
            norm, changed, w = normalize_tasks_document(raw, kind="strm")
            warnings.extend(w)
            if changed:
                pending_writes.append((strm_file, norm, "strm_tasks.json"))

    for msg in warnings:
        _log(f"⚠ 配置迁移提示: {msg}")

    if not pending_writes:
        return {
            "migrated": False,
            "backup_dir": None,
            "migrated_files": [],
            "warnings": warnings,
        }

    backup_dir = _backup_existing_configs(config_path)
    migrated_files: List[str] = []
    for target_path, content, label in pending_writes:
        if atomic_write_json(target_path, content):
            migrated_files.append(label)
        else:
            warnings.append(f"原子写入失败: {target_path}")

    if migrated_files:
        _log(f"🔄 已自动迁移旧版配置 ({', '.join(migrated_files)})，迁移前备份: {backup_dir}")

    return {
        "migrated": bool(migrated_files),
        "backup_dir": str(backup_dir),
        "migrated_files": migrated_files,
        "warnings": warnings,
    }
