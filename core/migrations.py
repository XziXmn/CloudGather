"""数据库 schema 版本与迁移

v0.6.x 的库没有版本表，视为 v1。升级到 v2 之前会：
1. 使用 sqlite3.Connection.backup() 生成一致性快照；
2. 复制同目录下的 tasks.json / strm_tasks.json；
3. 保留旧 delete_queue 表数据，把记录以 FROZEN_LEGACY 状态写入 delete_queue_v2。

备份目录固定在 db_path.parent/backups/，避免测试污染仓库的 config/。
"""

import shutil
import sqlite3
from datetime import datetime
from pathlib import Path
from typing import Optional

CURRENT_SCHEMA_VERSION = 2

V2_STATEMENTS = [
    """
    CREATE TABLE IF NOT EXISTS db_schema_version (
        version INTEGER PRIMARY KEY,
        applied_at TEXT NOT NULL,
        note TEXT
    )
    """,
    """
    CREATE TABLE IF NOT EXISTS task_runs (
        run_id TEXT PRIMARY KEY,
        task_id TEXT NOT NULL,
        task_type TEXT NOT NULL,
        trigger_source TEXT NOT NULL,
        requested_by TEXT,
        config_revision INTEGER DEFAULT 1,
        options_json TEXT,
        state TEXT NOT NULL,
        attempt INTEGER DEFAULT 1,
        created_at TEXT NOT NULL,
        started_at TEXT,
        finished_at TEXT,
        last_progress_at TEXT,
        next_retry_at TEXT,
        stats_json TEXT,
        error_code TEXT,
        error_operation TEXT,
        error_message TEXT,
        retryable INTEGER DEFAULT 0
    )
    """,
    """
    CREATE INDEX IF NOT EXISTS idx_task_runs_task_created
    ON task_runs(task_id, created_at DESC)
    """,
    """
    CREATE INDEX IF NOT EXISTS idx_task_runs_state
    ON task_runs(state)
    """,
    # 同一任务同一类型最多一个活动运行；建索引前先收敛历史重复
    """
    UPDATE task_runs SET state = 'INTERRUPTED'
    WHERE state IN ('QUEUED', 'CHECKING', 'RUNNING')
      AND rowid NOT IN (
          SELECT MIN(rowid) FROM task_runs
          WHERE state IN ('QUEUED', 'CHECKING', 'RUNNING')
          GROUP BY task_id, task_type
      )
    """,
    """
    CREATE UNIQUE INDEX IF NOT EXISTS uq_task_runs_active
    ON task_runs(task_id, task_type)
    WHERE state IN ('QUEUED', 'CHECKING', 'RUNNING')
    """,
    """
    CREATE TABLE IF NOT EXISTS idempotency_keys (
        principal TEXT NOT NULL,
        idempotency_key TEXT NOT NULL,
        request_hash TEXT NOT NULL,
        run_id TEXT NOT NULL,
        created_at TEXT NOT NULL,
        expires_at TEXT,
        PRIMARY KEY (principal, idempotency_key)
    )
    """,
    """
    CREATE INDEX IF NOT EXISTS idx_idempotency_run
    ON idempotency_keys(run_id)
    """,
    """
    CREATE TABLE IF NOT EXISTS operation_intents (
        op_id TEXT PRIMARY KEY,
        run_id TEXT NOT NULL,
        task_id TEXT NOT NULL,
        source_path TEXT NOT NULL,
        target_path TEXT NOT NULL,
        temp_path TEXT,
        status TEXT NOT NULL,
        expected_size INTEGER,
        expected_hash TEXT,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL
    )
    """,
    """
    CREATE INDEX IF NOT EXISTS idx_operation_intents_run
    ON operation_intents(run_id)
    """,
    """
    CREATE INDEX IF NOT EXISTS idx_operation_intents_status
    ON operation_intents(status)
    """,
    """
    CREATE TABLE IF NOT EXISTS delete_queue_v2 (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        task_id TEXT NOT NULL,
        run_id TEXT,
        source_path TEXT NOT NULL,
        source_size INTEGER,
        source_mtime_ns INTEGER,
        source_inode INTEGER,
        source_hash TEXT,
        target_path TEXT,
        target_identity TEXT,
        target_hash TEXT,
        delete_at TEXT NOT NULL,
        delete_parent INTEGER DEFAULT 0,
        time_base TEXT DEFAULT 'SYNC_COMPLETE',
        state TEXT NOT NULL DEFAULT 'PENDING_REVIEW',
        reason TEXT,
        created_at TEXT DEFAULT CURRENT_TIMESTAMP,
        updated_at TEXT DEFAULT CURRENT_TIMESTAMP,
        UNIQUE(task_id, source_path)
    )
    """,
    """
    CREATE INDEX IF NOT EXISTS idx_delete_queue_v2_task
    ON delete_queue_v2(task_id, state)
    """,
    """
    CREATE INDEX IF NOT EXISTS idx_delete_queue_v2_due
    ON delete_queue_v2(delete_at)
    """,
]

LEGACY_DELETE_MIGRATION = """
INSERT OR IGNORE INTO delete_queue_v2
    (task_id, run_id, source_path, source_size, source_mtime_ns, source_inode,
     source_hash, target_path, target_identity, target_hash, delete_at,
     delete_parent, time_base, state, reason, created_at, updated_at)
SELECT task_id, NULL, source_path, NULL, NULL, NULL,
       NULL, NULL, NULL, NULL, delete_at,
       delete_parent, time_base, 'FROZEN_LEGACY',
       'v0.6.x 遗留记录缺少目标校验信息',
       COALESCE(created_at, datetime('now')), datetime('now')
FROM delete_queue
"""


def _table_exists(conn: sqlite3.Connection, name: str) -> bool:
    row = conn.execute(
        "SELECT name FROM sqlite_master WHERE type='table' AND name=?", (name,)
    ).fetchone()
    return row is not None


def _current_version(conn: sqlite3.Connection) -> int:
    if not _table_exists(conn, "db_schema_version"):
        return 0
    row = conn.execute("SELECT MAX(version) AS v FROM db_schema_version").fetchone()
    if row is None:
        return 0
    value = row[0] if not isinstance(row, sqlite3.Row) else row["v"]
    return int(value or 0)


def _count_frozen_legacy(conn: sqlite3.Connection) -> int:
    if not _table_exists(conn, "delete_queue_v2"):
        return 0
    row = conn.execute(
        "SELECT COUNT(*) FROM delete_queue_v2 WHERE state='FROZEN_LEGACY'"
    ).fetchone()
    return int(row[0] if row else 0)


def _backup_database(src_path: Path, dst_path: Path) -> None:
    dst_path.parent.mkdir(parents=True, exist_ok=True)
    source = sqlite3.connect(str(src_path), timeout=30.0)
    destination = sqlite3.connect(str(dst_path))
    try:
        source.backup(destination)
    finally:
        destination.close()
        source.close()


def _backup_before_migration(db_path: Path, config_dir: Path) -> Path:
    stamp = datetime.now().strftime("%Y%m%d_%H%M%S_%f")
    backup_dir = Path(config_dir) / "backups" / f"pre_v2_{stamp}"
    backup_dir.mkdir(parents=True, exist_ok=True)
    _backup_database(db_path, backup_dir / "cloudgather.db")
    for name in ("tasks.json", "strm_tasks.json", "strm_protection_state.json"):
        src = Path(config_dir) / name
        if src.is_file():
            try:
                shutil.copy2(src, backup_dir / name)
            except OSError:
                pass
    return backup_dir


def _apply_v2(conn: sqlite3.Connection, migrate_legacy: bool) -> int:
    try:
        conn.execute("PRAGMA journal_mode=WAL")
    except sqlite3.Error:
        pass

    conn.commit()
    conn.execute("BEGIN IMMEDIATE")
    try:
        for statement in V2_STATEMENTS:
            conn.execute(statement)

        migrated = 0
        if migrate_legacy and _table_exists(conn, "delete_queue"):
            before = conn.total_changes
            conn.execute(LEGACY_DELETE_MIGRATION)
            migrated = conn.total_changes - before

        conn.execute(
            "INSERT OR REPLACE INTO db_schema_version (version, applied_at, note) "
            "VALUES (?, ?, ?)",
            (
                CURRENT_SCHEMA_VERSION,
                datetime.now().isoformat(),
                "task_runs/idempotency/operation_intents/delete_queue_v2",
            ),
        )
        conn.commit()
        return migrated
    except Exception:
        conn.rollback()
        raise


def run_migrations(
    db_path,
    config_dir=None,
    backup_before_migrate: bool = True,
    is_legacy: Optional[bool] = None,
) -> dict:
    """把数据库升级到 CURRENT_SCHEMA_VERSION，返回迁移摘要。"""
    db_path = Path(db_path)
    config_dir = Path(config_dir) if config_dir is not None else db_path.parent

    result = {
        "from_version": 0,
        "to_version": CURRENT_SCHEMA_VERSION,
        "backup_dir": None,
        "migrated_delete_records": 0,
        "skipped": False,
    }

    db_path.parent.mkdir(parents=True, exist_ok=True)
    is_new = (not db_path.exists()) or db_path.stat().st_size == 0

    conn = sqlite3.connect(str(db_path), timeout=30.0)
    conn.row_factory = sqlite3.Row
    try:
        version = _current_version(conn)
        if version == 0 and not is_new:
            # v0.6.x 的库没有版本表，按 v1 处理
            version = 1
        result["from_version"] = version

        if not is_new and version >= CURRENT_SCHEMA_VERSION:
            result["skipped"] = True
            result["migrated_delete_records"] = _count_frozen_legacy(conn)
            return result

        legacy = is_new is False if is_legacy is None else bool(is_legacy)

        if legacy and backup_before_migrate and not is_new:
            result["backup_dir"] = str(_backup_before_migration(db_path, config_dir))

        result["migrated_delete_records"] = _apply_v2(conn, migrate_legacy=legacy)
        return result
    finally:
        conn.close()
