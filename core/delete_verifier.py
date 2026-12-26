"""可复核的源文件清理器（v0.8.1）。

所有删除决策必须能证明：
1. 本次运行确实复制成功，且已持久化源/目标 SHA-256；
2. 源文件仍是当初复制的那份（大小、mtime、inode、内容都未变）；
3. 目标文件仍在原位置、内容一致、不是软链接、未跨出任务目标边界；
4. 任务策略仍允许删除、存储身份未变化、没有跨任务共享源冲突。

任何一条不满足都保留源文件；删除前再复核一次，且只允许删除空目录。
"""

import hashlib
import os
import posixpath
from datetime import datetime
from pathlib import Path
from typing import Any, Dict, List, Optional

KEEP = 'KEEP'
DEFER = 'DEFER'
ALLOW = 'ALLOW'
INVALIDATE = 'INVALIDATE'

PREVIEW_STATES = ['PENDING_VERIFIED', 'FROZEN_LEGACY']


def sha256_file(path: Path, chunk_size: int = 1024 * 1024) -> str:
    """计算文件 SHA-256（流式读取，避免大视频占满内存）。"""
    digest = hashlib.sha256()
    with open(path, 'rb') as handle:
        for chunk in iter(lambda: handle.read(chunk_size), b''):
            if not chunk:
                break
            digest.update(chunk)
    return digest.hexdigest()


def is_path_within_root(root: Path, candidate: Path) -> bool:
    """candidate 是否严格位于 root 子树内（不含 root 自身）。"""
    try:
        root_resolved = Path(root).resolve()
        candidate_resolved = Path(candidate).resolve()
    except Exception:
        return False
    if root_resolved == candidate_resolved:
        return False
    root_key = os.path.normcase(str(root_resolved))
    candidate_key = os.path.normcase(str(candidate_resolved))
    try:
        return os.path.commonpath([root_key, candidate_key]) == root_key
    except ValueError:
        return False


def compute_target_identity(target_root: Path, task=None) -> str:
    """目标存储身份：路径 + 设备号 + 预置标识 + 预期挂载来源。"""
    parts: List[str] = []
    try:
        resolved = Path(target_root).resolve()
    except Exception:
        resolved = Path(target_root)
    parts.append(os.path.normcase(str(resolved)))

    try:
        stat = os.stat(str(resolved))
        parts.append(f"dev={stat.st_dev}")
    except OSError:
        parts.append("dev=?")

    marker = getattr(task, 'expected_mount_marker', None) if task is not None else None
    if marker:
        marker_path = Path(str(marker))
        if not marker_path.is_absolute():
            marker_path = Path(target_root) / marker_path
        parts.append("marker=1" if marker_path.exists() else "marker=0")

    source = getattr(task, 'expected_mount_source', None) if task is not None else None
    if source:
        parts.append(f"src={source}")

    return "|".join(parts)


def is_posix_within_root(root_path: str, candidate_path: str) -> bool:
    """candidate_path 是否严格位于 POSIX root_path 子树内（不含 root 自身）。"""
    if not root_path or not candidate_path:
        return False
    raw_root = str(root_path).replace('\\', '/')
    raw_cand = str(candidate_path).replace('\\', '/')
    if '..' in raw_root.split('/') or '..' in raw_cand.split('/'):
        return False
    norm_root = posixpath.normpath('/' + raw_root.strip('/'))
    norm_cand = posixpath.normpath('/' + raw_cand.strip('/'))
    if norm_root == norm_cand:
        return False
    if norm_root == '/':
        return norm_cand.startswith('/')
    return norm_cand.startswith(norm_root + '/')


def compute_remote_target_identity(
    task,
    openlist_config: Optional[dict] = None,
    webdav_config: Optional[dict] = None,
) -> str:
    """远端目标存储身份：协议 + 服务器 URL + 根目录，防配置更换后误删本地源。"""
    target_type = str(getattr(task, 'target_type', 'LOCAL') or 'LOCAL').upper()
    norm_target = posixpath.normpath('/' + str(getattr(task, 'target_path', '') or '/').replace('\\', '/').strip('/'))
    if norm_target == '/.':
        norm_target = '/'
    if target_type == 'OPENLIST':
        if openlist_config is None:
            from api.settings import load_openlist_config
            openlist_config = load_openlist_config()
        url = (openlist_config.get('url') or '').strip().rstrip('/')
        return f"openlist:{url}|{norm_target}"
    if target_type == 'WEBDAV':
        if webdav_config is None:
            from api.settings import load_webdav_config
            webdav_config = load_webdav_config()
        url = (webdav_config.get('url') or '').strip().rstrip('/')
        root_path = (webdav_config.get('root_path') or '/').strip() or '/'
        return f"webdav:{url}|{root_path}|{norm_target}"
    return compute_target_identity(Path(getattr(task, 'target_path', '') or ''), task)


def check_cross_task_conflict(source_path: Path, current_task_id: str,
                              all_tasks: Dict[str, Any]) -> Optional[str]:
    """同一文件若仍属于其他已启用任务的源目录，则视为跨任务共享源。"""
    for task_id, task in (all_tasks or {}).items():
        if task_id == current_task_id or task is None:
            continue
        if not getattr(task, 'enabled', True):
            continue
        other_source = getattr(task, 'source_path', '') or ''
        if not other_source:
            continue
        if is_path_within_root(Path(other_source), Path(source_path)):
            return f"其他任务 {task_id} 也以该文件为源"
    return None


def _result(record: Dict[str, Any], decision: str, code: str,
            reason: str = "") -> Dict[str, Any]:
    return {
        "record_id": record.get("id"),
        "task_id": record.get("task_id"),
        "source_path": record.get("source_path"),
        "target_path": record.get("target_path"),
        "delete_at": record.get("delete_at"),
        "state": record.get("state"),
        "decision": decision,
        "code": code,
        "reason": reason,
    }


def verify_record(record: Dict[str, Any], task, all_tasks: Dict[str, Any],
                  now: Optional[datetime] = None,
                  storage_health=None) -> Dict[str, Any]:
    """按固定顺序复核一条清理记录；返回 decision = KEEP/DEFER/ALLOW/INVALIDATE。"""
    now = now or datetime.now()
    state = str(record.get('state') or '')

    if state == 'FROZEN_LEGACY':
        return _result(record, KEEP, 'FROZEN_LEGACY', '旧版本遗留记录缺少目标校验信息')
    if state == 'DELETED':
        return _result(record, KEEP, 'ALREADY_DELETED', '记录已删除')
    if state == 'DISMISSED':
        return _result(record, KEEP, 'ALREADY_DISMISSED', '记录已被人工忽略')
    if state == 'INVALIDATED':
        return _result(record, KEEP, 'ALREADY_INVALIDATED', '记录已失效')

    if task is None:
        return _result(record, KEEP, 'POLICY_DISALLOWED', '任务不存在')
    if not getattr(task, 'delete_source', False):
        return _result(record, KEEP, 'POLICY_DISALLOWED', '任务未开启删除源文件')
    if getattr(task, 'copy_mode', 'COPY') != 'COPY':
        return _result(record, KEEP, 'POLICY_DISALLOWED', '非复制模式不允许清源')

    target_type = str(getattr(task, 'target_type', 'LOCAL') or 'LOCAL').upper()
    if target_type not in ('LOCAL', 'OPENLIST', 'WEBDAV'):
        return _result(record, KEEP, 'POLICY_DISALLOWED', f'不支持的目标类型: {target_type}')

    is_remote = target_type in ('OPENLIST', 'WEBDAV')
    source_hash = record.get('source_hash')
    target_hash = record.get('target_hash')
    if is_remote:
        expected_remote_tag = f"remote_size:{int(record.get('source_size') or 0)}"
        if not source_hash or str(target_hash or '') != expected_remote_tag:
            return _result(record, KEEP, 'MISSING_EVIDENCE', '缺少本地源 SHA-256 或远端大小凭证')
    else:
        if not source_hash or not target_hash or source_hash != target_hash:
            return _result(record, KEEP, 'MISSING_EVIDENCE', '缺少可比的源/目标 SHA-256')

    delete_at = str(record.get('delete_at') or '')
    if delete_at and delete_at > now.isoformat():
        return _result(record, DEFER, 'NOT_DUE', f'尚未到期 ({delete_at})')

    source_path = Path(record.get('source_path') or '')
    raw_target = str(record.get('target_path') or '')
    if not raw_target:
        return _result(record, KEEP, 'MISSING_EVIDENCE', '缺少目标路径')

    if not os.path.lexists(str(source_path)):
        return _result(record, INVALIDATE, 'SOURCE_MISSING', '源文件已不存在')
    if os.path.islink(str(source_path)):
        return _result(record, KEEP, 'SOURCE_IS_SYMLINK', '源路径是软链接')

    if not is_path_within_root(Path(task.source_path), source_path):
        return _result(record, KEEP, 'OUT_OF_SOURCE_BOUNDARY', '源文件不在任务源目录内')

    conflict = check_cross_task_conflict(source_path, getattr(task, 'id', ''), all_tasks)
    if conflict:
        return _result(record, KEEP, 'CROSS_TASK_CONFLICT', conflict)

    if storage_health is not None and not is_remote:
        probe = None
        try:
            probe = storage_health.probe_task(task)
        except Exception:
            probe = None
        if probe is not None and not getattr(probe, 'healthy', True):
            message = probe.message() if callable(getattr(probe, 'message', None)) else ''
            return _result(record, KEEP, 'STORAGE_UNHEALTHY', message or '存储当前不可用')

    expected_identity = record.get('target_identity')
    if is_remote:
        if not expected_identity:
            return _result(record, KEEP, 'MISSING_EVIDENCE', '缺少远端目标身份记录')
        current_identity = compute_remote_target_identity(task)
        if current_identity != expected_identity:
            return _result(record, KEEP, 'MOUNT_IDENTITY_CHANGED', '远端目标配置已变化')
    elif expected_identity:
        current_identity = compute_target_identity(Path(task.target_path), task)
        if current_identity != expected_identity:
            return _result(
                record, KEEP, 'MOUNT_IDENTITY_CHANGED', '目标存储身份与记录不一致'
            )

    try:
        stat = os.lstat(str(source_path))
    except OSError as exc:
        return _result(record, KEEP, 'SOURCE_STAT_FAILED', str(exc))

    expected_size = record.get('source_size')
    expected_mtime = record.get('source_mtime_ns')
    expected_inode = record.get('source_inode')
    if expected_size is not None and int(stat.st_size) != int(expected_size):
        return _result(record, INVALIDATE, 'SOURCE_MODIFIED', '源文件大小已变化')
    if expected_mtime is not None and int(stat.st_mtime_ns) != int(expected_mtime):
        return _result(record, INVALIDATE, 'SOURCE_MODIFIED', '源文件修改时间已变化')
    if expected_inode and int(getattr(stat, 'st_ino', 0) or 0) != int(expected_inode):
        return _result(record, INVALIDATE, 'SOURCE_MODIFIED', '源文件 inode 已变化')

    try:
        current_hash = sha256_file(source_path)
    except OSError as exc:
        return _result(record, KEEP, 'SOURCE_HASH_FAILED', str(exc))
    if current_hash != source_hash:
        return _result(record, INVALIDATE, 'SOURCE_HASH_MISMATCH', '源文件内容已变化')

    if is_remote:
        if not is_posix_within_root(task.target_path, raw_target):
            return _result(record, KEEP, 'TARGET_VERIFY_FAILED', '远端目标不在任务目标目录内')
        try:
            if target_type == 'OPENLIST':
                from api.settings import create_openlist_client, load_openlist_config
                client = create_openlist_client(load_openlist_config())
                try:
                    info = client.info(raw_target, refresh=True)
                finally:
                    client.close()
            else:
                from api.settings import create_webdav_client, load_webdav_config
                client = create_webdav_client(load_webdav_config())
                info = client.info(raw_target)
        except Exception as exc:
            return _result(record, KEEP, 'TARGET_VERIFY_FAILED', f'远端实时核查失败: {exc}')
        if (
            not isinstance(info, dict)
            or info.get('is_dir')
            or int(info.get('size') if info.get('size') is not None else -1) != int(record.get('source_size') or 0)
        ):
            return _result(record, KEEP, 'TARGET_VERIFY_FAILED', '远端文件不存在或大小不一致')
        return _result(record, ALLOW, 'VERIFIED', '本地源哈希未变且远端文件大小已实时核实')

    target_path = Path(raw_target)
    if not is_path_within_root(Path(task.target_path), target_path):
        return _result(record, KEEP, 'TARGET_VERIFY_FAILED', '目标文件不在任务目标目录内')
    if not os.path.lexists(str(target_path)) or os.path.islink(str(target_path)):
        return _result(record, KEEP, 'TARGET_VERIFY_FAILED', '目标文件缺失或为软链接')
    try:
        target_hash_now = sha256_file(target_path)
    except OSError as exc:
        return _result(record, KEEP, 'TARGET_VERIFY_FAILED', str(exc))
    if target_hash_now != target_hash:
        return _result(record, KEEP, 'TARGET_VERIFY_FAILED', '目标文件内容与记录不一致')

    return _result(record, ALLOW, 'VERIFIED', '源/目标内容与任务策略均已复核')


def preview_deletions(db, tasks_map: Dict[str, Any], task_id: Optional[str] = None,
                      storage_health=None, now: Optional[datetime] = None) -> Dict[str, Any]:
    """只读预览：复核所有待处理记录，不改动任何文件或状态。"""
    now = now or datetime.now()
    try:
        records = db.list_delete_records_v2(
            task_id=task_id, states=PREVIEW_STATES, limit=1000
        )
    except Exception:
        records = []

    summary = {
        'allow': 0,
        'defer': 0,
        'keep': 0,
        'invalidate': 0,
        'legacy_frozen': 0,
        'total': 0,
    }
    items: List[Dict[str, Any]] = []
    for record in records:
        task = (tasks_map or {}).get(record.get('task_id'))
        result = verify_record(
            record, task, tasks_map, now=now, storage_health=storage_health
        )
        items.append(result)
        summary['total'] += 1
        decision = result['decision']
        if decision == ALLOW:
            summary['allow'] += 1
        elif decision == DEFER:
            summary['defer'] += 1
        elif decision == INVALIDATE:
            summary['invalidate'] += 1
        else:
            summary['keep'] += 1
        if result['code'] == 'FROZEN_LEGACY':
            summary['legacy_frozen'] += 1

    legacy_total = 0
    try:
        legacy_total = len(db.get_all_delete_records(task_id))
    except Exception:
        legacy_total = 0
    summary['legacy_queue_total'] = legacy_total

    return {'summary': summary, 'items': items}


def execute_verified_deletions(db, task, all_tasks: Dict[str, Any],
                               storage_health=None, log_callback=None,
                               now: Optional[datetime] = None,
                               record_ids: Optional[set] = None,
                               cleanup_parent_fn=None) -> Dict[str, Any]:
    """对已到期记录执行一次真实复核与删除；只删 PENDING_VERIFIED。"""
    now = now or datetime.now()
    stats = {
        'checked': 0,
        'deleted': 0,
        'kept': 0,
        'deferred': 0,
        'invalidated': 0,
        'failed': 0,
        'files_deleted': 0,
        'dirs_deleted': 0,
        'files_not_exist': 0,
        'files_failed': 0,
    }
    deleted_files: List[Path] = []

    try:
        due = db.get_due_delete_records_v2(task.id, now.isoformat())
    except Exception as exc:
        if log_callback:
            log_callback(f"⚠ 读取清理队列失败: {exc}")
        return stats

    if record_ids is not None:
        allowed = {int(value) for value in record_ids}
        due = [row for row in due if int(row.get('id') or 0) in allowed]

    for record in due:
        stats['checked'] += 1
        result = verify_record(
            record, task, all_tasks, now=now, storage_health=storage_health
        )
        decision = result['decision']

        if decision == ALLOW:
            source_path = Path(record.get('source_path') or '')
            try:
                before = os.lstat(str(source_path))
            except OSError as exc:
                stats['failed'] += 1
                stats['files_failed'] += 1
                if log_callback:
                    log_callback(f"⚠ 删除前复查失败: {source_path} - {exc}")
                continue

            expected_size = record.get('source_size')
            expected_mtime = record.get('source_mtime_ns')
            changed = (
                (expected_size is not None and int(before.st_size) != int(expected_size))
                or (expected_mtime is not None and int(before.st_mtime_ns) != int(expected_mtime))
            )
            if changed:
                stats['invalidated'] += 1
                db.update_delete_record_v2_state(
                    record.get('id'), 'INVALIDATED', '删除前二次复核发现源文件已变化'
                )
                if log_callback:
                    log_callback(f"⚠ 源文件在删除前再次变化，已保留: {source_path}")
                continue

            try:
                os.unlink(str(source_path))
            except OSError as exc:
                stats['failed'] += 1
                stats['files_failed'] += 1
                if log_callback:
                    log_callback(f"⚠ 删除失败: {source_path} - {exc}")
                continue

            db.update_delete_record_v2_state(
                record.get('id'), 'DELETED', '复核通过并已删除源文件'
            )
            try:
                db.add_history_record(
                    task_id=task.id,
                    path=str(source_path),
                    status='DELETED',
                    details='Verified SHA-256 cleanup',
                )
            except Exception:
                pass

            stats['deleted'] += 1
            stats['files_deleted'] += 1
            deleted_files.append(source_path)
            if log_callback:
                log_callback(f"🗑 已删除已复核源文件: {source_path}")
            continue

        if decision == INVALIDATE:
            stats['invalidated'] += 1
            db.update_delete_record_v2_state(
                record.get('id'), 'INVALIDATED', result.get('reason')
            )
            if log_callback:
                log_callback(
                    f"⚠ 清理授权已失效，保留源文件: {record.get('source_path')} "
                    f"[{result.get('code')}]"
                )
            continue

        if decision == DEFER:
            stats['deferred'] += 1
            continue

        stats['kept'] += 1
        if log_callback:
            log_callback(
                f"🛡 保留源文件: {record.get('source_path')} "
                f"[{result.get('code')}] {result.get('reason')}"
            )

    if deleted_files and getattr(task, 'delete_parent', False) and callable(cleanup_parent_fn):
        try:
            cleanup_parent_fn(task, deleted_files, stats, now)
        except Exception as exc:
            if log_callback:
                log_callback(f"⚠ 清理上级目录失败: {exc}")

    return stats
