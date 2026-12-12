"""
存储健康探测与离线退避

设计目标（v0.6.4）：
- 把「路径是否合法」与「当前能否安全读写」分开判断；
- 源与目标分别探测，任何一侧不可用都不触碰文件系统；
- 挂载身份依据：Linux mountinfo 的挂载源 + 管理员预置标识文件（绝不自动创建）；
- 只对可恢复故障（网络短断、挂载消失、设备未就绪）做退避重试；
- 权限拒绝、只读、空间不足属于不可恢复，直接报错交给人处理；
- 同一存储同一时刻只允许一个探测者，避免断网时探测风暴。
"""

import errno
import os
import posixpath
import random
import socket
import stat as stat_module
import threading
import time
from dataclasses import dataclass, replace
from datetime import datetime
from enum import Enum
from pathlib import Path
from typing import Callable, Dict, List, Optional, Tuple


class ErrorCode(str, Enum):
    """探测失败原因分类。"""

    MOUNT_DISCONNECTED = "MOUNT_DISCONNECTED"            # 挂载点消失，路径落到根文件系统
    MOUNT_IDENTITY_MISMATCH = "MOUNT_IDENTITY_MISMATCH"  # 挂载源与预期不符
    MOUNT_EMPTY_ROOT = "MOUNT_EMPTY_ROOT"                # 挂载根变成普通空目录 / 标识文件丢失
    PERMISSION_DENIED = "PERMISSION_DENIED"              # 权限不足
    READ_ONLY_FS = "READ_ONLY_FS"                        # 只读文件系统
    DISK_FULL = "DISK_FULL"                              # 空间不足
    NETWORK_TIMEOUT = "NETWORK_TIMEOUT"                  # 网络超时
    REMOTE_UNAVAILABLE = "REMOTE_UNAVAILABLE"            # 远端不可达
    PATH_INVALID = "PATH_INVALID"                        # 路径不存在或配置错误
    UNKNOWN = "UNKNOWN"                                  # 未分类


class StorageState(str, Enum):
    """存储整体状态，供界面展示。"""

    HEALTHY = "HEALTHY"
    OFFLINE = "OFFLINE"
    RECOVERING = "RECOVERING"
    ERROR = "ERROR"


# 只有这些原因允许自动退避重试
RECOVERABLE_CODES = {
    ErrorCode.MOUNT_DISCONNECTED,
    ErrorCode.MOUNT_IDENTITY_MISMATCH,
    ErrorCode.MOUNT_EMPTY_ROOT,
    ErrorCode.NETWORK_TIMEOUT,
    ErrorCode.REMOTE_UNAVAILABLE,
}

# Windows 上常见的可恢复网络/设备错误码
_WIN_RECOVERABLE = {21, 53, 55, 59, 64, 67, 1167, 1231}

# 跨平台的 POSIX errno 可恢复集合
_POSIX_RECOVERABLE_ERRNOS = {
    getattr(errno, "ESTALE", -1),
    getattr(errno, "ENOTCONN", -1),
    getattr(errno, "EIO", -1),
    getattr(errno, "ETIMEDOUT", -1),
    getattr(errno, "ECONNRESET", -1),
    getattr(errno, "ECONNABORTED", -1),
    getattr(errno, "EHOSTDOWN", -1),
    getattr(errno, "EHOSTUNREACH", -1),
    getattr(errno, "ENETUNREACH", -1),
    getattr(errno, "ENETDOWN", -1),
    getattr(errno, "ENETRESET", -1),
}


@dataclass
class ProbeResult:
    """单个路径的探测结果。"""

    healthy: bool
    path: str
    code: ErrorCode = ErrorCode.UNKNOWN
    message: str = ""
    recoverable: bool = False
    checked_at: str = ""
    storage_id: str = ""
    mount_point: Optional[str] = None
    mount_source: Optional[str] = None
    elapsed_ms: int = 0

    def to_dict(self) -> dict:
        return {
            "healthy": self.healthy,
            "path": self.path,
            "code": self.code.value if isinstance(self.code, ErrorCode) else str(self.code),
            "message": self.message,
            "recoverable": self.recoverable,
            "checked_at": self.checked_at,
            "storage_id": self.storage_id,
            "mount_point": self.mount_point,
            "mount_source": self.mount_source,
            "elapsed_ms": self.elapsed_ms,
        }


@dataclass
class TaskProbe:
    """源与目标分别探测后的汇总。"""

    healthy: bool
    storage_id: str
    source: Optional[ProbeResult] = None
    target: Optional[ProbeResult] = None

    def failures(self) -> List[ProbeResult]:
        return [r for r in (self.source, self.target) if r is not None and not r.healthy]

    @property
    def code(self) -> ErrorCode:
        failed = self.failures()
        return failed[0].code if failed else ErrorCode.UNKNOWN

    @property
    def recoverable(self) -> bool:
        failed = self.failures()
        if not failed:
            return False
        return all(r.recoverable for r in failed)

    @property
    def failed_storage_id(self) -> str:
        failed = self.failures()
        if not failed:
            return self.storage_id
        first = failed[0]
        return first.storage_id or self.storage_id

    def storage_keys(self) -> List[str]:
        keys: List[str] = []
        for result in (self.source, self.target):
            if result is not None and result.storage_id:
                keys.append(result.storage_id)
        return keys

    def message(self) -> str:
        failed = self.failures()
        if not failed:
            return ""
        return "; ".join(f"{r.path}: {r.message}" for r in failed)

    def to_dict(self) -> dict:
        return {
            "healthy": self.healthy,
            "storage_id": self.storage_id,
            "code": self.code.value,
            "recoverable": self.recoverable,
            "message": self.message(),
            "failed_storage_id": self.failed_storage_id,
            "source": self.source.to_dict() if self.source else None,
            "target": self.target.to_dict() if self.target else None,
        }


def _default_jitter(seconds: float) -> float:
    span = max(1.0, seconds * 0.1)
    return seconds + random.uniform(-span, span)


def _default_clock() -> datetime:
    return datetime.now()


def _unescape_mountinfo_field(value: str) -> str:
    """解析 mountinfo 的八进制转义（空格 \\040、制表 \\011、换行 \\012、反斜杠 \\134）。"""
    if "\\" not in value:
        return value
    out: List[str] = []
    i = 0
    length = len(value)
    while i < length:
        ch = value[i]
        if ch == "\\" and i + 3 < length and value[i + 1:i + 4].isdigit():
            try:
                out.append(chr(int(value[i + 1:i + 4], 8)))
                i += 4
                continue
            except ValueError:
                pass
        out.append(ch)
        i += 1
    return "".join(out)


def parse_mountinfo(text: str) -> List[dict]:
    """解析 /proc/self/mountinfo 文本，返回挂载点、来源与文件系统类型。"""
    mounts: List[dict] = []
    for raw_line in text.splitlines():
        line = raw_line.strip()
        if not line:
            continue
        parts = line.split(" - ", 1)
        if len(parts) != 2:
            continue
        fields = parts[0].split()
        if len(fields) < 5:
            continue
        tail = parts[1].split()
        if len(tail) < 2:
            continue
        mounts.append({
            "mount_point": _unescape_mountinfo_field(fields[4]),
            "fstype": _unescape_mountinfo_field(tail[0]),
            "source": _unescape_mountinfo_field(tail[1]),
        })
    return mounts


def _is_posix_path(path: str) -> bool:
    """以 / 开头的路径按 POSIX 语义处理（测试可在 Windows 上注入 Linux 挂载表）。"""
    return isinstance(path, str) and path.startswith("/")


def _normalize(path: str) -> str:
    if _is_posix_path(path):
        return posixpath.normpath(path)
    try:
        return os.path.normpath(os.path.abspath(path))
    except Exception:
        return path


def _dirname(path: str) -> str:
    if _is_posix_path(path):
        return posixpath.dirname(path)
    return os.path.dirname(path)


def _is_root_path(path: str) -> bool:
    return path == "/" or path == "\\"


def _is_within(child: str, parent: str) -> bool:
    """判断 child 是否等于 parent 或位于其下（按路径边界，避免 /a/bc 命中 /a/b）。"""
    child_n = _normalize(child)
    parent_n = _normalize(parent)
    if child_n == parent_n:
        return True
    if _is_root_path(parent_n):
        return True
    sep = "/" if _is_posix_path(parent_n) else os.sep
    prefix = parent_n if parent_n.endswith(sep) else parent_n + sep
    return child_n.startswith(prefix)


def find_mount_point(path: str, mounts: List[dict]) -> Optional[dict]:
    """返回覆盖 path 的最长前缀挂载项。"""
    best: Optional[dict] = None
    best_len = -1
    for mount in mounts:
        mp = mount.get("mount_point")
        if not mp:
            continue
        if _is_within(path, mp) and len(_normalize(mp)) > best_len:
            best = mount
            best_len = len(_normalize(mp))
    return best


def nearest_existing_ancestor(path: str) -> Optional[str]:
    """向上查找最近存在的祖先目录（用于尚未创建的目标路径）。"""
    norm = _normalize(path)
    current = _dirname(norm)
    seen = set()
    while current and current not in seen:
        seen.add(current)
        try:
            if os.path.exists(current):
                return current
        except OSError:
            return None
        parent = _dirname(current)
        if parent == current:
            break
        current = parent
    return None


def classify_os_error(exc: BaseException) -> Tuple[ErrorCode, bool]:
    """把异常归类为 ErrorCode，并给出是否可恢复。"""
    if isinstance(exc, PermissionError):
        return ErrorCode.PERMISSION_DENIED, False
    if isinstance(exc, FileNotFoundError):
        return ErrorCode.PATH_INVALID, False
    if isinstance(exc, (TimeoutError, socket.timeout)):
        return ErrorCode.NETWORK_TIMEOUT, True
    if isinstance(exc, OSError):
        winerror = getattr(exc, "winerror", None)
        if winerror in _WIN_RECOVERABLE:
            return ErrorCode.REMOTE_UNAVAILABLE, True
        code = getattr(exc, "errno", None)
        if code in _POSIX_RECOVERABLE_ERRNOS:
            return ErrorCode.REMOTE_UNAVAILABLE, True
        if code == errno.EROFS:
            return ErrorCode.READ_ONLY_FS, False
        if code in (errno.ENOSPC, getattr(errno, "EDQUOT", -1)):
            return ErrorCode.DISK_FULL, False
        if code in (errno.EACCES, errno.EPERM):
            return ErrorCode.PERMISSION_DENIED, False
        if code in (errno.ENOENT, errno.ENOTDIR):
            return ErrorCode.PATH_INVALID, False
        if code in (errno.EIO, errno.ESTALE, errno.ENOTCONN):
            return ErrorCode.REMOTE_UNAVAILABLE, True
    return ErrorCode.UNKNOWN, False


def _format_error(exc: BaseException) -> str:
    text = str(exc).strip()
    if not text:
        text = exc.__class__.__name__
    return text[:300]


class StorageHealthManager:
    """按存储维度维护健康快照与退避计数。"""

    BACKOFF_STEPS = [30, 60, 300, 900, 1800]
    MAX_BACKOFF = 1800
    MOUNTINFO_TTL = 5.0

    def __init__(
        self,
        mountinfo_reader: Optional[Callable[[], str]] = None,
        jitter_fn: Optional[Callable[[float], float]] = None,
        clock: Optional[Callable[[], datetime]] = None,
        probe_lock_timeout: float = 2.0,
    ):
        self._mountinfo_reader = mountinfo_reader
        self._jitter_fn = jitter_fn or _default_jitter
        self._clock = clock or _default_clock
        self._probe_lock_timeout = float(probe_lock_timeout)

        self._locks: Dict[str, threading.Lock] = {}
        self._lock_guard = threading.Lock()
        self._cache: Dict[str, ProbeResult] = {}
        self._failures: Dict[str, int] = {}
        self._state: Dict[str, StorageState] = {}
        self._cache_lock = threading.RLock()
        self._mounts_cache: Optional[List[dict]] = None
        self._mounts_ts = 0.0

    # ------------------------------------------------------------------ 内部

    def _get_lock(self, storage_id: str) -> threading.Lock:
        with self._lock_guard:
            lock = self._locks.get(storage_id)
            if lock is None:
                lock = threading.Lock()
                self._locks[storage_id] = lock
            return lock

    def _load_mounts(self) -> Optional[List[dict]]:
        now = time.monotonic()
        if self._mounts_cache is not None and (now - self._mounts_ts) < self.MOUNTINFO_TTL:
            return self._mounts_cache

        text: Optional[str] = None
        if self._mountinfo_reader is not None:
            try:
                text = self._mountinfo_reader()
            except Exception:
                text = None
        elif os.name == "posix" and os.path.exists("/proc/self/mountinfo"):
            try:
                with open("/proc/self/mountinfo", "r", encoding="utf-8", errors="replace") as fh:
                    text = fh.read()
            except OSError:
                text = None

        if text is None:
            return None

        mounts = parse_mountinfo(text)
        self._mounts_cache = mounts
        self._mounts_ts = now
        return mounts

    def _now_iso(self) -> str:
        return self._clock().isoformat()

    def _finish(self, result: ProbeResult, storage_id: str) -> ProbeResult:
        result.storage_id = storage_id
        with self._cache_lock:
            self._cache[storage_id] = result
            if result.healthy:
                self._state[storage_id] = StorageState.HEALTHY
            elif result.recoverable:
                self._state[storage_id] = StorageState.OFFLINE
            else:
                self._state[storage_id] = StorageState.ERROR
        return result

    # ------------------------------------------------------------------ 探测

    def probe_local_path(
        self,
        path: str,
        require_mount: bool = False,
        expected_marker: Optional[str] = None,
        expected_mount_source: Optional[str] = None,
        storage_id: Optional[str] = None,
        allow_missing: bool = False,
    ) -> ProbeResult:
        """探测一个本地路径当前是否可安全读写。

        注意：探测过程绝不创建目录、文件或标识，避免破坏现场。

        Args:
            allow_missing: 路径尚不存在时是否视为可用（仅用于未开启挂载检查的目标目录，
                交由执行阶段的 mkdir 创建）。开启挂载检查时绝不允许。
        """
        storage_key = storage_id or _normalize(path)
        started = time.monotonic()
        lock = self._get_lock(storage_key)

        # 同一存储只允许一个探测者；拿不到锁就复用最近一次快照
        if not lock.acquire(timeout=self._probe_lock_timeout):
            with self._cache_lock:
                cached = self._cache.get(storage_key)
            if cached is not None:
                return cached
            return self._finish(ProbeResult(
                healthy=False,
                path=path,
                code=ErrorCode.UNKNOWN,
                message="探测进行中",
                recoverable=True,
                checked_at=self._now_iso(),
            ), storage_key)

        try:
            result = self._probe_locked(
                path,
                require_mount=require_mount,
                expected_marker=expected_marker,
                expected_mount_source=expected_mount_source,
                allow_missing=allow_missing,
            )
            result.elapsed_ms = int((time.monotonic() - started) * 1000)
            result.checked_at = self._now_iso()
            return self._finish(result, storage_key)
        finally:
            lock.release()

    def _probe_locked(
        self,
        path: str,
        require_mount: bool,
        expected_marker: Optional[str],
        expected_mount_source: Optional[str],
        allow_missing: bool,
    ) -> ProbeResult:
        target = Path(path)

        # 1. 存在性与类型
        try:
            st = os.stat(str(target))
        except OSError as exc:
            code, recoverable = classify_os_error(exc)
            if code == ErrorCode.PATH_INVALID:
                if require_mount:
                    return ProbeResult(
                        healthy=False,
                        path=str(path),
                        code=ErrorCode.MOUNT_DISCONNECTED,
                        message="挂载路径不存在，挂载点可能已断开",
                        recoverable=True,
                    )
                if allow_missing:
                    return self._probe_nearest_ancestor(path, exc)
            return ProbeResult(
                healthy=False,
                path=str(path),
                code=code,
                message=_format_error(exc),
                recoverable=recoverable,
            )

        if not stat_module.S_ISDIR(st.st_mode):
            return ProbeResult(
                healthy=False,
                path=str(path),
                code=ErrorCode.PATH_INVALID,
                message="路径不是目录",
                recoverable=False,
            )

        # 2. 基本权限（POSIX 才有可靠语义）
        if os.name == "posix" and not os.access(str(target), os.R_OK | os.X_OK):
            return ProbeResult(
                healthy=False,
                path=str(path),
                code=ErrorCode.PERMISSION_DENIED,
                message="目录不可读或不可进入",
                recoverable=False,
            )

        # 3. 挂载身份
        mounts = self._load_mounts()
        mount_point: Optional[str] = None
        mount_source: Optional[str] = None

        if mounts is not None:
            mount_info = find_mount_point(str(target), mounts)
            if mount_info:
                mount_point = mount_info.get("mount_point")
                mount_source = mount_info.get("source")

            if require_mount and mount_point is not None and _is_root_path(_normalize(mount_point)):
                return ProbeResult(
                    healthy=False,
                    path=str(path),
                    code=ErrorCode.MOUNT_DISCONNECTED,
                    message="路径已回落到根文件系统，挂载点未挂载",
                    recoverable=True,
                    mount_point=mount_point,
                    mount_source=mount_source,
                )

            if expected_mount_source and mount_source and mount_source != expected_mount_source:
                return ProbeResult(
                    healthy=False,
                    path=str(path),
                    code=ErrorCode.MOUNT_IDENTITY_MISMATCH,
                    message=f"挂载源不匹配（实际 {mount_source}，预期 {expected_mount_source}）",
                    recoverable=True,
                    mount_point=mount_point,
                    mount_source=mount_source,
                )

            if require_mount and not expected_marker and mount_point and not _mount_root_has_entries(mount_point):
                return ProbeResult(
                    healthy=False,
                    path=str(path),
                    code=ErrorCode.MOUNT_EMPTY_ROOT,
                    message="挂载根为空，疑似挂载失败后留下的空目录",
                    recoverable=True,
                    mount_point=mount_point,
                    mount_source=mount_source,
                )

        # 4. 管理员预置标识（绝不创建）
        if expected_marker:
            candidates = [target / expected_marker]
            if mount_point:
                root_candidate = Path(mount_point) / expected_marker
                if _normalize(str(root_candidate)) != _normalize(str(candidates[0])):
                    candidates.append(root_candidate)
            if not any(c.exists() for c in candidates):
                return ProbeResult(
                    healthy=False,
                    path=str(path),
                    code=ErrorCode.MOUNT_EMPTY_ROOT,
                    message=f"挂载标识不存在: {expected_marker}",
                    recoverable=True,
                    mount_point=mount_point,
                    mount_source=mount_source,
                )

        return ProbeResult(
            healthy=True,
            path=str(path),
            code=ErrorCode.UNKNOWN,
            message="正常",
            recoverable=False,
            mount_point=mount_point,
            mount_source=mount_source,
        )

    def _probe_nearest_ancestor(self, path: str, original: OSError) -> ProbeResult:
        """目标尚未创建时，检查最近存在的祖先目录是否可写。"""
        ancestor = nearest_existing_ancestor(path)
        if not ancestor:
            return ProbeResult(
                healthy=False,
                path=path,
                code=ErrorCode.PATH_INVALID,
                message=_format_error(original),
                recoverable=False,
            )
        try:
            st = os.stat(ancestor)
            if not stat_module.S_ISDIR(st.st_mode):
                return ProbeResult(
                    healthy=False,
                    path=path,
                    code=ErrorCode.PATH_INVALID,
                    message=f"上级路径不是目录: {ancestor}",
                    recoverable=False,
                )
            if os.name == "posix" and not os.access(ancestor, os.W_OK | os.X_OK):
                return ProbeResult(
                    healthy=False,
                    path=path,
                    code=ErrorCode.PERMISSION_DENIED,
                    message=f"上级目录不可写: {ancestor}",
                    recoverable=False,
                )
        except OSError as exc:
            code, recoverable = classify_os_error(exc)
            return ProbeResult(
                healthy=False,
                path=path,
                code=code,
                message=_format_error(exc),
                recoverable=recoverable,
            )

        return ProbeResult(
            healthy=True,
            path=path,
            code=ErrorCode.UNKNOWN,
            message=f"目标尚未创建，执行时创建（上级: {ancestor}）",
            recoverable=False,
        )

    def probe_task(self, task, include_target: bool = True) -> TaskProbe:
        """按任务配置分别探测源与本地目标。

        只有 mount_check_target 指定的那一侧才做挂载身份检查，
        另一侧仅做基础存在/权限检查，避免把标识文件要求套到普通目录。
        """
        source_path = getattr(task, "source_path", "") or ""
        target_path = getattr(task, "target_path", "") or ""
        explicit_id = (getattr(task, "storage_id", None) or "").strip() or None
        base_id = explicit_id or source_path or getattr(task, "id", "")

        require = bool(getattr(task, "require_mount_check", False))
        mode = (getattr(task, "mount_check_target", "TARGET") or "TARGET").upper()
        if mode not in {"TARGET", "SOURCE", "BOTH"}:
            mode = "TARGET"

        target_type = (getattr(task, "target_type", "LOCAL") or "LOCAL").upper()
        check_source = require and mode in ("SOURCE", "BOTH")
        check_target = require and mode in ("TARGET", "BOTH") and target_type == "LOCAL"

        marker = getattr(task, "expected_mount_marker", None) or None
        expected_source = getattr(task, "expected_mount_source", None) or None

        # storage_id 键：开启挂载检查的一侧使用任务配置的分组 ID，另一侧用真实路径
        if explicit_id and require and mode == "BOTH":
            source_key = f"{explicit_id}:source"
            target_key = f"{explicit_id}:target"
        elif explicit_id and check_source:
            source_key = explicit_id
            target_key = _normalize(target_path)
        elif explicit_id and check_target:
            source_key = _normalize(source_path)
            target_key = explicit_id
        else:
            source_key = _normalize(source_path)
            target_key = _normalize(target_path)

        source = self.probe_local_path(
            source_path,
            require_mount=check_source,
            expected_marker=marker if check_source else None,
            expected_mount_source=expected_source if check_source else None,
            storage_id=source_key,
            allow_missing=False,
        )

        target: Optional[ProbeResult] = None
        if include_target and target_type == "LOCAL" and target_path:
            target = self.probe_local_path(
                target_path,
                require_mount=check_target,
                expected_marker=marker if check_target else None,
                expected_mount_source=expected_source if check_target else None,
                storage_id=target_key,
                allow_missing=not check_target,
            )

        healthy = source.healthy and (target is None or target.healthy)
        return TaskProbe(
            healthy=healthy,
            storage_id=base_id,
            source=source,
            target=target,
        )

    # ------------------------------------------------------------------ 退避

    def next_backoff_seconds(self, failures: int) -> float:
        if failures <= 0:
            return 0.0
        index = min(failures - 1, len(self.BACKOFF_STEPS) - 1)
        base = float(self.BACKOFF_STEPS[index])
        value = self._jitter_fn(base)
        return max(1.0, min(value, float(self.MAX_BACKOFF) * 1.1))

    def record_failure(self, storage_id: str, code: ErrorCode, message: str = "") -> float:
        """记录一次失败并返回下一次重试延迟（秒）。"""
        recoverable = code in RECOVERABLE_CODES
        with self._cache_lock:
            failures = self._failures.get(storage_id, 0) + 1
            self._failures[storage_id] = failures
            self._state[storage_id] = StorageState.OFFLINE if recoverable else StorageState.ERROR
            current = self._cache.get(storage_id)
            base = current or ProbeResult(healthy=False, path=storage_id, storage_id=storage_id)
            self._cache[storage_id] = replace(
                base,
                healthy=False,
                code=code,
                message=message or base.message,
                recoverable=recoverable,
                storage_id=storage_id,
            )
        return self.next_backoff_seconds(failures)

    def record_success(self, storage_id: str) -> None:
        with self._cache_lock:
            self._failures[storage_id] = 0
            self._state[storage_id] = StorageState.HEALTHY
            current = self._cache.get(storage_id)
            if current is not None:
                self._cache[storage_id] = replace(
                    current,
                    healthy=True,
                    code=ErrorCode.UNKNOWN,
                    message="正常",
                    recoverable=False,
                    checked_at=self._now_iso(),
                    storage_id=storage_id,
                )

    def get_failures(self, storage_id: str) -> int:
        with self._cache_lock:
            return self._failures.get(storage_id, 0)

    def get_snapshot(self) -> List[dict]:
        with self._cache_lock:
            items: List[dict] = []
            for storage_id, result in self._cache.items():
                state = self._state.get(storage_id, StorageState.HEALTHY)
                items.append({
                    "storage_id": storage_id,
                    "state": state.value,
                    "failures": self._failures.get(storage_id, 0),
                    **result.to_dict(),
                })
            return items

    def reset(self) -> None:
        with self._cache_lock:
            self._cache.clear()
            self._failures.clear()
            self._state.clear()
        self._mounts_cache = None
        self._mounts_ts = 0.0


def _mount_root_has_entries(mount_point: str) -> bool:
    try:
        with os.scandir(mount_point) as it:
            for _ in it:
                return True
        return False
    except OSError:
        # 无法列举时不要误报挂载失败
        return True
