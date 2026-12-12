"""CloudGather 可复现同步基准。

用隔离临时目录构造混合文件集，覆盖 roadmap 要求的三个核心场景：
A. 首次同步（冷目标，rule_not_exists）
B. 零变化同步（必须零上传、目标 mtime 不变）
C. 1% 变更增量（修改 + 新增各约 1%）

每个场景结束后都做全量文件清单与字节内容校验；任一不一致以非 0 退出。
脚本不会写入项目 config/ 目录，也不访问网络。

用法：
    python tests/benchmark_sync.py --counts 1000 --rounds 3
    python tests/benchmark_sync.py --counts 1000,10000 --rounds 5 --output benchmark.json
"""

import argparse
import json
import platform
import sqlite3
import statistics
import sys
import tempfile
import time
import tracemalloc
from datetime import datetime
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import version
from core.database import Database
from core.worker import BATCH_LIMIT, FileSyncer


def write_bytes(path: Path, data: bytes) -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(data)
    return path


def make_payload(index: int, extension: str) -> bytes:
    """小元数据保持轻量，视频块随索引变化大小与内容。"""
    if extension in (".nfo", ".srt"):
        return (f"metadata-{index:05d}-" + "x" * (index % 160)).encode("utf-8")
    if extension == ".jpg":
        return bytes((index + offset) % 251 for offset in range(256 + index % 512))
    size = 1024 + (index % 4096)
    return bytes((index % 251,)) * size


def build_dataset(source_root: Path, count: int) -> list[Path]:
    files = []
    for index in range(count):
        extension = (".mkv", ".nfo", ".srt", ".jpg")[index % 4]
        parts = [f"show_{index % 17:02d}", f"season_{index % 5:02d}"]
        if index % 4 >= 2:
            parts.append(f"disc_{index % 3}")
        if index % 4 == 3:
            parts.append("extras")
        path = source_root.joinpath(*parts, f"item_{index:05d}{extension}")
        files.append(write_bytes(path, make_payload(index, extension)))
    return files


def verify_tree(source_root: Path, target_root: Path) -> list[str]:
    """逐文件核对目标是否存在、大小与字节内容完全一致。"""
    problems = []
    source_root = Path(source_root)
    target_root = Path(target_root)
    for path in sorted(source_root.rglob("*")):
        if not path.is_file():
            continue
        relative = path.relative_to(source_root)
        target = target_root / relative
        if not target.is_file():
            problems.append(f"缺失: {relative}")
            continue
        try:
            if target.stat().st_size != path.stat().st_size:
                problems.append(f"大小不一致: {relative}")
                continue
            if target.read_bytes() != path.read_bytes():
                problems.append(f"内容不一致: {relative}")
        except OSError as exc:
            problems.append(f"读取失败: {relative} - {exc}")
    return problems


def run_scenario(syncer: FileSyncer, **kwargs) -> tuple[dict, float, float]:
    tracemalloc.start()
    started = time.perf_counter()
    try:
        stats = syncer.sync_directory(**kwargs)
    finally:
        elapsed = time.perf_counter() - started
        _current, peak = tracemalloc.get_traced_memory()
        tracemalloc.stop()
    return stats, elapsed, peak / (1024 * 1024)


def count_file_cache(db: Database) -> int:
    try:
        with db.get_connection() as conn:
            row = conn.execute("SELECT COUNT(*) AS total FROM file_cache").fetchone()
            return int(row["total"]) if row is not None else 0
    except sqlite3.Error:
        return -1


def mtime_snapshot(root: Path) -> dict[str, int]:
    snapshot = {}
    root = Path(root)
    if not root.exists():
        return snapshot
    for path in sorted(root.rglob("*")):
        if path.is_file():
            try:
                snapshot[str(path.relative_to(root))] = path.stat().st_mtime_ns
            except OSError:
                snapshot[str(path.relative_to(root))] = -1
    return snapshot


def benchmark_count(count: int, rounds: int, work_root: Path, stability_delay: float) -> dict:
    round_reports = []
    failures = []

    for round_index in range(1, rounds + 1):
        round_root = work_root / f"count_{count}" / f"round_{round_index}"
        source_root = round_root / "source"
        target_root = round_root / "target"
        source_root.mkdir(parents=True, exist_ok=True)
        target_root.mkdir(parents=True, exist_ok=True)

        db_path = round_root / "bench.db"
        db = Database(str(db_path))
        task_id = f"bench_{count}_{round_index}"
        try:
            build_dataset(source_root, count)
            syncer = FileSyncer(
                source_dir=str(source_root),
                target_dir=str(target_root),
                task_id=task_id,
                db=db,
            )

            scenario_a, elapsed_a, peak_a = run_scenario(
                syncer, rule_not_exists=True, thread_count=1
            )
            problems_a = verify_tree(source_root, target_root)
            if problems_a:
                failures.extend(f"[{count}/R{round_index}/A] {item}" for item in problems_a)
            if scenario_a["success"] != count:
                failures.append(
                    f"[{count}/R{round_index}/A] success={scenario_a['success']} 预期 {count}"
                )

            before_mtimes = mtime_snapshot(target_root)
            scenario_b, elapsed_b, peak_b = run_scenario(
                syncer, rule_not_exists=True, thread_count=1
            )
            after_mtimes = mtime_snapshot(target_root)
            changed_targets = [
                key for key, value in before_mtimes.items()
                if after_mtimes.get(key) != value
            ]
            if scenario_b["success"] != 0:
                failures.append(
                    f"[{count}/R{round_index}/B] 零变化仍上传 {scenario_b['success']} 个"
                )
            if changed_targets:
                failures.append(
                    f"[{count}/R{round_index}/B] 零变化改写了目标: {changed_targets[:3]}"
                )
            problems_b = verify_tree(source_root, target_root)
            if problems_b:
                failures.extend(f"[{count}/R{round_index}/B] {item}" for item in problems_b)

            change_count = max(1, count // 100)
            existing_files = sorted(
                item for item in source_root.rglob("*") if item.is_file()
            )
            for offset in range(change_count):
                path = existing_files[offset % len(existing_files)]
                write_bytes(
                    path,
                    path.read_bytes() + b"-changed-" + bytes([(offset + 31) % 251]) * 17,
                )
            for index in range(change_count):
                extension = (".mkv", ".nfo", ".srt", ".jpg")[(index + 1) % 4]
                write_bytes(
                    source_root / "new_items" / f"new_{index:04d}{extension}",
                    make_payload(index + 104729, extension) + b"-new",
                )

            scenario_c, elapsed_c, peak_c = run_scenario(
                syncer,
                rule_not_exists=True,
                rule_size_diff=True,
                rule_mtime_newer=True,
                thread_count=1,
            )
            problems_c = verify_tree(source_root, target_root)
            if problems_c:
                failures.extend(f"[{count}/R{round_index}/C] {item}" for item in problems_c)
            expected_c = change_count * 2
            if scenario_c["success"] < expected_c:
                failures.append(
                    f"[{count}/R{round_index}/C] success={scenario_c['success']} 少于预期 {expected_c}"
                )

            round_reports.append({
                "round": round_index,
                "files": count,
                "first_sync": {
                    "elapsed_s": round(elapsed_a, 3),
                    "throughput_files_per_s": round(count / elapsed_a, 1) if elapsed_a else 0.0,
                    "peak_mib": round(peak_a, 3),
                    "stats": scenario_a,
                },
                "zero_change": {
                    "elapsed_s": round(elapsed_b, 3),
                    "throughput_files_per_s": round(count / elapsed_b, 1) if elapsed_b else 0.0,
                    "peak_mib": round(peak_b, 3),
                    "stats": scenario_b,
                },
                "one_percent_change": {
                    "elapsed_s": round(elapsed_c, 3),
                    "throughput_files_per_s": round(count / elapsed_c, 1) if elapsed_c else 0.0,
                    "peak_mib": round(peak_c, 3),
                    "expected_success": expected_c,
                    "stats": scenario_c,
                },
                "file_cache_rows": count_file_cache(db),
            })
        finally:
            db.close()

    def median_of(scenario: str, key: str) -> float:
        values = [item[scenario][key] for item in round_reports]
        return round(statistics.median(values), 3) if values else 0.0

    summary = {
        "files": count,
        "rounds": rounds,
        "median_elapsed_s": {
            "first_sync": median_of("first_sync", "elapsed_s"),
            "zero_change": median_of("zero_change", "elapsed_s"),
            "one_percent_change": median_of("one_percent_change", "elapsed_s"),
        },
        "median_throughput_files_per_s": {
            "first_sync": median_of("first_sync", "throughput_files_per_s"),
            "zero_change": median_of("zero_change", "throughput_files_per_s"),
            "one_percent_change": median_of("one_percent_change", "throughput_files_per_s"),
        },
        "median_peak_mib": {
            "first_sync": median_of("first_sync", "peak_mib"),
            "zero_change": median_of("zero_change", "peak_mib"),
            "one_percent_change": median_of("one_percent_change", "peak_mib"),
        },
        "verification": "PASS" if not failures else "FAIL",
    }
    return {
        "count": count,
        "rounds": round_reports,
        "summary": summary,
        "failures": failures,
    }


def print_count_report(report: dict):
    summary = report["summary"]
    print()
    print(f"=== {summary['files']} 个文件 / {summary['rounds']} 轮 ===")
    for label, key in (
        ("A 首次同步", "first_sync"),
        ("B 零变化  ", "zero_change"),
        ("C 1% 变更 ", "one_percent_change"),
    ):
        print(
            f"{label} 中位耗时 {summary['median_elapsed_s'][key]:>7.3f}s  "
            f"吞吐 {summary['median_throughput_files_per_s'][key]:>9.1f} files/s  "
            f"峰值 {summary['median_peak_mib'][key]:>7.3f} MiB"
        )
    print(f"校验结果: {summary['verification']}")
    for failure in report["failures"][:10]:
        print(f"  ✗ {failure}")
    if len(report["failures"]) > 10:
        print(f"  ... 另有 {len(report['failures']) - 10} 条失败")


def main() -> int:
    parser = argparse.ArgumentParser(description="CloudGather 同步基准")
    parser.add_argument("--counts", default="1000", help="逗号分隔的文件数量，默认 1000")
    parser.add_argument("--rounds", type=int, default=3, help="每个规模的轮数，默认 3")
    parser.add_argument(
        "--stability-delay",
        type=float,
        default=0.0,
        help="覆盖 FileSyncer.STABILITY_CHECK_DELAY（默认 0，便于可复现基准）",
    )
    parser.add_argument("--output", default=None, help="可选：把完整报告写入 JSON 文件")
    args = parser.parse_args()

    counts = []
    for chunk in str(args.counts).split(","):
        chunk = chunk.strip()
        if not chunk:
            continue
        value = int(chunk)
        if value <= 0:
            parser.error("--counts 必须是正整数")
        counts.append(value)
    if not counts:
        parser.error("--counts 不能为空")
    if args.rounds <= 0:
        parser.error("--rounds 必须大于 0")

    previous_delay = FileSyncer.STABILITY_CHECK_DELAY
    FileSyncer.STABILITY_CHECK_DELAY = max(0.0, float(args.stability_delay))

    report = {
        "generated_at": datetime.now().isoformat(),
        "environment": {
            "platform": platform.platform(),
            "python": sys.version.split()[0],
            "sqlite": sqlite3.sqlite_version,
            "cloudgather_version": version.__version__,
        },
        "config": {
            "counts": counts,
            "rounds": args.rounds,
            "thread_count": 1,
            "copy_mode": "COPY",
            "stability_check_delay_s": FileSyncer.STABILITY_CHECK_DELAY,
            "batch_limit": BATCH_LIMIT,
            "dataset": "多级目录 + mkv/nfo/srt/jpg 混合文件",
            "scenarios": ["first_sync", "zero_change", "one_percent_change"],
        },
        "results": [],
    }

    print("CloudGather 同步基准")
    print(f"  平台: {report['environment']['platform']}")
    print(f"  Python: {report['environment']['python']}  SQLite: {report['environment']['sqlite']}")
    print(f"  版本: {report['environment']['cloudgather_version']}")
    print(
        f"  配置: thread_count=1, copy_mode=COPY, "
        f"stability_delay={FileSyncer.STABILITY_CHECK_DELAY}s, batch_limit={BATCH_LIMIT}"
    )

    any_failure = False
    try:
        with tempfile.TemporaryDirectory(prefix="cg_bench_") as temp_name:
            work_root = Path(temp_name)
            for count in counts:
                result = benchmark_count(count, args.rounds, work_root, args.stability_delay)
                report["results"].append(result)
                print_count_report(result)
                if result["failures"]:
                    any_failure = True
    finally:
        FileSyncer.STABILITY_CHECK_DELAY = previous_delay

    if args.output:
        output_path = Path(args.output)
        output_path.parent.mkdir(parents=True, exist_ok=True)
        output_path.write_text(
            json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8"
        )
        print(f"\n报告已写入: {output_path}")

    print("\n总体校验:", "FAIL" if any_failure else "PASS")
    return 1 if any_failure else 0


if __name__ == "__main__":
    sys.exit(main())
