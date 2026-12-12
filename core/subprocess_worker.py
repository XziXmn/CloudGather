"""同步子进程：JSON-Lines 心跳与结果回传。

父进程通过 ``run_sync_in_subprocess`` 启动，子进程只做文件同步，绝不访问 SQLite。
"""

import json
import os
import subprocess
import sys
import threading
import time
from pathlib import Path
from typing import Callable, Optional

PROJECT_ROOT = Path(__file__).resolve().parents[1]
HEARTBEAT_INTERVAL = 0.5
Emit = Callable[[dict], None]


class WorkerStuckError(RuntimeError):
    """子进程心跳超时（通常是挂载点内核态假死）。"""

    def __init__(self, storage_id: str, pid: Optional[int], elapsed: float,
                 message: Optional[str] = None):
        self.storage_id = storage_id
        self.pid = pid
        self.elapsed = elapsed
        super().__init__(
            message
            or f"同步子进程心跳超时: storage={storage_id}, pid={pid}, {elapsed:.1f}s 无心跳"
        )


def run_worker_once(payload: dict, emit: Emit) -> dict:
    """在子进程内执行一次目录同步，通过 emit 回传事件。"""
    from core.worker import FileSyncer

    stop_event = threading.Event()
    heartbeat_thread: Optional[threading.Thread] = None

    def heartbeat_loop():
        while not stop_event.wait(HEARTBEAT_INTERVAL):
            try:
                emit({"type": "heartbeat", "ts": time.time()})
            except Exception:
                return

    debug_hang = payload.get("debug_hang_seconds")
    if debug_hang:
        # 模拟挂载点内核态假死：不发送任何心跳
        time.sleep(float(debug_hang))
    else:
        heartbeat_thread = threading.Thread(
            target=heartbeat_loop, daemon=True, name="WorkerHeartbeat"
        )
        heartbeat_thread.start()

    try:
        syncer = FileSyncer(
            source_dir=payload["source_dir"],
            target_dir=payload["target_dir"],
            task_id=None,
            db=None,
        )
        delay = payload.get("stability_check_delay")
        if delay is not None:
            syncer.STABILITY_CHECK_DELAY = max(0.0, float(delay))

        def on_log(message):
            emit({"type": "log", "message": str(message)})

        def on_progress(stats):
            emit({"type": "progress", "stats": dict(stats or {})})

        def on_file_result(source_file, target_file, result):
            emit({
                "type": "file_result",
                "source": str(source_file),
                "target": str(target_file),
                "result": result,
            })

        stats = syncer.sync_directory(
            overwrite_existing=bool(payload.get("overwrite_existing", False)),
            rule_not_exists=bool(payload.get("rule_not_exists", False)),
            rule_size_diff=bool(payload.get("rule_size_diff", False)),
            rule_mtime_newer=bool(payload.get("rule_mtime_newer", False)),
            thread_count=int(payload.get("thread_count", 1) or 1),
            log_callback=on_log,
            progress_callback=on_progress,
            size_min_bytes=payload.get("size_min_bytes"),
            size_max_bytes=payload.get("size_max_bytes"),
            suffix_mode=payload.get("suffix_mode", "NONE"),
            suffix_list=payload.get("suffix_list"),
            file_result_callback=on_file_result,
            retry_count=int(payload.get("retry_count", 0) or 0),
            copy_mode=payload.get("copy_mode", "COPY"),
        )
        emit({"type": "done", "stats": stats})
        return stats
    except Exception as exc:
        emit({
            "type": "error",
            "error_type": type(exc).__name__,
            "message": str(exc),
            "errno": getattr(exc, "errno", None),
        })
        raise
    finally:
        stop_event.set()
        if heartbeat_thread is not None:
            heartbeat_thread.join(timeout=2.0)


def _emit_locked(obj: dict, lock: threading.Lock):
    line = json.dumps(obj, ensure_ascii=False)
    with lock:
        sys.stdout.write(line + "\n")
        sys.stdout.flush()


def _terminate(proc: subprocess.Popen, grace: float = 1.0):
    if proc.poll() is not None:
        return
    try:
        proc.terminate()
    except Exception:
        pass
    try:
        proc.wait(timeout=grace)
        return
    except Exception:
        pass
    try:
        proc.kill()
    except Exception:
        pass
    try:
        proc.wait(timeout=2.0)
    except Exception:
        pass


def run_sync_in_subprocess(payload: dict,
                           on_progress: Optional[Callable[[dict], None]] = None,
                           on_log: Optional[Callable[[str], None]] = None,
                           on_file_result: Optional[Callable[[str, str, str], None]] = None,
                           heartbeat_timeout: float = 30.0,
                           storage_id: str = "",
                           python_executable: Optional[str] = None) -> dict:
    """启动同步子进程并等待完成；心跳超时会终止进程并抛 WorkerStuckError。"""
    executable = python_executable or sys.executable
    env = dict(os.environ)
    env["PYTHONIOENCODING"] = "utf-8"
    env["PYTHONUTF8"] = "1"

    proc = subprocess.Popen(
        [executable, "-m", "core.subprocess_worker"],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        encoding="utf-8",
        errors="replace",
        cwd=str(PROJECT_ROOT),
        env=env,
    )

    state: dict = {"done": None, "error": None, "settled": False}
    state_lock = threading.Lock()
    eof_event = threading.Event()
    last_heartbeat = [time.monotonic()]
    stderr_lines: list[str] = []

    def settle(**kwargs):
        with state_lock:
            if state["settled"]:
                return
            state.update(kwargs)
            state["settled"] = True
        eof_event.set()

    def reader():
        try:
            for line in proc.stdout:
                line = line.strip()
                if not line:
                    continue
                try:
                    message = json.loads(line)
                except (TypeError, ValueError):
                    continue
                kind = message.get("type")
                last_heartbeat[0] = time.monotonic()
                if kind == "heartbeat":
                    continue
                if kind == "log" and on_log:
                    try:
                        on_log(message.get("message", ""))
                    except Exception:
                        pass
                elif kind == "progress" and on_progress:
                    try:
                        on_progress(message.get("stats") or {})
                    except Exception:
                        pass
                elif kind == "file_result" and on_file_result:
                    try:
                        on_file_result(
                            message.get("source", ""),
                            message.get("target", ""),
                            message.get("result", ""),
                        )
                    except Exception:
                        pass
                elif kind == "done":
                    settle(done=message.get("stats") or {})
                elif kind == "error":
                    settle(error=message)
        except Exception:
            pass
        finally:
            eof_event.set()

    def stderr_reader():
        try:
            for line in proc.stderr:
                if len(stderr_lines) < 200:
                    stderr_lines.append(line.rstrip())
        except Exception:
            pass

    def stdin_writer():
        try:
            proc.stdin.write(json.dumps(payload, ensure_ascii=False))
            proc.stdin.close()
        except Exception:
            pass

    out_thread = threading.Thread(target=reader, daemon=True, name="SubprocessWorkerReader")
    err_thread = threading.Thread(target=stderr_reader, daemon=True, name="SubprocessWorkerStderr")
    in_thread = threading.Thread(target=stdin_writer, daemon=True, name="SubprocessWorkerStdin")
    out_thread.start()
    err_thread.start()
    in_thread.start()

    timeout = max(0.1, float(heartbeat_timeout))
    try:
        while not eof_event.wait(timeout=0.1):
            elapsed = time.monotonic() - last_heartbeat[0]
            if elapsed > timeout:
                _terminate(proc)
                raise WorkerStuckError(storage_id, proc.pid, elapsed)
        try:
            proc.wait(timeout=5.0)
        except subprocess.TimeoutExpired:
            _terminate(proc)
            raise RuntimeError("同步子进程已输出结果但未退出")
    finally:
        if proc.poll() is None:
            _terminate(proc)
        for stream in (proc.stdin, proc.stdout, proc.stderr):
            try:
                if stream is not None:
                    stream.close()
            except Exception:
                pass
        for thread in (in_thread, out_thread, err_thread):
            try:
                thread.join(timeout=1.0)
            except Exception:
                pass

    with state_lock:
        done = state["done"]
        error = state["error"]

    if error:
        errno_value = error.get("errno")
        message = error.get("message") or "同步子进程失败"
        if errno_value:
            raise OSError(int(errno_value), message)
        raise RuntimeError(message)

    if done is None:
        detail = " | ".join(stderr_lines[-3:])[:500]
        suffix = f": {detail}" if detail else ""
        raise RuntimeError(f"同步子进程异常退出 (code={proc.returncode}){suffix}")

    return done


def main():
    raw = sys.stdin.read()
    try:
        payload = json.loads(raw or "{}")
    except ValueError as exc:
        sys.stderr.write(f"invalid payload: {exc}")
        raise SystemExit(2)

    lock = threading.Lock()
    try:
        run_worker_once(payload, lambda obj: _emit_locked(obj, lock))
    except Exception:
        raise SystemExit(1)


if __name__ == "__main__":
    main()
