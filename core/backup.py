"""配置与 SQLite 数据库的在线备份、校验与恢复（v1.0.0-rc1）。

设计要点：
1. 数据库使用 SQLite 官方 ``Connection.backup`` 在线快照，不需要停机；
2. 每个备份目录写入 ``manifest.json``，记录大小与 SHA-256，恢复前强制校验；
3. 恢复前自动创建 ``pre-restore:`` 安全快照，校验失败或存在活动运行一律拒绝；
4. 仅恢复白名单配置文件，备份编号做严格格式与路径边界校验，禁止目录穿越。
"""

from __future__ import annotations

import os
import re
import shutil
import sqlite3
import tempfile
import uuid
from datetime import datetime
from pathlib import Path
from typing import Any, Dict, List, Optional

import version as version_module
from core.config_store import atomic_write_json, safe_load_json

CONFIG_FILES = (
    "tasks.json",
    "strm_tasks.json",
    "system.json",
    "extensions.json",
    "openlist.json",
    "webdav.json",
    "bot_config.json",
)
DB_FILENAME = "cloudgather.db"
MANIFEST_FILENAME = "manifest.json"
BACKUP_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,95}$")
MAX_NOTE_LEN = 200
HASH_CHUNK_SIZE = 64 * 1024


class BackupConflictError(RuntimeError):
    """存在运行中或排队中的任务时拒绝在线恢复。"""


def _sha256_file(path: Path) -> str:
    import hashlib

    digest = hashlib.sha256()
    with open(path, "rb") as file_obj:
        while True:
            chunk = file_obj.read(HASH_CHUNK_SIZE)
            if not chunk:
                break
            digest.update(chunk)
    return digest.hexdigest()


def _is_within(base: str, candidate: str) -> bool:
    """严格子树判断（realpath + normcase + commonpath）。"""
    try:
        base_key = os.path.normcase(os.path.realpath(str(base)))
        candidate_key = os.path.normcase(os.path.realpath(str(candidate)))
        return os.path.commonpath([base_key, candidate_key]) == base_key
    except (ValueError, OSError):
        return False


def _resolve_backup_dir(backups_dir, backup_id) -> Path:
    if not isinstance(backup_id, str) or not BACKUP_ID_RE.match(backup_id or ""):
        raise ValueError("备份编号格式非法")
    root = Path(backups_dir)
    candidate = root / backup_id
    if not _is_within(str(root), str(candidate)):
        raise ValueError("备份编号越界")
    return candidate


def _copy_sqlite_online(src_db: Path, dst_db: Path) -> int:
    """用 SQLite 在线备份 API 复制数据库，返回 schema 版本。"""
    src_db = Path(src_db)
    dst_db = Path(dst_db)
    dst_db.parent.mkdir(parents=True, exist_ok=True)

    source = sqlite3.connect(str(src_db))
    target = sqlite3.connect(str(dst_db))
    try:
        source.backup(target)
        target.commit()
    finally:
        target.close()
        source.close()

    check = sqlite3.connect(str(dst_db))
    try:
        row = check.execute("PRAGMA integrity_check").fetchone()
        verdict = str(row[0]).strip().lower() if row else ""
        if verdict != "ok":
            raise ValueError(f"数据库完整性校验失败: {verdict or 'empty'}")
        try:
            found = check.execute("SELECT MAX(version) FROM db_schema_version").fetchone()
            return int(found[0] or 0) if found else 0
        except sqlite3.Error:
            return 0
    finally:
        check.close()


def _atomic_copy_file(src: Path, dst: Path) -> None:
    """同目录临时文件 + fsync + os.replace，避免恢复中断留下半截文件。"""
    src = Path(src)
    dst = Path(dst)
    dst.parent.mkdir(parents=True, exist_ok=True)
    fd, temp_name = tempfile.mkstemp(
        prefix=f".{dst.name}.", suffix=".tmp", dir=str(dst.parent)
    )
    try:
        with os.fdopen(fd, "wb") as out, open(src, "rb") as inp:
            while True:
                chunk = inp.read(1024 * 1024)
                if not chunk:
                    break
                out.write(chunk)
            out.flush()
            os.fsync(out.fileno())
        os.replace(temp_name, dst)
    except Exception:
        try:
            os.unlink(temp_name)
        except OSError:
            pass
        raise


def _file_entry(path: Path) -> Dict[str, Any]:
    return {
        "name": path.name,
        "size": path.stat().st_size,
        "sha256": _sha256_file(path),
    }


def create_backup(config_dir, db_path=None, backups_dir=None, note: str = "",
                  app_version: Optional[str] = None) -> Dict[str, Any]:
    """创建一份在线备份，返回摘要信息。"""
    config_dir = Path(config_dir)
    db_path = Path(db_path) if db_path else config_dir / DB_FILENAME
    backups_dir = Path(backups_dir) if backups_dir else config_dir / "backups"
    backups_dir.mkdir(parents=True, exist_ok=True)

    now = datetime.now()
    created_at = now.isoformat()
    backup_id = f"{now.strftime('%Y%m%d-%H%M%S')}-{uuid.uuid4().hex[:6]}"
    temp_dir = backups_dir / f".tmp_{backup_id}"
    final_dir = backups_dir / backup_id

    if temp_dir.exists():
        shutil.rmtree(temp_dir, ignore_errors=True)
    temp_dir.mkdir(parents=True, exist_ok=False)

    files: List[Dict[str, Any]] = []
    schema_version = 0
    try:
        if db_path.is_file():
            schema_version = _copy_sqlite_online(db_path, temp_dir / DB_FILENAME)
            files.append(_file_entry(temp_dir / DB_FILENAME))

        for name in CONFIG_FILES:
            source = config_dir / name
            if source.is_file():
                _atomic_copy_file(source, temp_dir / name)
                files.append(_file_entry(temp_dir / name))

        manifest = {
            "backup_id": backup_id,
            "created_at": created_at,
            "app_version": str(app_version or getattr(version_module, "__version__", "")),
            "schema_version": int(schema_version),
            "note": str(note or "")[:MAX_NOTE_LEN],
            "files": files,
        }
        if not atomic_write_json(temp_dir / MANIFEST_FILENAME, manifest):
            raise OSError("备份清单写入失败")

        if final_dir.exists():
            shutil.rmtree(final_dir, ignore_errors=True)
        os.replace(str(temp_dir), str(final_dir))
    except Exception:
        shutil.rmtree(temp_dir, ignore_errors=True)
        raise

    return {
        "backup_id": backup_id,
        "created_at": created_at,
        "app_version": manifest["app_version"],
        "schema_version": int(schema_version),
        "note": manifest["note"],
        "file_count": len(files),
        "total_size": sum(int(item["size"]) for item in files),
        "files": files,
    }


def list_backups(config_dir, backups_dir=None) -> List[Dict[str, Any]]:
    """列出可用备份摘要，按创建时间倒序；损坏条目直接跳过。"""
    root = Path(backups_dir) if backups_dir else Path(config_dir) / "backups"
    if not root.is_dir():
        return []

    items: List[Dict[str, Any]] = []
    for entry in root.iterdir():
        if not entry.is_dir() or entry.name.startswith(".tmp_"):
            continue
        manifest_path = entry / MANIFEST_FILENAME
        if not manifest_path.is_file():
            continue
        manifest, _error = safe_load_json(manifest_path, default=None)
        if not isinstance(manifest, dict) or not manifest:
            continue
        files = manifest.get("files")
        if not isinstance(files, list):
            files = []
        items.append({
            "backup_id": str(manifest.get("backup_id") or entry.name),
            "created_at": manifest.get("created_at"),
            "app_version": manifest.get("app_version"),
            "schema_version": manifest.get("schema_version", 0),
            "note": manifest.get("note", ""),
            "file_count": len(files),
            "total_size": sum(
                int(item.get("size", 0) or 0)
                for item in files
                if isinstance(item, dict)
            ),
        })

    items.sort(
        key=lambda item: (str(item.get("created_at") or ""), str(item.get("backup_id") or "")),
        reverse=True,
    )
    return items


def verify_backup(backup_dir) -> Dict[str, Any]:
    """校验备份清单、文件大小与 SHA-256，以及 SQLite 完整性。"""
    directory = Path(backup_dir)
    result: Dict[str, Any] = {
        "valid": False,
        "backup_id": directory.name,
        "errors": [],
        "checked_files": 0,
        "app_version": None,
        "schema_version": 0,
    }

    manifest, error = safe_load_json(directory / MANIFEST_FILENAME, default=None)
    if error:
        result["errors"].append(error)
    if not isinstance(manifest, dict):
        result["errors"].append("manifest.json 缺失或格式非法")
        return result

    result["backup_id"] = str(manifest.get("backup_id") or directory.name)
    result["app_version"] = manifest.get("app_version")
    try:
        result["schema_version"] = int(manifest.get("schema_version") or 0)
    except (TypeError, ValueError):
        result["schema_version"] = 0
        result["errors"].append("schema_version 非法")

    files = manifest.get("files")
    if not isinstance(files, list) or not files:
        result["errors"].append("备份未包含任何文件")
        return result

    seen = set()
    for entry in files:
        if not isinstance(entry, dict):
            result["errors"].append("files 条目格式非法")
            continue
        name = str(entry.get("name") or "")
        if (not name or name in (".", "..") or name != Path(name).name
                or "/" in name or "\\" in name):
            result["errors"].append(f"非法文件名: {name!r}")
            continue
        if name in seen:
            result["errors"].append(f"重复文件: {name}")
            continue
        seen.add(name)

        target = directory / name
        if not target.is_file():
            result["errors"].append(f"文件缺失: {name}")
            continue
        try:
            expected_size = int(entry.get("size"))
        except (TypeError, ValueError):
            result["errors"].append(f"文件大小非法: {name}")
            continue
        actual_size = target.stat().st_size
        if actual_size != expected_size:
            result["errors"].append(
                f"文件大小不一致: {name} (期望 {expected_size}, 实际 {actual_size})"
            )
            continue
        expected_hash = str(entry.get("sha256") or "").lower()
        actual_hash = _sha256_file(target)
        if not expected_hash or actual_hash != expected_hash:
            result["errors"].append(f"文件摘要不一致: {name}")
            continue
        result["checked_files"] += 1

    db_file = directory / DB_FILENAME
    if db_file.is_file():
        try:
            conn = sqlite3.connect(str(db_file))
            try:
                row = conn.execute("PRAGMA integrity_check").fetchone()
            finally:
                conn.close()
            verdict = str(row[0]).strip().lower() if row else ""
            if verdict != "ok":
                result["errors"].append(f"数据库完整性校验失败: {verdict or 'empty'}")
        except sqlite3.Error as exc:
            result["errors"].append(f"数据库无法打开: {exc}")

    result["valid"] = not result["errors"]
    return result


def _has_active_runs(scheduler) -> bool:
    """检查内存任务状态与数据库活动运行。"""
    for registry in ("tasks", "strm_tasks"):
        for task in (getattr(scheduler, registry, {}) or {}).values():
            value = getattr(getattr(task, "status", None), "value", "") or ""
            if str(value).upper() in ("QUEUED", "RUNNING"):
                return True

    db = getattr(scheduler, "db", None)
    if db is None:
        return False
    try:
        runs = db.list_runs(limit=200)
    except Exception:
        return False
    for run in runs or []:
        if str(run.get("state") or "").upper() in ("QUEUED", "CHECKING", "RUNNING"):
            return True
    return False


def _reload_bot_auth(bot_auth) -> bool:
    if bot_auth is None:
        return False
    lock = getattr(bot_auth, "_lock", None)
    try:
        if lock is not None:
            with lock:
                bot_auth._config = bot_auth._load()
        else:
            bot_auth._config = bot_auth._load()
        return True
    except Exception:
        return False


def restore_backup(backup_id: str, config_dir, db_path=None, backups_dir=None,
                   scheduler=None, bot_auth=None,
                   create_safety_backup: bool = True) -> Dict[str, Any]:
    """校验并恢复备份；失败抛 FileNotFoundError / ValueError / BackupConflictError。"""
    config_dir = Path(config_dir)
    db_path = Path(db_path) if db_path else config_dir / DB_FILENAME
    backups_dir = Path(backups_dir) if backups_dir else config_dir / "backups"

    directory = _resolve_backup_dir(backups_dir, backup_id)
    if not directory.is_dir():
        raise FileNotFoundError(f"备份不存在: {backup_id}")

    verification = verify_backup(directory)
    if not verification["valid"]:
        raise ValueError("备份校验失败: " + "；".join(verification["errors"]))

    if scheduler is not None and _has_active_runs(scheduler):
        raise BackupConflictError("存在运行中或排队中的任务，请等待完成或取消后再恢复")

    manifest, _error = safe_load_json(directory / MANIFEST_FILENAME, default={})
    files = manifest.get("files") if isinstance(manifest, dict) else []
    names = [
        str(item.get("name"))
        for item in (files or [])
        if isinstance(item, dict) and item.get("name")
    ]

    safety_backup_id = None
    if create_safety_backup:
        safety = create_backup(
            config_dir, db_path=db_path, backups_dir=backups_dir,
            note=f"pre-restore:{backup_id}",
        )
        safety_backup_id = safety["backup_id"]

    restored_files: List[str] = []

    # 释放现有连接，避免 Windows 文件占用
    if scheduler is not None:
        existing_db = getattr(scheduler, "db", None)
        if existing_db is not None:
            try:
                existing_db.close()
            except Exception:
                pass

    if DB_FILENAME in names and (directory / DB_FILENAME).is_file():
        db_path.parent.mkdir(parents=True, exist_ok=True)
        temp_db = db_path.with_name(f".{db_path.name}.restore.tmp")
        try:
            if temp_db.exists():
                temp_db.unlink()
            _copy_sqlite_online(directory / DB_FILENAME, temp_db)
            os.replace(str(temp_db), str(db_path))
        except Exception:
            try:
                if temp_db.exists():
                    temp_db.unlink()
            except OSError:
                pass
            # 回退：直接在线写回（SQLite backup 可跨已存在文件）
            _copy_sqlite_online(directory / DB_FILENAME, db_path)
        for suffix in ("-wal", "-shm"):
            leftover = db_path.with_name(db_path.name + suffix)
            if leftover.exists():
                try:
                    leftover.unlink()
                except OSError:
                    pass
        restored_files.append(DB_FILENAME)

    for name in names:
        if name == DB_FILENAME or name not in CONFIG_FILES:
            continue
        source = directory / name
        if not source.is_file():
            continue
        _atomic_copy_file(source, config_dir / name)
        restored_files.append(name)

    reloaded = False
    if scheduler is not None:
        try:
            from core.config_migration import migrate_config_dir
            from core.database import Database

            if getattr(scheduler, "db", None) is not None:
                scheduler.db = Database(str(db_path))
            migration_result = migrate_config_dir(config_dir)
            if hasattr(scheduler, "config_migration_result"):
                scheduler.config_migration_result = migration_result
            # 恢复是「整库替换」语义：先清空内存注册表，避免已删除任务残留
            for registry in ("tasks", "strm_tasks"):
                registry_map = getattr(scheduler, registry, None)
                if isinstance(registry_map, dict):
                    registry_map.clear()
            scheduler.load_tasks()
            scheduler.load_strm_tasks()
            reloaded = True
        except Exception:
            reloaded = False

    if _reload_bot_auth(bot_auth):
        reloaded = True

    return {
        "restored": True,
        "backup_id": backup_id,
        "safety_backup_id": safety_backup_id,
        "restored_files": restored_files,
        "reloaded": reloaded,
    }
