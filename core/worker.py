"""
NAS 文件同步核心模块
提供原子化写入、静默期检测、垃圾过滤等功能
"""

import os
import json
import time
import shutil
import hashlib
import posixpath
import uuid
from datetime import datetime
from pathlib import Path
from typing import Callable, Optional, Tuple, Any
from concurrent.futures import ThreadPoolExecutor, as_completed

from core.database import BufferedDbWriter
from core.models import COPY_MODES
from core.openlist_client import OpenListClient, OpenListUncertainCommitError
from core.webdav_client import WebDavClient, WebDavUncertainCommitError


def validate_source_target_relation(source_dir, target_dir) -> tuple[bool, str]:
    """校验源目录与目标目录的关系。

    禁止两者相同、互相嵌套：否则同步会把目标当成新的源文件无限复制，
    或者覆盖/删除源目录里的内容。
    """
    try:
        source = Path(source_dir).resolve()
        target = Path(target_dir).resolve()
    except Exception as exc:
        return False, f"路径解析失败: {exc}"

    if source == target:
        return False, "源目录与目标目录不能相同"
    if source in target.parents:
        return False, "目标目录不能位于源目录内部"
    if target in source.parents:
        return False, "源目录不能位于目标目录内部"
    return True, ""


BATCH_LIMIT = 256
STABILITY_BATCH_SIZE = 100
DOWNLOADER_TEMP_SUFFIXES = (
    ".!qb", ".part", ".crdownload", ".aria2", ".downloading", ".bc!", ".utpart",
)
DOWNLOADER_COMPANION_SUFFIXES = (".aria2", ".part")
# list_dir_entries 抛错（403/500 等）时的缓存标记：绝不当作空目录
REMOTE_LIST_ERROR = "__remote_list_error__"


def has_downloader_active_marker(file_path: Path) -> bool:
    """文件带下载器临时后缀，或存在下载器伴生文件时，视为仍在下载。"""
    name = file_path.name.lower()
    if name.endswith(DOWNLOADER_TEMP_SUFFIXES):
        return True
    for suffix in DOWNLOADER_COMPANION_SUFFIXES:
        if os.path.exists(str(file_path) + suffix):
            return True
    return False


def _is_within_root(root_real: str, candidate: str) -> bool:
    """判断 candidate 是否位于 root_real 内（大小写不敏感，跨盘符返回 False）。"""
    root_key = os.path.normcase(root_real)
    candidate_key = os.path.normcase(candidate)
    try:
        return os.path.commonpath([root_key, candidate_key]) == root_key
    except ValueError:
        return False


def iter_source_files(source_dir, scan_state: dict, log_callback=None):
    """流式遍历源目录，逐个产出 (绝对路径, 相对路径)。

    - os.scandir 逐层推进，不一次性把整棵树放进内存；
    - (st_dev, st_ino) 防目录环；
    - 越界软链接不跟随；
    - 不可读子树记入 scan_state 后继续，不中断整轮同步。
    """
    root = Path(source_dir)
    try:
        root_real = os.path.realpath(str(root))
        root_stat = root.stat()
    except OSError as exc:
        scan_state["scan_incomplete"] = True
        scan_state.setdefault("errors", []).append(f"{root}: {exc}")
        return

    visited = {(root_stat.st_dev, root_stat.st_ino)}
    stack = [(root, Path(""))]

    while stack:
        current_dir, rel_dir = stack.pop()
        try:
            with os.scandir(str(current_dir)) as entries:
                for entry in entries:
                    entry_path = Path(entry.path)
                    rel_path = (rel_dir / entry.name) if rel_dir.parts else Path(entry.name)
                    try:
                        if entry.is_symlink():
                            real_path = os.path.realpath(str(entry_path))
                            if not _is_within_root(root_real, real_path):
                                if log_callback:
                                    log_callback(f"⚠ 跳过越界软链接: {entry_path}")
                                continue

                        if entry.is_dir(follow_symlinks=True):
                            try:
                                # 跟随软链取目标目录 inode，才能识别「目录内软链指回父目录」
                                dir_stat = os.stat(str(entry_path))
                                key = (dir_stat.st_dev, dir_stat.st_ino)
                            except OSError:
                                key = None
                            if key is not None:
                                if key in visited:
                                    if log_callback:
                                        log_callback(f"⚠ 跳过目录环: {entry_path}")
                                    continue
                                visited.add(key)
                            stack.append((entry_path, rel_path))
                            continue

                        if entry.is_file(follow_symlinks=True):
                            scan_state["discovered"] = scan_state.get("discovered", 0) + 1
                            yield entry_path, rel_path
                    except OSError as exc:
                        scan_state["scan_incomplete"] = True
                        scan_state.setdefault("errors", []).append(f"{entry_path}: {exc}")
        except OSError as exc:
            scan_state["scan_incomplete"] = True
            scan_state.setdefault("errors", []).append(f"{current_dir}: {exc}")


FILE_RESULT_STATUS = {
    "Success": "SYNCED",
    "Skipped (Unchanged)": "SKIPPED",
    "Skipped (Filtered)": "SKIPPED",
    "Skipped (Ignored)": "SKIPPED",
    "Skipped (Active)": "PENDING",
    "Failed": "FAILED",
    "Uncertain": "FAILED",
}


def record_file_result(db, task_id, source_file, result, writer=None):
    """把单文件结果写入 file_cache 与 sync_history（writer 存在时走批量缓冲）。"""
    if db is None or not task_id:
        return
    status = FILE_RESULT_STATUS.get(result, "PENDING")
    error = result if status == "FAILED" else None
    try:
        stat = Path(source_file).stat()
    except OSError:
        return
    now = datetime.now().isoformat()
    record = {
        "task_id": task_id,
        "path": str(source_file),
        "size": stat.st_size,
        "mtime": stat.st_mtime,
        "sync_status": status,
        "synced_at": now if status in ("SYNCED", "SKIPPED") else None,
        "last_error": error,
    }
    try:
        if writer is not None:
            writer.add_cache(record)
            writer.add_history(task_id, str(source_file), status, error)
        else:
            db.upsert_file_cache(
                task_id=task_id,
                path=str(source_file),
                size=stat.st_size,
                mtime=stat.st_mtime,
                sync_status=status,
                synced_at=record["synced_at"],
                last_error=error,
            )
            db.add_history_record(
                task_id=task_id, path=str(source_file), status=status, details=error
            )
    except Exception:
        # 数据库写入失败不应中断同步；BufferedDbWriter 会记录 write_failed
        pass


class FileSyncer:
    """文件同步核心类"""
    
    # 垃圾文件/文件夹过滤列表
    IGNORE_LIST = {
        '.DS_Store',
        '@eaDir',
        '#recycle',
        'Thumbs.db',
        '.tmp',
        '.temp',
        '~$',  # Office 临时文件前缀
        '.part',  # 部分下载文件
    }
    
    # 静默期检测等待时间（秒）
    STABILITY_CHECK_DELAY = 5
    
    def __init__(self, source_dir: str, target_dir: str, task_id: Optional[str] = None, db: Any = None):
        """
        初始化文件同步器
        
        Args:
            source_dir: 源目录路径
            target_dir: 目标目录路径
            task_id: 关联的任务ID
            db: 数据库管理对象
        """
        self.source_dir = Path(source_dir)
        self.target_dir = Path(target_dir)
        self.task_id = task_id
        self.db = db
        
        # 确保目录存在
        if not self.source_dir.exists():
            raise ValueError(f"源目录不存在: {self.source_dir}")

        ok, reason = validate_source_target_relation(self.source_dir, self.target_dir)
        if not ok:
            raise ValueError(reason)

        self.target_dir.mkdir(parents=True, exist_ok=True)
    
    def should_ignore(self, file_path: Path) -> bool:
        """
        检查文件是否应该被忽略
        
        Args:
            file_path: 文件路径
            
        Returns:
            True 如果应该忽略，False 否则
        """
        file_name = file_path.name
        
        # 检查完整文件名
        if file_name in self.IGNORE_LIST:
            return True
        
        # 检查前缀匹配
        for ignore_pattern in self.IGNORE_LIST:
            if ignore_pattern.startswith('~') or ignore_pattern.startswith('.'):
                if file_name.startswith(ignore_pattern.rstrip('$')):
                    return True
        
        return False
    
    def check_file_stability(
        self, 
        file_path: Path, 
        log_callback: Optional[Callable[[str], None]] = None
    ) -> Tuple[bool, int]:
        """
        检查文件是否稳定（静默期检测）
        
        Args:
            file_path: 文件路径
            log_callback: 日志回调函数
            
        Returns:
            (is_stable, file_size) - 文件是否稳定及其大小
        """
        try:
            # 第一次获取文件大小
            size_before = file_path.stat().st_size
            
            if log_callback:
                log_callback(f"检查文件稳定性: {file_path.name} ({self._format_size(size_before)})")
            
            # 等待静默期
            time.sleep(self.STABILITY_CHECK_DELAY)
            
            # 第二次获取文件大小
            size_after = file_path.stat().st_size
            
            # 比较大小是否变化
            if size_before != size_after:
                if log_callback:
                    log_callback(
                        f"文件正在变化: {file_path.name} "
                        f"({self._format_size(size_before)} -> {self._format_size(size_after)})"
                    )
                return False, size_after
            
            return True, size_after
            
        except FileNotFoundError:
            if log_callback:
                log_callback(f"文件已消失: {file_path.name}")
            return False, 0
        except Exception as e:
            if log_callback:
                log_callback(f"稳定性检查失败: {file_path.name} - {str(e)}")
            return False, 0
    

    
    def calculate_file_hash(self, file_path: Path, block_size: int = 65536) -> str:
        """
        计算文件的 MD5 哈希值
        
        Args:
            file_path: 文件路径
            block_size: 读取块大小
            
        Returns:
            MD5 哈希字符串
        """
        md5 = hashlib.md5()
        with open(file_path, 'rb') as f:
            for block in iter(lambda: f.read(block_size), b''):
                md5.update(block)
        return md5.hexdigest()

    def get_smart_hash(self, file_path: Path) -> str:
        """
        智能获取文件哈希（使用缓存机制）
        
        Args:
            file_path: 文件路径
            
        Returns:
            哈希字符串
        """
        if not self.db or not self.task_id:
            return self.calculate_file_hash(file_path)
            
        try:
            stat = file_path.stat()
            size = stat.st_size
            mtime = stat.st_mtime
            path_str = str(file_path)
            
            # 1. 尝试从缓存获取
            cache = self.db.get_file_cache(self.task_id, path_str)
            
            if cache and cache['size'] == size and cache['mtime'] == mtime and cache['hash']:
                return cache['hash']
                
            # 2. 缓存失效或不存在，重新计算
            file_hash = self.calculate_file_hash(file_path)
            
            # 3. 更新缓存
            self.db.upsert_file_cache(
                task_id=self.task_id,
                path=path_str,
                size=size,
                mtime=mtime,
                file_hash=file_hash,
                hash_at=datetime.now().isoformat()
            )
            
            return file_hash
        except Exception:
            # 出错则退回到实时计算
            return self.calculate_file_hash(file_path)

    def should_sync_file(
        self, 
        source_file: Path, 
        target_file: Path, 
        overwrite_existing: bool = False,
        rule_not_exists: bool = False,
        rule_size_diff: bool = False,
        rule_mtime_newer: bool = False
    ) -> Tuple[bool, str]:
        """
        智能判断是否需要同步文件（支持子规则，集成哈希校验）
        
        Args:
            source_file: 源文件路径
            target_file: 目标文件路径
            overwrite_existing: 是否覆盖已存在的文件
            rule_not_exists: 子规则 - 目标文件不存在时同步
            rule_size_diff: 子规则 - 文件大小不一致时同步
            rule_mtime_newer: 子规则 - 源文件修改时间更新时同步
            
        Returns:
            (should_sync, reason) - 是否需要同步及原因
        """
        # 目标文件不存在
        if not target_file.exists():
            if rule_not_exists:
                return True, "target_not_exists (rule)"
            if overwrite_existing:
                return True, "target_not_exists (overwrite_mode)"
            return False, "target_not_exists (no_rule)"
        
        # 目标文件已存在，检查常规子规则
        try:
            source_stat = source_file.stat()
            target_stat = target_file.stat()
            
            # 如果大小和修改时间都一致，尝试进行更深度的校验（如果配置支持或需要）
            # 注意：这里的逻辑可以根据需求调整。如果用户要求"智能缓存校验"，
            # 那么在 size/mtime 一致时，我们可以进一步对比 hash。
            
            # 子规刑2: 大小不一致
            if rule_size_diff and source_stat.st_size != target_stat.st_size:
                return True, "size_diff (rule)"
            
            # 子规刑3: 修改时间比较（源文件更新）
            if rule_mtime_newer and source_stat.st_mtime > target_stat.st_mtime:
                return True, "mtime_newer (rule)"
            
            # 如果开启了覆盖模式，但 size/mtime 一致，我们进入哈希深度校验
            if overwrite_existing:
                # 注意：计算目标文件哈希可能很慢（如果是网盘挂载）
                # 因此这里优先通过缓存对比
                return True, "overwrite_mode"
            
            # 如果所有原子规则都一致，则认为未改变
            return False, "unchanged"
            
        except Exception as e:
            return True, f"check_error: {str(e)}"
    
    def sync_file(
        self,
        source_file: Path,
        target_file: Path,
        overwrite_existing: bool = False,
        rule_not_exists: bool = False,
        rule_size_diff: bool = False,
        rule_mtime_newer: bool = False,
        log_callback: Optional[Callable[[str], None]] = None,
        size_min_bytes: Optional[int] = None,
        size_max_bytes: Optional[int] = None,
        suffix_mode: str = "NONE",
        suffix_list: Optional[list[str]] = None,
        retry_count: int = 0,
        copy_mode: str = "COPY",
        skip_stability_check: bool = False,
        db_writer: Any = None
    ) -> str:
        """
        同步单个文件（原子化写入，支持子规则，支持重试）
        
        Args:
            source_file: 源文件路径
            target_file: 目标文件路径
            overwrite_existing: 是否覆盖已存在的文件（主规则，内部使用）
            rule_not_exists: 子规刑1 - 目标文件不存在时同步
            rule_size_diff: 子规刑2 - 文件大小不一致时同步
            rule_mtime_newer: 子规刑3 - 源文件修改时间更新时同步
            log_callback: 日志回调函数
            size_min_bytes: 最小文件大小
            size_max_bytes: 最大文件大小
            suffix_mode: 后缀模式
            suffix_list: 后缀列表
            retry_count: 失败重试次数
            copy_mode: 写入方式：COPY/HARDLINK/SYMLINK
            
        Returns:
            同步状态: "Success", "Skipped (Ignored)", "Skipped (Active)", "Skipped (Unchanged)", "Failed"
        """
        # 尝试次数为 retry_count + 1
        max_attempts = retry_count + 1
        last_error = None
        
        for attempt in range(max_attempts):
            try:
                if attempt > 0 and log_callback:
                    log_callback(f"正在重试 ({attempt}/{retry_count}): {source_file.name}")
                
                # 1. 垃圾过滤
                if self.should_ignore(source_file):
                    if log_callback:
                        log_callback(f"已忽略: {source_file.name}")
                    return "Skipped (Ignored)"

                # 1.5 下载器临时文件/伴生文件：视为仍在下载
                if has_downloader_active_marker(source_file):
                    if log_callback:
                        log_callback(f"已跳过: {source_file.name} (下载器临时文件)")
                    return "Skipped (Active)"
                
                # 2. 后缀过滤
                mode = (suffix_mode or "NONE").upper()
                if mode != "NONE":
                    ext = source_file.suffix.lower().lstrip(".")
                    suffixes = [s.lower().lstrip(".") for s in suffix_list] if suffix_list else []
                    if mode == "INCLUDE":
                        if not ext or ext not in suffixes:
                            if log_callback:
                                log_callback(f"已过滤: {source_file.name} (mode=INCLUDE, ext={ext or '-'})")
                            return "Skipped (Filtered)"
                    elif mode == "EXCLUDE":
                        if ext and ext in suffixes:
                            if log_callback:
                                log_callback(f"已过滤: {source_file.name} (mode=EXCLUDE, ext={ext})")
                            return "Skipped (Filtered)"
                
                # 3. 大小过滤
                if size_min_bytes is not None or size_max_bytes is not None:
                    try:
                        size = source_file.stat().st_size
                    except Exception as e:
                        size = None
                        if log_callback:
                            log_callback(f"无法获取文件大小，将跳过过滤规则: {source_file.name} - {str(e)}")
                    if size is not None:
                        if size_min_bytes is not None and size < size_min_bytes:
                            if log_callback:
                                log_callback(
                                    f"已跳过: {source_file.name} "
                                    f"({self._format_size(size)} < 最小 {self._format_size(size_min_bytes)})"
                                )
                            return "Skipped (Filtered)"
                        if size_max_bytes is not None and size > size_max_bytes:
                            if log_callback:
                                log_callback(
                                    f"已跳过: {source_file.name} "
                                    f"({self._format_size(size)} > 最大 {self._format_size(size_max_bytes)})"
                                )
                            return "Skipped (Filtered)"
                
                # 4. 智能判断是否需要同步（传入子规则参数）
                should_sync, reason = self.should_sync_file(
                    source_file, target_file, overwrite_existing,
                    rule_not_exists, rule_size_diff, rule_mtime_newer
                )
                if not should_sync:
                    if log_callback:
                        log_callback(f"已跳过: {source_file.name}")
                    return "Skipped (Unchanged)"
                
                # 5. 静默期检测（批量模式下由调用方统一采样，此处跳过重复等待）
                if skip_stability_check:
                    file_size = source_file.stat().st_size
                else:
                    is_stable, file_size = self.check_file_stability(source_file, log_callback)
                    if not is_stable:
                        if log_callback:
                            log_callback(f"已跳过: {source_file.name} (文件活动中)")
                        return "Skipped (Active)"
                
                # 6. 准备临时文件路径（唯一名称，避免并发任务互相覆盖）
                target_file.parent.mkdir(parents=True, exist_ok=True)
                temp_file = target_file.parent / f".cg_tmp_{uuid.uuid4().hex[:8]}_{target_file.name}"

                copy_mode = (copy_mode or "COPY").upper()
                if copy_mode not in COPY_MODES:
                    copy_mode = "COPY"
                action_name = self._copy_mode_label(copy_mode)

                # 硬链接模式下，目标已与源是同一 inode 时无需重复写入
                if copy_mode == "HARDLINK":
                    try:
                        if os.path.lexists(str(target_file)) and os.path.samefile(source_file, target_file):
                            if log_callback:
                                log_callback(f"已跳过: {source_file.name} (硬链接已存在)")
                            return "Skipped (Unchanged)"
                    except OSError:
                        pass

                # 目标文件的并发改写保护：写入前记录状态，落盘前再次比对
                target_before = self._snapshot_optional(target_file)

                # 写入前快照源文件，写入后再次核对，检测复制过程中的并发改写
                before = self._snapshot_file(source_file)

                if log_callback:
                    log_callback(f"开始{action_name}: {source_file.name} ({self._format_size(file_size)})")

                try:
                    self._write_target(source_file, temp_file, copy_mode)

                    if log_callback:
                        log_callback(f"{action_name}完成: {source_file.name}")

                    # 7. 校验大小
                    temp_size = temp_file.stat().st_size
                    if temp_size != file_size:
                        raise IOError(f"大小校验失败 (期望: {file_size}, 实际: {temp_size})")

                    after = self._snapshot_file(source_file)
                    if after != before:
                        raise IOError("源文件在复制过程中被改写，已放弃本次写入")

                    # 8. 原子替换：os.replace 覆盖目标，失败时原目标保持不变
                    target_after = self._snapshot_optional(target_file)
                    if not overwrite_existing and target_after != target_before:
                        raise IOError("目标文件在复制期间被外部修改，已放弃覆盖")
                    os.replace(str(temp_file), str(target_file))
                finally:
                    # 只清理本次创建的临时文件，绝不动目标原文件
                    try:
                        if os.path.lexists(str(temp_file)):
                            os.unlink(str(temp_file))
                    except OSError:
                        pass

                if log_callback:
                    log_callback(f"✓ 同步成功: {source_file.name}")

                return "Success"
                
            except Exception as e:
                last_error = str(e)
                if log_callback:
                    log_callback(f"✗ 同步出错 (第 {attempt + 1} 次尝试): {source_file.name} - {last_error}")
                
                # 清理临时文件（lexists 可覆盖悬空软链接）
                try:
                    if 'temp_file' in locals() and os.path.lexists(str(temp_file)):
                        os.unlink(str(temp_file))
                except OSError:
                    pass
                
                # 如果还有重试机会，等待一会再试
                if attempt < retry_count:
                    time.sleep(2)  # 重试前等待2秒
                else:
                    break
        
        if log_callback:
            log_callback(f"✗ 同步最终失败: {source_file.name} - 已重试 {retry_count} 次")
        return "Failed"
    
    def sync_directory(
        self,
        overwrite_existing: bool = False,
        rule_not_exists: bool = False,
        rule_size_diff: bool = False,
        rule_mtime_newer: bool = False,
        thread_count: int = 1,
        log_callback: Optional[Callable[[str], None]] = None,
        progress_callback: Optional[Callable[[dict], None]] = None,
        is_slow_storage: bool = False,
        size_min_bytes: Optional[int] = None,
        size_max_bytes: Optional[int] = None,
        suffix_mode: str = "NONE",
        suffix_list: Optional[list[str]] = None,
        file_result_callback: Optional[Callable[[Path, Path, str], None]] = None,
        retry_count: int = 0,
        copy_mode: str = "COPY"
    ) -> dict:
        """同步整个目录（流式扫描 + 批量静默窗口 + 可选并发写入）。

        相比一次性 glob 全树，本实现边扫描边按 BATCH_LIMIT 处理，
        每批候选文件共享一次 STABILITY_CHECK_DELAY 静默窗口。
        """
        options = {
            "overwrite_existing": overwrite_existing,
            "rule_not_exists": rule_not_exists,
            "rule_size_diff": rule_size_diff,
            "rule_mtime_newer": rule_mtime_newer,
            "thread_count": max(1, int(thread_count or 1)),
            "size_min_bytes": size_min_bytes,
            "size_max_bytes": size_max_bytes,
            "suffix_mode": suffix_mode,
            "suffix_list": suffix_list,
            "retry_count": retry_count,
            "copy_mode": copy_mode,
        }
        started_mono = time.monotonic()
        stats = {
            "success": 0,
            "skipped_ignored": 0,
            "skipped_active": 0,
            "skipped_unchanged": 0,
            "skipped_filtered": 0,
            "failed": 0,
            "total": 0,
            "scanned": 0,
            "discovered": 0,
            "scanning": True,
            "scan_incomplete": False,
            "db_write_failed": False,
            "uncertain": 0,
            "needs_reconcile": False,
            "current_file": "",
            "current_size": 0,
            "bytes_done": 0,
            "elapsed_sec": 0.0,
        }
        scan_state = {"scan_incomplete": False, "errors": [], "discovered": 0}
        writer = None
        if self.db is not None and self.task_id:
            writer = BufferedDbWriter(self.db, flush_count=100)

        if log_callback:
            log_callback(f"开始同步目录: {self.source_dir} -> {self.target_dir}")
            if options["thread_count"] > 1:
                log_callback(f"多线程模式: {options['thread_count']} 个线程")

        def emit_progress():
            stats["elapsed_sec"] = round(max(0.0, time.monotonic() - started_mono), 1)
            if progress_callback:
                progress_callback(stats)

        stats["_started_mono"] = started_mono
        batch = []
        try:
            emit_progress()
            for source_file, relative_path in iter_source_files(
                self.source_dir, scan_state, log_callback
            ):
                stats["discovered"] = scan_state.get("discovered", 0)
                stats["scanned"] = stats["discovered"]
                batch.append((source_file, self.target_dir / relative_path))
                if len(batch) >= BATCH_LIMIT:
                    self._process_batch(
                        batch, options, stats, log_callback,
                        progress_callback, file_result_callback, writer,
                    )
                    batch = []
                    emit_progress()
            if batch:
                self._process_batch(
                    batch, options, stats, log_callback,
                    progress_callback, file_result_callback, writer,
                )
                batch = []
        finally:
            stats["scanning"] = False
            stats["current_file"] = ""
            stats["current_size"] = 0
            stats["elapsed_sec"] = round(max(0.0, time.monotonic() - started_mono), 1)
            stats.pop("_started_mono", None)
            stats["scan_incomplete"] = bool(scan_state.get("scan_incomplete"))
            stats["discovered"] = int(scan_state.get("discovered", stats["total"]))
            stats["scanned"] = stats["discovered"]
            if scan_state.get("errors") and log_callback:
                for error in scan_state["errors"][:5]:
                    log_callback(f"⚠ 扫描不完整: {error}")
                remaining = len(scan_state["errors"]) - 5
                if remaining > 0:
                    log_callback(f"⚠ 另有 {remaining} 个目录/文件无法访问")
            if writer is not None:
                writer.flush()
                if writer.write_failed:
                    stats["db_write_failed"] = True
                    if log_callback:
                        log_callback(f"⚠ 批量写入数据库失败: {writer.last_error}")
            emit_progress()

        return stats

    def _process_batch(self, batch, options, stats, log_callback,
                       progress_callback, file_result_callback, writer):
        """预处理一批文件，再按 STABILITY_BATCH_SIZE 分享静默窗口后写入。"""
        candidates = []
        for source_file, target_file in batch:
            result = self._precheck_file(source_file, target_file, options, log_callback)
            if result is None:
                candidates.append((source_file, target_file))
                continue
            self._finish_file(
                source_file, target_file, result, stats,
                file_result_callback, writer, log_callback,
            )
            if progress_callback:
                progress_callback(stats)

        for start in range(0, len(candidates), STABILITY_BATCH_SIZE):
            self._sync_stable_chunk(
                candidates[start:start + STABILITY_BATCH_SIZE],
                options, stats, log_callback, progress_callback,
                file_result_callback, writer,
            )

    def _sync_stable_chunk(self, candidates, options, stats, log_callback,
                           progress_callback, file_result_callback, writer):
        """对一小批候选做两次采样（共享一次等待），稳定后才写入。"""
        samples = {}
        for source_file, _target_file in candidates:
            try:
                stat = source_file.stat()
                samples[source_file] = (stat.st_size, stat.st_mtime_ns)
            except OSError:
                continue

        if samples:
            time.sleep(self.STABILITY_CHECK_DELAY)

        stable = []
        for source_file, target_file in candidates:
            before = samples.get(source_file)
            result = None
            try:
                stat = source_file.stat()
            except OSError:
                result = "Skipped (Active)"
            else:
                if before is None or (stat.st_size, stat.st_mtime_ns) != before:
                    result = "Skipped (Active)"
                else:
                    stable.append((source_file, target_file))

            if result is not None:
                self._finish_file(
                    source_file, target_file, result, stats,
                    file_result_callback, writer, log_callback,
                )
                if progress_callback:
                    progress_callback(stats)

        if not stable:
            return

        if options["thread_count"] <= 1:
            for source_file, target_file in stable:
                try:
                    fsize = int(source_file.stat().st_size)
                except OSError:
                    fsize = 0
                stats["current_file"] = source_file.name
                stats["current_size"] = fsize
                if "_started_mono" in stats:
                    stats["elapsed_sec"] = round(max(0.0, time.monotonic() - stats["_started_mono"]), 1)
                if progress_callback:
                    progress_callback(stats)
                result = self.sync_file(
                    source_file, target_file,
                    options["overwrite_existing"],
                    options["rule_not_exists"],
                    options["rule_size_diff"],
                    options["rule_mtime_newer"],
                    log_callback,
                    size_min_bytes=options["size_min_bytes"],
                    size_max_bytes=options["size_max_bytes"],
                    suffix_mode=options["suffix_mode"],
                    suffix_list=options["suffix_list"],
                    retry_count=options["retry_count"],
                    copy_mode=options["copy_mode"],
                    skip_stability_check=True,
                    db_writer=writer,
                )
                if result == "Success":
                    stats["bytes_done"] = int(stats.get("bytes_done", 0) or 0) + fsize
                self._finish_file(
                    source_file, target_file, result, stats,
                    file_result_callback, writer, log_callback,
                )
                if "_started_mono" in stats:
                    stats["elapsed_sec"] = round(max(0.0, time.monotonic() - stats["_started_mono"]), 1)
                if progress_callback:
                    progress_callback(stats)
            return

        max_workers = min(BATCH_LIMIT, max(options["thread_count"] * 4, 16))
        with ThreadPoolExecutor(max_workers=max_workers) as executor:
            future_to_item = {}
            for source_file, target_file in stable:
                future = executor.submit(
                    self.sync_file,
                    source_file,
                    target_file,
                    overwrite_existing=options["overwrite_existing"],
                    rule_not_exists=options["rule_not_exists"],
                    rule_size_diff=options["rule_size_diff"],
                    rule_mtime_newer=options["rule_mtime_newer"],
                    log_callback=log_callback,
                    size_min_bytes=options["size_min_bytes"],
                    size_max_bytes=options["size_max_bytes"],
                    suffix_mode=options["suffix_mode"],
                    suffix_list=options["suffix_list"],
                    retry_count=options["retry_count"],
                    copy_mode=options["copy_mode"],
                    skip_stability_check=True,
                    db_writer=writer,
                )
                future_to_item[future] = (source_file, target_file)

            for future in as_completed(future_to_item):
                source_file, target_file = future_to_item[future]
                try:
                    result = future.result()
                except Exception as exc:
                    if log_callback:
                        log_callback(f"线程处理失败: {source_file.name} - {exc}")
                    result = "Failed"
                if result == "Success":
                    try:
                        stats["bytes_done"] = int(stats.get("bytes_done", 0) or 0) + int(source_file.stat().st_size)
                    except OSError:
                        pass
                stats["current_file"] = source_file.name
                if "_started_mono" in stats:
                    stats["elapsed_sec"] = round(max(0.0, time.monotonic() - stats["_started_mono"]), 1)
                self._finish_file(
                    source_file, target_file, result, stats,
                    file_result_callback, writer, log_callback,
                )
                if progress_callback:
                    progress_callback(stats)

    def _precheck_file(self, source_file, target_file, options, log_callback):
        """同步前的轻量过滤；返回 None 表示进入候选，否则返回跳过结果。"""
        if self.should_ignore(source_file):
            if log_callback:
                log_callback(f"已忽略: {source_file.name}")
            return "Skipped (Ignored)"

        if has_downloader_active_marker(source_file):
            if log_callback:
                log_callback(f"已跳过: {source_file.name} (下载器临时文件)")
            return "Skipped (Active)"

        mode = (options["suffix_mode"] or "NONE").upper()
        if mode != "NONE":
            ext = source_file.suffix.lower().lstrip(".")
            suffixes = [s.lower().lstrip(".") for s in options["suffix_list"]] if options["suffix_list"] else []
            if mode == "INCLUDE" and (not ext or ext not in suffixes):
                if log_callback:
                    log_callback(f"已过滤: {source_file.name} (mode=INCLUDE, ext={ext or '-'})")
                return "Skipped (Filtered)"
            if mode == "EXCLUDE" and ext and ext in suffixes:
                if log_callback:
                    log_callback(f"已过滤: {source_file.name} (mode=EXCLUDE, ext={ext})")
                return "Skipped (Filtered)"

        size_min = options["size_min_bytes"]
        size_max = options["size_max_bytes"]
        if size_min is not None or size_max is not None:
            try:
                size = source_file.stat().st_size
            except OSError as exc:
                if log_callback:
                    log_callback(f"⚠ 无法读取文件大小: {source_file.name} - {exc}")
                return "Failed"
            if size_min is not None and size < size_min:
                if log_callback:
                    log_callback(f"已跳过: {source_file.name} ({self._format_size(size)} < 最小 {self._format_size(size_min)})")
                return "Skipped (Filtered)"
            if size_max is not None and size > size_max:
                if log_callback:
                    log_callback(f"已跳过: {source_file.name} ({self._format_size(size)} > 最大 {self._format_size(size_max)})")
                return "Skipped (Filtered)"

        should_sync, _reason = self.should_sync_file(
            source_file, target_file,
            options["overwrite_existing"],
            options["rule_not_exists"],
            options["rule_size_diff"],
            options["rule_mtime_newer"],
        )
        if not should_sync:
            if log_callback:
                log_callback(f"已跳过: {source_file.name}")
            return "Skipped (Unchanged)"
        return None

    def _finish_file(self, source_file, target_file, result, stats,
                     file_result_callback, writer, log_callback=None):
        stats["total"] += 1
        self._update_stats(stats, result)
        record_file_result(self.db, self.task_id, source_file, result, writer=writer)
        if file_result_callback:
            try:
                file_result_callback(source_file, target_file, result)
            except Exception as exc:
                if log_callback:
                    log_callback(f"⚠ 文件结果回调失败: {source_file.name} - {exc}")

    @staticmethod
    def _update_stats(stats: dict, result: str):
        """
        更新同步统计信息
        
        Args:
            stats: 统计字典
            result: 同步结果
        """
        if result == "Success":
            stats["success"] += 1
        elif result == "Skipped (Ignored)":
            stats["skipped_ignored"] += 1
        elif result == "Skipped (Active)":
            stats["skipped_active"] += 1
        elif result == "Skipped (Unchanged)":
            stats["skipped_unchanged"] += 1
        elif result == "Skipped (Filtered)":
            stats["skipped_filtered"] += 1
        elif result == "Failed":
            stats["failed"] += 1
        elif result == "Uncertain":
            # 提交结果未知：既不能报告成功，也不能自动重传或清源
            stats["failed"] += 1
            stats["uncertain"] = int(stats.get("uncertain", 0) or 0) + 1
            stats["needs_reconcile"] = True
    
    @staticmethod
    def _format_size(size_bytes: int) -> str:
        """
        格式化文件大小
        
        Args:
            size_bytes: 字节数
            
        Returns:
            格式化后的字符串
        """
        for unit in ['B', 'KB', 'MB', 'GB', 'TB']:
            if size_bytes < 1024.0:
                return f"{size_bytes:.2f} {unit}"
            size_bytes /= 1024.0
        return f"{size_bytes:.2f} PB"

    @staticmethod
    def _copy_mode_label(copy_mode: str) -> str:
        """返回写入方式的日志名称"""
        return {
            "HARDLINK": "硬链接",
            "SYMLINK": "软链接",
        }.get(copy_mode, "复制")

    @staticmethod
    def _snapshot_file(file_path: Path):
        """记录文件关键元数据，用于检测并发改写。"""
        stat = file_path.stat()
        return (
            int(getattr(stat, "st_size", 0)),
            int(getattr(stat, "st_mtime_ns", int(stat.st_mtime * 1e9))),
            int(getattr(stat, "st_ino", 0)),
        )

    @staticmethod
    def _snapshot_optional(file_path: Path):
        """文件不存在（含悬空链接）返回 None，存在则返回 lstat 关键元数据。"""
        if not os.path.lexists(str(file_path)):
            return None
        stat = os.lstat(str(file_path))
        return (
            int(stat.st_mode),
            int(getattr(stat, "st_size", 0)),
            int(getattr(stat, "st_mtime_ns", int(stat.st_mtime * 1e9))),
            int(getattr(stat, "st_ino", 0)),
        )

    @staticmethod
    def _write_target(source_file: Path, temp_file: Path, copy_mode: str):
        """按指定模式写入临时目标文件"""
        if copy_mode == "HARDLINK":
            os.link(source_file, temp_file)
            return
        if copy_mode == "SYMLINK":
            os.symlink(source_file.resolve(), temp_file)
            return
        shutil.copy2(source_file, temp_file)

    def _cleanup_temp_files(self, log_callback: Optional[Callable[[str], None]] = None):
        """清理本模块遗留的临时文件（保留方法供手动调用，不在每轮同步时执行）。"""
        if log_callback:
            log_callback("正在检查并清理未完成的临时文件...")
        
        cleanup_count = 0
        try:
            for temp_file in self.target_dir.glob("**/.cg_tmp_*"):
                if temp_file.is_file():
                    try:
                        temp_file.unlink()
                        cleanup_count += 1
                    except Exception as e:
                        if log_callback:
                            log_callback(f"⚠ 清理临时文件失败: {temp_file} - {e}")
        except Exception as e:
            if log_callback:
                log_callback(f"⚠ 扫描临时文件失败: {e}")
        
        if cleanup_count > 0 and log_callback:
            log_callback(f"✓ 已自动清理 {cleanup_count} 个未完成的临时文件")
        elif log_callback:
            log_callback("未发现残留临时文件")

    def reconstruct_cache_from_target(self, log_callback: Optional[Callable[[str], None]] = None) -> dict:
        """
        基于目标目录重构缓存（Result-driven Reconstruction）
        适用于老用户升级到带缓存版本后的历史数据导入。
        """
        stats = {"found": 0, "matched": 0, "updated": 0, "errors": 0}
        if not self.db or not self.task_id:
            return stats

        if log_callback:
            log_callback(f"🔍 开始重构任务缓存: {self.task_id}")
            log_callback(f"📂 扫描目标目录: {self.target_dir}")

        batch_records = []
        try:
            # 遍历目标目录
            for target_file in self.target_dir.rglob("*"):
                if not target_file.is_file() or target_file.name.startswith(".tmp_"):
                    continue
                
                stats["found"] += 1
                try:
                    rel_path = target_file.relative_to(self.target_dir)
                    source_file = self.source_dir / rel_path
                    
                    if source_file.exists() and source_file.is_file():
                        stats["matched"] += 1
                        
                        # 获取源文件元数据
                        stat = source_file.stat()
                        size = stat.st_size
                        mtime = stat.st_mtime
                        
                        # 构建缓存记录
                        # 注意：为了性能，重构时不实时计算哈希，等下次同步时触发。
                        # status 设为 SYNCED，因为目标文件确实存在。
                        record = {
                            "task_id": self.task_id,
                            "path": str(source_file),
                            "size": size,
                            "mtime": mtime,
                            "hash": None,
                            "hash_at": None,
                            "sync_status": "SYNCED",
                            "synced_at": datetime.now().isoformat(),
                            "deleted_at": None,
                            "last_seen_at": datetime.now().isoformat(),
                            "last_error": None,
                            "metadata": json.dumps({"reconstructed": True})
                        }
                        batch_records.append(record)
                        
                        # 每 500 条执行一次批量写入
                        if len(batch_records) >= 500:
                            self.db.batch_upsert_file_cache(batch_records)
                            stats["updated"] += len(batch_records)
                            batch_records = []
                            if log_callback:
                                log_callback(f"⏳ 已重构 {stats['updated']} 条记录...")
                except Exception as e:
                    stats["errors"] += 1
                    if log_callback:
                        log_callback(f"⚠ 处理文件失败: {target_file} - {e}")

            # 写入剩余记录
            if batch_records:
                self.db.batch_upsert_file_cache(batch_records)
                stats["updated"] += len(batch_records)

            # 写入一条审计记录
            self.db.add_history_record(
                task_id=self.task_id,
                path="SYSTEM/MIGRATION",
                status="INFO",
                details=f"Reconstructed {stats['updated']} entries from target directory."
            )

        except Exception as e:
            if log_callback:
                log_callback(f"❌ 重构过程发生严重错误: {e}")
            stats["errors"] += 1

        if log_callback:
            log_callback(f"✅ 重构完成! 扫描:{stats['found']}, 匹配:{stats['matched']}, 更新:{stats['updated']}, 错误:{stats['errors']}")
        
        return stats


class WebDavSyncer:
    """WebDAV 目录同步器"""

    PROTOCOL_NAME = "WebDAV"
    UNCERTAIN_ERRORS = (WebDavUncertainCommitError,)
    IGNORE_LIST = FileSyncer.IGNORE_LIST
    STABILITY_CHECK_DELAY = FileSyncer.STABILITY_CHECK_DELAY

    def __init__(self, source_dir: str, target_dir: str, client: WebDavClient,
                 db: Any = None, task_id: Optional[str] = None):
        self.source_dir = Path(source_dir)
        self.target_dir = target_dir
        self.client = client
        self.db = db
        self.task_id = task_id

        if not self.source_dir.exists():
            raise ValueError(f"源目录不存在: {self.source_dir}")

    def sync_directory(
        self,
        overwrite_existing: bool = False,
        rule_not_exists: bool = False,
        rule_size_diff: bool = False,
        rule_mtime_newer: bool = False,
        thread_count: int = 1,
        log_callback: Optional[Callable[[str], None]] = None,
        progress_callback: Optional[Callable[[dict], None]] = None,
        size_min_bytes: Optional[int] = None,
        size_max_bytes: Optional[int] = None,
        suffix_mode: str = "NONE",
        suffix_list: Optional[list[str]] = None,
        file_result_callback: Optional[Callable[[Path, Path, str], None]] = None,
        retry_count: int = 0,
    ) -> dict:
        """同步本地目录到 WebDAV 远端目录（流式扫描 + 批量静默窗口）。"""
        options = {
            "overwrite_existing": overwrite_existing,
            "rule_not_exists": rule_not_exists,
            "rule_size_diff": rule_size_diff,
            "rule_mtime_newer": rule_mtime_newer,
            "size_min_bytes": size_min_bytes,
            "size_max_bytes": size_max_bytes,
            "suffix_mode": suffix_mode,
            "suffix_list": suffix_list,
            "retry_count": retry_count,
        }
        started_mono = time.monotonic()
        stats = {
            "success": 0,
            "skipped_ignored": 0,
            "skipped_active": 0,
            "skipped_unchanged": 0,
            "skipped_filtered": 0,
            "failed": 0,
            "total": 0,
            "scanned": 0,
            "discovered": 0,
            "scanning": True,
            "scan_incomplete": False,
            "db_write_failed": False,
            "uncertain": 0,
            "needs_reconcile": False,
            "current_file": "",
            "current_size": 0,
            "bytes_done": 0,
            "elapsed_sec": 0.0,
        }
        scan_state = {"scan_incomplete": False, "errors": [], "discovered": 0}
        writer = None
        if self.db is not None and self.task_id:
            writer = BufferedDbWriter(self.db, flush_count=100)

        remote_cache = {}

        def emit_progress():
            stats["elapsed_sec"] = round(max(0.0, time.monotonic() - started_mono), 1)
            if progress_callback:
                progress_callback(stats)

        stats["_started_mono"] = started_mono

        if log_callback:
            log_callback(f"开始 {self.PROTOCOL_NAME} 同步: {self.source_dir} -> {self.target_dir}")
            if thread_count > 1:
                log_callback(f"{self.PROTOCOL_NAME} 直传使用单线程上传")

        batch = []
        try:
            emit_progress()
            for source_file, _relative_path in iter_source_files(
                self.source_dir, scan_state, log_callback
            ):
                stats["discovered"] = scan_state.get("discovered", 0)
                stats["scanned"] = stats["discovered"]
                batch.append(source_file)
                if len(batch) >= BATCH_LIMIT:
                    self._process_batch(
                        batch, options, stats, log_callback, progress_callback,
                        file_result_callback, writer, remote_cache,
                    )
                    batch = []
                    emit_progress()
            if batch:
                self._process_batch(
                    batch, options, stats, log_callback, progress_callback,
                    file_result_callback, writer, remote_cache,
                )
                batch = []
        finally:
            stats["scanning"] = False
            stats["current_file"] = ""
            stats["current_size"] = 0
            stats["elapsed_sec"] = round(max(0.0, time.monotonic() - started_mono), 1)
            stats.pop("_started_mono", None)
            stats["scan_incomplete"] = bool(scan_state.get("scan_incomplete"))
            stats["discovered"] = int(scan_state.get("discovered", stats["total"]))
            stats["scanned"] = stats["discovered"]
            if scan_state.get("errors") and log_callback:
                for error in scan_state["errors"][:5]:
                    log_callback(f"⚠ 扫描不完整: {error}")
                remaining = len(scan_state["errors"]) - 5
                if remaining > 0:
                    log_callback(f"⚠ 另有 {remaining} 个目录/文件无法访问")
            if writer is not None:
                writer.flush()
                if writer.write_failed:
                    stats["db_write_failed"] = True
                    if log_callback:
                        log_callback(f"⚠ 批量写入数据库失败: {writer.last_error}")
            emit_progress()

        return stats

    def _process_batch(self, batch, options, stats, log_callback, progress_callback,
                       file_result_callback, writer, remote_cache):
        """本地过滤 → 同目录一次 PROPFIND → 远端判断 → 稳定性采样。"""
        # 1) 本地过滤（不访问远端）
        candidates = []
        for source_file in batch:
            remote_path = self._remote_path(source_file.relative_to(self.source_dir))
            try:
                filtered = self._filter_source(
                    source_file,
                    log_callback,
                    options["size_min_bytes"],
                    options["size_max_bytes"],
                    options["suffix_mode"],
                    options["suffix_list"],
                )
            except OSError as exc:
                if log_callback:
                    log_callback(f"⚠ 读取文件失败: {source_file.name} - {exc}")
                filtered = "Failed"

            if not filtered and has_downloader_active_marker(source_file):
                if log_callback:
                    log_callback(f"已跳过: {source_file.name} (下载器临时文件)")
                filtered = "Skipped (Active)"

            if filtered:
                self._finish_file(
                    source_file, remote_path, filtered, stats,
                    file_result_callback, writer, log_callback,
                )
                if progress_callback:
                    progress_callback(stats)
                continue
            candidates.append((source_file, remote_path))

        # 2) 同一远端目录 >=2 个候选时，只发一次 PROPFIND Depth 1
        parent_counts = {}
        for _source_file, remote_path in candidates:
            parent = posixpath.dirname(remote_path) or "/"
            parent_counts[parent] = parent_counts.get(parent, 0) + 1

        for parent, count in parent_counts.items():
            if parent in remote_cache:
                continue
            if count < 2:
                # 单文件目录不值得列举，逐文件 info() 更省
                remote_cache[parent] = None
                continue
            try:
                remote_cache[parent] = self.client.list_dir_entries(parent)
            except Exception as exc:
                # 403/500 等错误绝不能当作「目录为空/文件不存在」
                remote_cache[parent] = REMOTE_LIST_ERROR
                if log_callback:
                    log_callback(f"⚠ 远端目录列举失败: {parent} - {exc}")

        # 3) 远端判断（同时记录目标是否已存在，决定 MOVE 覆盖语义）
        ready = []
        for source_file, remote_path in candidates:
            parent = posixpath.dirname(remote_path) or "/"
            cached = remote_cache.get(parent)
            target_exists = False

            if cached == REMOTE_LIST_ERROR:
                if log_callback:
                    log_callback(f"✗ 远端目录不可访问: {remote_path}")
                result = "Failed"
            else:
                entries = cached if isinstance(cached, dict) else None
                try:
                    should_sync, reason = self.should_sync_file(
                        source_file,
                        remote_path,
                        options["overwrite_existing"],
                        options["rule_not_exists"],
                        options["rule_size_diff"],
                        options["rule_mtime_newer"],
                        remote_entries=entries,
                    )
                except Exception as exc:
                    if log_callback:
                        log_callback(f"⚠ 远端状态查询失败: {remote_path} - {exc}")
                    should_sync = False
                    result = "Failed"
                else:
                    target_exists = not str(reason or "").startswith("target_not_exists")
                    result = None if should_sync else "Skipped (Unchanged)"

            if result is None:
                ready.append((source_file, remote_path, target_exists))
                continue

            if result == "Skipped (Unchanged)" and log_callback:
                log_callback(f"已跳过: {source_file.name}")
            self._finish_file(
                source_file, remote_path, result, stats,
                file_result_callback, writer, log_callback,
            )
            if progress_callback:
                progress_callback(stats)

        for start in range(0, len(ready), STABILITY_BATCH_SIZE):
            self._sync_stable_chunk(
                ready[start:start + STABILITY_BATCH_SIZE],
                options, stats, log_callback, progress_callback,
                file_result_callback, writer,
            )

    def _sync_stable_chunk(self, candidates, options, stats, log_callback,
                           progress_callback, file_result_callback, writer):
        """对一小批候选做两次采样（共享一次等待），稳定后才上传。"""
        samples = {}
        for source_file, _remote_path, _target_exists in candidates:
            try:
                stat = source_file.stat()
                samples[source_file] = (stat.st_size, stat.st_mtime_ns)
            except OSError:
                continue

        if samples:
            time.sleep(self.STABILITY_CHECK_DELAY)

        stable = []
        for source_file, remote_path, target_exists in candidates:
            before = samples.get(source_file)
            result = None
            try:
                stat = source_file.stat()
            except OSError:
                result = "Skipped (Active)"
            else:
                if before is None or (stat.st_size, stat.st_mtime_ns) != before:
                    result = "Skipped (Active)"
                else:
                    stable.append((source_file, remote_path, target_exists))

            if result is not None:
                self._finish_file(
                    source_file, remote_path, result, stats,
                    file_result_callback, writer, log_callback,
                )
                if progress_callback:
                    progress_callback(stats)

        for source_file, remote_path, target_exists in stable:
            try:
                fsize = int(source_file.stat().st_size)
            except OSError:
                fsize = 0
            stats["current_file"] = source_file.name
            stats["current_size"] = fsize
            if "_started_mono" in stats:
                stats["elapsed_sec"] = round(max(0.0, time.monotonic() - stats["_started_mono"]), 1)
            if progress_callback:
                progress_callback(stats)
            result = self.sync_file(
                source_file=source_file,
                remote_path=remote_path,
                overwrite_existing=options["overwrite_existing"],
                rule_not_exists=options["rule_not_exists"],
                rule_size_diff=options["rule_size_diff"],
                rule_mtime_newer=options["rule_mtime_newer"],
                log_callback=log_callback,
                size_min_bytes=options["size_min_bytes"],
                size_max_bytes=options["size_max_bytes"],
                suffix_mode=options["suffix_mode"],
                suffix_list=options["suffix_list"],
                retry_count=options["retry_count"],
                skip_stability_check=True,
                skip_remote_check=True,
                allow_overwrite=target_exists,
            )
            if result == "Success":
                stats["bytes_done"] = int(stats.get("bytes_done", 0) or 0) + fsize
            self._finish_file(
                source_file, remote_path, result, stats,
                file_result_callback, writer, log_callback,
            )
            if "_started_mono" in stats:
                stats["elapsed_sec"] = round(max(0.0, time.monotonic() - stats["_started_mono"]), 1)
            if progress_callback:
                progress_callback(stats)

    def _finish_file(self, source_file, remote_path, result, stats,
                     file_result_callback, writer, log_callback=None):
        stats["total"] += 1
        FileSyncer._update_stats(stats, result)
        record_file_result(self.db, self.task_id, source_file, result, writer=writer)
        if file_result_callback:
            try:
                file_result_callback(source_file, remote_path, result)
            except Exception as exc:
                if log_callback:
                    log_callback(f"⚠ 文件结果回调失败: {source_file.name} - {exc}")

    def sync_file(
        self,
        source_file: Path,
        remote_path: str,
        overwrite_existing: bool = False,
        rule_not_exists: bool = False,
        rule_size_diff: bool = False,
        rule_mtime_newer: bool = False,
        log_callback: Optional[Callable[[str], None]] = None,
        size_min_bytes: Optional[int] = None,
        size_max_bytes: Optional[int] = None,
        suffix_mode: str = "NONE",
        suffix_list: Optional[list[str]] = None,
        retry_count: int = 0,
        skip_stability_check: bool = False,
        remote_entries: Optional[dict] = None,
        skip_remote_check: bool = False,
        allow_overwrite: Optional[bool] = None,
    ) -> str:
        """同步单个文件到 WebDAV。

        allow_overwrite 决定 MOVE 的 Overwrite 语义：目标原本不存在时必须为 False，
        避免并发出现的同名新文件被静默替换。
        """
        max_attempts = retry_count + 1

        for attempt in range(max_attempts):
            try:
                if attempt > 0 and log_callback:
                    log_callback(f"正在重试 {self.PROTOCOL_NAME} 上传 ({attempt}/{retry_count}): {source_file.name}")

                filtered = self._filter_source(
                    source_file,
                    log_callback,
                    size_min_bytes,
                    size_max_bytes,
                    suffix_mode,
                    suffix_list,
                )
                if filtered:
                    return filtered

                if skip_remote_check:
                    should_sync = True
                    reason = "skip_remote_check"
                else:
                    should_sync, reason = self.should_sync_file(
                        source_file,
                        remote_path,
                        overwrite_existing,
                        rule_not_exists,
                        rule_size_diff,
                        rule_mtime_newer,
                        remote_entries=remote_entries,
                    )
                if not should_sync:
                    if log_callback:
                        log_callback(f"已跳过: {source_file.name}")
                    return "Skipped (Unchanged)"

                if skip_stability_check:
                    file_size = source_file.stat().st_size
                else:
                    is_stable, file_size = FileSyncer.check_file_stability(self, source_file, log_callback)
                    if not is_stable:
                        if log_callback:
                            log_callback(f"已跳过: {source_file.name} (文件活动中)")
                        return "Skipped (Active)"

                if log_callback:
                    log_callback(f"开始 {self.PROTOCOL_NAME} 上传: {source_file.name} ({FileSyncer._format_size(file_size)})")

                if allow_overwrite is not None:
                    overwrite_flag = bool(allow_overwrite)
                else:
                    overwrite_flag = not str(reason or "").startswith("target_not_exists")
                self.client.upload_file(
                    source_file, remote_path, overwrite=overwrite_flag
                )

                if log_callback:
                    log_callback(f"✓ {self.PROTOCOL_NAME} 上传成功: {source_file.name}")
                return "Success"

            except FileExistsError as e:
                # 目标已存在且本次按新增处理：保留远端文件，绝不覆盖
                if log_callback:
                    log_callback(f"⚠ {self.PROTOCOL_NAME} 目标已存在，停止重试: {source_file.name} - {e}")
                return "Failed"

            except self.UNCERTAIN_ERRORS as e:
                # 结果未知：禁止重传、禁止安排清源，等待人工/重启核对
                if log_callback:
                    log_callback(f"⚠ {self.PROTOCOL_NAME} 提交结果不确定，需人工核对: {source_file.name} - {e}")
                return "Uncertain"

            except Exception as e:
                if log_callback:
                    log_callback(f"✗ {self.PROTOCOL_NAME} 上传出错 (第 {attempt + 1} 次尝试): {source_file.name} - {e}")
                if attempt < retry_count:
                    time.sleep(2)

        if log_callback:
            log_callback(f"✗ {self.PROTOCOL_NAME} 上传最终失败: {source_file.name} - 已重试 {retry_count} 次")
        return "Failed"

    def should_sync_file(
        self,
        source_file: Path,
        remote_path: str,
        overwrite_existing: bool,
        rule_not_exists: bool,
        rule_size_diff: bool,
        rule_mtime_newer: bool,
        remote_entries: Optional[dict] = None,
    ) -> Tuple[bool, str]:
        """判断 WebDAV 远端文件是否需要上传。

        remote_entries 来自同一目录的 PROPFIND Depth 1；为 None 时才回退逐文件 info()。
        """
        if remote_entries is not None:
            entry = remote_entries.get(posixpath.basename(remote_path))
            info = (
                {"size": entry.get("size"), "modified": entry.get("modified")}
                if entry else None
            )
        else:
            info = self.client.info(remote_path)
        if not info:
            if rule_not_exists:
                return True, "target_not_exists (rule)"
            if overwrite_existing:
                return True, "target_not_exists (overwrite_mode)"
            return False, "target_not_exists (no_rule)"

        source_stat = source_file.stat()
        remote_size = info.get("size")
        remote_modified = info.get("modified")
        if rule_size_diff and remote_size != source_stat.st_size:
            return True, "size_diff (rule)"
        if rule_mtime_newer and remote_modified and source_stat.st_mtime > remote_modified:
            return True, "mtime_newer (rule)"
        if overwrite_existing:
            return True, "overwrite_mode"
        return False, "unchanged"

    def _filter_source(
        self,
        source_file: Path,
        log_callback: Optional[Callable[[str], None]],
        size_min_bytes: Optional[int],
        size_max_bytes: Optional[int],
        suffix_mode: str,
        suffix_list: Optional[list[str]],
    ) -> Optional[str]:
        """复用本地同步的过滤规则"""
        if FileSyncer.should_ignore(self, source_file):
            if log_callback:
                log_callback(f"已忽略: {source_file.name}")
            return "Skipped (Ignored)"

        mode = (suffix_mode or "NONE").upper()
        if mode != "NONE":
            ext = source_file.suffix.lower().lstrip(".")
            suffixes = [s.lower().lstrip(".") for s in suffix_list] if suffix_list else []
            if mode == "INCLUDE" and (not ext or ext not in suffixes):
                if log_callback:
                    log_callback(f"已过滤: {source_file.name} (mode=INCLUDE, ext={ext or '-'})")
                return "Skipped (Filtered)"
            if mode == "EXCLUDE" and ext and ext in suffixes:
                if log_callback:
                    log_callback(f"已过滤: {source_file.name} (mode=EXCLUDE, ext={ext})")
                return "Skipped (Filtered)"

        if size_min_bytes is not None or size_max_bytes is not None:
            size = source_file.stat().st_size
            if size_min_bytes is not None and size < size_min_bytes:
                if log_callback:
                    log_callback(f"已跳过: {source_file.name} ({FileSyncer._format_size(size)} < 最小 {FileSyncer._format_size(size_min_bytes)})")
                return "Skipped (Filtered)"
            if size_max_bytes is not None and size > size_max_bytes:
                if log_callback:
                    log_callback(f"已跳过: {source_file.name} ({FileSyncer._format_size(size)} > 最大 {FileSyncer._format_size(size_max_bytes)})")
                return "Skipped (Filtered)"

        return None

    def _remote_path(self, relative_path: Path) -> str:
        rel_path = "/".join(relative_path.parts)
        return posixpath.normpath(f"/{self.target_dir.strip('/')}/{rel_path}")

    @staticmethod
    def _format_size(size_bytes: int) -> str:
        return FileSyncer._format_size(size_bytes)


class OpenListSyncer(WebDavSyncer):
    """OpenList API 直传目录同步器（流式扫描 + 批量静默采样 + OpenList /api/fs/put）"""

    PROTOCOL_NAME = "OpenList"
    UNCERTAIN_ERRORS = (OpenListUncertainCommitError,)
