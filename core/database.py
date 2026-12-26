"""
数据库管理模块
使用 SQLite 存储删除队列和目录树等大数据结构
"""

import sqlite3
import json
import os
import threading
import time
from pathlib import Path
from typing import List, Dict, Optional, Any
from datetime import datetime
from contextlib import contextmanager

from core.migrations import run_migrations


class Database:
    """SQLite 数据库管理类"""
    
    def __init__(self, db_path: str = "config/cloudgather.db"):
        """
        初始化数据库连接
        
        Args:
            db_path: 数据库文件路径
        """
        self.db_path = Path(db_path)
        self._local = threading.local()
        # 记录所有线程创建的连接，close() 时统一关闭，避免 Windows 文件句柄残留
        self._connections: List[sqlite3.Connection] = []
        self._connections_lock = threading.Lock()
        
        # 确保数据库目录存在
        self.db_path.parent.mkdir(parents=True, exist_ok=True)

        # 判断是否为已存在的旧库（决定迁移前是否备份）
        existed_before = self.db_path.exists() and self.db_path.stat().st_size > 0

        # 初始化数据库结构（v1 基础表）
        self._init_database()

        # 升级到当前 schema（v2：运行记录、幂等键、操作意图、删除队列 v2）
        self.migration_result = run_migrations(
            self.db_path,
            config_dir=self.db_path.parent,
            backup_before_migrate=existed_before,
            is_legacy=existed_before,
        )
    
    @contextmanager
    def get_connection(self):
        """获取线程本地的数据库连接（上下文管理器）"""
        if not hasattr(self._local, 'conn'):
            conn = sqlite3.connect(
                str(self.db_path),
                check_same_thread=False,
                timeout=30.0
            )
            conn.row_factory = sqlite3.Row
            try:
                conn.execute("PRAGMA busy_timeout=30000")
            except sqlite3.Error:
                pass
            self._local.conn = conn
            with self._connections_lock:
                self._connections.append(conn)
        
        try:
            yield self._local.conn
        except Exception:
            self._local.conn.rollback()
            raise
    
    def _init_database(self):
        """初始化数据库表结构"""
        with self.get_connection() as conn:
            cursor = conn.cursor()
            
            # 创建删除队列表
            cursor.execute("""
                CREATE TABLE IF NOT EXISTS delete_queue (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    task_id TEXT NOT NULL,
                    source_path TEXT NOT NULL UNIQUE,
                    delete_at TEXT NOT NULL,
                    delete_parent INTEGER DEFAULT 0,
                    time_base TEXT DEFAULT 'SYNC_COMPLETE',
                    created_at TEXT DEFAULT CURRENT_TIMESTAMP,
                    updated_at TEXT DEFAULT CURRENT_TIMESTAMP
                )
            """)
            
            # 创建索引
            cursor.execute("""
                CREATE INDEX IF NOT EXISTS idx_delete_queue_task_id 
                ON delete_queue(task_id)
            """)
            
            cursor.execute("""
                CREATE INDEX IF NOT EXISTS idx_delete_queue_delete_at 
                ON delete_queue(delete_at)
            """)
            
            cursor.execute("""
                CREATE INDEX IF NOT EXISTS idx_delete_queue_source_path 
                ON delete_queue(source_path)
            """)
            
            # 创建目录树表（为未来扩展准备）
            cursor.execute("""
                CREATE TABLE IF NOT EXISTS directory_tree (
                    path TEXT PRIMARY KEY,
                    parent_path TEXT,
                    is_directory INTEGER DEFAULT 1,
                    size INTEGER DEFAULT 0,
                    mtime TEXT,
                    synced_at TEXT,
                    task_id TEXT,
                    metadata TEXT
                )
            """)
            
            cursor.execute("""
                CREATE INDEX IF NOT EXISTS idx_directory_tree_parent 
                ON directory_tree(parent_path)
            """)
            
            cursor.execute("""
                CREATE INDEX IF NOT EXISTS idx_directory_tree_task_id 
                ON directory_tree(task_id)
            """)
            
            # 创建配置表（存储迁移状态等元数据）
            cursor.execute("""
                CREATE TABLE IF NOT EXISTS config (
                    key TEXT PRIMARY KEY,
                    value TEXT,
                    updated_at TEXT DEFAULT CURRENT_TIMESTAMP
                )
            """)
            
            # 创建文件缓存表（用于完整性校验和删除安全增强）
            cursor.execute("""
                CREATE TABLE IF NOT EXISTS file_cache (
                    task_id TEXT NOT NULL,
                    path TEXT NOT NULL,
                    size INTEGER NOT NULL,
                    mtime REAL NOT NULL,
                    hash TEXT,
                    hash_at TEXT,
                    sync_status TEXT DEFAULT 'PENDING',
                    synced_at TEXT,
                    deleted_at TEXT,
                    last_seen_at TEXT,
                    last_error TEXT,
                    metadata TEXT,
                    PRIMARY KEY (task_id, path)
                )
            """)
            
            cursor.execute("""
                CREATE INDEX IF NOT EXISTS idx_file_cache_task_path 
                ON file_cache(task_id, path)
            """)
            
            cursor.execute("""
                CREATE INDEX IF NOT EXISTS idx_file_cache_status 
                ON file_cache(task_id, sync_status)
            """)

            # 创建历史记录表（支持智能去重）
            cursor.execute("""
                CREATE TABLE IF NOT EXISTS sync_history (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    task_id TEXT NOT NULL,
                    path TEXT NOT NULL,
                    status TEXT NOT NULL,
                    timestamp TEXT NOT NULL,
                    details TEXT,
                    count INTEGER DEFAULT 1
                )
            """)

            cursor.execute("""
                CREATE INDEX IF NOT EXISTS idx_sync_history_task_path 
                ON sync_history(task_id, path)
            """)

            cursor.execute("""
                CREATE INDEX IF NOT EXISTS idx_sync_history_timestamp 
                ON sync_history(timestamp)
            """)

            # Bot 审计日志（v0.9.0）：只记录动作与结果，绝不保存明文 token 或 token 哈希
            cursor.execute("""
                CREATE TABLE IF NOT EXISTS bot_audit_logs (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    created_at TEXT NOT NULL,
                    principal_id TEXT,
                    principal_name TEXT,
                    action TEXT NOT NULL,
                    task_id TEXT,
                    run_id TEXT,
                    idempotency_key TEXT,
                    status_code INTEGER NOT NULL,
                    result_code TEXT,
                    detail TEXT
                )
            """)

            cursor.execute("""
                CREATE INDEX IF NOT EXISTS idx_bot_audit_created
                ON bot_audit_logs(created_at DESC, id DESC)
            """)

            conn.commit()
    
    # ==================== 删除队列操作 ====================
    
    def add_delete_record(self, task_id: str, source_path: str, delete_at: str,
                         delete_parent: bool = False, time_base: str = "SYNC_COMPLETE"):
        """
        添加或更新删除记录
        
        Args:
            task_id: 任务ID
            source_path: 源文件路径
            delete_at: 删除时间（ISO格式）
            delete_parent: 是否删除上级目录
            time_base: 时间基准类型
        """
        with self.get_connection() as conn:
            cursor = conn.cursor()
            cursor.execute("""
                INSERT INTO delete_queue (task_id, source_path, delete_at, delete_parent, time_base)
                VALUES (?, ?, ?, ?, ?)
                ON CONFLICT(source_path) DO UPDATE SET
                    task_id = excluded.task_id,
                    delete_at = excluded.delete_at,
                    delete_parent = excluded.delete_parent,
                    time_base = excluded.time_base,
                    updated_at = CURRENT_TIMESTAMP
            """, (task_id, source_path, delete_at, int(delete_parent), time_base))
            conn.commit()
    
    def get_expired_records(self, task_id: str, current_time: str) -> List[Dict[str, Any]]:
        """
        获取指定任务的已到期删除记录
        
        Args:
            task_id: 任务ID
            current_time: 当前时间（ISO格式）
            
        Returns:
            到期记录列表
        """
        with self.get_connection() as conn:
            cursor = conn.cursor()
            cursor.execute("""
                SELECT id, task_id, source_path, delete_at, delete_parent, time_base
                FROM delete_queue
                WHERE task_id = ? AND delete_at <= ?
                ORDER BY delete_at ASC
            """, (task_id, current_time))
            
            rows = cursor.fetchall()
            return [dict(row) for row in rows]
    
    def get_pending_records(self, task_id: str, current_time: str, 
                           base_dir: Optional[str] = None) -> List[Dict[str, Any]]:
        """
        获取指定任务的未到期删除记录
        
        Args:
            task_id: 任务ID
            current_time: 当前时间（ISO格式）
            base_dir: 可选的目录过滤（检查记录是否在该目录下）
            
        Returns:
            未到期记录列表
        """
        with self.get_connection() as conn:
            cursor = conn.cursor()
            
            if base_dir:
                # 使用 LIKE 模糊匹配子目录
                cursor.execute("""
                    SELECT id, task_id, source_path, delete_at, delete_parent, time_base
                    FROM delete_queue
                    WHERE task_id = ? AND delete_at > ? AND source_path LIKE ?
                    ORDER BY delete_at ASC
                """, (task_id, current_time, f"{base_dir}%"))
            else:
                cursor.execute("""
                    SELECT id, task_id, source_path, delete_at, delete_parent, time_base
                    FROM delete_queue
                    WHERE task_id = ? AND delete_at > ?
                    ORDER BY delete_at ASC
                """, (task_id, current_time))
            
            rows = cursor.fetchall()
            return [dict(row) for row in rows]
    
    def remove_delete_record(self, source_path: str):
        """
        删除指定的删除记录
        
        Args:
            source_path: 源文件路径
        """
        with self.get_connection() as conn:
            cursor = conn.cursor()
            cursor.execute("DELETE FROM delete_queue WHERE source_path = ?", (source_path,))
            conn.commit()
    
    def remove_delete_records_by_id(self, record_ids: List[int]):
        """
        批量删除删除记录
        
        Args:
            record_ids: 记录ID列表
        """
        if not record_ids:
            return
        
        with self.get_connection() as conn:
            cursor = conn.cursor()
            placeholders = ','.join('?' * len(record_ids))
            cursor.execute(f"DELETE FROM delete_queue WHERE id IN ({placeholders})", record_ids)
            conn.commit()
    
    def get_all_delete_records(self, task_id: Optional[str] = None) -> List[Dict[str, Any]]:
        """
        获取所有删除记录
        
        Args:
            task_id: 可选的任务ID过滤
            
        Returns:
            删除记录列表
        """
        with self.get_connection() as conn:
            cursor = conn.cursor()
            
            if task_id:
                cursor.execute("""
                    SELECT id, task_id, source_path, delete_at, delete_parent, time_base
                    FROM delete_queue
                    WHERE task_id = ?
                    ORDER BY delete_at ASC
                """, (task_id,))
            else:
                cursor.execute("""
                    SELECT id, task_id, source_path, delete_at, delete_parent, time_base
                    FROM delete_queue
                    ORDER BY delete_at ASC
                """)
            
            rows = cursor.fetchall()
            return [dict(row) for row in rows]
    
    def get_delete_queue_count(self, task_id: Optional[str] = None) -> int:
        """
        获取删除队列中的记录数量
        
        Args:
            task_id: 可选的任务ID过滤
            
        Returns:
            记录数量
        """
        with self.get_connection() as conn:
            cursor = conn.cursor()
            
            if task_id:
                cursor.execute("SELECT COUNT(*) FROM delete_queue WHERE task_id = ?", (task_id,))
            else:
                cursor.execute("SELECT COUNT(*) FROM delete_queue")
            
            return cursor.fetchone()[0]
    
    # ==================== 文件缓存操作 ====================
    
    def upsert_file_cache(self, task_id: str, path: str, size: int, mtime: float, 
                          file_hash: Optional[str] = None, hash_at: Optional[str] = None,
                          sync_status: str = 'PENDING', synced_at: Optional[str] = None,
                          deleted_at: Optional[str] = None, last_seen_at: Optional[str] = None,
                          last_error: Optional[str] = None, metadata: Optional[str] = None):
        """添加或更新文件缓存记录"""
        with self.get_connection() as conn:
            cursor = conn.cursor()
            cursor.execute("""
                INSERT INTO file_cache (
                    task_id, path, size, mtime, hash, hash_at, 
                    sync_status, synced_at, deleted_at, last_seen_at, 
                    last_error, metadata
                )
                VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                ON CONFLICT(task_id, path) DO UPDATE SET
                    size = excluded.size,
                    mtime = excluded.mtime,
                    hash = CASE
                        WHEN excluded.hash IS NOT NULL THEN excluded.hash
                        WHEN file_cache.size IS NOT excluded.size
                             OR file_cache.mtime IS NOT excluded.mtime THEN NULL
                        ELSE file_cache.hash
                    END,
                    hash_at = CASE
                        WHEN excluded.hash_at IS NOT NULL THEN excluded.hash_at
                        WHEN file_cache.size IS NOT excluded.size
                             OR file_cache.mtime IS NOT excluded.mtime THEN NULL
                        ELSE file_cache.hash_at
                    END,
                    sync_status = excluded.sync_status,
                    synced_at = COALESCE(excluded.synced_at, synced_at),
                    deleted_at = COALESCE(excluded.deleted_at, deleted_at),
                    last_seen_at = COALESCE(excluded.last_seen_at, last_seen_at),
                    last_error = excluded.last_error,
                    metadata = COALESCE(excluded.metadata, metadata)
            """, (task_id, path, size, mtime, file_hash, hash_at, 
                  sync_status, synced_at, deleted_at, last_seen_at, 
                  last_error, metadata))
            conn.commit()
    
    def get_file_cache(self, task_id: str, path: str) -> Optional[Dict[str, Any]]:
        """获取单个文件缓存记录"""
        with self.get_connection() as conn:
            cursor = conn.cursor()
            cursor.execute("""
                SELECT * FROM file_cache WHERE task_id = ? AND path = ?
            """, (task_id, path))
            row = cursor.fetchone()
            return dict(row) if row else None
            
    def update_sync_status(self, task_id: str, path: str, status: str, 
                           synced_at: Optional[str] = None, deleted_at: Optional[str] = None, 
                           error: Optional[str] = None):
        """更新同步或删除状态"""
        with self.get_connection() as conn:
            cursor = conn.cursor()
            updates = ["sync_status = ?", "last_error = ?"]
            params = [status, error]
            
            if synced_at:
                updates.append("synced_at = ?")
                params.append(synced_at)
            if deleted_at:
                updates.append("deleted_at = ?")
                params.append(deleted_at)
                
            params.extend([task_id, path])
            query = f"UPDATE file_cache SET {', '.join(updates)} WHERE task_id = ? AND path = ?"
            cursor.execute(query, params)
            conn.commit()

    def is_file_synced(self, task_id: str, path: str) -> bool:
        """检查文件是否已同步或确认为跳过"""
        with self.get_connection() as conn:
            cursor = conn.cursor()
            cursor.execute("""
                SELECT sync_status FROM file_cache WHERE task_id = ? AND path = ?
            """, (task_id, path))
            row = cursor.fetchone()
            if row:
                return row['sync_status'] in ('SYNCED', 'SKIPPED')
            return False

    def get_cache_count(self) -> int:
        """获取缓存记录总数"""
        with self.get_connection() as conn:
            cursor = conn.cursor()
            cursor.execute("SELECT COUNT(*) FROM file_cache")
            return cursor.fetchone()[0]

    def get_task_cache_count(self, task_id: str) -> int:
        """获取指定任务的缓存记录数"""
        with self.get_connection() as conn:
            cursor = conn.cursor()
            cursor.execute("SELECT COUNT(*) FROM file_cache WHERE task_id = ?", (task_id,))
            return cursor.fetchone()[0]

    def clear_task_cache(self, task_id: str):
        """清理指定任务的所有缓存"""
        with self.get_connection() as conn:
            cursor = conn.cursor()
            cursor.execute("DELETE FROM file_cache WHERE task_id = ?", (task_id,))
            conn.commit()

    def batch_upsert_file_cache(self, records: List[Dict[str, Any]]):
        """批量添加或更新文件缓存记录"""
        if not records:
            return
            
        with self.get_connection() as conn:
            cursor = conn.cursor()
            cursor.executemany("""
                INSERT INTO file_cache (
                    task_id, path, size, mtime, hash, hash_at, 
                    sync_status, synced_at, deleted_at, last_seen_at, 
                    last_error, metadata
                )
                VALUES (
                    :task_id, :path, :size, :mtime, :hash, :hash_at, 
                    :sync_status, :synced_at, :deleted_at, :last_seen_at, 
                    :last_error, :metadata
                )
                ON CONFLICT(task_id, path) DO UPDATE SET
                    size = excluded.size,
                    mtime = excluded.mtime,
                    hash = CASE
                        WHEN excluded.hash IS NOT NULL THEN excluded.hash
                        WHEN file_cache.size IS NOT excluded.size
                             OR file_cache.mtime IS NOT excluded.mtime THEN NULL
                        ELSE file_cache.hash
                    END,
                    hash_at = CASE
                        WHEN excluded.hash_at IS NOT NULL THEN excluded.hash_at
                        WHEN file_cache.size IS NOT excluded.size
                             OR file_cache.mtime IS NOT excluded.mtime THEN NULL
                        ELSE file_cache.hash_at
                    END,
                    sync_status = excluded.sync_status,
                    synced_at = COALESCE(excluded.synced_at, synced_at),
                    deleted_at = COALESCE(excluded.deleted_at, deleted_at),
                    last_seen_at = COALESCE(excluded.last_seen_at, last_seen_at),
                    last_error = excluded.last_error,
                    metadata = COALESCE(excluded.metadata, metadata)
            """, records)
            conn.commit()

    # ==================== 历史记录操作 ====================

    @staticmethod
    def _add_history_record_cursor(cursor, task_id: str, path: str, status: str,
                                   details: Optional[str], now: str) -> str:
        """在给定游标上执行单条历史去重写入，返回 inserted/updated。"""
        cursor.execute("""
            SELECT id, status, count FROM sync_history 
            WHERE task_id = ? AND path = ? 
            ORDER BY timestamp DESC, id DESC LIMIT 1
        """, (task_id, path))
        last_record = cursor.fetchone()

        if last_record and last_record['status'] == status:
            cursor.execute("""
                UPDATE sync_history SET 
                    timestamp = ?, 
                    details = ?,
                    count = count + 1
                WHERE id = ?
            """, (now, details, last_record['id']))
            return 'updated'

        cursor.execute("""
            INSERT INTO sync_history (task_id, path, status, timestamp, details)
            VALUES (?, ?, ?, ?, ?)
        """, (task_id, path, status, now, details))
        return 'inserted'

    def add_history_record(self, task_id: str, path: str, status: str, details: Optional[str] = None):
        """
        添加历史记录，实现智能去重逻辑：
        如果同一个文件最后一次记录的状态与当前一致，则更新时间戳和计数，不再新增条目。
        """
        now = datetime.now().isoformat()
        with self.get_connection() as conn:
            cursor = conn.cursor()
            self._add_history_record_cursor(cursor, task_id, path, status, details, now)
            conn.commit()

    def batch_add_history_records(self, records: List[Dict[str, Any]]) -> int:
        """单事务批量写入同步历史，逐条执行与 add_history_record 相同的去重逻辑。

        records: [{'task_id', 'path', 'status', 'details', 'timestamp'?}, ...]
        返回处理的记录条数。
        """
        if not records:
            return 0
        default_now = datetime.now().isoformat()
        written = 0
        with self.get_connection() as conn:
            cursor = conn.cursor()
            for record in records:
                self._add_history_record_cursor(
                    cursor,
                    record.get('task_id'),
                    record.get('path'),
                    record.get('status'),
                    record.get('details'),
                    record.get('timestamp') or default_now,
                )
                written += 1
            conn.commit()
        return written

    def get_history(self, task_id: Optional[str] = None, limit: int = 100, offset: int = 0) -> List[Dict[str, Any]]:
        """获取历史记录"""
        with self.get_connection() as conn:
            cursor = conn.cursor()
            if task_id:
                cursor.execute("""
                    SELECT * FROM sync_history 
                    WHERE task_id = ? 
                    ORDER BY timestamp DESC, id DESC
                    LIMIT ? OFFSET ?
                """, (task_id, limit, offset))
            else:
                cursor.execute("""
                    SELECT * FROM sync_history 
                    ORDER BY timestamp DESC, id DESC
                    LIMIT ? OFFSET ?
                """, (limit, offset))
            
            rows = cursor.fetchall()
            return [dict(row) for row in rows]

    def get_file_history(self, task_id: str, path: str) -> List[Dict[str, Any]]:
        """获取单个文件的审计历史"""
        with self.get_connection() as conn:
            cursor = conn.cursor()
            cursor.execute("""
                SELECT * FROM sync_history 
                WHERE task_id = ? AND path = ? 
                ORDER BY timestamp DESC, id DESC
            """, (task_id, path))
            rows = cursor.fetchall()
            return [dict(row) for row in rows]

    def clear_history(self, task_id: Optional[str] = None):
        """清理历史记录"""
        with self.get_connection() as conn:
            cursor = conn.cursor()
            if task_id:
                cursor.execute("DELETE FROM sync_history WHERE task_id = ?", (task_id,))
            else:
                cursor.execute("DELETE FROM sync_history")
            conn.commit()
    
    # ==================== 配置操作 ====================
    
    def set_config(self, key: str, value: str):
        """设置配置项"""
        with self.get_connection() as conn:
            cursor = conn.cursor()
            cursor.execute("""
                INSERT INTO config (key, value, updated_at)
                VALUES (?, ?, CURRENT_TIMESTAMP)
                ON CONFLICT(key) DO UPDATE SET
                    value = excluded.value,
                    updated_at = CURRENT_TIMESTAMP
            """, (key, value))
            conn.commit()
    
    def get_config(self, key: str, default: Optional[str] = None) -> Optional[str]:
        """获取配置项"""
        with self.get_connection() as conn:
            cursor = conn.cursor()
            cursor.execute("SELECT value FROM config WHERE key = ?", (key,))
            row = cursor.fetchone()
            return row[0] if row else default
    
    # ==================== 迁移操作 ====================
    
    def migrate_from_json(self, delete_queue: List[Dict[str, Any]]) -> int:
        """
        从 JSON 格式的删除队列迁移到数据库
        
        Args:
            delete_queue: JSON 格式的删除队列数据
            
        Returns:
            迁移的记录数量
        """
        if not delete_queue:
            return 0
        
        migrated_count = 0
        with self.get_connection() as conn:
            cursor = conn.cursor()
            
            for record in delete_queue:
                try:
                    task_id = record.get('task_id')
                    source_path = record.get('source_path')
                    delete_at = record.get('delete_at')
                    delete_parent = record.get('delete_parent', False)
                    time_base = record.get('time_base', 'SYNC_COMPLETE')
                    
                    if not all([task_id, source_path, delete_at]):
                        continue
                    
                    cursor.execute("""
                        INSERT OR IGNORE INTO delete_queue 
                        (task_id, source_path, delete_at, delete_parent, time_base)
                        VALUES (?, ?, ?, ?, ?)
                    """, (task_id, source_path, delete_at, int(delete_parent), time_base))
                    
                    if cursor.rowcount > 0:
                        migrated_count += 1

                    # 同步写入 delete_queue_v2 并冻结为 FROZEN_LEGACY，绝不自动删除
                    has_v2 = cursor.execute(
                        "SELECT 1 FROM sqlite_master WHERE type='table' AND name='delete_queue_v2'"
                    ).fetchone()
                    if has_v2:
                        cursor.execute("""
                            INSERT OR IGNORE INTO delete_queue_v2
                            (task_id, run_id, source_path, source_size, source_mtime_ns, source_inode,
                             source_hash, target_path, target_identity, target_hash, delete_at,
                             delete_parent, time_base, state, reason, created_at, updated_at)
                            VALUES (?, NULL, ?, NULL, NULL, NULL,
                                    NULL, NULL, NULL, NULL, ?,
                                    ?, ?, 'FROZEN_LEGACY',
                                    '旧版 JSON 删除队列遗留记录缺少目标校验信息',
                                    datetime('now'), datetime('now'))
                        """, (task_id, source_path, delete_at, int(delete_parent), time_base))
                
                except Exception as e:
                    print(f"迁移记录失败: {record.get('source_path')} - {e}")
                    continue
            
            conn.commit()
        
        return migrated_count
    

    # ==================== 运行记录与操作意图（v0.7.0） ====================

    RUN_UPDATE_FIELDS = {
        'started_at', 'finished_at', 'last_progress_at', 'next_retry_at',
        'stats_json', 'error_code', 'error_operation', 'error_message',
        'retryable', 'attempt',
    }

    ACTIVE_STATES_SQL = "('QUEUED', 'CHECKING', 'RUNNING')"

    def _row_to_run(self, row) -> Optional[Dict[str, Any]]:
        """把 task_runs 行转换为字典，并解析 options/stats JSON。"""
        if row is None:
            return None
        data = dict(row)
        raw_options = data.pop('options_json', None)
        try:
            data['options'] = json.loads(raw_options) if raw_options else {}
        except (TypeError, ValueError):
            data['options'] = {}
        raw_stats = data.pop('stats_json', None)
        try:
            data['stats'] = json.loads(raw_stats) if raw_stats else None
        except (TypeError, ValueError):
            data['stats'] = None
        data['retryable'] = bool(data.get('retryable'))
        return data

    @staticmethod
    def _state_value(state) -> str:
        return state.value if hasattr(state, 'value') else str(state)

    def enqueue_run_atomic(self, run_id: str, task_id: str, task_type: str,
                           trigger_source: str, config_revision: int = 1,
                           options: Optional[Dict[str, Any]] = None,
                           requested_by: Optional[str] = None,
                           idempotency_key: Optional[str] = None,
                           principal: str = 'system',
                           request_hash: Optional[str] = None):
        """在单个短事务内完成幂等校验、活动运行校验与登记。

        Returns:
            (是否受理, 结果代码, run 字典)
            结果代码：CREATED / IDEMPOTENT_REPLAY / IDEMPOTENCY_CONFLICT /
                     ALREADY_ACTIVE / DB_ERROR: ...
        """
        now = datetime.now().isoformat()
        options_json = json.dumps(options or {}, ensure_ascii=False, sort_keys=True)
        request_digest = request_hash or ''

        try:
            with self.get_connection() as conn:
                cursor = conn.cursor()
                # 清理可能存在的隐式事务，确保 BEGIN IMMEDIATE 可执行
                conn.commit()
                cursor.execute("BEGIN IMMEDIATE")
                try:
                    if idempotency_key:
                        cursor.execute(
                            "SELECT run_id, request_hash FROM idempotency_keys "
                            "WHERE principal = ? AND idempotency_key = ?",
                            (principal, idempotency_key),
                        )
                        existing_key = cursor.fetchone()
                        if existing_key is not None:
                            existing_run = self.get_run(existing_key['run_id'])
                            conn.rollback()
                            if existing_key['request_hash'] == request_digest:
                                return True, 'IDEMPOTENT_REPLAY', existing_run
                            return False, 'IDEMPOTENCY_CONFLICT', existing_run

                    cursor.execute(
                        "SELECT * FROM task_runs WHERE task_id = ? AND task_type = ? "
                        f"AND state IN {self.ACTIVE_STATES_SQL} LIMIT 1",
                        (task_id, task_type),
                    )
                    active = cursor.fetchone()
                    if active is not None:
                        conn.rollback()
                        return False, 'ALREADY_ACTIVE', self._row_to_run(active)

                    cursor.execute(
                        "INSERT INTO task_runs "
                        "(run_id, task_id, task_type, trigger_source, requested_by, "
                        " config_revision, options_json, state, attempt, created_at) "
                        "VALUES (?, ?, ?, ?, ?, ?, ?, 'QUEUED', 1, ?)",
                        (
                            run_id, task_id, task_type, trigger_source, requested_by,
                            int(config_revision or 1), options_json, now,
                        ),
                    )
                    if idempotency_key:
                        cursor.execute(
                            "INSERT INTO idempotency_keys "
                            "(principal, idempotency_key, request_hash, run_id, created_at) "
                            "VALUES (?, ?, ?, ?, ?)",
                            (principal, idempotency_key, request_digest, run_id, now),
                        )
                    conn.commit()
                    return True, 'CREATED', self.get_run(run_id)
                except sqlite3.IntegrityError:
                    conn.rollback()
                    # 并发下部分唯一索引可能先于显式查重触发，语义仍按“已有活动运行”返回
                    active = self.get_active_run(task_id, task_type)
                    if active is not None:
                        return False, 'ALREADY_ACTIVE', active
                    raise
                except Exception:
                    conn.rollback()
                    raise
        except sqlite3.Error as exc:
            return False, f'DB_ERROR: {exc}', None

    def get_run(self, run_id: str) -> Optional[Dict[str, Any]]:
        with self.get_connection() as conn:
            row = conn.execute(
                "SELECT * FROM task_runs WHERE run_id = ?", (run_id,)
            ).fetchone()
            return self._row_to_run(row)

    def get_active_run(self, task_id: str, task_type: str = 'sync') -> Optional[Dict[str, Any]]:
        with self.get_connection() as conn:
            row = conn.execute(
                "SELECT * FROM task_runs WHERE task_id = ? AND task_type = ? "
                f"AND state IN {self.ACTIVE_STATES_SQL} "
                "ORDER BY created_at DESC LIMIT 1",
                (task_id, task_type),
            ).fetchone()
            return self._row_to_run(row)

    def get_latest_run(self, task_id: str, task_type: str = 'sync') -> Optional[Dict[str, Any]]:
        with self.get_connection() as conn:
            row = conn.execute(
                "SELECT * FROM task_runs WHERE task_id = ? AND task_type = ? "
                "ORDER BY created_at DESC LIMIT 1",
                (task_id, task_type),
            ).fetchone()
            return self._row_to_run(row)

    def update_run_state(self, run_id: str, state, **fields) -> Optional[Dict[str, Any]]:
        """更新运行状态与允许的字段，返回更新后的 run。"""
        state_value = self._state_value(state)
        assignments = ['state = ?']
        values: List[Any] = [state_value]

        for key, value in fields.items():
            if key not in self.RUN_UPDATE_FIELDS:
                continue
            assignments.append(f"{key} = ?")
            if key == 'retryable':
                value = 1 if value else 0
            values.append(value)

        values.append(run_id)
        try:
            with self.get_connection() as conn:
                conn.execute(
                    f"UPDATE task_runs SET {', '.join(assignments)} WHERE run_id = ?",
                    values,
                )
                conn.commit()
            return self.get_run(run_id)
        except sqlite3.Error:
            return None

    def list_runs(self, task_id: Optional[str] = None,
                  task_type: Optional[str] = None, state=None,
                  limit: int = 50, offset: int = 0) -> List[Dict[str, Any]]:
        clauses: List[str] = []
        params: List[Any] = []
        if task_id:
            clauses.append('task_id = ?')
            params.append(task_id)
        if task_type:
            clauses.append('task_type = ?')
            params.append(task_type)
        if state:
            clauses.append('state = ?')
            params.append(self._state_value(state))

        where = f" WHERE {' AND '.join(clauses)}" if clauses else ''
        sql = (
            f"SELECT * FROM task_runs{where} ORDER BY created_at DESC LIMIT ? OFFSET ?"
        )
        params.extend([max(1, min(int(limit), 500)), max(0, int(offset))])

        with self.get_connection() as conn:
            rows = conn.execute(sql, params).fetchall()
            return [self._row_to_run(row) for row in rows]

    def cancel_run(self, run_id: str, reason: str = ''):
        """取消运行。仅排队/等待恢复可直接取消。"""
        run = self.get_run(run_id)
        if run is None:
            return False, '运行记录不存在', None

        state = run.get('state')
        if state in ('QUEUED', 'WAITING_RECOVERY'):
            updated = self.update_run_state(
                run_id,
                'CANCELLED',
                finished_at=datetime.now().isoformat(),
                error_message=reason or '用户取消',
            )
            return True, '', updated
        if state in ('RUNNING', 'CHECKING'):
            return False, '运行中不能强制取消，请等待本轮结束', run
        return False, f'运行已结束 (状态: {state})', run

    def requeue_run(self, run_id: str):
        """把等待恢复/排队的运行重新置为 QUEUED，尝试次数加一。"""
        run = self.get_run(run_id)
        if run is None:
            return False, '运行记录不存在', None
        if run.get('state') not in ('WAITING_RECOVERY', 'QUEUED'):
            return False, f"状态 {run.get('state')} 不允许重新排队", run
        try:
            with self.get_connection() as conn:
                conn.execute(
                    "UPDATE task_runs SET state = 'QUEUED', attempt = attempt + 1, "
                    "next_retry_at = NULL "
                    "WHERE run_id = ? AND state IN ('WAITING_RECOVERY', 'QUEUED')",
                    (run_id,),
                )
                conn.commit()
            return True, '', self.get_run(run_id)
        except sqlite3.Error as exc:
            return False, f'DB_ERROR: {exc}', None

    def reconcile_on_startup(self) -> Dict[str, Any]:
        """启动核对：中断遗留运行，列出仍待投递的排队运行。"""
        now = datetime.now().isoformat()
        result: Dict[str, Any] = {
            'interrupted': 0,
            'needs_reconcile': 0,
            'queued_runs': [],
        }
        try:
            with self.get_connection() as conn:
                cursor = conn.cursor()

                # 有未完成操作意图的运行不能直接判定为中断，先转待核对
                cursor.execute(
                    "UPDATE task_runs SET state = 'NEEDS_RECONCILE', finished_at = ?, "
                    "error_code = 'UNFINISHED_OPERATION', "
                    "error_message = '重启时仍有未完成操作', retryable = 0 "
                    "WHERE state IN ('RUNNING', 'CHECKING') AND run_id IN ("
                    "    SELECT DISTINCT run_id FROM operation_intents "
                    "    WHERE status IN ('PENDING', 'WRITING'))",
                    (now,),
                )
                result['needs_reconcile'] = cursor.rowcount

                cursor.execute(
                    "UPDATE task_runs SET state = 'INTERRUPTED', finished_at = ?, "
                    "error_code = 'PROCESS_INTERRUPTED', "
                    "error_message = '进程重启，运行被中断', retryable = 1 "
                    "WHERE state IN ('RUNNING', 'CHECKING')",
                    (now,),
                )
                result['interrupted'] = cursor.rowcount

                cursor.execute(
                    "UPDATE operation_intents SET status = 'NEEDS_RECONCILE', updated_at = ? "
                    "WHERE status IN ('PENDING', 'WRITING')",
                    (now,),
                )

                cursor.execute(
                    "SELECT run_id FROM task_runs WHERE state = 'QUEUED' "
                    "ORDER BY created_at ASC"
                )
                result['queued_runs'] = [row['run_id'] for row in cursor.fetchall()]
                conn.commit()
        except sqlite3.Error as exc:
            result['error'] = str(exc)
        return result

    def record_operation_intent(self, op_id: str, run_id: str, task_id: str,
                                source_path: str, target_path: str,
                                temp_path: Optional[str] = None,
                                expected_size: Optional[int] = None,
                                expected_hash: Optional[str] = None,
                                status: str = 'PENDING') -> bool:
        now = datetime.now().isoformat()
        try:
            with self.get_connection() as conn:
                conn.execute(
                    "INSERT OR REPLACE INTO operation_intents "
                    "(op_id, run_id, task_id, source_path, target_path, temp_path, "
                    " status, expected_size, expected_hash, created_at, updated_at) "
                    "VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
                    (op_id, run_id, task_id, source_path, target_path, temp_path,
                     status, expected_size, expected_hash, now, now),
                )
                conn.commit()
            return True
        except sqlite3.Error:
            return False

    def complete_operation_intent(self, op_id: str, status: str = 'COMPLETED') -> bool:
        try:
            with self.get_connection() as conn:
                conn.execute(
                    "UPDATE operation_intents SET status = ?, updated_at = ? "
                    "WHERE op_id = ?",
                    (status, datetime.now().isoformat(), op_id),
                )
                conn.commit()
            return True
        except sqlite3.Error:
            return False

    def list_pending_intents(self, run_id: Optional[str] = None,
                             limit: int = 200) -> List[Dict[str, Any]]:
        sql = (
            "SELECT * FROM operation_intents "
            "WHERE status IN ('PENDING', 'WRITING', 'NEEDS_RECONCILE')"
        )
        params: List[Any] = []
        if run_id:
            sql += ' AND run_id = ?'
            params.append(run_id)
        sql += ' ORDER BY created_at ASC LIMIT ?'
        params.append(max(1, min(int(limit), 1000)))
        with self.get_connection() as conn:
            rows = conn.execute(sql, params).fetchall()
            return [dict(row) for row in rows]

    # ==================== 删除队列 v2（可复核清理） ====================

    def add_delete_record_v2(self, task_id: str, run_id: Optional[str], source_path: str,
                             source_size: Optional[int], source_mtime_ns: Optional[int],
                             source_inode: Optional[int], source_hash: Optional[str],
                             target_path: Optional[str], target_identity: Optional[str],
                             target_hash: Optional[str], delete_at: str,
                             delete_parent: bool = False,
                             time_base: str = 'SYNC_COMPLETE',
                             state: str = 'PENDING_VERIFIED',
                             reason: Optional[str] = None) -> int:
        """写入/更新一条可复核清理记录，返回记录 id。"""
        now = datetime.now().isoformat()
        with self.get_connection() as conn:
            cursor = conn.cursor()
            cursor.execute(
                """
                INSERT INTO delete_queue_v2
                    (task_id, run_id, source_path, source_size, source_mtime_ns,
                     source_inode, source_hash, target_path, target_identity, target_hash,
                     delete_at, delete_parent, time_base, state, reason, created_at, updated_at)
                VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                ON CONFLICT(task_id, source_path) DO UPDATE SET
                    run_id = excluded.run_id,
                    source_size = excluded.source_size,
                    source_mtime_ns = excluded.source_mtime_ns,
                    source_inode = excluded.source_inode,
                    source_hash = excluded.source_hash,
                    target_path = excluded.target_path,
                    target_identity = excluded.target_identity,
                    target_hash = excluded.target_hash,
                    delete_at = excluded.delete_at,
                    delete_parent = excluded.delete_parent,
                    time_base = excluded.time_base,
                    state = excluded.state,
                    reason = excluded.reason,
                    updated_at = excluded.updated_at
                """,
                (
                    task_id, run_id, source_path, source_size, source_mtime_ns,
                    source_inode, source_hash, target_path, target_identity, target_hash,
                    delete_at, 1 if delete_parent else 0, time_base, state, reason,
                    now, now,
                ),
            )
            conn.commit()
            row = cursor.execute(
                "SELECT id FROM delete_queue_v2 WHERE task_id = ? AND source_path = ?",
                (task_id, source_path),
            ).fetchone()
            return int(row['id']) if row is not None else 0

    def get_delete_record_v2(self, record_id: int) -> Optional[Dict[str, Any]]:
        with self.get_connection() as conn:
            row = conn.execute(
                "SELECT * FROM delete_queue_v2 WHERE id = ?", (int(record_id),)
            ).fetchone()
            return dict(row) if row is not None else None

    def list_delete_records_v2(self, task_id: Optional[str] = None,
                               states: Optional[List[str]] = None,
                               limit: int = 200) -> List[Dict[str, Any]]:
        clauses: List[str] = []
        params: List[Any] = []
        if task_id:
            clauses.append('task_id = ?')
            params.append(task_id)
        if states:
            placeholders = ','.join('?' * len(states))
            clauses.append(f"state IN ({placeholders})")
            params.extend(states)
        where = f" WHERE {' AND '.join(clauses)}" if clauses else ''
        params.append(max(1, min(int(limit), 1000)))
        with self.get_connection() as conn:
            rows = conn.execute(
                f"SELECT * FROM delete_queue_v2{where} "
                "ORDER BY delete_at ASC, id ASC LIMIT ?",
                params,
            ).fetchall()
            return [dict(row) for row in rows]

    def get_due_delete_records_v2(self, task_id: str,
                                 current_time: str) -> List[Dict[str, Any]]:
        """仅返回已到期且仍待复核（PENDING_VERIFIED）的记录。"""
        with self.get_connection() as conn:
            rows = conn.execute(
                "SELECT * FROM delete_queue_v2 WHERE task_id = ? "
                "AND state = 'PENDING_VERIFIED' AND delete_at <= ? "
                "ORDER BY delete_at ASC",
                (task_id, current_time),
            ).fetchall()
            return [dict(row) for row in rows]

    def update_delete_record_v2_state(self, record_id: int, state: str,
                                      reason: Optional[str] = None) -> bool:
        try:
            with self.get_connection() as conn:
                conn.execute(
                    "UPDATE delete_queue_v2 SET state = ?, "
                    "reason = COALESCE(?, reason), updated_at = ? WHERE id = ?",
                    (state, reason, datetime.now().isoformat(), int(record_id)),
                )
                conn.commit()
            return True
        except sqlite3.Error:
            return False

    def has_pending_delete_v2(self, task_id: str, base_dir: str,
                              current_time: str) -> bool:
        """目录子树下是否还有未到期的待复核记录或冻结的遗留记录。

        Windows 路径分隔符为 ``\\``，无法用 SQL LIKE 前缀可靠匹配，
        因此取出候选后在 Python 侧按规范化后的严格子树判定。
        """
        base_key = self._normalize_delete_path(base_dir)
        if not base_key:
            return False
        with self.get_connection() as conn:
            rows = conn.execute(
                "SELECT source_path FROM delete_queue_v2 WHERE task_id = ? "
                "AND (state = 'FROZEN_LEGACY' "
                "     OR (state = 'PENDING_VERIFIED' AND delete_at > ?))",
                (task_id, current_time),
            ).fetchall()
        for row in rows:
            candidate = self._normalize_delete_path(row['source_path'])
            if not candidate:
                continue
            if candidate == base_key:
                continue
            if self._is_path_within(base_key, candidate):
                return True
        return False

    @staticmethod
    def _normalize_delete_path(path: Any) -> str:
        """规范化路径用于子树比较；空值返回空串。"""
        if not path:
            return ""
        try:
            return os.path.normcase(os.path.realpath(os.path.abspath(str(path))))
        except (OSError, ValueError):
            return ""

    @staticmethod
    def _is_path_within(base_key: str, candidate_key: str) -> bool:
        """candidate 是否位于 base 的严格子树内（跨盘返回 False）。"""
        try:
            common = os.path.commonpath([base_key, candidate_key])
        except ValueError:
            return False
        return os.path.normcase(common) == os.path.normcase(base_key)

    def get_delete_queue_summary(self, task_id: Optional[str] = None) -> Dict[str, Any]:
        """按状态汇总 delete_queue_v2。"""
        summary: Dict[str, Any] = {
            'verified_pending': 0,
            'legacy_frozen': 0,
            'deleted': 0,
            'invalidated': 0,
            'dismissed': 0,
            'never_verified': 0,
            'total': 0,
        }
        clauses: List[str] = []
        params: List[Any] = []
        if task_id:
            clauses.append('task_id = ?')
            params.append(task_id)
        where = f" WHERE {' AND '.join(clauses)}" if clauses else ''
        with self.get_connection() as conn:
            rows = conn.execute(
                f"SELECT state, COUNT(*) AS n FROM delete_queue_v2{where} GROUP BY state",
                params,
            ).fetchall()

        mapping = {
            'PENDING_VERIFIED': 'verified_pending',
            'FROZEN_LEGACY': 'legacy_frozen',
            'DELETED': 'deleted',
            'INVALIDATED': 'invalidated',
            'DISMISSED': 'dismissed',
        }
        for row in rows:
            count = int(row['n'])
            summary['total'] += count
            key = mapping.get(str(row['state']))
            if key:
                summary[key] += count
            else:
                summary['never_verified'] += count
        return summary

    # ==================== Bot 审计与幂等查表（v0.9.0） ====================

    _BOT_REDACTED = "[REDACTED]"

    @classmethod
    def _sanitize_bot_text(cls, value: Any, limit: Optional[int] = None) -> Optional[str]:
        """审计文本脱敏：抹掉疑似凭据，并按需截断。"""
        if value is None:
            return None
        text = str(value)
        if "cgbot_" in text:
            return cls._BOT_REDACTED
        if limit is not None and len(text) > limit:
            text = text[:limit]
        return text

    def lookup_idempotency_key(self, principal: str, idempotency_key: str) -> Optional[Dict[str, Any]]:
        """按 (principal, key) 查询已受理的幂等请求，附带对应运行记录。"""
        if not principal or not idempotency_key:
            return None
        with self.get_connection() as conn:
            row = conn.execute(
                """
                SELECT principal, idempotency_key, request_hash, run_id, created_at, expires_at
                FROM idempotency_keys
                WHERE principal = ? AND idempotency_key = ?
                """,
                (str(principal), str(idempotency_key)),
            ).fetchone()
        if not row:
            return None
        record = {
            'principal': row['principal'],
            'idempotency_key': row['idempotency_key'],
            'request_hash': row['request_hash'],
            'run_id': row['run_id'],
            'created_at': row['created_at'],
            'expires_at': row['expires_at'],
        }
        record['run'] = self.get_run(record['run_id'])
        return record

    def add_bot_audit(self, action: str, principal_id: Optional[str] = None,
                      principal_name: Optional[str] = None, task_id: Optional[str] = None,
                      run_id: Optional[str] = None, idempotency_key: Optional[str] = None,
                      status_code: int = 200, result_code: Optional[str] = None,
                      detail: Optional[str] = None) -> bool:
        """写入一条 Bot 审计日志；失败不抛异常，避免影响主流程。"""
        if not action:
            return False
        try:
            created_at = datetime.now().isoformat()
            safe_detail = self._sanitize_bot_text(detail, limit=200)
            safe_key = self._sanitize_bot_text(idempotency_key, limit=128)
            with self.get_connection() as conn:
                conn.execute(
                    """
                    INSERT INTO bot_audit_logs (
                        created_at, principal_id, principal_name, action, task_id,
                        run_id, idempotency_key, status_code, result_code, detail
                    ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                    """,
                    (
                        created_at,
                        principal_id,
                        principal_name,
                        str(action),
                        task_id,
                        run_id,
                        safe_key,
                        int(status_code),
                        result_code,
                        safe_detail,
                    ),
                )
                conn.commit()
            return True
        except Exception:
            return False

    def list_bot_audits(self, limit: int = 100, offset: int = 0,
                        principal_id: Optional[str] = None,
                        action: Optional[str] = None) -> List[Dict[str, Any]]:
        """按时间倒序列出 Bot 审计日志。"""
        try:
            limit = int(limit)
        except (TypeError, ValueError):
            limit = 100
        limit = max(1, min(200, limit))
        try:
            offset = int(offset)
        except (TypeError, ValueError):
            offset = 0
        offset = max(0, offset)

        clauses: List[str] = []
        params: List[Any] = []
        if principal_id:
            clauses.append('principal_id = ?')
            params.append(principal_id)
        if action:
            clauses.append('action = ?')
            params.append(action)
        where = f" WHERE {' AND '.join(clauses)}" if clauses else ''
        params.extend([limit, offset])

        with self.get_connection() as conn:
            rows = conn.execute(
                f"""
                SELECT id, created_at, principal_id, principal_name, action, task_id,
                       run_id, idempotency_key, status_code, result_code, detail
                FROM bot_audit_logs{where}
                ORDER BY id DESC
                LIMIT ? OFFSET ?
                """,
                params,
            ).fetchall()
        return [dict(row) for row in rows]

    def close(self):
        """关闭所有线程创建的数据库连接。"""
        with self._connections_lock:
            connections = list(self._connections)
            self._connections.clear()
        for conn in connections:
            try:
                conn.close()
            except Exception:
                pass
        if hasattr(self._local, 'conn'):
            try:
                delattr(self._local, 'conn')
            except Exception:
                pass


class BufferedDbWriter:
    """文件缓存与同步历史的批量缓冲写入器。

    单条 upsert/insert 每次 commit，在上千文件时会放大 fsync 次数。
    本类把记录攒到 flush_count 条或 flush_interval 秒后一次性提交。
    task_runs / operation_intents / 删除队列等可靠性关键数据不得走此通道。
    """

    CACHE_FIELDS = (
        'task_id', 'path', 'size', 'mtime', 'hash', 'hash_at', 'sync_status',
        'synced_at', 'deleted_at', 'last_seen_at', 'last_error', 'metadata',
    )

    def __init__(self, db: 'Database', flush_count: int = 100, flush_interval: float = 1.0):
        self.db = db
        self.flush_count = max(1, int(flush_count))
        self.flush_interval = max(0.0, float(flush_interval))
        self._lock = threading.RLock()
        self._cache_records: List[Dict[str, Any]] = []
        self._history_records: List[Dict[str, Any]] = []
        self._last_flush = time.monotonic()
        self.write_failed = False
        self.last_error: Optional[str] = None
        self.flushed_records = 0

    def add_cache(self, record: Dict[str, Any]):
        """缓冲一条 file_cache 记录（字段缺失补 None，sync_status 默认 PENDING）。"""
        item = {field: record.get(field) for field in self.CACHE_FIELDS}
        if not item.get('sync_status'):
            item['sync_status'] = 'PENDING'
        with self._lock:
            self._cache_records.append(item)
            self._maybe_flush_locked()

    def add_history(self, task_id: str, path: str, status: str,
                    details: Optional[str] = None, timestamp: Optional[str] = None):
        """缓冲一条 sync_history 记录。"""
        with self._lock:
            self._history_records.append({
                'task_id': task_id,
                'path': path,
                'status': status,
                'details': details,
                'timestamp': timestamp,
            })
            self._maybe_flush_locked()

    def pending_count(self) -> int:
        with self._lock:
            return len(self._cache_records) + len(self._history_records)

    def _maybe_flush_locked(self):
        total = len(self._cache_records) + len(self._history_records)
        if total >= self.flush_count:
            self.flush()
        elif total and self.flush_interval:
            if (time.monotonic() - self._last_flush) >= self.flush_interval:
                self.flush()

    def flush(self) -> bool:
        """提交当前缓冲；返回是否全部成功。失败记录会被丢弃并置 write_failed。"""
        with self._lock:
            cache_records = self._cache_records
            history_records = self._history_records
            self._cache_records = []
            self._history_records = []
            self._last_flush = time.monotonic()

        if not cache_records and not history_records:
            return not self.write_failed

        ok = True
        try:
            if cache_records:
                self.db.batch_upsert_file_cache(cache_records)
            if history_records:
                self.db.batch_add_history_records(history_records)
        except Exception as exc:  # 数据库错误不中断同步，由调用方通过 write_failed 感知
            ok = False
            with self._lock:
                self.write_failed = True
                self.last_error = str(exc)
        else:
            with self._lock:
                self.flushed_records += len(cache_records) + len(history_records)
        return ok
