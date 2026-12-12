"""跨存储并发隔离与执行槽位管理。

目标：不同存储（盘符/挂载点）可以并行，同一存储或路径重叠的任务必须串行；
子进程心跳超时后隔离该存储，避免内核态假死拖住其他存储。
"""

import os
import posixpath
import threading
import time
from typing import Any, Optional


def _normalize_local(path: str) -> str:
    return os.path.normcase(os.path.realpath(os.path.abspath(str(path))))


def paths_overlap(path_a: Optional[str], path_b: Optional[str],
                  is_remote: bool = False) -> bool:
    """判断两个路径是否相同或互为上下级；空路径视为不重叠。"""
    if not path_a or not path_b:
        return False

    if is_remote:
        left = posixpath.normpath("/" + str(path_a).strip("/"))
        right = posixpath.normpath("/" + str(path_b).strip("/"))
        if left == right:
            return True
        if left == "/" or right == "/":
            return True
        return left.startswith(right + "/") or right.startswith(left + "/")

    try:
        left = _normalize_local(path_a)
        right = _normalize_local(path_b)
        common = os.path.commonpath([left, right])
        return common in (left, right)
    except ValueError:
        # Windows 跨盘符无法比较公共前缀
        return False
    except Exception:
        # 路径解析异常时保守判定为重叠，宁可串行也不并发写
        return True


class ExecutionPool:
    """执行槽位与存储隔离状态（线程安全）。"""

    def __init__(self, max_workers: int = 2, max_stuck_processes: int = 4):
        self._lock = threading.RLock()
        self.max_workers = self._clamp_workers(max_workers)
        self.max_stuck_processes = max(1, int(max_stuck_processes))
        self._active: dict[str, dict[str, Any]] = {}
        self._isolated: dict[str, dict[str, Any]] = {}
        self._stuck: list[dict[str, Any]] = []
        self._last_storage_id: Optional[str] = None

    @staticmethod
    def _clamp_workers(value: Any) -> int:
        try:
            number = int(value)
        except (TypeError, ValueError):
            number = 2
        return max(1, min(4, number))

    def set_max_workers(self, value: Any):
        with self._lock:
            self.max_workers = self._clamp_workers(value)

    # ---------- 存储隔离 ----------

    def is_storage_isolated(self, storage_id: Optional[str]) -> bool:
        if not storage_id:
            return False
        with self._lock:
            return storage_id in self._isolated

    def isolate_storage(self, storage_id: Optional[str], reason: str = ""):
        if not storage_id:
            return
        with self._lock:
            self._isolated[storage_id] = {
                "reason": reason or "",
                "isolated_at": time.time(),
            }

    def clear_storage_isolation(self, storage_id: Optional[str]):
        if not storage_id:
            return
        with self._lock:
            self._isolated.pop(storage_id, None)

    # ---------- 残留进程 ----------

    def record_stuck_process(self, storage_id: Optional[str], pid: Optional[int],
                             reason: str = ""):
        with self._lock:
            self._stuck.append({
                "storage_id": storage_id or "",
                "pid": pid,
                "reason": reason or "",
                "recorded_at": time.time(),
            })

    def stuck_process_count(self) -> int:
        with self._lock:
            return len(self._stuck)

    def can_spawn_process(self) -> bool:
        return self.stuck_process_count() < self.max_stuck_processes

    # ---------- 槽位 ----------

    def try_acquire(self, task_id: str, storage_id: str,
                    write_paths: Optional[list[str]] = None,
                    is_remote: bool = False,
                    read_paths: Optional[list[str]] = None) -> tuple[bool, str]:
        """申请执行槽位，返回 (是否成功, 原因码)。"""
        write_list = [p for p in (write_paths or []) if p]
        read_list = [p for p in (read_paths or []) if p]
        remote = bool(is_remote)

        with self._lock:
            if storage_id and storage_id in self._isolated:
                return False, "STORAGE_ISOLATED"
            if task_id in self._active:
                return False, "ALREADY_ACTIVE"
            if storage_id:
                for active in self._active.values():
                    if active["storage_id"] == storage_id:
                        return False, "STORAGE_BUSY"
            if len(self._active) >= self.max_workers:
                return False, "POOL_BUSY"

            for active in self._active.values():
                if bool(active["is_remote"]) != remote:
                    continue
                old_write = active["write_paths"]
                old_read = active["read_paths"]

                for new_path in write_list:
                    for old_path in old_write + old_read:
                        if paths_overlap(new_path, old_path, remote):
                            return False, "PATH_CONFLICT"
                for new_path in read_list:
                    for old_path in old_write:
                        if paths_overlap(new_path, old_path, remote):
                            return False, "PATH_CONFLICT"

            self._active[task_id] = {
                "storage_id": storage_id or "",
                "write_paths": write_list,
                "read_paths": read_list,
                "is_remote": remote,
                "started_at": time.time(),
            }
            if storage_id:
                self._last_storage_id = storage_id
            return True, "OK"

    def release(self, task_id: str):
        with self._lock:
            self._active.pop(task_id, None)

    def pick_next_index(self, candidates: list[dict]) -> Optional[int]:
        """优先挑选与上次派发不同存储的候选项，避免单存储饿死其他存储。"""
        if not candidates:
            return None
        with self._lock:
            last_storage = self._last_storage_id
        for index, item in enumerate(candidates):
            if item.get("storage_id") != last_storage:
                return index
        return 0

    def get_snapshot(self) -> dict:
        with self._lock:
            active_tasks = [
                {
                    "task_id": task_id,
                    "storage_id": item["storage_id"],
                    "started_at": item["started_at"],
                    "is_remote": item["is_remote"],
                }
                for task_id, item in self._active.items()
            ]
            isolated = {
                storage_id: dict(info)
                for storage_id, info in self._isolated.items()
            }
            return {
                "max_workers": self.max_workers,
                "active_count": len(self._active),
                "active_tasks": active_tasks,
                "isolated_storages": isolated,
                "stuck_process_count": len(self._stuck),
                "max_stuck_processes": self.max_stuck_processes,
            }
