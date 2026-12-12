"""Bot 凭据、权限与限流管理（v0.7.1 只读，v0.9.0 开放受限写）。

设计要点：
1. 磁盘只保存 SHA-256 摘要，明文凭据仅在创建/轮换时返回一次；
2. 默认关闭（enabled=False），写权限单独开关（write_enabled），写接口仅限非破坏性复制；
3. 权限按 scope 与任务白名单收敛，认证失败不区分「不存在」与「摘要不匹配」；
4. 限流使用进程内 60 秒滑窗，按主体计数。
"""

from __future__ import annotations

import hashlib
import hmac
import math
import secrets
import threading
import time
import uuid
from collections import deque
from datetime import datetime
from pathlib import Path
from typing import Any, Dict, List, Optional, Tuple

from core.config_store import atomic_write_json, safe_load_json

TOKEN_PREFIX = "cgbot_"

READ_SCOPES = ("health:read", "tasks:read", "runs:read")
WRITE_SCOPES = ("runs:start",)
ALL_SCOPES = READ_SCOPES + WRITE_SCOPES

DEFAULT_RATE_LIMIT_PER_MINUTE = 60
MAX_RATE_LIMIT_PER_MINUTE = 600
RATE_WINDOW_SECONDS = 60.0


def hash_token(token: str) -> str:
    """返回凭据的 SHA-256 十六进制摘要。"""
    return hashlib.sha256((token or "").encode("utf-8")).hexdigest()


def _now_iso() -> str:
    return datetime.now().isoformat()


def _default_config() -> Dict[str, Any]:
    return {
        "enabled": False,
        "write_enabled": False,
        "rate_limit_per_minute": DEFAULT_RATE_LIMIT_PER_MINUTE,
        "principals": [],
    }


class BotAuthManager:
    """Bot 配置与凭据管理器（线程安全）。"""

    def __init__(self, config_path):
        self.config_path = Path(config_path)
        self._lock = threading.RLock()
        self._rate_lock = threading.Lock()
        self._rate_windows: Dict[str, deque] = {}
        self._config = self._load()

    # ---------------- 读写 ----------------

    def _load(self) -> Dict[str, Any]:
        raw, _error = safe_load_json(self.config_path, default=None)
        config = _default_config()
        if not isinstance(raw, dict):
            return config

        config["enabled"] = bool(raw.get("enabled", False))
        config["write_enabled"] = bool(raw.get("write_enabled", False))
        try:
            rate = int(raw.get("rate_limit_per_minute", DEFAULT_RATE_LIMIT_PER_MINUTE))
        except (TypeError, ValueError):
            rate = DEFAULT_RATE_LIMIT_PER_MINUTE
        config["rate_limit_per_minute"] = max(1, min(rate, MAX_RATE_LIMIT_PER_MINUTE))

        principals = raw.get("principals")
        if isinstance(principals, list):
            config["principals"] = [
                self._normalize_principal(item)
                for item in principals
                if isinstance(item, dict) and item.get("id")
            ]
        return config

    def _normalize_principal(self, item: Dict[str, Any]) -> Dict[str, Any]:
        scopes = [str(scope) for scope in (item.get("scopes") or []) if str(scope) in ALL_SCOPES]
        if not scopes:
            scopes = list(READ_SCOPES)

        allowed = []
        for task_id in item.get("allowed_task_ids") or ["*"]:
            text = str(task_id).strip()
            if text and text not in allowed:
                allowed.append(text)
        if not allowed:
            allowed = ["*"]

        return {
            "id": str(item.get("id")),
            "name": str(item.get("name") or "未命名凭据")[:64],
            "token_hash": str(item.get("token_hash") or ""),
            "token_prefix": str(item.get("token_prefix") or ""),
            "scopes": scopes,
            "allowed_task_ids": allowed,
            "revoked": bool(item.get("revoked", False)),
            "created_at": item.get("created_at"),
            "rotated_at": item.get("rotated_at"),
            "last_used_at": item.get("last_used_at"),
        }

    def _save(self) -> bool:
        return atomic_write_json(self.config_path, self._config)

    @staticmethod
    def _public(principal: Dict[str, Any]) -> Dict[str, Any]:
        """对外展示字段：绝不包含 token_hash。"""
        return {
            "id": principal["id"],
            "name": principal["name"],
            "token_prefix": principal["token_prefix"],
            "scopes": list(principal["scopes"]),
            "allowed_task_ids": list(principal["allowed_task_ids"]),
            "revoked": bool(principal["revoked"]),
            "created_at": principal.get("created_at"),
            "rotated_at": principal.get("rotated_at"),
            "last_used_at": principal.get("last_used_at"),
        }

    def _find(self, principal_id: str) -> Optional[Dict[str, Any]]:
        for principal in self._config["principals"]:
            if principal["id"] == principal_id:
                return principal
        return None

    # ---------------- 配置 ----------------

    def is_enabled(self) -> bool:
        with self._lock:
            return bool(self._config["enabled"])

    def is_write_enabled(self) -> bool:
        with self._lock:
            return bool(self._config["write_enabled"])

    def get_rate_limit(self) -> int:
        with self._lock:
            return int(self._config["rate_limit_per_minute"])

    def get_public_config(self) -> Dict[str, Any]:
        with self._lock:
            return {
                "enabled": bool(self._config["enabled"]),
                "write_enabled": bool(self._config["write_enabled"]),
                "rate_limit_per_minute": int(self._config["rate_limit_per_minute"]),
                "principals": [self._public(p) for p in self._config["principals"]],
            }

    def update_settings(self, enabled: bool = None, rate_limit_per_minute: int = None,
                        write_enabled: bool = None) -> Dict[str, Any]:
        with self._lock:
            if enabled is not None:
                self._config["enabled"] = bool(enabled)
            if write_enabled is not None:
                self._config["write_enabled"] = bool(write_enabled)
            if rate_limit_per_minute is not None:
                try:
                    rate = int(rate_limit_per_minute)
                except (TypeError, ValueError):
                    raise ValueError("限流必须是整数")
                if rate < 1 or rate > MAX_RATE_LIMIT_PER_MINUTE:
                    raise ValueError(f"限流需在 1-{MAX_RATE_LIMIT_PER_MINUTE} 之间")
                self._config["rate_limit_per_minute"] = rate
            self._save()
            return self.get_public_config()

    # ---------------- 凭据生命周期 ----------------

    def create_principal(self, name: str, scopes: List[str] = None,
                         allowed_task_ids: List[str] = None) -> Tuple[Dict[str, Any], str]:
        name = (name or "").strip()
        if not name:
            raise ValueError("凭据名称不能为空")
        if len(name) > 64:
            raise ValueError("凭据名称不能超过 64 个字符")

        scopes = list(scopes) if scopes else list(READ_SCOPES)
        invalid = [scope for scope in scopes if scope not in ALL_SCOPES]
        if invalid:
            raise ValueError(f"未知权限: {', '.join(invalid)}")

        allowed = self._clean_task_ids(allowed_task_ids)
        token = TOKEN_PREFIX + secrets.token_urlsafe(24)

        with self._lock:
            principal = {
                "id": f"bot_{uuid.uuid4().hex[:12]}",
                "name": name,
                "token_hash": hash_token(token),
                "token_prefix": token[:12],
                "scopes": scopes,
                "allowed_task_ids": allowed,
                "revoked": False,
                "created_at": _now_iso(),
                "rotated_at": None,
                "last_used_at": None,
            }
            self._config["principals"].append(principal)
            self._save()
            return self._public(principal), token

    @staticmethod
    def _clean_task_ids(allowed_task_ids) -> List[str]:
        if allowed_task_ids is None:
            return ["*"]
        if isinstance(allowed_task_ids, str):
            allowed_task_ids = allowed_task_ids.split(",")
        cleaned: List[str] = []
        for item in allowed_task_ids:
            text = str(item).strip()
            if text and text not in cleaned:
                cleaned.append(text)
        if not cleaned:
            raise ValueError("授权任务不能为空（可使用 * 表示全部）")
        return cleaned

    def update_principal(self, principal_id: str, name: str = None, scopes: List[str] = None,
                         allowed_task_ids: List[str] = None) -> Optional[Dict[str, Any]]:
        with self._lock:
            principal = self._find(principal_id)
            if principal is None:
                return None
            if name is not None:
                name = name.strip()
                if not name:
                    raise ValueError("凭据名称不能为空")
                principal["name"] = name[:64]
            if scopes is not None:
                scopes = list(scopes)
                invalid = [scope for scope in scopes if scope not in ALL_SCOPES]
                if invalid:
                    raise ValueError(f"未知权限: {', '.join(invalid)}")
                principal["scopes"] = scopes
            if allowed_task_ids is not None:
                principal["allowed_task_ids"] = self._clean_task_ids(allowed_task_ids)
            self._save()
            return self._public(principal)

    def rotate_principal(self, principal_id: str) -> Optional[Tuple[Dict[str, Any], str]]:
        with self._lock:
            principal = self._find(principal_id)
            if principal is None:
                return None
            if principal["revoked"]:
                raise ValueError("已撤销的凭据无法轮换")

            token = TOKEN_PREFIX + secrets.token_urlsafe(24)
            principal["token_hash"] = hash_token(token)
            principal["token_prefix"] = token[:12]
            principal["rotated_at"] = _now_iso()
            self._save()
            return self._public(principal), token

    def revoke_principal(self, principal_id: str) -> Optional[Dict[str, Any]]:
        with self._lock:
            principal = self._find(principal_id)
            if principal is None:
                return None
            principal["revoked"] = True
            self._save()
            return self._public(principal)

    def delete_principal(self, principal_id: str) -> bool:
        with self._lock:
            before = len(self._config["principals"])
            self._config["principals"] = [
                p for p in self._config["principals"] if p["id"] != principal_id
            ]
            if len(self._config["principals"]) == before:
                return False
            self._save()
            return True

    # ---------------- 认证与授权 ----------------

    def authenticate(self, token: str) -> Tuple[Optional[Dict[str, Any]], str]:
        if not self.is_enabled():
            return None, "BOT_DISABLED"
        if not token or not token.startswith(TOKEN_PREFIX):
            return None, "INVALID_TOKEN"

        digest = hash_token(token)
        with self._lock:
            for principal in self._config["principals"]:
                stored = principal.get("token_hash") or ""
                if not stored or not hmac.compare_digest(stored, digest):
                    continue
                if principal.get("revoked"):
                    return None, "TOKEN_REVOKED"
                principal["last_used_at"] = _now_iso()
                return self._public(principal), "OK"
        return None, "INVALID_TOKEN"

    @staticmethod
    def has_scope(principal: Dict[str, Any], scope: str) -> bool:
        return scope in (principal.get("scopes") or [])

    @staticmethod
    def can_access_task(principal: Dict[str, Any], task_id: str) -> bool:
        allowed = principal.get("allowed_task_ids") or []
        return "*" in allowed or str(task_id) in allowed

    def get_principal(self, principal_id: str) -> Optional[Dict[str, Any]]:
        """按 ID 读取主体公开信息（不含 token_hash）。"""
        with self._lock:
            principal = self._find(principal_id)
            return self._public(principal) if principal else None

    def verify_principal_for_run(self, principal_id: str, task_id: str,
                                 required_scope: str = "runs:start") -> Tuple[bool, str, str]:
        """消费前二次复核：Bot 开关、凭据状态、scope 与任务白名单。

        返回 (是否允许, 错误码, 说明)。
        """
        if not self.is_enabled():
            return False, "BOT_DISABLED", "Bot 接口已被关闭"
        if not self.is_write_enabled():
            return False, "BOT_WRITE_DISABLED", "Bot 写权限已被关闭"
        with self._lock:
            principal = self._find(principal_id)
            if principal is None:
                return False, "PRINCIPAL_NOT_FOUND", "发起运行的主体已不存在"
            if principal.get("revoked"):
                return False, "TOKEN_REVOKED", "发起运行的凭据已被撤销"
            public = self._public(principal)
        if not self.has_scope(public, required_scope):
            return False, "INSUFFICIENT_SCOPE", f"缺少所需权限 {required_scope}"
        if not self.can_access_task(public, task_id):
            return False, "TASK_NOT_AUTHORIZED", "任务不在该凭据的白名单内"
        return True, "OK", ""

    def check_rate_limit(self, principal_id: str, now: float = None) -> Tuple[bool, int]:
        """60 秒滑窗限流，返回 (是否允许, 建议重试秒数)。"""
        limit = max(1, self.get_rate_limit())
        current = time.monotonic() if now is None else float(now)

        with self._rate_lock:
            window = self._rate_windows.setdefault(principal_id, deque())
            cutoff = current - RATE_WINDOW_SECONDS
            while window and window[0] <= cutoff:
                window.popleft()
            if len(window) >= limit:
                retry_after = max(1, int(math.ceil(window[0] + RATE_WINDOW_SECONDS - current)))
                return False, retry_after
            window.append(current)
            return True, 0
