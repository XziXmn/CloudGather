"""配置文件安全读写工具。

提供两类能力：
1. ``atomic_write_json``：临时文件 + fsync + ``os.replace``，避免写入中断导致配置被截断；
2. ``safe_load_json``：JSON 损坏时把原文件备份为 ``<name>.corrupt.<ts>``，
   并返回默认值而不是覆盖原文件，便于事后恢复。
"""

from __future__ import annotations

import json
import os
import tempfile
from datetime import datetime
from pathlib import Path
from typing import Any, Optional, Tuple

# 备份文件保留后缀，便于人工识别与恢复
CORRUPT_SUFFIX = ".corrupt"


def _default_backup_path(path: Path) -> Path:
    stamp = datetime.now().strftime("%Y%m%d-%H%M%S")
    return path.with_name(f"{path.name}{CORRUPT_SUFFIX}.{stamp}")


def safe_load_json(path: Path, default: Optional[Any] = None) -> Tuple[Any, Optional[str]]:
    """安全读取 JSON 文件。

    Args:
        path: 配置文件路径
        default: 文件不存在或解析失败时返回的默认值

    Returns:
        (数据, 错误说明)。成功时错误说明为 ``None``。
    """
    path = Path(path)
    if not path.exists():
        return (default if default is not None else {}), None

    try:
        with open(path, "r", encoding="utf-8-sig") as file_obj:
            return json.load(file_obj), None
    except (json.JSONDecodeError, UnicodeDecodeError) as exc:
        # 只备份、不覆盖：损坏文件保留原样，另存一份带时间戳的副本
        message = f"配置文件解析失败: {path} - {exc}"
        try:
            backup_path = _default_backup_path(path)
            backup_path.write_bytes(path.read_bytes())
        except Exception as backup_exc:  # 备份失败不影响主流程
            message += f"（备份失败: {backup_exc}）"
        return (default if default is not None else {}), message
    except OSError as exc:
        return (default if default is not None else {}), f"配置文件读取失败: {path} - {exc}"


def atomic_write_json(path: Path, data: Any, *, indent: int = 2) -> bool:
    """原子写入 JSON 文件。

    先写入同目录临时文件并 flush + fsync，再用 ``os.replace`` 覆盖目标文件。
    任一环节失败都会清理临时文件，目标文件保持原内容。
    """
    path = Path(path)
    try:
        path.parent.mkdir(parents=True, exist_ok=True)
    except OSError:
        return False

    serialized = json.dumps(data, indent=indent, ensure_ascii=False)
    temp_path: Optional[Path] = None
    try:
        fd, temp_name = tempfile.mkstemp(
            prefix=f".{path.name}.", suffix=".tmp", dir=str(path.parent)
        )
        temp_path = Path(temp_name)
        with os.fdopen(fd, "w", encoding="utf-8", newline="\n") as file_obj:
            file_obj.write(serialized)
            file_obj.flush()
            os.fsync(file_obj.fileno())
        os.replace(str(temp_path), str(path))
        temp_path = None
        return True
    except Exception:
        if temp_path is not None:
            try:
                temp_path.unlink()
            except Exception:
                pass
        return False
