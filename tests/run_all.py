"""统一测试入口。

以子进程方式串行执行 tests/ 目录下的全部测试脚本，任一失败则整体失败。
之所以不用 unittest discover：既有测试脚本是裸 assert + main() 形式，
不是 unittest TestCase，discover 会报告 0 个用例。

用法:
    python tests/run_all.py            # 运行全部
    python tests/run_all.py v063 v064  # 只运行文件名包含这些关键字的脚本
"""
from __future__ import annotations

import subprocess
import sys
import time
from pathlib import Path

TESTS_DIR = Path(__file__).resolve().parent
ROOT_DIR = TESTS_DIR.parent


def discover_scripts() -> list[Path]:
    """返回按文件名排序的测试脚本列表（排除本文件与 __init__）。"""
    scripts = []
    for path in sorted(TESTS_DIR.glob("test_*.py")):
        if path.name == Path(__file__).name:
            continue
        scripts.append(path)
    return scripts


def run_script(path: Path) -> tuple[bool, float, str]:
    started = time.monotonic()
    env = dict(**__import__("os").environ)
    env.setdefault("PYTHONIOENCODING", "utf-8")
    env.setdefault("PYTHONUTF8", "1")
    proc = subprocess.run(
        [sys.executable, str(path)],
        cwd=str(ROOT_DIR),
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        env=env,
    )
    elapsed = time.monotonic() - started
    output = (proc.stdout or "") + (proc.stderr or "")
    return proc.returncode == 0, elapsed, output


def main(argv: list[str]) -> int:
    filters = [item.lower() for item in argv[1:] if not item.startswith("-")]
    scripts = discover_scripts()
    if filters:
        scripts = [p for p in scripts if any(f in p.name.lower() for f in filters)]
    if not scripts:
        print("[run_all] 未找到匹配的测试脚本")
        return 1

    print(f"[run_all] 共 {len(scripts)} 个测试脚本, 解释器: {sys.executable}")
    failures: list[tuple[str, str]] = []
    total_started = time.monotonic()
    for index, path in enumerate(scripts, start=1):
        print(f"\n===== [{index}/{len(scripts)}] {path.name} =====", flush=True)
        ok, elapsed, output = run_script(path)
        # 输出过长的只保留尾部，避免刷屏
        text = output.strip()
        if len(text) > 8000:
            text = "...(前部省略)...\n" + text[-8000:]
        if text:
            print(text)
        status = "PASS" if ok else "FAIL"
        print(f"----- {path.name}: {status} ({elapsed:.2f}s) -----", flush=True)
        if not ok:
            failures.append((path.name, output))

    total_elapsed = time.monotonic() - total_started
    print("\n" + "=" * 60)
    if failures:
        print(f"[run_all] 失败 {len(failures)}/{len(scripts)} 个脚本, 总耗时 {total_elapsed:.2f}s")
        for name, _ in failures:
            print(f"  - FAIL {name}")
        return 1
    print(f"[run_all] 全部通过 {len(scripts)}/{len(scripts)} 个脚本, 总耗时 {total_elapsed:.2f}s")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
