"""任务日志路由。

替代原有全局 ``_current_task_id`` 的实现：原先多个任务并发时日志会串到
"当前任务"，甚至在任务结束后写进别的任务。新的 ``LogManager`` 采用
``threading.local`` 保存当前运行的 ``(task_id, run_id)``，并保证：

* 只有设置了上下文的线程才会把日志写入任务专属缓冲；
* 并发线程各自独立，不会互相覆盖；
* 缓冲有上限，避免长时间运行吃满内存。
"""

from __future__ import annotations

import threading
from datetime import datetime
from typing import Dict, List, Optional, Tuple


class LogManager:
    """线程安全的内存日志缓冲，按 task_id 路由。"""

    def __init__(self, max_logs: int = 500):
        self.max_logs = max(1, int(max_logs))
        self._lock = threading.Lock()
        self._buffers: Dict[str, List[str]] = {"general": []}
        self._local = threading.local()
        self.file_handler = None  # 由 main 注入，用于写入磁盘日志

    # ---------- 上下文 ----------

    def set_context(self, task_id: Optional[str], run_id: Optional[str] = None):
        """设置当前线程的任务上下文；传入 None 表示清除。"""
        self._local.context = (task_id, run_id) if task_id else None

    def clear_context(self):
        self._local.context = None

    def get_context(self) -> Optional[Tuple[str, Optional[str]]]:
        return getattr(self._local, "context", None)

    # ---------- 写入 ----------

    def attach_file_handler(self, file_handler):
        self.file_handler = file_handler
        path = getattr(file_handler, "baseFilename", None)
        if not path:
            return
        try:
            with open(path, "r", encoding="utf-8", errors="replace") as handle:
                lines = [
                    line.replace("\x00", "").rstrip("\r\n")
                    for line in handle.readlines()
                    if line.strip()
                ]
            if not lines:
                return
            tail = lines[-self.max_logs:]
            with self._lock:
                if not self._buffers.get("general"):
                    self._buffers["general"] = tail
        except OSError:
            pass

    def log(self, message: str):
        """记录一条日志：写入 general 缓冲、当前任务缓冲以及文件日志。"""
        timestamp = datetime.now().strftime("%Y-%m-%d %H:%M:%S")
        entry = f"[{timestamp}] {message}"

        if self.file_handler is not None:
            try:
                # 直接写入文件 handler，避免控制台刷屏
                import logging

                self.file_handler.handle(
                    logging.LogRecord(
                        name="cloudgather",
                        level=logging.INFO,
                        pathname="",
                        lineno=0,
                        msg=message,
                        args=(),
                        exc_info=None,
                    )
                )
            except Exception:
                pass

        context = self.get_context()
        with self._lock:
            self._append_locked("general", entry)
            if context:
                task_entry = entry
                if context[1]:
                    task_entry = f"[run:{str(context[1])[:8]}] {entry}"
                self._append_locked(context[0], task_entry)

    def log_for_task(self, task_id: str, message: str, run_id: Optional[str] = None):
        """显式写入指定任务的日志（不依赖线程上下文）。"""
        timestamp = datetime.now().strftime("%Y-%m-%d %H:%M:%S")
        entry = f"[{timestamp}] {message}"
        with self._lock:
            self._append_locked("general", entry)
            self._append_locked(task_id, entry)

    def _append_locked(self, key: str, entry: str):
        buffer = self._buffers.setdefault(key, [])
        buffer.append(entry)
        if len(buffer) > self.max_logs:
            del buffer[: len(buffer) - self.max_logs]

    # ---------- 读取 ----------

    def get_logs(self, task_id: str = "general") -> List[str]:
        with self._lock:
            return list(self._buffers.get(task_id, []))

    def clear(self, task_id: str = "general"):
        with self._lock:
            if task_id in self._buffers:
                self._buffers[task_id] = []

    def drop_task(self, task_id: str):
        """任务被删除时释放缓冲。"""
        with self._lock:
            self._buffers.pop(task_id, None)
