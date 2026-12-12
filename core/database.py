"""
数据库管理模块
使用 SQLite 存储删除队列和目录树等大数据结构
"""

import sqlite3
import json
import threading
from pathlib import Path
from typing import List, Dict, Optional, Any
from datetime import datetime
from contextlib import contextmanager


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
        
        # 初始化数据库结构
        self._init_database()
    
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
                    hash = COALESCE(excluded.hash, hash),
                    hash_at = COALESCE(excluded.hash_at, hash_at),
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
                    hash = COALESCE(excluded.hash, hash),
                    hash_at = COALESCE(excluded.hash_at, hash_at),
                    sync_status = excluded.sync_status,
                    synced_at = COALESCE(excluded.synced_at, synced_at),
                    deleted_at = COALESCE(excluded.deleted_at, deleted_at),
                    last_seen_at = COALESCE(excluded.last_seen_at, last_seen_at),
                    last_error = excluded.last_error,
                    metadata = COALESCE(excluded.metadata, metadata)
            """, records)
            conn.commit()

    # ==================== 历史记录操作 ====================

    def add_history_record(self, task_id: str, path: str, status: str, details: Optional[str] = None):
        """
        添加历史记录，实现智能去重逻辑：
        如果同一个文件最后一次记录的状态与当前一致，则更新时间戳和计数，不再新增条目。
        """
        now = datetime.now().isoformat()
        with self.get_connection() as conn:
            cursor = conn.cursor()
            
            # 查找该文件最后一条记录
            cursor.execute("""
                SELECT id, status, count FROM sync_history 
                WHERE task_id = ? AND path = ? 
                ORDER BY timestamp DESC LIMIT 1
            """, (task_id, path))
            last_record = cursor.fetchone()
            
            if last_record and last_record['status'] == status:
                # 状态相同，更新时间戳和计数
                cursor.execute("""
                    UPDATE sync_history SET 
                        timestamp = ?, 
                        details = ?,
                        count = count + 1
                    WHERE id = ?
                """, (now, details, last_record['id']))
            else:
                # 状态不同或无记录，新增
                cursor.execute("""
                    INSERT INTO sync_history (task_id, path, status, timestamp, details)
                    VALUES (?, ?, ?, ?, ?)
                """, (task_id, path, status, now, details))
            
            conn.commit()

    def get_history(self, task_id: Optional[str] = None, limit: int = 100, offset: int = 0) -> List[Dict[str, Any]]:
        """获取历史记录"""
        with self.get_connection() as conn:
            cursor = conn.cursor()
            if task_id:
                cursor.execute("""
                    SELECT * FROM sync_history 
                    WHERE task_id = ? 
                    ORDER BY timestamp DESC 
                    LIMIT ? OFFSET ?
                """, (task_id, limit, offset))
            else:
                cursor.execute("""
                    SELECT * FROM sync_history 
                    ORDER BY timestamp DESC 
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
                ORDER BY timestamp DESC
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
                
                except Exception as e:
                    print(f"迁移记录失败: {record.get('source_path')} - {e}")
                    continue
            
            conn.commit()
        
        return migrated_count
    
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
