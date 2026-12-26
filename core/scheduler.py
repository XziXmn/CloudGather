"""
任务调度管理器
使用 APScheduler 进行定时调度，通过队列解耦调度和执行
"""

import copy
import json
import queue
import threading
import time
import os
import shutil
import sqlite3
import uuid
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import Dict, List, Optional, Callable, Set
from datetime import datetime, timedelta

from apscheduler.schedulers.background import BackgroundScheduler
from apscheduler.triggers.interval import IntervalTrigger
from apscheduler.triggers.cron import CronTrigger
from apscheduler.triggers.date import DateTrigger

from core.models import (
    RunState,
    TERMINAL_RUN_STATES,
    SyncTask,
    TaskStatus,
    ScheduleType,
    StrmTask,
)
from core.database import BufferedDbWriter, Database
from core.execution_pool import ExecutionPool
from core.subprocess_worker import WorkerStuckError, run_sync_in_subprocess
from core.worker import (
    FileSyncer,
    OpenListSyncer,
    WebDavSyncer,
    record_file_result,
    validate_source_target_relation,
)
from core.config_store import atomic_write_json, safe_load_json
from core.delete_verifier import (
    compute_remote_target_identity,
    compute_target_identity,
    execute_verified_deletions,
    preview_deletions,
    sha256_file,
)
from core.config_migration import CONFIG_SCHEMA_VERSION, migrate_config_dir
from core.storage_health import (
    ErrorCode,
    StorageHealthManager,
    classify_os_error,
)


class TaskScheduler:
    """任务调度管理器（支持多任务系统）"""
    
    def __init__(self, config_path: str = "config/tasks.json", strm_config_path: str = "config/strm_tasks.json"):
        """
        初始化调度器
        
        Args:
            config_path: 同步任务配置文件路径
            strm_config_path: STRM 任务配置文件路径
        """
        self.config_path = Path(config_path)
        self.strm_config_path = Path(strm_config_path)
        
        # 任务存储：使用不同的字典分开存储
        self.tasks: Dict[str, SyncTask] = {}  # task_id -> SyncTask
        self.strm_tasks: Dict[str, StrmTask] = {}  # task_id -> StrmTask
        
        self.task_queue = queue.Queue()  # 任务执行队列（元组：(system_key, task_id)）
        self.scheduler = BackgroundScheduler()  # APScheduler 后台调度器
        self.consumer_thread: Optional[threading.Thread] = None
        self.is_running = False
        self.bot_auth = None  # 消费前二次复核依赖，由 create_app 注入
        self.log_callback: Optional[Callable[[str], None]] = None
        self.task_context_callback: Optional[Callable[[Optional[str]], None]] = None  # 任务上下文回调
        self.task_progress: Dict[str, dict] = {}  # 任务进度缓存: task_id -> progress_info
        self.task_stats: Dict[str, dict] = {}  # 任务最终统计信息: task_id -> stats
        # 保护任务状态与入队判断，避免定时触发/手动触发并发重复入队
        self._state_lock = threading.RLock()
        # 配置文件损坏时禁止写回，避免把损坏文件覆盖成空任务列表
        self._config_corrupted = False
        self._strm_config_corrupted = False
        
        # 初始化数据库（SQLite）
        db_path = self.config_path.parent / "cloudgather.db"
        self.db = Database(str(db_path))

        # 自动兼容并迁移旧版 JSON 配置文件（幂等，无变更不写盘、不冗余备份）
        self.config_migration_result = migrate_config_dir(
            self.config_path.parent, log_callback=self._log
        )

        # 挂载感知与离线自动恢复
        self.storage_health = StorageHealthManager()
        self._recovery_executor: Optional[ThreadPoolExecutor] = ThreadPoolExecutor(
            max_workers=2, thread_name_prefix="RecoveryProbe"
        )
        self._recovery_inflight: Set[str] = set()
        # 运行记录：task_id -> run_id（供进度节流写入）
        self._active_runs: Dict[str, str] = {}
        self._run_progress_ts: Dict[str, float] = {}

        # v0.8.0：跨存储并发隔离 + 非阻塞派发
        self.execution_pool = ExecutionPool(max_workers=2)
        self._worker_executor: Optional[ThreadPoolExecutor] = None
        self._pending_items: List[dict] = []
        self._pending_lock = threading.Lock()
        
        # 向后兼容：保留内存队列（已废弃，仅用于迁移）
        self.delete_queue: List[dict] = []
        self._delete_queue_lock = threading.Lock()
        
        # 确保配置目录存在
        try:
            self.config_path.parent.mkdir(parents=True, exist_ok=True)
            self.strm_config_path.parent.mkdir(parents=True, exist_ok=True)
            if self.log_callback:
                self.log_callback(f"✓ 配置目录已创建: {self.config_path.parent}")
        except Exception as e:
            print(f"⚠️ 创建配置目录失败: {e}")
        
        # 确保配置文件存在，避免宿主机挂载目录未生成文件
        self._ensure_config_file()
        self._ensure_strm_config_file()
        
        # 自动检测并执行缓存迁移
        self._auto_migrate_cache_if_needed()
        
        # 加载已保存的任务
        self.load_tasks()
        self.load_strm_tasks()
    
    def set_log_callback(self, callback: Callable[[str], None]):
        """
        设置日志回调函数
        
        Args:
            callback: 日志回调函数
        """
        self.log_callback = callback
    
    def set_task_context_callback(self, callback: Callable[[Optional[str]], None]):
        """
        设置任务上下文回调函数
        
        Args:
            callback: 任务上下文回调函数，参数为当前任务ID或None
        """
        self.task_context_callback = callback
    
    def _log(self, message: str):
        """
        输出日志
        
        Args:
            message: 日志消息
        """
        if self.log_callback:
            self.log_callback(message)
    
    def _schedule_file_deletion(self, task: SyncTask, source_file: Path,
                                target_file: Optional[Path] = None,
                                run_id: Optional[str] = None):
        """为成功复制的文件登记一条「待复核」清理记录。

        v0.8.1：只有本地复制（COPY）且源/目标内容一致时才进入可复核队列；
        WebDAV、硬链接、软链接一律不登记，避免没有强证据却授权删除。
        """
        # 未开启删除则直接返回
        if not getattr(task, "delete_source", False):
            return

        # 允许 0 天表示同步完成后立即删除，负数一律按 0 处理
        delay_days = getattr(task, "delete_delay_days", None)
        if delay_days is None:
            delay_days = 0
        try:
            delay_days = int(delay_days)
        except (TypeError, ValueError):
            delay_days = 0
        if delay_days < 0:
            delay_days = 0

        base_type = (getattr(task, "delete_time_base", "SYNC_COMPLETE") or "SYNC_COMPLETE").upper()

        # 计算基准时间
        try:
            if base_type == "FILE_CREATE":
                stat = source_file.stat()
                base_time = datetime.fromtimestamp(stat.st_ctime)
            else:
                # 默认使用同步完成时间（近似为当前时间）
                base_time = datetime.now()
        except Exception as e:
            self._log(f"⚠ 计算删除时间失败: {source_file} - {e}")
            return

        delete_at = base_time + timedelta(days=delay_days)

        # 1) 只处理复制模式；远端目标（OPENLIST / WEBDAV）登记本地哈希 + 远端大小凭证
        if getattr(task, "copy_mode", "COPY") != "COPY":
            self._log(
                f"🛡 非复制模式不登记自动清源: {source_file} "
                f"(copy_mode={getattr(task, 'copy_mode', 'COPY')})"
            )
            return

        target_type = str(getattr(task, "target_type", "LOCAL") or "LOCAL").upper()
        if target_type not in ("LOCAL", "OPENLIST", "WEBDAV"):
            self._log(f"🛡 不支持的目标类型，不登记自动清源: {source_file}")
            return

        if not target_file:
            self._log(f"🛡 缺少目标路径，无法登记自动清源: {source_file}")
            return

        source_path = Path(source_file)
        try:
            if os.path.islink(str(source_path)) or not source_path.is_file():
                self._log(f"🛡 源路径不是普通文件，跳过自动清源: {source_path}")
                return
        except OSError as exc:
            self._log(f"⚠ 检查源文件失败，跳过自动清源: {source_file} - {exc}")
            return

        if target_type in ("OPENLIST", "WEBDAV"):
            import posixpath as _posixpath
            remote_target = _posixpath.normpath("/" + str(target_file).replace("\\", "/").lstrip("/"))
            try:
                source_stat = os.lstat(str(source_path))
                source_hash = sha256_file(source_path)
                target_identity = compute_remote_target_identity(task)
            except OSError as exc:
                self._log(f"⚠ 计算远端清源证据失败，跳过自动清源: {source_file} - {exc}")
                return

            try:
                self.db.add_delete_record_v2(
                    task_id=task.id,
                    run_id=run_id,
                    source_path=str(source_path),
                    source_size=int(getattr(source_stat, "st_size", 0) or 0),
                    source_mtime_ns=int(getattr(source_stat, "st_mtime_ns", 0) or 0),
                    source_inode=int(getattr(source_stat, "st_ino", 0) or 0),
                    source_hash=source_hash,
                    target_path=remote_target,
                    target_identity=target_identity,
                    target_hash=f"remote_size:{int(getattr(source_stat, 'st_size', 0) or 0)}",
                    delete_at=delete_at.isoformat(),
                    delete_parent=bool(getattr(task, "delete_parent", False)),
                    time_base=base_type,
                    state="PENDING_VERIFIED",
                    reason="等待到期后核对本地哈希与远端文件",
                )
            except Exception as e:
                self._log(f"⚠ 登记远端可复核清理失败: {source_file} - {e}")
            return

        target_path = Path(target_file)
        try:
            if os.path.islink(str(target_path)) or not target_path.is_file():
                self._log(f"🛡 目标路径不是普通文件，跳过自动清源: {target_path}")
                return
        except OSError as exc:
            self._log(f"⚠ 检查目标失败，跳过自动清源: {source_file} - {exc}")
            return

        # 3) 计算并比对源/目标 SHA-256（删除授权必须有强证据）
        try:
            source_stat = os.lstat(str(source_path))
            source_hash = sha256_file(source_path)
            target_hash = sha256_file(target_path)
            target_identity = compute_target_identity(Path(task.target_path), task)
        except OSError as exc:
            self._log(f"⚠ 计算删除证据失败，跳过自动清源: {source_file} - {exc}")
            return

        if source_hash != target_hash:
            self._log(f"🛡 源/目标内容不一致，不登记自动清源: {source_file.name}")
            return

        # 4) 写入可复核队列（到期后仍需再次复核）
        try:
            self.db.add_delete_record_v2(
                task_id=task.id,
                run_id=run_id,
                source_path=str(source_path),
                source_size=int(getattr(source_stat, "st_size", 0) or 0),
                source_mtime_ns=int(getattr(source_stat, "st_mtime_ns", 0) or 0),
                source_inode=int(getattr(source_stat, "st_ino", 0) or 0),
                source_hash=source_hash,
                target_path=str(target_path),
                target_identity=target_identity,
                target_hash=target_hash,
                delete_at=delete_at.isoformat(),
                delete_parent=bool(getattr(task, "delete_parent", False)),
                time_base=base_type,
                state="PENDING_VERIFIED",
                reason="等待到期后复核源/目标内容",
            )
        except Exception as e:
            self._log(f"⚠ 登记可复核清理失败: {source_file} - {e}")

    def _on_file_synced(self, task: SyncTask, source_file: Path, result: str):
        """单个文件同步完成回调，用于调度删除和更新缓存"""
        # 更新缓存状态
        status_map = {
            "Success": "SYNCED",
            "Skipped (Unchanged)": "SKIPPED",
            "Skipped (Filtered)": "SKIPPED",
            "Skipped (Ignored)": "SKIPPED",
            "Skipped (Active)": "PENDING",
            "Failed": "FAILED"
        }
        
        sync_status = status_map.get(result, "PENDING")
        error_msg = None if sync_status != "FAILED" else result
        
        try:
            stat = source_file.stat()
            self.db.upsert_file_cache(
                task_id=task.id,
                path=str(source_file),
                size=stat.st_size,
                mtime=stat.st_mtime,
                sync_status=sync_status,
                synced_at=datetime.now().isoformat() if sync_status in ("SYNCED", "SKIPPED") else None,
                last_error=error_msg
            )
            
            # 添加历史记录（带去重）
            self.db.add_history_record(
                task_id=task.id,
                path=str(source_file),
                status=sync_status,
                details=result if sync_status == "FAILED" else None
            )
        except Exception as e:
            self._log(f"⚠ 更新文件缓存失败: {source_file} - {e}")

        # 调度删除
        if result == "Success":
            self._schedule_file_deletion(task, source_file)

    def _process_delete_queue_for_task(self, task: SyncTask, allow_cleanup: bool = True):
        """清理队列：默认只读统计；仅当系统开关开启且本轮证据完整时才执行复核删除。

        旧 delete_queue（含 v0.6.x 遗留记录）永不自动删除，只做统计告警。
        """
        task_id = task.id
        try:
            records = self.db.get_all_delete_records(task_id)
        except Exception as e:
            self._log(f"⚠ 读取删除队列失败: {e}")
            records = []

        try:
            summary = self.db.get_delete_queue_summary(task_id)
            due = self.db.get_due_delete_records_v2(task_id, datetime.now().isoformat())
        except Exception:
            summary = {}
            due = []

        config = self._load_system_config()
        enabled = bool(config.get("enable_verified_delete", False))
        task_allows = bool(getattr(task, "delete_source", False))

        if not enabled or not allow_cleanup or not task_allows:
            self._log(
                f"🛡 清理队列只读: 任务「{task.name}」旧队列 {len(records)} 条，"
                f"可复核队列 {summary.get('verified_pending', 0)} 条（到期 {len(due)} 条）。"
                f"自动清源开关: {'开' if enabled else '关'}，"
                f"本轮允许清理: {'是' if allow_cleanup else '否'}。"
            )
            return

        stats = execute_verified_deletions(
            self.db,
            task,
            self.tasks,
            storage_health=self.storage_health,
            log_callback=self._log,
            cleanup_parent_fn=self._cleanup_parent_dirs_for_deleted,
        )
        self._log(
            f"🧹 可复核清理完成: 任务「{task.name}」检查 {stats['checked']} 条，"
            f"删除 {stats['deleted']} 个，保留 {stats['kept']} 个，"
            f"失效 {stats['invalidated']} 个，失败 {stats['failed']} 个。"
        )

    def _cleanup_parent_dirs_for_deleted(self, task: SyncTask, deleted_files: List[Path], delete_stats: dict, now: datetime):
        """根据任务配置，为本轮已删除的文件向上尝试删除上级目录"""
        # 未启用目录删除，直接返回
        if not getattr(task, "delete_parent", False):
            return
        if not deleted_files:
            return

        # 解析任务源目录与关键路径
        try:
            root = Path(task.source_path)
            try:
                root_resolved = root.resolve()
            except Exception:
                root_resolved = root
        except Exception:
            return

        home_dir = Path.home()
        try:
            home_resolved = home_dir.resolve()
        except Exception:
            home_resolved = home_dir

        max_levels = 0
        try:
            max_levels = int(getattr(task, "delete_parent_levels", 0) or 0)
        except (TypeError, ValueError):
            max_levels = 0
        if max_levels <= 0:
            return

        # v0.6.3 起禁用「强制删除非空目录」：只允许删除空目录
        force_delete_nonempty = False

        processed_dirs: Set[Path] = set()

        for file_path in deleted_files:
            # 只处理源目录子树内的文件
            try:
                fp = Path(file_path)
            except Exception:
                continue

            parent = fp.parent
            level = 1

            while level <= max_levels:
                cand = parent
                if cand in processed_dirs:
                    # 已处理过的目录不必重复
                    break

                if not cand.exists():
                    break

                try:
                    cand_resolved = cand.resolve()
                except Exception:
                    cand_resolved = cand

                # 根目录 / 用户主目录 / 任务源目录本身 禁止删除
                root_of_drive = Path(cand_resolved.anchor) if cand_resolved.anchor else None
                if (root_of_drive is not None and cand_resolved == root_of_drive) or cand_resolved == home_resolved:
                    break
                if cand_resolved == root_resolved:
                    # 不删除 source_path 本身，停止向上检查
                    break

                # cand 必须在任务源目录子树内
                if root_resolved not in cand_resolved.parents:
                    break

                # 若目录下还有未到删除时间的文件，则暂缓删除
                if self._has_pending_delete_entries(task_id=task.id, base_dir=cand_resolved, queue_snapshot=[], now=now):
                    break

                # 非强制模式下，仅在目录物理为空时删除
                if not force_delete_nonempty:
                    try:
                        if any(cand.iterdir()):
                            break
                    except Exception:
                        break

                # 安全删除该目录
                try:
                    os.rmdir(str(cand))
                    delete_stats["dirs_deleted"] += 1
                    self._log(f"🗑 已删除上级目录: {cand}")
                except Exception as e:
                    self._log(f"⚠ 删除上级目录失败: {cand} - {e}")
                    break

                processed_dirs.add(cand)
                # 继续向上尝试
                parent = cand.parent
                level += 1

    def _has_pending_delete_entries(self, task_id: str, base_dir: Path, queue_snapshot: List[dict], now: datetime) -> bool:
        """判断指定目录子树下是否存在未到删除时间的记录"""
        # 使用数据库查询（旧队列）
        try:
            pending_records = self.db.get_pending_records(
                task_id=task_id,
                current_time=now.isoformat(),
                base_dir=str(base_dir)
            )
            if len(pending_records) > 0:
                return True
        except Exception as e:
            self._log(f"⚠ 查询未到期记录失败: {e}")
            # 出错时保守处理，返回 True 避免误删
            return True

        # 可复核队列（含冻结的遗留记录）
        try:
            return self.db.has_pending_delete_v2(
                task_id, str(base_dir), now.isoformat()
            )
        except Exception as e:
            self._log(f"⚠ 查询可复核清理记录失败: {e}")
            return True

    def _load_system_config(self) -> dict:
        """读取系统配置：优先本调度器配置目录下的 system.json。"""
        from api.settings import SYSTEM_CONFIG_DEFAULTS

        config = dict(SYSTEM_CONFIG_DEFAULTS)
        path = self.config_path.parent / 'system.json'
        if path.exists():
            data, error = safe_load_json(path, default=None)
            if error:
                self._log(f"⚠ 读取系统配置失败: {error}")
            if isinstance(data, dict):
                config.update(data)
        return config

    def _update_progress(self, task_id: str, stats: dict):
        """更新任务进度，兼容同步任务与 STRM 任务的统计结构。"""
        success = int(stats.get("success", 0) or 0)
        failed = int(stats.get("failed", 0) or 0)
        skipped = int(stats.get("skipped", 0) or 0)
        if not skipped:
            skipped = sum(
                int(stats.get(key, 0) or 0)
                for key in ("skipped_ignored", "skipped_active", "skipped_unchanged", "skipped_filtered")
            )

        done = success + skipped + failed
        total = int(stats.get("total", 0) or 0)
        scanning = bool(stats.get("scanning"))
        discovered = int(stats.get("discovered", stats.get("scanned", 0)) or 0)

        current_file = str(stats.get("current_file") or "")
        current_size = int(stats.get("current_size", 0) or 0)
        bytes_done = int(stats.get("bytes_done", 0) or 0)
        elapsed_sec = float(stats.get("elapsed_sec", 0.0) or 0.0)
        speed_bps = int(bytes_done / elapsed_sec) if elapsed_sec >= 0.5 and bytes_done > 0 else 0

        telemetry = {
            "current_file": current_file,
            "current_size": current_size,
            "bytes_done": bytes_done,
            "elapsed_sec": elapsed_sec,
            "speed_bps": speed_bps,
        }
        if scanning:
            # 扫描阶段总量未知：展示不确定进度，避免 0% 卡死观感
            progress = {
                "done": done,
                "total": 0,
                "success": success,
                "skipped": skipped,
                "failed": failed,
                "scanning": True,
                "discovered": discovered,
                "percent": None,
                **telemetry,
            }
        else:
            percent = (done / total * 100) if total > 0 else 0
            progress = {
                "done": done,
                "total": total,
                "success": success,
                "skipped": skipped,
                "failed": failed,
                "scanning": False,
                "discovered": discovered,
                "percent": round(percent, 1),
                **telemetry,
            }
        self.task_progress[task_id] = progress

        # 运行记录的进度心跳（节流，避免每次回调都写库）
        run_id = self._active_runs.get(task_id)
        if run_id:
            now_ts = time.monotonic()
            if now_ts - self._run_progress_ts.get(task_id, 0.0) >= 2.0:
                self._run_progress_ts[task_id] = now_ts
                try:
                    self.db.update_run_state(
                        run_id, RunState.RUNNING,
                        last_progress_at=datetime.now().isoformat(),
                    )
                except Exception:
                    pass

    def _auto_migrate_cache_if_needed(self):
        """自动检测并执行缓存迁移（Result-driven Reconstruction）
        在系统启动时检测缓存表是否为空，如果为空则自动执行迁移
        """
        try:
            # 检查缓存表是否为空
            cache_count = self.db.get_cache_count()
            task_count = len(self.tasks) + len(self.strm_tasks)
            
            self._log(f"🔍 缓存自动迁移检查: 缓存记录={cache_count}, 任务总数={task_count}")
            
            # 如果缓存为空但存在任务，则自动执行迁移
            if cache_count == 0 and task_count > 0:
                self._log("🔄 检测到缓存为空，自动启动缓存迁移...")
                
                # 为每个同步任务执行重构
                for task in self.tasks.values():
                    try:
                        self._log(f"🛠 自动重构同步任务缓存: {task.name}")
                        syncer = FileSyncer(
                            source_dir=task.source_path,
                            target_dir=task.target_path,
                            task_id=task.id,
                            db=self.db
                        )
                        stats = syncer.reconstruct_cache_from_target(log_callback=self._log)
                        self._log(f"✅ 同步任务 '{task.name}' 缓存重构完成: 扫描{stats['found']}, 匹配{stats['matched']}, 更新{stats['updated']}")
                    except Exception as e:
                        self._log(f"❌ 同步任务 '{task.name}' 缓存重构失败: {e}")
                
                # 为每个STRM任务执行重构
                for task in self.strm_tasks.values():
                    try:
                        self._log(f"🛠 自动重构STRM任务缓存: {task.name}")
                        from core.strm_generator import StrmGenerator
                        generator = StrmGenerator(task, self._log, self.db)
                        stats = generator.reconstruct_cache_from_target(log_callback=self._log)
                        self._log(f"✅ STRM任务 '{task.name}' 缓存重构完成: 扫描{stats['found']}, 匹配{stats['matched']}, 更新{stats['updated']}")
                    except Exception as e:
                        self._log(f"❌ STRM任务 '{task.name}' 缓存重构失败: {e}")
                
                # 再次检查缓存数量
                final_count = self.db.get_cache_count()
                self._log(f"✅ 缓存自动迁移完成! 新增缓存记录: {final_count}")
            elif cache_count > 0:
                self._log(f"✅ 缓存已存在 ({cache_count} 条记录)，跳过自动迁移")
            else:
                self._log("ℹ️ 无任务配置，无需执行缓存迁移")
                
        except Exception as e:
            self._log(f"⚠ 缓存自动迁移检查失败: {e}")

    def _ensure_config_file(self):
        """确保配置文件存在，若缺失则创建空文件"""
        try:
            self.config_path.parent.mkdir(parents=True, exist_ok=True)
            if not self.config_path.exists():
                data = {
                    "schema_version": CONFIG_SCHEMA_VERSION,
                    "tasks": [],
                    "last_saved": datetime.now().isoformat(),
                    "delete_queue": []
                }
                atomic_write_json(self.config_path, data)
        except Exception as e:
            # 使用 print 保证启动阶段也能看到
            print(f"⚠️ 无法创建配置文件 {self.config_path}: {e}")
            if self.log_callback:
                self.log_callback(f"⚠️ 无法创建配置文件: {self.config_path} - {e}")
    
    def _ensure_strm_config_file(self):
        """确保 STRM 任务配置文件存在，若缺失则创建空文件"""
        try:
            self.strm_config_path.parent.mkdir(parents=True, exist_ok=True)
            if not self.strm_config_path.exists():
                data = {
                    "schema_version": CONFIG_SCHEMA_VERSION,
                    "tasks": [],
                    "last_saved": datetime.now().isoformat()
                }
                atomic_write_json(self.strm_config_path, data)
        except Exception as e:
            print(f"⚠️ 无法创建 STRM 配置文件 {self.strm_config_path}: {e}")
            if self.log_callback:
                self.log_callback(f"⚠️ 无法创建 STRM 配置文件: {self.strm_config_path} - {e}")
    
    def _validate_task_paths(self, task: SyncTask) -> bool:
        """检查任务的源/目标目录可用性，并在需要时创建目标目录"""
        try:
            if getattr(task, "copy_mode", "COPY") == "SYMLINK" and getattr(task, "delete_source", False):
                self._log("✗ 软链接模式不能同时删除源文件，否则目标链接会失效")
                return False
            if getattr(task, "target_type", "LOCAL") in ("WEBDAV", "OPENLIST") and getattr(task, "copy_mode", "COPY") != "COPY":
                self._log(f"✗ {getattr(task, 'target_type', 'LOCAL')} 目标只支持复制文件")
                return False

            source = Path(task.source_path)
            target = Path(task.target_path)
            
            if not source.exists():
                self._log(f"✗ 源目录不存在: {source}")
                return False
            if not source.is_dir():
                self._log(f"✗ 源路径不是目录: {source}")
                return False
            if not os.access(source, os.R_OK):
                self._log(f"✗ 没有读取源目录的权限: {source}")
                return False

            if getattr(task, "target_type", "LOCAL") == "WEBDAV":
                from api.settings import create_webdav_client, load_webdav_config
                config = load_webdav_config()
                if not config.get("url"):
                    self._log("✗ 未配置 WebDAV 服务器")
                    return False
                client = create_webdav_client(config)
                client.ensure_dir(task.target_path)
                return True
            if getattr(task, "target_type", "LOCAL") == "OPENLIST":
                from api.settings import create_openlist_client, load_openlist_config
                config = load_openlist_config()
                if not config.get("url"):
                    self._log("✗ 未配置 OpenList 服务器")
                    return False
                client = create_openlist_client(config)
                client.ensure_dir(task.target_path)
                return True
            
            if not target.exists():
                target.mkdir(parents=True, exist_ok=True)
                self._log(f"📁 已创建目标目录: {target}")
            if not target.is_dir():
                self._log(f"✗ 目标路径不是目录: {target}")
                return False
            if not os.access(target, os.W_OK):
                self._log(f"✗ 没有写入目标目录的权限: {target}")
                return False

            ok, reason = validate_source_target_relation(source, target)
            if not ok:
                self._log(f"✗ {reason}")
                return False

            return True
        except PermissionError as e:
            self._log(f"✗ 目录权限不足: {e}")
            return False
        except Exception as e:
            self._log(f"✗ 目录检查失败: {e}")
            import traceback
            self._log(f"错误详情: {traceback.format_exc()}")
            return False
    
    def add_task(self, task: SyncTask) -> bool:
        """
        添加任务到调度器
        
        Args:
            task: 同步任务对象
            
        Returns:
            是否添加成功
        """
        try:
            if task.id in self.tasks:
                self._log(f"任务已存在: {task.name} ({task.id})")
                return False
            
            # 添加到任务字典
            self.tasks[task.id] = task
            
            # 如果任务启用且调度器已运行，则添加定时任务
            if task.enabled and self.is_running:
                self._schedule_task(task)
            
            # 保存配置
            self.save_tasks()
            
            self._log(f"✓ 任务添加完成: {task.name}")
            return True
            
        except Exception as e:
            self._log(f"✗ 添加任务失败: {task.name} - {str(e)}")
            import traceback
            self._log(f"错误详情: {traceback.format_exc()}")
            return False
    
    def remove_task(self, task_id: str) -> bool:
        """
        移除任务
        
        Args:
            task_id: 任务ID
            
        Returns:
            是否移除成功
        """
        try:
            if task_id not in self.tasks:
                self._log(f"任务不存在: {task_id}")
                return False
            
            task = self.tasks[task_id]
            
            # 从调度器中移除（真实 job_id 带系统前缀）
            job_id = self._job_id(task_id, 'sync')
            if self.scheduler.get_job(job_id):
                self.scheduler.remove_job(job_id)
            self._cancel_recovery(task_id)
            
            # 从任务字典中移除
            del self.tasks[task_id]
            
            # 保存配置
            self.save_tasks()
            
            self._log(f"✓ 任务已移除: {task.name}")
            return True
            
        except Exception as e:
            self._log(f"✗ 移除任务失败: {task_id} - {str(e)}")
            return False
    
    def update_task(self, task_id: str, **kwargs) -> bool:
        """
        更新任务配置
        
        Args:
            task_id: 任务ID
            **kwargs: 要更新的字段
            
        Returns:
            是否更新成功
        """
        try:
            if task_id not in self.tasks:
                self._log(f"任务不存在: {task_id}")
                return False
            
            task = self.tasks[task_id]
            old_interval = task.interval
            old_enabled = task.enabled
            old_schedule_type = task.schedule_type
            old_cron = task.cron_expression

            # 更新字段
            for key, value in kwargs.items():
                if key == 'schedule_type' and isinstance(value, str):
                    try:
                        value = ScheduleType[value.upper()]
                    except KeyError:
                        self._log(f"✗ 无效的调度类型: {value}")
                        return False
                if hasattr(task, key):
                    setattr(task, key, value)

            if kwargs:
                task.revision = max(1, int(getattr(task, 'revision', 1) or 1)) + 1

            schedule_changed = (
                task.interval != old_interval
                or task.enabled != old_enabled
                or task.schedule_type != old_schedule_type
                or task.cron_expression != old_cron
            )

            # 调度配置变化时重建 APScheduler job
            if schedule_changed and self.is_running:
                job_id = self._job_id(task_id, 'sync')
                if self.scheduler.get_job(job_id):
                    self.scheduler.remove_job(job_id)
                
                if task.enabled:
                    self._schedule_task(task)
            
            if not task.enabled:
                self._cancel_recovery(task_id)
                if task.status == TaskStatus.WAITING_RECOVERY:
                    task.update_status(TaskStatus.IDLE)
                    task.next_retry_at = None

            # 保存配置
            self.save_tasks()
            
            self._log(f"✓ 任务已更新: {task.name}")
            return True
            
        except Exception as e:
            self._log(f"✗ 更新任务失败: {task_id} - {str(e)}")
            return False
    
    def get_task(self, task_id: str) -> Optional[SyncTask]:
        """
        获取任务对象
        
        Args:
            task_id: 任务ID
            
        Returns:
            任务对象，不存在则返回 None
        """
        return self.tasks.get(task_id)
    
    def get_all_tasks(self) -> List[SyncTask]:
        """
        获取所有任务列表
        
        Returns:
            任务列表
        """
        return list(self.tasks.values())
    
    def _job_id(self, task_id: str, system_key: str = 'sync') -> str:
        """APScheduler 内部的真实 job_id（带系统前缀）。"""
        return f"{system_key}_{task_id}"

    def _truthy_option(self, value, default=False) -> bool:
        if value is None:
            return default
        if isinstance(value, bool):
            return value
        if isinstance(value, str):
            return value.lower() in {"true", "1", "yes", "on"}
        return bool(value)

    def _security_snapshot(self, task) -> dict:
        """运行入队时固化的安全相关配置，执行前用于复核。"""
        return {
            'delete_source': bool(getattr(task, 'delete_source', False)),
            'delete_parent': bool(getattr(task, 'delete_parent', False)),
            'delete_parent_levels': int(getattr(task, 'delete_parent_levels', 0) or 0),
            'copy_mode': getattr(task, 'copy_mode', 'COPY'),
            'target_type': getattr(task, 'target_type', 'LOCAL'),
            'target_path': getattr(task, 'target_path', ''),
        }

    def _security_snapshot_changed(self, task, snapshot) -> str:
        """返回安全配置变化的说明；无变化返回空字符串。"""
        if not isinstance(snapshot, dict) or not snapshot:
            return ''
        current = self._security_snapshot(task)
        if snapshot.get('target_path') != current['target_path']:
            return '目标路径已变更'
        if not snapshot.get('delete_source') and current['delete_source']:
            return '运行排队后新开启了删除源文件'
        if snapshot.get('copy_mode') != current['copy_mode']:
            return '写入方式已变更'
        if snapshot.get('target_type') != current['target_type']:
            return '目标类型已变更'
        return ''

    def _set_task_context(self, task_id: Optional[str], run_id: Optional[str] = None):
        """兼容单参数/双参数的任务上下文回调。"""
        callback = self.task_context_callback
        if callback is None:
            return
        try:
            callback(task_id, run_id)
        except TypeError:
            try:
                callback(task_id)
            except Exception:
                pass
        except Exception:
            pass

    def _finish_run(self, run_id: Optional[str], stats: dict, total_skipped: int = 0):
        """按统计结果收敛运行终态。"""
        if not run_id:
            return
        failed = int(stats.get('failed', 0) or 0)
        success = int(stats.get('success', 0) or 0)
        if stats.get('needs_reconcile'):
            # 提交结果未知：必须人工/重启核对，不能报告成功
            state = RunState.NEEDS_RECONCILE
            error_code = 'UNCERTAIN_COMMIT'
            retryable = 0
        elif stats.get('scan_incomplete'):
            # 远端扫描不完整：即使没有单文件失败也不能算成功
            state = RunState.PARTIAL_FAILED
            error_code = 'SCAN_INCOMPLETE'
            retryable = 0
        elif failed <= 0:
            state = RunState.SUCCEEDED
            error_code = None
            retryable = 0
        elif success > 0 or total_skipped > 0:
            state = RunState.PARTIAL_FAILED
            error_code = 'PARTIAL_FAILURE'
            retryable = 0
        else:
            state = RunState.FAILED
            error_code = 'ALL_FILES_FAILED'
            retryable = 1
        persisted_stats = dict(stats or {})
        if 'skipped' not in persisted_stats:
            persisted_stats['skipped'] = int(total_skipped or 0)
        self.db.update_run_state(
            run_id,
            state,
            finished_at=datetime.now().isoformat(),
            stats_json=json.dumps(persisted_stats, ensure_ascii=False),
            error_code=error_code,
            retryable=retryable,
        )

    def _recovery_job_id(self, task_id: str) -> str:
        """恢复探测的 APScheduler job_id（与同步任务 job 分开命名空间）。"""
        return f"recovery_{task_id}"

    def _storage_key_for(self, task, probe=None) -> str:
        """任务对应的存储键，用于退避计数与状态快照。"""
        if probe is not None:
            keys = probe.storage_keys()
            if keys:
                return keys[0]
        return (
            getattr(task, "storage_id", None)
            or getattr(task, "source_path", "")
            or getattr(task, "id", "")
        )

    def _cancel_recovery(self, task_id: str, clear_retry: bool = True):
        """移除待执行的恢复探测 job。"""
        try:
            job_id = self._recovery_job_id(task_id)
            if self.scheduler.get_job(job_id):
                self.scheduler.remove_job(job_id)
        except Exception:
            pass
        if clear_retry:
            task = self.tasks.get(task_id)
            if task is not None:
                task.next_retry_at = None

    def _enter_waiting_recovery(self, task, storage_key: str, code, message: str,
                                run_id: Optional[str] = None):
        """把任务置为等待恢复，并按退避序列安排下一次探测。"""
        if not isinstance(code, ErrorCode):
            try:
                code = ErrorCode(str(code))
            except ValueError:
                code = ErrorCode.UNKNOWN

        delay = self.storage_health.record_failure(storage_key, code, message or "")
        retry_at = datetime.now() + timedelta(seconds=delay)

        task.update_status(TaskStatus.WAITING_RECOVERY)
        task.last_error = f"[{code.value}] {message}"[:300]
        task.next_retry_at = retry_at.isoformat()

        if run_id:
            self.db.update_run_state(
                run_id,
                RunState.WAITING_RECOVERY,
                next_retry_at=retry_at.isoformat(),
                error_code=code.value,
                error_message=(message or '')[:300],
                retryable=1,
                last_progress_at=datetime.now().isoformat(),
            )

        if self.is_running and getattr(task, "enabled", True):
            try:
                self.scheduler.add_job(
                    func=self._schedule_recovery_probe,
                    trigger=DateTrigger(run_date=retry_at),
                    id=self._recovery_job_id(task.id),
                    args=[task.id, storage_key],
                    replace_existing=True,
                    misfire_grace_time=300,
                    max_instances=1,
                )
            except Exception as e:
                self._log(f"⚠ 注册恢复探测失败: {task.name} - {e}")

        self._log(
            f"⏸ 任务进入等待恢复: {task.name} "
            f"(原因: {code.value}, 第 {self.storage_health.get_failures(storage_key)} 次失败, "
            f"下次探测: {retry_at.strftime('%H:%M:%S')})"
        )
        self.save_tasks()

    def _schedule_recovery_probe(self, task_id: str, storage_key: str):
        """调度线程只负责提交探测任务，绝不在此等待 I/O。"""
        with self._state_lock:
            if task_id in self._recovery_inflight:
                return
            task = self.tasks.get(task_id)
            if task is None or not getattr(task, "enabled", True):
                return
            if task.status != TaskStatus.WAITING_RECOVERY:
                return
            self._recovery_inflight.add(task_id)

        executor = self._recovery_executor
        if executor is None:
            with self._state_lock:
                self._recovery_inflight.discard(task_id)
            return
        try:
            executor.submit(self._attempt_recovery, task_id, storage_key)
        except Exception as e:
            with self._state_lock:
                self._recovery_inflight.discard(task_id)
            self._log(f"⚠ 提交恢复探测失败: {task_id} - {e}")

    def _attempt_recovery(self, task_id: str, storage_key: str):
        """在专用线程池中执行实际探测，成功后自动补一轮。"""
        try:
            if not self.is_running:
                return
            task = self.tasks.get(task_id)
            if task is None or not getattr(task, "enabled", True):
                return
            if task.status != TaskStatus.WAITING_RECOVERY:
                return

            self._log(f"🔍 开始恢复探测: {task.name}")
            probe = self.storage_health.probe_task(task)

            if probe.healthy:
                for key in probe.storage_keys():
                    self.storage_health.record_success(key)
                task.last_error = None
                task.next_retry_at = None
                self._cancel_recovery(task_id, clear_retry=False)
                task.update_status(TaskStatus.IDLE)
                self.save_tasks()

                # 优先复用等待恢复的原 run，保证一条运行记录覆盖完整生命周期
                latest = self.db.get_latest_run(task_id, 'sync')
                reused = False
                if latest and latest.get('state') == RunState.WAITING_RECOVERY.value:
                    requeued, _reason, _run = self.db.requeue_run(latest['run_id'])
                    if requeued:
                        with self._state_lock:
                            task.update_status(TaskStatus.QUEUED)
                            self.task_queue.put((
                                'sync', task_id, latest['run_id'],
                                dict(latest.get('options') or {}),
                            ))
                        reused = True
                        self._log(f"✓ 存储已恢复，复用原运行继续执行: {task.name}")
                if not reused:
                    ok, reason, _run = self.enqueue_run(
                        task_id, "sync", trigger_source="recovery"
                    )
                    if ok:
                        self._log(f"✓ 存储已恢复，任务重新入队: {task.name}")
                    else:
                        self._log(f"⚠ 存储已恢复，但重新入队失败: {task.name} - {reason}")
                return

            if probe.recoverable:
                self._enter_waiting_recovery(
                    task, probe.failed_storage_id, probe.code, probe.message()
                )
                return

            task.update_status(TaskStatus.ERROR)
            task.last_error = f"[{probe.code.value}] {probe.message()}"[:300]
            task.next_retry_at = None
            self._cancel_recovery(task_id, clear_retry=False)
            self._log(
                f"✗ 恢复探测判定为不可恢复故障，任务终止: {task.name} - {probe.message()}"
            )
            self.save_tasks()
        except Exception as e:
            self._log(f"⚠ 恢复探测异常: {task_id} - {e}")
        finally:
            with self._state_lock:
                self._recovery_inflight.discard(task_id)

    def _schedule_task(self, task, system_key='sync'):
        """
        将任务添加到 APScheduler（支持多任务系统）
        
        Args:
            task: 任务对象（SyncTask 或 StrmTask）
            system_key: 系统标识（'sync' 或 'strm'）
        """
        # 根据调度类型选择不同的 trigger
        if task.schedule_type == ScheduleType.CRON:
            # Cron 表达式调度
            if not task.cron_expression:
                self._log(f"⚠ 任务 {task.name} 的 Cron 表达式为空，跳过调度")
                return
            try:
                # 解析 cron 表达式：分 时 日 月 星期
                parts = task.cron_expression.strip().split()
                if len(parts) == 5:
                    minute, hour, day, month, day_of_week = parts
                    trigger = CronTrigger(
                        minute=minute,
                        hour=hour,
                        day=day,
                        month=month,
                        day_of_week=day_of_week
                    )
                    self._log(f"任务已调度 (Cron): {task.name} ({task.cron_expression})")
                else:
                    self._log(f"⚠ 任务 {task.name} 的 Cron 表达式格式错误: {task.cron_expression}")
                    return
            except Exception as e:
                self._log(f"⚠ 解析 Cron 表达式失败: {task.name} - {str(e)}")
                return
        else:
            # 间隔调度（默认）
            trigger = IntervalTrigger(seconds=task.interval)
            self._log(f"任务已调度 (Interval): {task.name} (间隔: {task.interval}s)")
        
        # 统一 job_id 规则，读写必须使用同一个 ID
        job_id = self._job_id(task.id, system_key)
        
        self.scheduler.add_job(
            func=self._on_task_triggered,
            trigger=trigger,
            id=job_id,  # 使用前缀后的 job_id
            args=[task.id, system_key],  # 传递 system_key
            replace_existing=True
        )
    
    def _on_task_triggered(self, task_id: str, system_key: str = 'sync'):
        """定时器触发回调：统一走 enqueue_task。"""
        ok, reason = self.enqueue_task(task_id, system_key=system_key, trigger_source='schedule')
        if not ok:
            task = self.tasks.get(task_id) if system_key == 'sync' else self.strm_tasks.get(task_id)
            name = task.name if task else task_id
            self._log(f"⚠ 跳过本次调度: {name} [{system_key}] - {reason}")

    def set_bot_auth(self, bot_auth) -> None:
        """注入 Bot 凭据管理器，用于消费前复核 Bot 发起的运行。"""
        self.bot_auth = bot_auth

    def enqueue_run(self, task_id: str, system_key: str = 'sync',
                    trigger_source: str = 'manual',
                    options: Optional[dict] = None,
                    requested_by: Optional[str] = None,
                    idempotency_key: Optional[str] = None,
                    principal: str = 'system',
                    request_hash: Optional[str] = None
                    ) -> tuple[bool, str, Optional[dict]]:
        """登记并投递一次运行（唯一入队入口）。

        IDLE / ERROR / WAITING_RECOVERY 允许入队；QUEUED / RUNNING 拒绝重复入队。
        只有数据库持久受理成功后才会写入内存队列。

        Returns:
            (是否受理, 结果代码, run 字典)
        """
        if not self.is_running:
            return False, "调度器未运行", None

        task = self.tasks.get(task_id) if system_key == 'sync' else self.strm_tasks.get(task_id)
        if task is None:
            return False, "任务不存在", None
        if not getattr(task, 'enabled', True):
            return False, "任务已禁用", None

        with self._state_lock:
            # 幂等必须优先于活动运行检查：同键同请求重放时应返回原 run，
            # 而不是因为任务仍在排队/运行而报 ALREADY_ACTIVE。
            if idempotency_key:
                try:
                    existing = self.db.lookup_idempotency_key(principal, idempotency_key)
                except sqlite3.Error as exc:
                    return False, f"DB_ERROR: {exc}", None
                if existing:
                    if (existing.get('request_hash') or '') == (request_hash or ''):
                        return True, "IDEMPOTENT_REPLAY", existing.get('run')
                    return False, "IDEMPOTENCY_CONFLICT", existing.get('run')

            if task.status in (TaskStatus.QUEUED, TaskStatus.RUNNING):
                try:
                    active_run = self.db.get_active_run(task_id, system_key)
                except sqlite3.Error as exc:
                    return False, f"DB_ERROR: {exc}", None
                return False, "ALREADY_ACTIVE", active_run
            if task.status == TaskStatus.WAITING_RECOVERY and trigger_source == 'schedule':
                # 等待恢复期间保留一个等待项，合并定时触发（手动/恢复仍可入队）
                return False, "任务正在等待存储恢复，合并本次定时触发", None

            payload_options = dict(options or {})
            payload_options.setdefault('_snapshot', self._security_snapshot(task))
            if idempotency_key:
                # 下划线前缀，public_run_dict 对外自动过滤；供消费前复核审计关联
                payload_options['_idempotency_key'] = idempotency_key

            run_id = f"run_{uuid.uuid4().hex[:16]}"
            ok, code, run = self.db.enqueue_run_atomic(
                run_id=run_id,
                task_id=task_id,
                task_type=system_key,
                trigger_source=trigger_source,
                config_revision=getattr(task, 'revision', 1),
                options=payload_options,
                requested_by=requested_by,
                idempotency_key=idempotency_key,
                principal=principal,
                request_hash=request_hash,
            )
            if not ok:
                return False, code, run
            if code == 'IDEMPOTENT_REPLAY':
                # 同一幂等键的重复请求：返回原 run，绝不重复投递
                return True, code, run

            task.update_status(TaskStatus.QUEUED)
            if system_key == 'sync':
                self._cancel_recovery(task_id)
            queue_run_id = run['run_id'] if run else run_id
            self.task_queue.put((system_key, task_id, queue_run_id, payload_options))

        self._log(
            f"⏱ 任务已加入队列: {task.name} [{system_key}] "
            f"({trigger_source}, run={queue_run_id[:12]})"
        )
        return True, code, run

    def enqueue_task(self, task_id: str, system_key: str = 'sync',
                     trigger_source: str = 'manual',
                     options: Optional[dict] = None) -> tuple[bool, str]:
        """兼容旧接口：返回 (是否入队成功, 失败原因)。"""
        ok, reason, _run = self.enqueue_run(
            task_id, system_key, trigger_source, options
        )
        return ok, reason

    def cancel_run(self, run_id: str, reason: str = ''):
        """取消一次运行；排队/等待恢复可直接取消。"""
        ok, message, run = self.db.cancel_run(run_id, reason)
        if ok and run:
            task_type = run.get('task_type', 'sync')
            task_id = run.get('task_id')
            task = self.tasks.get(task_id) if task_type == 'sync' else self.strm_tasks.get(task_id)
            if task is not None:
                self._cancel_recovery(task_id)
                if task.status in (TaskStatus.QUEUED, TaskStatus.WAITING_RECOVERY):
                    task.update_status(TaskStatus.IDLE)
                    task.next_retry_at = None
                    self.save_tasks()
        return ok, message, run

    def get_queue_snapshot(self) -> List[dict]:
        """返回当前队列快照（含暂存在内存的待派发项），不消费。"""
        with self.task_queue.mutex:
            items = list(self.task_queue.queue)
        with self._pending_lock:
            items.extend(
                (item["system_key"], item["task_id"], item["run_id"], item["options"])
                for item in self._pending_items
            )

        snapshot: List[dict] = []
        for item in items:
            system_key = 'sync'
            task_id = item
            run_id = None
            if isinstance(item, tuple):
                if len(item) == 4:
                    system_key, task_id, run_id, _options = item
                elif len(item) == 3:
                    system_key, task_id, _options = item
                elif len(item) == 2:
                    system_key, task_id = item
                else:
                    continue
            if not task_id:
                continue
            task = self.tasks.get(task_id) if system_key == 'sync' else self.strm_tasks.get(task_id)
            snapshot.append({
                "system_key": system_key,
                "task_id": task_id,
                "run_id": run_id,
                "task": task,
            })
        return snapshot

    def _task_consumer(self):
        """后台任务线程：收集队列项，按存储隔离规则非阻塞派发。"""
        self._log("📌 任务线程已启动")

        while self.is_running:
            try:
                self._collect_pending_items()
                dispatched = self._dispatch_pending_items()
                if not dispatched:
                    time.sleep(0.05)
            except Exception as e:
                self._log(f"任务线程异常: {str(e)}")
                import traceback
                self._log(f"错误详情: {traceback.format_exc()}")
                time.sleep(0.2)

        self._log("📌 任务线程已停止")

    def _collect_pending_items(self):
        """把 task_queue 中的项转存到 _pending_items（不阻塞）。"""
        while True:
            try:
                item = self.task_queue.get_nowait()
            except queue.Empty:
                break
            parsed = self._parse_queue_item(item)
            if parsed is None:
                try:
                    self.task_queue.task_done()
                except ValueError:
                    pass
                continue
            with self._pending_lock:
                self._pending_items.append(parsed)

    def _parse_queue_item(self, item):
        """解析队列项，任务不存在或系统未知时返回 None。"""
        system_key = 'sync'
        options: dict = {}
        run_id: Optional[str] = None
        if isinstance(item, tuple):
            if len(item) == 4:
                system_key, task_id, run_id, options = item
            elif len(item) == 3:
                system_key, task_id, options = item
            elif len(item) == 2:
                system_key, task_id = item
            else:
                self._log(f"⚠ 无法识别的队列项: {item!r}")
                return None
        else:
            task_id = item

        if system_key == 'sync':
            task = self.tasks.get(task_id)
        elif system_key == 'strm':
            task = self.strm_tasks.get(task_id)
        else:
            task = None
        if task is None:
            self._log(f"⚠ 任务不存在，跳过: {system_key}/{task_id}")
            return None

        return {
            "system_key": system_key,
            "task_id": task_id,
            "run_id": run_id,
            "options": dict(options or {}),
            "task": task,
            "pool_key": f"{system_key}:{task_id}",
        }

    def _dispatch_metadata(self, item) -> tuple:
        """计算派发所需的存储键、写入路径、读取路径与是否远端。"""
        task = item["task"]
        if item["system_key"] == 'sync':
            is_remote = getattr(task, "target_type", "LOCAL") in ("WEBDAV", "OPENLIST")
            storage_id = self._storage_key_for(task)
            write_paths = [getattr(task, "target_path", "")]
            if getattr(task, "delete_source", False):
                write_paths.append(getattr(task, "source_path", ""))
            read_paths = [] if is_remote else [getattr(task, "source_path", "")]
            return storage_id, write_paths, read_paths, is_remote

        storage_id = f"strm:{getattr(task, 'id', item['task_id'])}"
        write_paths = [getattr(task, "target_dir", "")]
        return storage_id, write_paths, [], False

    def _remove_pending_item(self, item):
        with self._pending_lock:
            for index, existing in enumerate(self._pending_items):
                if existing is item:
                    self._pending_items.pop(index)
                    break

    def _fail_isolated_item(self, item, storage_id: str):
        """已隔离存储的排队项立即失败，避免无限等待。"""
        self._remove_pending_item(item)
        task = item["task"]
        task.update_status(TaskStatus.ERROR)
        task.last_error = f"[STORAGE_ISOLATED] 存储已隔离: {storage_id}"[:300]
        task.next_retry_at = None
        self._fail_run(item["run_id"], "STORAGE_ISOLATED", "dispatch", "存储已隔离")
        if item["system_key"] == 'sync':
            self.save_tasks()
        else:
            self.save_strm_tasks()
        self._log(f"⛔ 存储已隔离，取消排队任务: {task.name} ({storage_id})")
        try:
            self.task_queue.task_done()
        except ValueError:
            pass

    def _dispatch_pending_items(self) -> int:
        """尝试把暂存项派发到 worker 线程池，返回本轮派发数。"""
        executor = self._worker_executor
        if executor is None:
            return 0

        # 已隔离存储：立即失败，不占用槽位
        with self._pending_lock:
            pending = list(self._pending_items)
        for item in pending:
            storage_id = self._dispatch_metadata(item)[0]
            if self.execution_pool.is_storage_isolated(storage_id):
                self._fail_isolated_item(item, storage_id)

        attempted = set()
        dispatched = 0
        while self.is_running:
            with self._pending_lock:
                remaining = [
                    item for item in self._pending_items
                    if item["pool_key"] not in attempted
                ]
            if not remaining:
                break

            index = self.execution_pool.pick_next_index([
                {
                    "task_id": item["task_id"],
                    "storage_id": self._dispatch_metadata(item)[0],
                }
                for item in remaining
            ])
            if index is None:
                break
            item = remaining[index]
            attempted.add(item["pool_key"])

            storage_id, write_paths, read_paths, is_remote = self._dispatch_metadata(item)
            ok, reason = self.execution_pool.try_acquire(
                item["pool_key"], storage_id, write_paths,
                is_remote=is_remote, read_paths=read_paths,
            )
            if not ok:
                if reason == "STORAGE_ISOLATED":
                    self._fail_isolated_item(item, storage_id)
                elif reason == "POOL_BUSY":
                    break
                # STORAGE_BUSY / PATH_CONFLICT / ALREADY_ACTIVE：跳过该项，继续尝试其他存储
                continue

            self._remove_pending_item(item)
            executor.submit(self._run_dispatched_item, item)
            dispatched += 1

        return dispatched

    def _run_dispatched_item(self, item):
        """线程池入口：执行任务并保证释放槽位与 task_done 精确一次。"""
        task = item["task"]
        try:
            if item["system_key"] == 'sync':
                self._execute_sync_task(
                    task, options=item["options"], run_id=item["run_id"]
                )
            else:
                self._execute_strm_task(
                    task, options=item["options"], run_id=item["run_id"]
                )
        except Exception as e:
            self._log(f"⚠ 派发任务执行异常: {task.name} - {e}")
        finally:
            self.execution_pool.release(item["pool_key"])
            try:
                self.task_queue.task_done()
            except ValueError:
                pass

    def _on_file_synced_fast(self, task: SyncTask, source_file: Path, result: str,
                             target_file: Optional[Path] = None,
                             run_id: Optional[str] = None):
        """worker 已批量写入缓存/历史，这里只负责登记可复核清理。"""
        if result == "Success":
            self._schedule_file_deletion(task, source_file, target_file, run_id)

    def _prepare_run(self, task, run_id: Optional[str]):
        """执行前校验运行记录，返回 (是否继续执行, 有效 run_id)。"""
        if not run_id:
            return True, None

        run_meta = self.db.get_run(run_id)
        if run_meta is None:
            self._log(f"⚠ 运行记录不存在，按旧流程执行: {task.name} (run={run_id[:12]})")
            return True, None

        state = run_meta.get('state')
        if state == RunState.CANCELLED.value:
            task.update_status(TaskStatus.IDLE)
            self._log(f"⏹ 运行已取消，跳过执行: {task.name} (run={run_id[:12]})")
            return False, None
        if state in TERMINAL_RUN_STATES:
            task.update_status(TaskStatus.IDLE)
            self._log(
                f"⏹ 运行已结束，跳过重复执行: {task.name} (run={run_id[:12]}, {state})"
            )
            return False, None

        if run_meta.get('trigger_source') == 'bot':
            rejected = self._bot_run_precheck(task, run_meta)
            if rejected:
                code, message = rejected
                self.db.update_run_state(
                    run_id, RunState.CANCELLED,
                    finished_at=datetime.now().isoformat(),
                    error_code=code,
                    error_message=message,
                    retryable=0,
                )
                task.update_status(TaskStatus.IDLE)
                self.db.add_bot_audit(
                    action='start_run_precheck',
                    principal_id=run_meta.get('requested_by'),
                    task_id=getattr(task, 'id', None),
                    run_id=run_id,
                    idempotency_key=(run_meta.get('options') or {}).get('_idempotency_key'),
                    status_code=403,
                    result_code=code,
                    detail=message,
                )
                self._log(
                    f"⏹ Bot 运行复核未通过，取消本次运行: {task.name} - {code}: {message}"
                )
                return False, None

        changed = self._security_snapshot_changed(
            task, (run_meta.get('options') or {}).get('_snapshot')
        )
        if changed:
            self.db.update_run_state(
                run_id, RunState.CANCELLED,
                finished_at=datetime.now().isoformat(),
                error_code='CONFIG_CHANGED',
                error_message=changed,
                retryable=0,
            )
            task.update_status(TaskStatus.IDLE)
            if run_meta.get('trigger_source') == 'bot':
                self.db.add_bot_audit(
                    action='start_run_precheck',
                    principal_id=run_meta.get('requested_by'),
                    task_id=getattr(task, 'id', None),
                    run_id=run_id,
                    idempotency_key=(run_meta.get('options') or {}).get('_idempotency_key'),
                    status_code=403,
                    result_code='CONFIG_CHANGED',
                    detail=changed,
                )
            self._log(
                f"⏹ 配置在排队期间发生安全相关变化，取消本次运行: {task.name} - {changed}"
            )
            return False, None

        self.db.update_run_state(
            run_id, RunState.CHECKING,
            started_at=datetime.now().isoformat(),
            last_progress_at=datetime.now().isoformat(),
        )
        self._active_runs[task.id] = run_id
        return True, run_id

    def _bot_run_precheck(self, task, run_meta: dict) -> Optional[tuple[str, str]]:
        """消费前二次复核 Bot 发起的运行；返回 (错误码, 说明) 表示应拒绝。"""
        if not getattr(task, 'enabled', True):
            return 'TASK_DISABLED', '任务在排队期间被禁用'
        if (run_meta.get('task_type') or 'sync') != 'sync':
            return 'HIGH_RISK_TASK', 'Bot 仅可启动普通同步复制任务'
        if getattr(task, 'delete_source', False):
            return 'HIGH_RISK_TASK', '任务开启了删除源文件，拒绝 Bot 启动'
        if getattr(task, 'overwrite_existing', False):
            return 'HIGH_RISK_TASK', '任务开启了强制覆盖，拒绝 Bot 启动'
        if str(getattr(task, 'copy_mode', 'COPY') or 'COPY').upper() != 'COPY':
            return 'HIGH_RISK_TASK', '仅支持普通复制（COPY）模式'

        bot_auth = getattr(self, 'bot_auth', None)
        if bot_auth is None:
            return 'BOT_DISABLED', 'Bot 凭据管理器不可用'
        allowed, code, message = bot_auth.verify_principal_for_run(
            run_meta.get('requested_by'), getattr(task, 'id', '')
        )
        if not allowed:
            return code, message

        expected_revision = run_meta.get('config_revision')
        try:
            if expected_revision is not None and int(expected_revision) != int(getattr(task, 'revision', 1)):
                return 'CONFIG_CHANGED', '任务配置在排队期间被修改'
        except (TypeError, ValueError):
            return 'CONFIG_CHANGED', '任务配置版本无法校验'
        return None

    def _fail_run(self, run_id: Optional[str], error_code: str, operation: str,
                  message: str = ""):
        """把运行记录收敛为失败终态。"""
        if not run_id:
            return
        self.db.update_run_state(
            run_id, RunState.FAILED,
            finished_at=datetime.now().isoformat(),
            error_code=error_code,
            error_operation=operation,
            error_message=(message or "")[:300],
            retryable=0,
        )

    def _run_sync_in_subprocess_for_task(self, task, run_overwrite, options,
                                         system_config, run_id):
        """在子进程中执行本地同步；心跳超时由 _execute_sync_task 捕获并隔离存储。"""
        if not self.execution_pool.can_spawn_process():
            raise RuntimeError("残留同步子进程过多，已暂停新建子进程")

        payload = {
            "source_dir": task.source_path,
            "target_dir": task.target_path,
            "overwrite_existing": bool(run_overwrite),
            "rule_not_exists": bool(getattr(task, "rule_not_exists", False)),
            "rule_size_diff": bool(getattr(task, "rule_size_diff", False)),
            "rule_mtime_newer": bool(getattr(task, "rule_mtime_newer", False)),
            "thread_count": int(getattr(task, "thread_count", 1) or 1),
            "size_min_bytes": getattr(task, "size_min_bytes", None),
            "size_max_bytes": getattr(task, "size_max_bytes", None),
            "suffix_mode": getattr(task, "suffix_mode", "NONE"),
            "suffix_list": getattr(task, "suffix_list", None),
            "retry_count": int(system_config.get("sync_retry_count", 3) or 0),
            "copy_mode": getattr(task, "copy_mode", "COPY"),
        }
        for key in ("stability_check_delay", "debug_hang_seconds"):
            if options.get(key) is not None:
                payload[key] = options[key]

        timeout = float(system_config.get("worker_heartbeat_timeout", 60.0) or 60.0)
        storage_id = self._storage_key_for(task)
        writer = BufferedDbWriter(self.db, flush_count=100)

        def on_file_result(source, target, result):
            path = Path(source)
            target_path = Path(target) if target else None
            record_file_result(self.db, task.id, path, result, writer=writer)
            if result == "Success":
                self._schedule_file_deletion(task, path, target_path, run_id)

        try:
            return run_sync_in_subprocess(
                payload,
                on_progress=lambda stats: self._update_progress(task.id, stats),
                on_log=self._log,
                on_file_result=on_file_result,
                heartbeat_timeout=timeout,
                storage_id=storage_id,
            )
        finally:
            writer.flush()
            if writer.write_failed:
                self._log(f"⚠ 子进程结果批量写库失败: {writer.last_error}")

    def _execute_sync_task(self, task: SyncTask, options: Optional[dict] = None,
                           run_id: Optional[str] = None):
        """执行同步任务（v0.7.0：带运行记录状态机）。"""
        task_id = task.id
        options = options or {}
        run_overwrite = self._truthy_option(
            options.get("overwrite_existing"), task.overwrite_existing
        )

        self._set_task_context(task_id, run_id)

        probe = None
        try:
            proceed, run_id = self._prepare_run(task, run_id)
            if not proceed:
                return

            # 存储预检：不创建目录、不触碰删除队列、不开始同步
            probe = self.storage_health.probe_task(task)
            if not probe.healthy:
                if probe.recoverable:
                    self._enter_waiting_recovery(
                        task, probe.failed_storage_id, probe.code, probe.message(),
                        run_id=run_id,
                    )
                    self._log(f"⏸ 存储暂不可用，等待自动恢复: {task.name} - {probe.message()}")
                    return
                task.update_status(TaskStatus.ERROR)
                task.last_error = f"[{probe.code.value}] {probe.message()}"[:300]
                task.next_retry_at = None
                self._fail_run(run_id, probe.code.value, 'storage_probe', probe.message())
                self._log(f"✗ 存储不可用且无法自动恢复，任务终止: {task.name} - {probe.message()}")
                return

            for key in probe.storage_keys():
                self.storage_health.record_success(key)
            task.last_error = None
            task.next_retry_at = None

            task.update_status(TaskStatus.RUNNING)
            if run_id:
                self.db.update_run_state(
                    run_id, RunState.RUNNING,
                    last_progress_at=datetime.now().isoformat(),
                )
            self._log(f"▶ 开始执行任务: {task.name}")

            # 先校验路径：校验不通过时绝不触碰删除队列（哪怕只是告警）
            if not self._validate_task_paths(task):
                task.update_status(TaskStatus.ERROR)
                self._fail_run(run_id, 'PATH_CHECK_FAILED', 'path_check', '路径检查失败')
                self._log(f"✗ 路径检查失败，任务终止: {task.name}")
                return

            # 同步前只做只读统计，绝不在本轮复制完成前删除文件
            try:
                self._process_delete_queue_for_task(task, allow_cleanup=False)
            except Exception as e:
                self._log(f"⚠ 处理删除队列失败: {task.name} - {e}")

            from api.settings import create_webdav_client, load_webdav_config
            system_config = self._load_system_config()
            retry_count = system_config.get('sync_retry_count', 3)

            if getattr(task, "target_type", "LOCAL") == "WEBDAV":
                webdav_config = load_webdav_config()
                syncer = WebDavSyncer(
                    source_dir=task.source_path,
                    target_dir=task.target_path,
                    client=create_webdav_client(webdav_config),
                    db=self.db,
                    task_id=task_id,
                )
                # WebDavSyncer 不支持 is_slow_storage / copy_mode 参数
                stats = syncer.sync_directory(
                    overwrite_existing=run_overwrite,
                    rule_not_exists=task.rule_not_exists,
                    rule_size_diff=task.rule_size_diff,
                    rule_mtime_newer=task.rule_mtime_newer,
                    thread_count=1,
                    log_callback=self._log,
                    progress_callback=lambda s: self._update_progress(task_id, s),
                    size_min_bytes=task.size_min_bytes,
                    size_max_bytes=task.size_max_bytes,
                    suffix_mode=task.suffix_mode,
                    suffix_list=task.suffix_list,
                    file_result_callback=lambda src, dst, result: self._on_file_synced_fast(
                        task, src, result, dst, run_id
                    ),
                    retry_count=retry_count
                )
            elif getattr(task, "target_type", "LOCAL") == "OPENLIST":
                from api.settings import create_openlist_client, load_openlist_config
                openlist_config = load_openlist_config()
                syncer = OpenListSyncer(
                    source_dir=task.source_path,
                    target_dir=task.target_path,
                    client=create_openlist_client(openlist_config),
                    db=self.db,
                    task_id=task_id,
                )
                stats = syncer.sync_directory(
                    overwrite_existing=run_overwrite,
                    rule_not_exists=task.rule_not_exists,
                    rule_size_diff=task.rule_size_diff,
                    rule_mtime_newer=task.rule_mtime_newer,
                    thread_count=1,
                    log_callback=self._log,
                    progress_callback=lambda s: self._update_progress(task_id, s),
                    size_min_bytes=task.size_min_bytes,
                    size_max_bytes=task.size_max_bytes,
                    suffix_mode=task.suffix_mode,
                    suffix_list=task.suffix_list,
                    file_result_callback=lambda src, dst, result: self._on_file_synced_fast(
                        task, src, result, dst, run_id
                    ),
                    retry_count=retry_count
                )
            else:
                isolate_worker = bool(
                    options.get(
                        "isolate_worker_process",
                        system_config.get("isolate_worker_process", False),
                    )
                )
                if isolate_worker:
                    stats = self._run_sync_in_subprocess_for_task(
                        task, run_overwrite, options, system_config, run_id
                    )
                else:
                    syncer = FileSyncer(
                        source_dir=task.source_path,
                        target_dir=task.target_path,
                        task_id=task_id,
                        db=self.db
                    )
                    stats = syncer.sync_directory(
                        overwrite_existing=run_overwrite,
                        rule_not_exists=task.rule_not_exists,
                        rule_size_diff=task.rule_size_diff,
                        rule_mtime_newer=task.rule_mtime_newer,
                        thread_count=task.thread_count,
                        log_callback=self._log,
                        progress_callback=lambda s: self._update_progress(task_id, s),
                        is_slow_storage=task.is_slow_storage,
                        size_min_bytes=task.size_min_bytes,
                        size_max_bytes=task.size_max_bytes,
                        suffix_mode=task.suffix_mode,
                        suffix_list=task.suffix_list,
                        file_result_callback=lambda src, dst, result: self._on_file_synced_fast(
                            task, src, result, dst, run_id
                        ),
                        retry_count=retry_count,
                        copy_mode=getattr(task, "copy_mode", "COPY")
                    )

            # 同步完成后：只有本轮证据完整（写库成功、扫描完整、无不确定提交）才允许清理
            allow_cleanup = not (
                stats.get('db_write_failed')
                or stats.get('scan_incomplete')
                or stats.get('needs_reconcile')
            )
            try:
                self._process_delete_queue_for_task(task, allow_cleanup=allow_cleanup)
            except Exception as e:
                self._log(f"⚠ 同步完成后处理删除队列失败: {task.name} - {e}")

            task.update_status(TaskStatus.IDLE)
            task.update_last_run_time()

            total_skipped = (
                stats.get('skipped_ignored', 0)
                + stats.get('skipped_active', 0)
                + stats.get('skipped_unchanged', 0)
                + stats.get('skipped_filtered', 0)
                + stats.get('skipped', 0)
            )
            self.task_stats[task_id] = {
                "total": stats.get('total', 0),
                "success": stats.get('success', 0),
                "skipped": total_skipped,
                "failed": stats.get('failed', 0),
                "skipped_filtered": stats.get('skipped_filtered', 0)
            }

            self._log(
                f"✓ 任务执行完成: {task.name} "
                f"(总文件数: {stats.get('total', 0)} "
                f"成功: {stats.get('success', 0)} "
                f"跳过: {total_skipped} "
                f"失败: {stats.get('failed', 0)})"
            )

            self._finish_run(run_id, stats, total_skipped)

        except WorkerStuckError as e:
            storage_key = e.storage_id or self._storage_key_for(task, probe)
            self.execution_pool.isolate_storage(storage_key, reason=str(e))
            self.execution_pool.record_stuck_process(storage_key, e.pid, reason=str(e))
            task.update_status(TaskStatus.ERROR)
            task.last_error = f"[WORKER_STUCK] {e}"[:300]
            task.next_retry_at = None
            if run_id:
                self.db.update_run_state(
                    run_id, RunState.NEEDS_RECONCILE,
                    finished_at=datetime.now().isoformat(),
                    error_code='WORKER_STUCK',
                    error_operation='subprocess',
                    error_message=str(e)[:300],
                    retryable=0,
                )
            self._log(f"⛔ 同步子进程心跳超时，已隔离存储: {task.name} - {e}")

        except (OSError, TimeoutError) as e:
            code, recoverable = classify_os_error(e)
            if recoverable:
                self._enter_waiting_recovery(
                    task, self._storage_key_for(task, probe), code, str(e),
                    run_id=run_id,
                )
                self._log(
                    f"⏸ 任务执行中遇到可恢复存储故障，转入等待恢复: "
                    f"{task.name} - [{code.value}] {e}"
                )
            else:
                task.update_status(TaskStatus.ERROR)
                task.last_error = f"[{code.value}] {str(e)}"[:300]
                task.next_retry_at = None
                self._fail_run(run_id, code.value, 'execute', str(e))
                self._log(f"✗ 任务执行失败: {task.name} - {str(e)}")
                import traceback
                self._log(f"错误详情: {traceback.format_exc()}")

        except Exception as e:
            task.update_status(TaskStatus.ERROR)
            task.last_error = str(e)[:300]
            task.next_retry_at = None
            self._fail_run(run_id, 'UNEXPECTED_ERROR', 'execute', str(e))
            self._log(f"✗ 任务执行失败: {task.name} - {str(e)}")
            import traceback
            self._log(f"错误详情: {traceback.format_exc()}")

        finally:
            self.task_progress.pop(task_id, None)
            self._active_runs.pop(task_id, None)
            self._run_progress_ts.pop(task_id, None)
            self._set_task_context(None)
            self.save_tasks()

    def _execute_strm_task(self, task: StrmTask, options: Optional[dict] = None,
                           run_id: Optional[str] = None):
        """执行 STRM 任务（v0.7.0：带运行记录状态机）。"""
        task_id = task.id
        options = options or {}
        self._set_task_context(task_id, run_id)

        try:
            proceed, run_id = self._prepare_run(task, run_id)
            if not proceed:
                return

            task.update_status(TaskStatus.RUNNING)
            if run_id:
                self.db.update_run_state(
                    run_id, RunState.RUNNING,
                    last_progress_at=datetime.now().isoformat(),
                )
            self._log(f"▶ 开始执行 STRM 任务: {task.name}")

            from core.strm_generator import StrmGenerator

            # 全量覆盖固化在本次运行选项中，不修改共享任务对象
            run_task = task
            if self._truthy_option(options.get("overwrite"), False) and not task.overwrite:
                run_task = copy.copy(task)
                run_task.overwrite = True

            generator = StrmGenerator(
                task=run_task,
                log_callback=self._log,
                db=self.db
            )

            stats = generator.run(
                progress_callback=lambda s: self._update_progress(task_id, s)
            )

            task.update_status(TaskStatus.IDLE)
            task.update_last_run_time()
            self.task_stats[task_id] = stats

            self._log(
                f"✓ STRM 任务完成: {task.name} "
                f"(总计: {stats['total']} "
                f"成功: {stats['success']} "
                f"跳过: {stats['skipped']} "
                f"失败: {stats['failed']})"
            )

            self._finish_run(run_id, stats, int(stats.get('skipped', 0) or 0))

        except Exception as e:
            task.update_status(TaskStatus.ERROR)
            self._log(f"✗ STRM 任务失败: {task.name} - {str(e)}")
            import traceback
            self._log(f"错误详情: {traceback.format_exc()}")
            self._fail_run(run_id, 'UNEXPECTED_ERROR', 'strm_generate', str(e))

        finally:
            self.task_progress.pop(task_id, None)
            self._active_runs.pop(task_id, None)
            self._run_progress_ts.pop(task_id, None)
            self._set_task_context(None)
            self.save_strm_tasks()

    def _recover_queued_runs(self, run_ids: List[str]):
        """重启后重新投递仍处于排队状态的运行。"""
        for run_id in run_ids or []:
            try:
                run = self.db.get_run(run_id)
                if run is None:
                    continue
                system_key = run.get('task_type', 'sync')
                task_id = run.get('task_id')
                task = (
                    self.tasks.get(task_id) if system_key == 'sync'
                    else self.strm_tasks.get(task_id)
                )
                if task is None or not getattr(task, 'enabled', True):
                    self.db.cancel_run(run_id, '重启后任务不存在或已禁用')
                    self._log(f"⏹ 重启后取消无效的排队运行: {run_id}")
                    continue
                if task.status in (TaskStatus.QUEUED, TaskStatus.RUNNING,
                                   TaskStatus.WAITING_RECOVERY):
                    continue
                payload_options = dict(run.get('options') or {})
                with self._state_lock:
                    task.update_status(TaskStatus.QUEUED)
                    self.task_queue.put((system_key, task_id, run_id, payload_options))
                self._log(f"↻ 重启后恢复排队运行: {task.name} (run={run_id[:12]})")
            except Exception as e:
                self._log(f"⚠ 恢复排队运行失败: {run_id} - {e}")

    def start(self):
        """启动调度器和任务线程（支持多任务系统）"""
        if self.is_running:
            self._log("⚠ 调度器已在运行")
            return
        
        self.is_running = True

        # 执行池：按配置的并发存储数创建 worker 线程池
        system_config = self._load_system_config()
        self.execution_pool.set_max_workers(
            system_config.get('max_concurrent_storages', 2)
        )
        if self._worker_executor is None:
            self._worker_executor = ThreadPoolExecutor(
                max_workers=self.execution_pool.max_workers,
                thread_name_prefix="SyncWorker",
            )

        # 启动核对：收敛上次进程遗留的活动运行，并重新投递仍排队的运行
        reconcile = self.db.reconcile_on_startup()
        if reconcile.get('interrupted') or reconcile.get('needs_reconcile'):
            self._log(
                f"🔎 启动核对: 中断 {reconcile.get('interrupted', 0)} 条, "
                f"待核对 {reconcile.get('needs_reconcile', 0)} 条"
            )
        if reconcile.get('error'):
            self._log(f"⚠ 启动核对失败: {reconcile['error']}")
        self._recover_queued_runs(reconcile.get('queued_runs') or [])

        if self._recovery_executor is None:
            self._recovery_executor = ThreadPoolExecutor(
                max_workers=2, thread_name_prefix="RecoveryProbe"
            )

        # 为所有启用的同步任务添加调度
        for task in self.tasks.values():
            if task.enabled:
                self._schedule_task(task, system_key='sync')

        # 重启后为等待恢复的任务重新安排探测（不依赖定时器间隔）
        for task in self.tasks.values():
            if not task.enabled or task.status != TaskStatus.WAITING_RECOVERY:
                continue
            retry_at = None
            if task.next_retry_at:
                try:
                    parsed = datetime.fromisoformat(task.next_retry_at)
                    retry_at = parsed if parsed > datetime.now() else datetime.now() + timedelta(seconds=2)
                except (TypeError, ValueError):
                    retry_at = None
            if retry_at is None:
                retry_at = datetime.now() + timedelta(seconds=2)
            task.next_retry_at = retry_at.isoformat()
            try:
                self.scheduler.add_job(
                    func=self._schedule_recovery_probe,
                    trigger=DateTrigger(run_date=retry_at),
                    id=self._recovery_job_id(task.id),
                    args=[task.id, self._storage_key_for(task)],
                    replace_existing=True,
                    misfire_grace_time=300,
                    max_instances=1,
                )
            except Exception as e:
                self._log(f"⚠ 重启后注册恢复探测失败: {task.name} - {e}")
        
        # 为所有启用的 STRM 任务添加调度
        for task in self.strm_tasks.values():
            if task.enabled:
                self._schedule_task(task, system_key='strm')
        
        # 启动 APScheduler
        self.scheduler.start()
        
        # 启动任务线程
        self.consumer_thread = threading.Thread(
            target=self._task_consumer,
            daemon=True,
            name="TaskConsumer"
        )
        self.consumer_thread.start()
        
        total_tasks = len(self.tasks) + len(self.strm_tasks)
        self._log(f"✓ 调度器已启动 (同步任务: {len(self.tasks)}, STRM 任务: {len(self.strm_tasks)}, 总计: {total_tasks})")
    
    def stop(self):
        """停止调度器和任务线程"""
        if not self.is_running:
            self._log("⚠ 调度器未运行")
            return
        
        self._log("正在停止调度器...")
        
        # 停止标志
        self.is_running = False
        
        # 停止 APScheduler
        self.scheduler.shutdown(wait=False)
        
        # 等待任务线程结束
        if self.consumer_thread and self.consumer_thread.is_alive():
            self.consumer_thread.join(timeout=5)
        
        # 关闭恢复探测线程池（不等待阻塞中的网络探测）
        executor = self._recovery_executor
        self._recovery_executor = None
        if executor is not None:
            try:
                executor.shutdown(wait=False, cancel_futures=True)
            except TypeError:
                executor.shutdown(wait=False)
            except Exception:
                pass
        with self._state_lock:
            self._recovery_inflight.clear()

        # 关闭同步 worker 线程池（不等待阻塞中的挂载 IO）
        executor = self._worker_executor
        self._worker_executor = None
        if executor is not None:
            try:
                executor.shutdown(wait=False, cancel_futures=True)
            except TypeError:
                executor.shutdown(wait=False)
            except Exception:
                pass

        # 未派发的暂存项必须精确 task_done，避免队列计数悬挂
        with self._pending_lock:
            pending = list(self._pending_items)
            self._pending_items.clear()
        for _ in pending:
            try:
                self.task_queue.task_done()
            except ValueError:
                pass

        # 保存任务状态
        self.save_tasks()
        self.save_strm_tasks()
        
        self._log("✓ 调度器已停止")
    
    def _migrate_v0_to_v1(self, data: dict) -> dict:
        """将无 schema_version 的旧配置迁移到 v1 结构
        - 确保 tasks 为列表
        - 确保 delete_queue 为列表
        """
        if not isinstance(data.get("tasks"), list):
            data["tasks"] = []
        if not isinstance(data.get("delete_queue"), list):
            data["delete_queue"] = []
        return data

    def _migrate_config(self, data: dict) -> dict:
        """根据 schema_version 对配置数据进行迁移"""
        old_version = data.get("schema_version", 0)
        try:
            version = int(old_version or 0)
        except (TypeError, ValueError):
            version = 0

        # 目前仅有 v0 -> v1 的迁移
        if version < 1:
            data = self._migrate_v0_to_v1(data)
            version = 1
            try:
                self._log(f"ℹ️ 检测到旧版配置，已从 schema_version {old_version} 迁移到 {version}")
            except Exception:
                pass

        # 将版本号提升到当前版本
        data["schema_version"] = CONFIG_SCHEMA_VERSION
        return data

    def load_tasks(self):
        """从配置文件加载同步任务"""
        try:
            if not self.config_path.exists():
                self._log(f"ℹ️ 配置文件不存在，使用空任务列表")
                return
            
            data, load_error = safe_load_json(self.config_path, default={})
            if load_error:
                # 损坏文件已在 safe_load_json 中备份；这里禁止后续写回，等待人工处理
                self._config_corrupted = True
                self._log(f"⚠ {load_error}")
                self._log("🛡 已暂停写回同步任务配置，避免覆盖损坏文件；请修复或删除该文件后重启")
                return
            self._config_corrupted = False
            if isinstance(data, list):
                data = {"tasks": data}
            elif not isinstance(data, dict):
                self._log("⚠ 同步任务配置结构异常，已按空配置处理")
                data = {}

            # 根据 schema_version 对配置进行迁移，兼容旧版本
            data = self._migrate_config(data)

            # 迁移删除队列从 JSON 到 SQLite（一次性迁移）
            json_delete_queue = data.get("delete_queue", [])
            migrated_json_dq = False
            if self.db.get_config("delete_queue_migrated") != "true":
                if json_delete_queue:
                    try:
                        migrated_count = self.db.migrate_from_json(json_delete_queue)
                        self._log(f"✓ 已迁移 {migrated_count} 条删除记录到数据库")
                        self.db.set_config("delete_queue_migrated", "true")
                        self.db.set_config("migration_time", datetime.now().isoformat())
                        migrated_json_dq = True
                    except Exception as e:
                        self._log(f"⚠ 迁移删除队列失败: {e}")
                else:
                    # 没有旧数据需要迁移，直接标记为已迁移
                    self.db.set_config("delete_queue_migrated", "true")
            elif json_delete_queue:
                # 兼容跨版本升级后 JSON 中仍残留旧 delete_queue 的情况
                try:
                    migrated_count = self.db.migrate_from_json(json_delete_queue)
                    if migrated_count:
                        self._log(f"✓ 已补充迁移 {migrated_count} 条旧 JSON 删除记录到数据库")
                    migrated_json_dq = True
                except Exception as e:
                    self._log(f"⚠ 迁移残留删除队列失败: {e}")

            # 加载待删除文件队列（已废弃，保留用于向后兼容）
            with self._delete_queue_lock:
                self.delete_queue = []  # 不再从 JSON 加载，改用数据库

            self.tasks.clear()
            loaded_count = 0
            failed_count = 0
            
            for task_data in data.get("tasks", []):
                try:
                    task = SyncTask.from_dict(task_data)
                    # 等待恢复状态需要跨重启保留，其余状态重置为 IDLE
                    if task.status != TaskStatus.WAITING_RECOVERY:
                        task.update_status(TaskStatus.IDLE)
                    self.tasks[task.id] = task
                    loaded_count += 1
                    
                except Exception as e:
                    task_name = task_data.get('name', '未知任务')
                    self._log(f"✗ 加载任务失败: {task_name} - {str(e)}")
                    failed_count += 1
            
            # 提示加载结果
            if failed_count > 0:
                self._log(f"⚠️ 有 {failed_count} 个任务加载失败")

            if migrated_json_dq and not self._config_corrupted:
                self.save_tasks()
            
            self._log(f"✓ 已加载 {loaded_count} 个同步任务")
            
        except Exception as e:
            self._log(f"✗ 加载同步任务配置失败: {str(e)}")
            import traceback
            self._log(f"错误详情: {traceback.format_exc()}")
    
    def load_strm_tasks(self):
        """从配置文件加载 STRM 任务"""
        try:
            if not self.strm_config_path.exists():
                self._log(f"ℹ️ STRM 配置文件不存在，使用空任务列表")
                return
            
            data, load_error = safe_load_json(self.strm_config_path, default={})
            if load_error:
                self._strm_config_corrupted = True
                self._log(f"⚠ {load_error}")
                self._log("🛡 已暂停写回 STRM 任务配置，避免覆盖损坏文件；请修复或删除该文件后重启")
                return
            self._strm_config_corrupted = False
            if isinstance(data, list):
                data = {"tasks": data}
            elif not isinstance(data, dict):
                self._log("⚠ STRM 任务配置结构异常，已按空配置处理")
                data = {}

            # 根据 schema_version 对配置进行迁移
            data = self._migrate_config(data)
            
            self.strm_tasks.clear()
            loaded_count = 0
            failed_count = 0
            
            for task_data in data.get("tasks", []):
                try:
                    task = StrmTask.from_dict(task_data)
                    # 重置状态为 IDLE
                    task.update_status(TaskStatus.IDLE)
                    self.strm_tasks[task.id] = task
                    loaded_count += 1
                    
                except Exception as e:
                    task_name = task_data.get('name', '未知 STRM 任务')
                    self._log(f"✗ 加载 STRM 任务失败: {task_name} - {str(e)}")
                    failed_count += 1
            
            if failed_count > 0:
                self._log(f"⚠️ 有 {failed_count} 个 STRM 任务加载失败")
            
            self._log(f"✓ 已加载 {loaded_count} 个 STRM 任务")
            
        except Exception as e:
            self._log(f"✗ 加载 STRM 任务配置失败: {str(e)}")
            import traceback
            self._log(f"错误详情: {traceback.format_exc()}")
    
    def save_tasks(self, force: bool = False):
        """保存同步任务到配置文件（删除队列已迁移到数据库，不再保存到 JSON）。

        配置文件损坏时默认拒绝写回，除非显式 force=True。
        """
        if self._config_corrupted and not force:
            self._log("🛡 同步任务配置处于损坏保护状态，已跳过写回")
            return
        try:
            # 确保配置目录存在
            self.config_path.parent.mkdir(parents=True, exist_ok=True)

            data = {
                "schema_version": CONFIG_SCHEMA_VERSION,
                "tasks": [task.to_dict() for task in self.tasks.values()],
                "last_saved": datetime.now().isoformat(),
                # 删除队列已迁移到数据库，JSON 中只保留空数组（向后兼容）
                "delete_queue": []
            }

            if not atomic_write_json(self.config_path, data):
                raise IOError(f"原子写入失败: {self.config_path}")
            
            # self._log(f"💾 同步任务配置已保存")
            
        except Exception as e:
            self._log(f"✗ 保存同步任务配置失败: {str(e)}")
            import traceback
            self._log(f"错误详情: {traceback.format_exc()}")
    
    def save_strm_tasks(self, force: bool = False):
        """保存 STRM 任务到配置文件。配置文件损坏时默认拒绝写回。"""
        if self._strm_config_corrupted and not force:
            self._log("🛡 STRM 任务配置处于损坏保护状态，已跳过写回")
            return
        try:
            # 确保配置目录存在
            self.strm_config_path.parent.mkdir(parents=True, exist_ok=True)
            
            data = {
                "schema_version": CONFIG_SCHEMA_VERSION,
                "tasks": [task.to_dict() for task in self.strm_tasks.values()],
                "last_saved": datetime.now().isoformat()
            }
            
            if not atomic_write_json(self.strm_config_path, data):
                raise IOError(f"原子写入失败: {self.strm_config_path}")
            
            # self._log(f"💾 STRM 任务配置已保存")
            
        except Exception as e:
            self._log(f"✗ 保存 STRM 任务配置失败: {str(e)}")
            import traceback
            self._log(f"错误详情: {traceback.format_exc()}")
    
    def trigger_task_now(self, task_id: str) -> bool:
        """立即触发任务执行（手动触发）。"""
        ok, reason = self.enqueue_task(task_id, 'sync', trigger_source='manual')
        if not ok:
            self._log(f"⚠ 无法立即执行任务: {task_id} - {reason}")
            return False

        task = self.tasks.get(task_id)
        if task:
            self._log(f"⚡ 手动触发任务: {task.name}")
        return True

    def get_queue_size(self) -> int:
        """获取当前等待派发的任务数（含内存暂存项）。"""
        with self._pending_lock:
            pending = len(self._pending_items)
        return self.task_queue.qsize() + pending
    
    def get_next_run_time(self, task_id: str):
        """
        获取任务的下次执行时间
        
        Args:
            task_id: 任务ID
            
        Returns:
            datetime 对象，如果任务未启用或不存在则返回 None
        """
        if task_id not in self.tasks:
            return None
        
        task = self.tasks[task_id]
        
        # 如果任务未启用，返回 None
        if not task.enabled:
            return None
        
        # 从 APScheduler 获取下次执行时间
        job = self.scheduler.get_job(self._job_id(task_id, 'sync'))
        if job and job.next_run_time:
            return job.next_run_time
        
        return None
    
    def __del__(self):
        """析构函数：确保资源清理"""
        if self.is_running:
            self.stop()
        # 关闭数据库连接
        try:
            self.db.close()
        except Exception:
            pass
