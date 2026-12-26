"""
数据模型定义
"""

import uuid
from datetime import datetime
from pathlib import Path
from typing import Optional, Dict, Any
from enum import Enum

COPY_MODES = {"COPY", "HARDLINK", "SYMLINK"}
TARGET_TYPES = {"LOCAL", "WEBDAV", "OPENLIST"}
REMOTE_TARGET_TYPES = {"WEBDAV", "OPENLIST"}
MOUNT_CHECK_TARGETS = {"TARGET", "SOURCE", "BOTH"}


def _coerce_bool(value: Any, default: bool = False) -> bool:
    if isinstance(value, bool):
        return value
    if isinstance(value, (int, float)):
        return value != 0
    if isinstance(value, str):
        low = value.strip().lower()
        if low in {"true", "1", "yes", "on"}:
            return True
        if low in {"false", "0", "no", "off"}:
            return False
    return default


def _coerce_int(value: Any, default: int, minimum: Optional[int] = None) -> int:
    try:
        parsed = int(value)
    except (TypeError, ValueError):
        parsed = default
    if minimum is not None and parsed < minimum:
        parsed = minimum
    return parsed


def _coerce_optional_int(value: Any, minimum: Optional[int] = None) -> Optional[int]:
    if value is None or value == "":
        return None
    try:
        parsed = int(value)
    except (TypeError, ValueError):
        return None
    if minimum is not None and parsed < minimum:
        return minimum
    return parsed


def _coerce_float(value: Any, default: float, minimum: Optional[float] = None) -> float:
    try:
        parsed = float(value)
    except (TypeError, ValueError):
        parsed = default
    if minimum is not None and parsed < minimum:
        parsed = minimum
    return parsed


def _parse_schedule_type(value: Any, cron_expression: Optional[str] = None) -> 'ScheduleType':
    if isinstance(value, ScheduleType):
        return value
    if isinstance(value, str):
        key = value.strip().upper()
        if key in ScheduleType.__members__:
            return ScheduleType[key]
    if cron_expression and str(cron_expression).strip():
        return ScheduleType.CRON
    return ScheduleType.INTERVAL


def _parse_task_status(value: Any) -> 'TaskStatus':
    if isinstance(value, TaskStatus):
        return value
    if isinstance(value, str):
        key = value.strip().upper()
        if key in TaskStatus.__members__:
            return TaskStatus[key]
    return TaskStatus.IDLE


def _parse_strm_mode(value: Any) -> 'StrmMode':
    if isinstance(value, StrmMode):
        return value
    if isinstance(value, str):
        raw = value.strip()
        low = raw.lower()
        for mode in StrmMode:
            if low == mode.value.lower():
                return mode
        aliases = {
            "alist_url": StrmMode.ALIST_URL,
            "openlisturl": StrmMode.ALIST_URL,
            "openlist_url": StrmMode.ALIST_URL,
            "raw_url": StrmMode.RAW_URL,
            "raw": StrmMode.RAW_URL,
            "alist_path": StrmMode.ALIST_PATH,
            "openlistpath": StrmMode.ALIST_PATH,
            "openlist_path": StrmMode.ALIST_PATH,
        }
        if low in aliases:
            return aliases[low]
    return StrmMode.ALIST_URL


def _normalize_suffix_list(value: Any, empty_as_none: bool = True):
    items = []
    if isinstance(value, str):
        raw_parts = value.replace(";", ",").split(",")
        items = [part.strip().lower().lstrip(".") for part in raw_parts if part.strip()]
    elif isinstance(value, (list, tuple, set)):
        items = [str(part).strip().lower().lstrip(".") for part in value if str(part).strip()]
    # 保序去重
    deduped = list(dict.fromkeys(items))
    if not deduped:
        return None if empty_as_none else []
    return deduped


def _normalize_smart_protection(value: Any) -> Dict[str, Any]:
    raw = value if isinstance(value, dict) else {}
    threshold = _coerce_int(raw.get("threshold", 100), 100, minimum=0)
    grace_scans = _coerce_int(raw.get("grace_scans", 3), 3, minimum=1)
    ratio = _coerce_float(raw.get("max_delete_ratio", 0.3), 0.3)
    if not (0.0 < ratio <= 1.0):
        ratio = 0.3
    return {
        "threshold": threshold,
        "grace_scans": grace_scans,
        "max_delete_ratio": ratio,
    }


def _strip_bearer(token: Optional[str]) -> Optional[str]:
    if token is None:
        return None
    cleaned = str(token).strip()
    if cleaned.lower().startswith("bearer "):
        cleaned = cleaned[7:].strip()
    return cleaned or None


class ScheduleType(Enum):
    """调度类型枚举"""
    INTERVAL = "INTERVAL"   # 间隔调度（秒、分、小时）
    CRON = "CRON"           # Cron 表达式调度


class TaskStatus(Enum):
    """任务状态枚举"""
    IDLE = "IDLE"           # 空闲状态
    QUEUED = "QUEUED"       # 已加入队列，等待执行
    RUNNING = "RUNNING"     # 正在执行
    ERROR = "ERROR"         # 执行出错
    WAITING_RECOVERY = "WAITING_RECOVERY"  # 存储离线，等待自动恢复


class RunState(str, Enum):
    """单次运行（run）的逻辑状态。"""

    QUEUED = "QUEUED"
    CHECKING = "CHECKING"
    RUNNING = "RUNNING"
    SUCCEEDED = "SUCCEEDED"
    PARTIAL_FAILED = "PARTIAL_FAILED"
    FAILED = "FAILED"
    WAITING_RECOVERY = "WAITING_RECOVERY"
    NEEDS_RECONCILE = "NEEDS_RECONCILE"
    INTERRUPTED = "INTERRUPTED"
    CANCELLED = "CANCELLED"


# 占用活动写入者名额的状态（同一任务同一时刻最多一个）
ACTIVE_RUN_STATES = {RunState.QUEUED, RunState.CHECKING, RunState.RUNNING}

# 不会再有后续动作的终态
TERMINAL_RUN_STATES = {
    RunState.SUCCEEDED,
    RunState.PARTIAL_FAILED,
    RunState.FAILED,
    RunState.NEEDS_RECONCILE,
    RunState.INTERRUPTED,
    RunState.CANCELLED,
}


class StrmMode(Enum):
    """STRM 文件生成模式枚举"""
    ALIST_URL = "AlistURL"      # Alist 下载链接
    RAW_URL = "RawURL"          # 真实源站链接
    ALIST_PATH = "AlistPath"    # Alist 路径


class SyncTask:
    """同步任务数据模型"""
    
    def __init__(
        self,
        name: str,
        source_path: str,
        target_path: str,
        interval: int = 300,  # 默认 5 分钟
        schedule_type: str = "INTERVAL",
        cron_expression: Optional[str] = None,
        task_id: Optional[str] = None,
        status: str = "IDLE",
        last_run_time: Optional[str] = None,
        enabled: bool = True,
        overwrite_existing: bool = False,  # 是否覆盖已存在的文件，默认跳过
        thread_count: int = 1,  # 同步线程数，默认1（单线程）
        rule_not_exists: bool = False,  # 子规则：文件不存在时同步
        rule_size_diff: bool = False,  # 子规则：大小不一致时同步
        rule_mtime_newer: bool = False,  # 子规则：源文件更新时同步
        is_slow_storage: bool = False,  # 目标是否为慢速存储（NAS/网盘挂载）
        size_min_bytes: Optional[int] = None,  # 最小文件大小（字节），None 表示不限制
        size_max_bytes: Optional[int] = None,  # 最大文件大小（字节），None 表示不限制
        suffix_mode: str = "NONE",  # 后缀过滤模式：NONE/INCLUDE/EXCLUDE
        suffix_list: Optional[list[str]] = None,  # 后缀列表，小写且不带点，如 ["mp4", "mkv"]
        delete_source: bool = False,  # 是否删除源文件
        delete_delay_days: Optional[int] = None,  # 删除延迟天数，0 表示同步完成后立即删除
        delete_time_base: str = "SYNC_COMPLETE",  # 删除时间基准：SYNC_COMPLETE / FILE_CREATE
        delete_parent: bool = False,  # 是否同时尝试删除上级目录
        delete_parent_levels: int = 0,  # 从文件所在目录向上最多尝试删除的层级数（0 表示不删目录）
        delete_parent_force: bool = False,  # 是否强制删除非空目录，就算目录下有未同步的元数据或者其他文件也删除
        copy_mode: str = "COPY",  # 写入方式：COPY/HARDLINK/SYMLINK
        target_type: str = "LOCAL",  # 目标类型：LOCAL/WEBDAV/OPENLIST
        require_mount_check: bool = False,  # 是否启用挂载身份检查
        mount_check_target: str = "TARGET",  # 检查哪一侧：TARGET/SOURCE/BOTH
        expected_mount_marker: Optional[str] = None,  # 管理员预置的挂载标识（相对路径）
        expected_mount_source: Optional[str] = None,  # 预期挂载来源（Linux mountinfo source）
        storage_id: Optional[str] = None,  # 存储唯一标识，默认使用源路径
        last_error: Optional[str] = None,  # 最近一次失败原因
        next_retry_at: Optional[str] = None,  # 下次自动重试时间（ISO）
        revision: int = 1  # 配置版本，每次修改递增
    ):
        """
        初始化同步任务
        
        Args:
            name: 任务名称
            source_path: 源目录路径
            target_path: 目标目录路径
            interval: 同步间隔（秒），当 schedule_type=INTERVAL 时有效
            schedule_type: 调度类型（INTERVAL 或 CRON）
            cron_expression: Cron 表达式，当 schedule_type=CRON 时使用
            task_id: 任务唯一标识符（UUID），不提供则自动生成
            status: 任务状态
            last_run_time: 上次运行时间（ISO格式字符串）
            enabled: 是否启用任务
            overwrite_existing: 是否覆盖已存在的文件（True=覆盖，False=跳过）
            thread_count: 同步线程数（1=单线程，>1=多线程）
            rule_not_exists: 子规则 - 目标不存在时同步
            rule_size_diff: 子规则 - 大小不一致时同步
            rule_mtime_newer: 子规则 - 源文件更新时同步
            is_slow_storage: 目标是否为慢速存储（NAS/网盘挂载）
            size_min_bytes: 最小文件大小（字节），None 表示不限制
            size_max_bytes: 最大文件大小（字节），None 表示不限制
            suffix_mode: 后缀过滤模式：NONE（默认）/INCLUDE/EXCLUDE
            suffix_list: 后缀列表（字符串数组），例如 ["mp4", "mkv"]
        """
        self.id = str(task_id).strip() if task_id and str(task_id).strip() else str(uuid.uuid4())
        self.name = name
        self.source_path = source_path
        self.target_path = target_path
        parsed_interval = _coerce_int(interval, 300)
        self.interval = parsed_interval if parsed_interval > 0 else 300
        self.cron_expression = (cron_expression or "").strip() or None if cron_expression is not None else None
        self.schedule_type = _parse_schedule_type(schedule_type, self.cron_expression)
        self.status = _parse_task_status(status)
        self.last_run_time = last_run_time
        self.enabled = _coerce_bool(enabled, True)
        self.recursive = True  # 固定为递归模式
        self.overwrite_existing = _coerce_bool(overwrite_existing, False)
        self.is_slow_storage = _coerce_bool(is_slow_storage, False)
        parsed_threads = _coerce_int(thread_count, 1, minimum=1)
        # 根据存储类型自动调整线程数
        if self.is_slow_storage:
            self.thread_count = min(parsed_threads, 2)  # 慢速存储限制最多2线程
        else:
            self.thread_count = parsed_threads  # 确保至少1个线程
        self.rule_not_exists = _coerce_bool(rule_not_exists, False)
        self.rule_size_diff = _coerce_bool(rule_size_diff, False)
        self.rule_mtime_newer = _coerce_bool(rule_mtime_newer, False)
        self.size_min_bytes = _coerce_optional_int(size_min_bytes, minimum=0)
        self.size_max_bytes = _coerce_optional_int(size_max_bytes, minimum=0)
        # 规范化后缀过滤配置
        self.suffix_mode = str(suffix_mode or "NONE").strip().upper()
        if self.suffix_mode not in {"NONE", "INCLUDE", "EXCLUDE"}:
            self.suffix_mode = "NONE"
        self.suffix_list = _normalize_suffix_list(suffix_list, empty_as_none=True)
        # 删除源文件配置
        self.delete_source = _coerce_bool(delete_source, False)
        self.delete_delay_days = _coerce_optional_int(delete_delay_days, minimum=0)
        self.delete_time_base = str(delete_time_base or "SYNC_COMPLETE").strip().upper()
        if self.delete_time_base not in {"SYNC_COMPLETE", "FILE_CREATE"}:
            self.delete_time_base = "SYNC_COMPLETE"
        self.delete_parent = _coerce_bool(delete_parent, False)
        # 目录删除层级（非负整数）
        self.delete_parent_levels = _coerce_int(delete_parent_levels, 0, minimum=0)
        # 是否强制删除非空目录
        self.delete_parent_force = _coerce_bool(delete_parent_force, False)
        self.copy_mode = str(copy_mode or "COPY").strip().upper()
        if self.copy_mode not in COPY_MODES:
            self.copy_mode = "COPY"
        self.target_type = str(target_type or "LOCAL").strip().upper()
        if self.target_type not in TARGET_TYPES:
            self.target_type = "LOCAL"

        # 挂载感知与离线自动恢复
        self.require_mount_check = _coerce_bool(require_mount_check, False)
        check_target = str(mount_check_target or "TARGET").strip().upper()
        self.mount_check_target = check_target if check_target in MOUNT_CHECK_TARGETS else "TARGET"
        self.expected_mount_marker = (str(expected_mount_marker).strip() if expected_mount_marker is not None else "") or None
        self.expected_mount_source = (str(expected_mount_source).strip() if expected_mount_source is not None else "") or None
        self.storage_id = (str(storage_id).strip() if storage_id is not None else "") or None
        self.last_error = last_error
        self.next_retry_at = next_retry_at

        self.revision = _coerce_int(revision, 1, minimum=1)
    
    def to_dict(self) -> Dict[str, Any]:
        """
        将任务对象转换为字典，用于 JSON 序列化
        
        Returns:
            包含任务所有字段的字典
        """
        return {
            "id": self.id,
            "name": self.name,
            "source_path": self.source_path,
            "target_path": self.target_path,
            "interval": self.interval,
            "schedule_type": self.schedule_type.value,
            "cron_expression": self.cron_expression,
            "status": self.status.value,
            "last_run_time": self.last_run_time,
            "enabled": self.enabled,
            "recursive": self.recursive,
            "overwrite_existing": self.overwrite_existing,
            "thread_count": self.thread_count,
            "rule_not_exists": self.rule_not_exists,
            "rule_size_diff": self.rule_size_diff,
            "rule_mtime_newer": self.rule_mtime_newer,
            "is_slow_storage": self.is_slow_storage,
            "size_min_bytes": self.size_min_bytes,
            "size_max_bytes": self.size_max_bytes,
            "suffix_mode": self.suffix_mode,
            "suffix_list": self.suffix_list,
            "delete_source": self.delete_source,
            "delete_delay_days": self.delete_delay_days,
            "delete_time_base": self.delete_time_base,
            "delete_parent": self.delete_parent,
            "delete_parent_levels": self.delete_parent_levels,
            "delete_parent_force": self.delete_parent_force,
            "copy_mode": self.copy_mode,
            "target_type": self.target_type,
            "require_mount_check": self.require_mount_check,
            "mount_check_target": self.mount_check_target,
            "expected_mount_marker": self.expected_mount_marker,
            "expected_mount_source": self.expected_mount_source,
            "storage_id": self.storage_id,
            "last_error": self.last_error,
            "next_retry_at": self.next_retry_at,
            "revision": self.revision
        }
    
    @classmethod
    def from_dict(cls, data: Dict[str, Any]) -> 'SyncTask':
        """
        从字典创建任务对象，用于 JSON 反序列化（兼容 v0.1~v0.6.x 历史字段与别名）
        """
        source_path = data.get("source_path") or data.get("source_dir")
        if not source_path:
            raise KeyError("source_path")
        target_path = data.get("target_path") or data.get("target_dir")
        if not target_path:
            raise KeyError("target_path")

        name = data.get("name") or Path(str(source_path)).name or "未命名任务"
        interval = data.get("interval") if data.get("interval") is not None else data.get("interval_seconds", 300)
        overwrite = _coerce_bool(data.get("overwrite_existing", False), False)

        # v0.1~v0.4.x 尚无 rule_* 子规则：若三键均缺失且未开启覆盖，自动补 rule_not_exists=True
        has_any_rule_key = any(k in data for k in ("rule_not_exists", "rule_size_diff", "rule_mtime_newer"))
        if has_any_rule_key:
            rule_not_exists = data.get("rule_not_exists", False)
            rule_size_diff = data.get("rule_size_diff", False)
            rule_mtime_newer = data.get("rule_mtime_newer", False)
        else:
            rule_not_exists = not overwrite
            rule_size_diff = False
            rule_mtime_newer = False

        return cls(
            task_id=data.get("id"),
            name=name,
            source_path=source_path,
            target_path=target_path,
            interval=interval,
            schedule_type=data.get("schedule_type", "INTERVAL"),
            cron_expression=data.get("cron_expression"),
            status=data.get("status", "IDLE"),
            last_run_time=data.get("last_run_time"),
            enabled=data.get("enabled", True),
            overwrite_existing=overwrite,
            thread_count=data.get("thread_count", 1),
            rule_not_exists=rule_not_exists,
            rule_size_diff=rule_size_diff,
            rule_mtime_newer=rule_mtime_newer,
            is_slow_storage=data.get("is_slow_storage", False),
            size_min_bytes=data.get("size_min_bytes"),
            size_max_bytes=data.get("size_max_bytes"),
            suffix_mode=data.get("suffix_mode", "NONE"),
            suffix_list=data.get("suffix_list"),
            delete_source=data.get("delete_source", False),
            delete_delay_days=data.get("delete_delay_days"),
            delete_time_base=data.get("delete_time_base", "SYNC_COMPLETE"),
            delete_parent=data.get("delete_parent", False),
            delete_parent_levels=data.get("delete_parent_levels", 0),
            delete_parent_force=data.get("delete_parent_force", False),
            copy_mode=data.get("copy_mode", "COPY"),
            target_type=data.get("target_type", "LOCAL"),
            require_mount_check=data.get("require_mount_check", False),
            mount_check_target=data.get("mount_check_target", "TARGET"),
            expected_mount_marker=data.get("expected_mount_marker"),
            expected_mount_source=data.get("expected_mount_source"),
            storage_id=data.get("storage_id"),
            last_error=data.get("last_error"),
            next_retry_at=data.get("next_retry_at"),
            revision=data.get("revision", 1)
        )
    
    def update_status(self, new_status: TaskStatus):
        """
        更新任务状态
        
        Args:
            new_status: 新的任务状态
        """
        self.status = new_status
    
    def update_last_run_time(self):
        """更新上次运行时间为当前时间"""
        self.last_run_time = datetime.now().isoformat()
    
    def __repr__(self) -> str:
        """字符串表示"""
        return (
            f"SyncTask(id={self.id}, name={self.name}, "
            f"status={self.status.value}, interval={self.interval}s)"
        )
    
    def __str__(self) -> str:
        """用户友好的字符串表示"""
        return f"[{self.status.value}] {self.name} ({self.interval}s)"


class StrmTask:
    """STRM 任务数据模型"""
    
    def __init__(
        self,
        name: str,
        source_dir: str,
        target_dir: str,
        interval: int = 3600,  # 默认 1 小时
        schedule_type: str = "INTERVAL",
        cron_expression: Optional[str] = None,
        task_id: Optional[str] = None,
        status: str = "IDLE",
        last_run_time: Optional[str] = None,
        enabled: bool = True,
        # OpenList 服务器配置（优先使用任务配置，为空则使用全局配置）
        openlist_url: Optional[str] = None,
        openlist_username: Optional[str] = None,
        openlist_password: Optional[str] = None,
        openlist_token: Optional[str] = None,
        openlist_public_url: Optional[str] = None,
        # STRM 生成配置
        mode: str = "AlistURL",  # STRM 生成模式
        flatten_mode: bool = False,  # 是否扁平化目录结构
        subtitle: bool = False,  # 是否同步字幕文件
        image: bool = False,  # 是否同步图片文件
        nfo: bool = False,  # 是否同步 NFO 文件
        overwrite: bool = False,  # 是否覆盖已存在的 STRM 文件
        other_ext: Optional[str] = None,  # 其他需要同步的扩展名（逗号分隔）
        # 性能配置
        max_workers: int = 50,  # 最大并发数
        max_downloaders: int = 5,  # 最大下载并发数
        wait_time: float = 0,  # 请求间隔等待时间（秒）
        # 同步配置
        sync_server: bool = False,  # 是否同步服务器上的删除操作
        sync_local_delete: bool = False,  # 是否同步本地删除到服务器
        sync_ignore: Optional[str] = None,  # 忽略同步的路径（正则表达式）
        suffix_mode: str = "NONE",  # 后缀过滤模式
        suffix_list: Optional[list] = None,  # 后缀列表
        # 智能保护配置
        smart_protection: Optional[Dict[str, Any]] = None,  # 智能删除保护配置
        revision: int = 1
    ):
        """
        初始化 STRM 任务
        
        Args:
            name: 任务名称
            source_dir: OpenList 源目录路径（如 /Movies）
            target_dir: 本地目标目录路径（生成 .strm 文件的位置）
            interval: 同步间隔（秒），当 schedule_type=INTERVAL 时有效
            schedule_type: 调度类型（INTERVAL 或 CRON）
            cron_expression: Cron 表达式，当 schedule_type=CRON 时使用
            task_id: 任务唯一标识符（UUID），不提供则自动生成
            status: 任务状态
            last_run_time: 上次运行时间（ISO格式字符串）
            enabled: 是否启用任务
            openlist_url: OpenList 服务器地址（留空则使用全局配置）
            openlist_username: OpenList 用户名（留空则使用全局配置）
            openlist_password: OpenList 密码（留空则使用全局配置）
            openlist_token: OpenList Token（留空则使用全局配置）
            openlist_public_url: 公共访问地址（留空则使用全局配置）
            mode: STRM 生成模式（AlistURL/RawURL/AlistPath）
            flatten_mode: 是否扁平化目录结构
            subtitle: 是否同步字幕文件
            image: 是否同步图片文件
            nfo: 是否同步 NFO 文件
            overwrite: 是否覆盖已存在的 STRM 文件
            other_ext: 其他需要同步的扩展名（逗号分隔）
            max_workers: 最大并发数
            max_downloaders: 最大下载并发数
            wait_time: 请求间隔等待时间（秒）
            sync_server: 是否同步服务器上的删除操作
            sync_ignore: 忽略同步的路径（正则表达式）
            smart_protection: 智能删除保护配置，格式如 {"threshold": 100, "grace_scans": 3}
        """
        self.id = str(task_id).strip() if task_id and str(task_id).strip() else str(uuid.uuid4())
        self.name = name
        self.source_dir = source_dir
        self.target_dir = target_dir
        parsed_interval = _coerce_int(interval, 3600)
        self.interval = parsed_interval if parsed_interval > 0 else 3600
        self.cron_expression = (cron_expression or "").strip() or None if cron_expression is not None else None
        self.schedule_type = _parse_schedule_type(schedule_type, self.cron_expression)
        self.status = _parse_task_status(status)
        self.last_run_time = last_run_time
        self.enabled = _coerce_bool(enabled, True)
        
        # OpenList 服务器配置
        self.openlist_url = (str(openlist_url).strip() if openlist_url is not None else "") or None
        self.openlist_username = (str(openlist_username).strip() if openlist_username is not None else "") or None
        self.openlist_password = openlist_password if openlist_password else None
        self.openlist_token = _strip_bearer(openlist_token)
        self.openlist_public_url = (str(openlist_public_url).strip() if openlist_public_url is not None else "") or None
        
        # STRM 生成配置（修复 RawURL 字符串转枚举 KeyError）
        self.mode = _parse_strm_mode(mode)
        self.flatten_mode = _coerce_bool(flatten_mode, False)
        self.subtitle = _coerce_bool(subtitle, False)
        self.image = _coerce_bool(image, False)
        self.nfo = _coerce_bool(nfo, False)
        self.overwrite = _coerce_bool(overwrite, False)
        self.other_ext = other_ext
        
        # 性能配置
        self.max_workers = _coerce_int(max_workers, 50, minimum=1)
        self.max_downloaders = _coerce_int(max_downloaders, 5, minimum=1)
        self.wait_time = _coerce_float(wait_time, 0.0, minimum=0.0)
        
        # 同步配置
        self.sync_server = _coerce_bool(sync_server, False)
        self.sync_local_delete = _coerce_bool(sync_local_delete, False)
        self.sync_ignore = sync_ignore
        
        # 兼容同步任务的过滤配置
        self.suffix_mode = str(suffix_mode or "NONE").strip().upper()
        if self.suffix_mode not in {"NONE", "INCLUDE", "EXCLUDE"}:
            self.suffix_mode = "NONE"
        self.suffix_list = _normalize_suffix_list(suffix_list, empty_as_none=False)
        
        # 智能保护配置
        self.smart_protection = _normalize_smart_protection(smart_protection)

        self.revision = _coerce_int(revision, 1, minimum=1)
    
    def to_dict(self) -> Dict[str, Any]:
        """
        将任务对象转换为字典，用于 JSON 序列化
        
        Returns:
            包含任务所有字段的字典
        """
        return {
            "id": self.id,
            "name": self.name,
            "source_dir": self.source_dir,
            "target_dir": self.target_dir,
            "interval": self.interval,
            "schedule_type": self.schedule_type.value,
            "cron_expression": self.cron_expression,
            "status": self.status.value,
            "last_run_time": self.last_run_time,
            "enabled": self.enabled,
            "openlist_url": self.openlist_url,
            "openlist_username": self.openlist_username,
            "openlist_password": self.openlist_password,
            "openlist_token": self.openlist_token,
            "openlist_public_url": self.openlist_public_url,
            "mode": self.mode.value,
            "flatten_mode": self.flatten_mode,
            "subtitle": self.subtitle,
            "image": self.image,
            "nfo": self.nfo,
            "overwrite": self.overwrite,
            "other_ext": self.other_ext,
            "max_workers": self.max_workers,
            "max_downloaders": self.max_downloaders,
            "wait_time": self.wait_time,
            "sync_server": self.sync_server,
            "sync_local_delete": self.sync_local_delete,
            "sync_ignore": self.sync_ignore,
            "suffix_mode": self.suffix_mode,
            "suffix_list": self.suffix_list,
            "smart_protection": self.smart_protection,
            "revision": self.revision
        }
    
    @classmethod
    def from_dict(cls, data: Dict[str, Any]) -> 'StrmTask':
        """
        从字典创建任务对象，用于 JSON 反序列化（兼容旧 Alist 键名与路径别名）
        """
        source_dir = data.get("source_dir") or data.get("source_path")
        if not source_dir:
            raise KeyError("source_dir")
        target_dir = data.get("target_dir") or data.get("target_path")
        if not target_dir:
            raise KeyError("target_dir")

        name = data.get("name") or Path(str(source_dir)).name or "未命名 STRM 任务"
        interval = data.get("interval") if data.get("interval") is not None else data.get("interval_seconds", 3600)

        return cls(
            task_id=data.get("id"),
            name=name,
            source_dir=source_dir,
            target_dir=target_dir,
            interval=interval,
            schedule_type=data.get("schedule_type", "INTERVAL"),
            cron_expression=data.get("cron_expression"),
            status=data.get("status", "IDLE"),
            last_run_time=data.get("last_run_time"),
            enabled=data.get("enabled", True),
            openlist_url=data.get("openlist_url") or data.get("alist_url"),
            openlist_username=data.get("openlist_username") or data.get("alist_username"),
            openlist_password=data.get("openlist_password") or data.get("alist_password"),
            openlist_token=data.get("openlist_token") or data.get("alist_token"),
            openlist_public_url=data.get("openlist_public_url") or data.get("alist_public_url"),
            mode=data.get("mode", "AlistURL"),
            flatten_mode=data.get("flatten_mode", False),
            subtitle=data.get("subtitle", False),
            image=data.get("image", False),
            nfo=data.get("nfo", False),
            overwrite=data.get("overwrite", False),
            other_ext=data.get("other_ext"),
            max_workers=data.get("max_workers", 50),
            max_downloaders=data.get("max_downloaders", 5),
            wait_time=data.get("wait_time", 0),
            sync_server=data.get("sync_server", False),
            sync_local_delete=data.get("sync_local_delete", False),
            sync_ignore=data.get("sync_ignore"),
            suffix_mode=data.get("suffix_mode", "NONE"),
            suffix_list=data.get("suffix_list", []),
            smart_protection=data.get("smart_protection", {"threshold": 100, "grace_scans": 3}),
            revision=data.get("revision", 1)
        )
    
    def update_status(self, new_status: TaskStatus):
        """
        更新任务状态
        
        Args:
            new_status: 新的任务状态
        """
        self.status = new_status
    
    def update_last_run_time(self):
        """更新上次运行时间为当前时间"""
        self.last_run_time = datetime.now().isoformat()
    
    def __repr__(self) -> str:
        """字符串表示"""
        return (
            f"StrmTask(id={self.id}, name={self.name}, "
            f"status={self.status.value}, interval={self.interval}s)"
        )
    
    def __str__(self) -> str:
        """用户友好的字符串表示"""
        return f"[{self.status.value}] {self.name} ({self.interval}s)"
