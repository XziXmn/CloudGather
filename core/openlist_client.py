"""
OpenList (原 AList) 客户端
封装 OpenList API 调用
"""

import logging
import os
import posixpath
import time
import uuid
import requests
from datetime import datetime
from typing import Optional, Dict, Any, List, AsyncIterator, Tuple
from dataclasses import dataclass
from pathlib import Path
from urllib.parse import quote


@dataclass
class OpenListFile:
    """OpenList 文件信息"""
    name: str
    path: str
    full_path: str
    is_dir: bool
    size: int
    modified: str
    sign: str = ""
    raw_url: str = ""
    download_url: str = ""
    
    @property
    def suffix(self) -> str:
        """获取文件扩展名（含点，如 .mp4）"""
        return Path(self.name).suffix
    
    @property
    def stem(self) -> str:
        """获取文件名（不含扩展名）"""
        return Path(self.name).stem


class OpenListUncertainCommitError(IOError):
    """OpenList 上传响应丢失且无法判定正式对象是否已落地。"""


class OpenListClient:
    """OpenList API 客户端"""
    
    # 视频文件扩展名
    VIDEO_EXTENSIONS = {
        '.mp4', '.mkv', '.avi', '.mov', '.flv', '.wmv', 
        '.mpeg', '.mpg', '.m4v', '.ts', '.rmvb', '.webm', '.m2ts'
    }
    
    # 字幕文件扩展名
    SUBTITLE_EXTENSIONS = {
        '.srt', '.ass', '.ssa', '.sub', '.vtt'
    }
    
    # 图片文件扩展名
    IMAGE_EXTENSIONS = {
        '.jpg', '.jpeg', '.png', '.bmp', '.gif', '.webp'
    }
    
    # NFO 文件扩展名
    NFO_EXTENSIONS = {'.nfo'}
    
    def __init__(
        self,
        url: str,
        username: Optional[str] = None,
        password: Optional[str] = None,
        token: Optional[str] = None,
        public_url: Optional[str] = None,
        timeout: int = 30,
        max_retries: int = 3,
        subtitle_extensions: Optional[List[str]] = None,
        image_extensions: Optional[List[str]] = None,
        nfo_extensions: Optional[List[str]] = None
    ):
        """
        初始化 OpenList 客户端
        
        Args:
            url: OpenList 服务器地址
            username: 用户名
            password: 密码
            token: JWT Token
            public_url: 公共访问地址
            timeout: 请求超时时间
            max_retries: 最大重试次数
            subtitle_extensions: 自定义字幕扩展名列表
            image_extensions: 自定义图片扩展名列表
            nfo_extensions: 自定义 NFO 扩展名列表
        """
        self.url = url.rstrip('/')
        self.username = username
        self.password = password
        self._token = token
        self.public_url = public_url.rstrip('/') if public_url else None
        self.timeout = timeout
        self.max_retries = max_retries
        
        # 使用自定义扩展名或默认值
        if subtitle_extensions:
            self.SUBTITLE_EXTENSIONS = {ext.lower() if ext.startswith('.') else f'.{ext.lower()}' for ext in subtitle_extensions}
        if image_extensions:
            self.IMAGE_EXTENSIONS = {ext.lower() if ext.startswith('.') else f'.{ext.lower()}' for ext in image_extensions}
        if nfo_extensions:
            self.NFO_EXTENSIONS = {ext.lower() if ext.startswith('.') else f'.{ext.lower()}' for ext in nfo_extensions}
            
        self._session = requests.Session()
        # 配置重试适配器
        from requests.adapters import HTTPAdapter
        from urllib3.util.retry import Retry
        retry_strategy = Retry(
            total=max_retries,
            status_forcelist=[429, 500, 502, 503, 504],
            allowed_methods=["HEAD", "GET", "POST", "OPTIONS"],
            backoff_factor=1
        )
        # 配置连接池：最大 20 个连接，每个 host 最大 10 个
        adapter = HTTPAdapter(
            max_retries=retry_strategy,
            pool_connections=20,
            pool_maxsize=20
        )
        self._session.mount("http://", adapter)
        self._session.mount("https://", adapter)
    
    @property
    def token(self) -> Optional[str]:
        """获取 Token，如果没有则尝试登录"""
        if not self._token:
            if self.username and self.password:
                self.login()
        return self._token
    
    def login(self) -> bool:
        """
        登录 OpenList 获取 Token
        
        Returns:
            是否登录成功
        """
        try:
            response = self._session.post(
                f"{self.url}/api/auth/login",
                json={
                    "username": self.username,
                    "password": self.password
                },
                timeout=self.timeout
            )
            
            if response.status_code == 200:
                data = response.json()
                if data.get('code') == 200:
                    self._token = data.get('data', {}).get('token')
                    if self._token:
                        logging.info(f"✅ OpenList 登录成功: {self.url}")
                        return True
                    else:
                        logging.error("❌ OpenList 登录失败: 未返回 Token")
                        return False
                else:
                    logging.error(f"❌ OpenList 登录失败: {data.get('message', '未知错误')}")
                    return False
            else:
                logging.error(f"❌ OpenList 登录失败: HTTP {response.status_code}")
                return False
                
        except Exception as e:
            logging.error(f"❌ OpenList 登录异常: {e}")
            return False
    
    @staticmethod
    def _clean_token(token: Optional[str]) -> str:
        """规范化 OpenList Token：去空白并兼容误填的 Bearer 前缀。"""
        raw = str(token or '').strip()
        if raw.lower().startswith('bearer '):
            raw = raw[7:].strip()
        return raw

    @staticmethod
    def _normalize_path(path: str) -> str:
        """规范化远端路径并拒绝 .. 越界。"""
        raw = str(path or '/').replace('\\', '/')
        for part in raw.split('/'):
            if part == '..':
                raise ValueError(f"OpenList 路径不允许越界: {path}")
        normalized = posixpath.normpath('/' + raw.strip('/'))
        return '/' if normalized == '/.' else normalized

    @staticmethod
    def _parse_modified_ts(value: Any) -> Optional[float]:
        """将 ISO8601 时间字符串或数字转换为 Unix 秒级时间戳。"""
        if value is None or value == '':
            return None
        if isinstance(value, (int, float)):
            return float(value)
        text = str(value).strip()
        if not text:
            return None
        try:
            if text.endswith('Z'):
                text = text[:-1] + '+00:00'
            return datetime.fromisoformat(text).timestamp()
        except ValueError:
            return None

    @staticmethod
    def _is_not_found_message(message: Optional[str]) -> bool:
        """判断 OpenList 业务错误消息是否代表目标不存在。"""
        if not message:
            return False
        low = str(message).lower()
        return any(
            token in low
            for token in (
                'object not found',
                'not found',
                'no such file',
                'file not found',
                'does not exist',
                '不存在',
            )
        )

    def _auth_headers(self, extra: Optional[Dict[str, str]] = None) -> Dict[str, str]:
        """构造不含 JSON Content-Type 的认证请求头（适用于 PUT 流式上传）。"""
        headers: Dict[str, str] = {}
        token = self._clean_token(self.token)
        if token:
            headers['Authorization'] = token
        if extra:
            headers.update(extra)
        return headers

    def _get_headers(self) -> Dict[str, str]:
        """获取 JSON 请求头（OpenList Auth 中间件直接比对原始 Token）。"""
        return self._auth_headers({'Content-Type': 'application/json'})

    def info(self, path: str, refresh: bool = False) -> Optional[Dict[str, Any]]:
        """精确查询文件或目录信息；不存在返回 None，其他错误抛出 IOError。"""
        normalized = self._normalize_path(path)
        try:
            response = self._session.post(
                f"{self.url}/api/fs/get",
                json={"path": normalized, "refresh": bool(refresh)},
                headers=self._get_headers(),
                timeout=self.timeout,
            )
        except Exception as exc:
            raise IOError(f"OpenList 查询异常: {normalized} - {exc}") from exc

        if response.status_code == 404:
            return None
        if response.status_code != 200:
            raise IOError(f"OpenList 查询失败: {normalized} (HTTP {response.status_code})")

        try:
            data = response.json()
        except Exception as exc:
            raise IOError(f"OpenList 查询响应解析失败: {normalized} - {exc}") from exc

        if not isinstance(data, dict):
            raise IOError(f"OpenList 查询响应格式无效: {normalized}")

        code = data.get('code')
        if code == 200:
            item = data.get('data') or {}
            if not isinstance(item, dict):
                return None
            return {
                "name": item.get("name", ""),
                "is_dir": bool(item.get("is_dir", False)),
                "size": int(item.get("size") or 0),
                "modified": self._parse_modified_ts(item.get("modified")),
                "modified_raw": item.get("modified") or "",
            }

        message = str(data.get('message') or '未知错误')
        if code == 404 or self._is_not_found_message(message):
            return None
        raise IOError(f"OpenList 查询失败: {normalized} - {message}")

    def _safe_info(self, path: str, refresh: bool = True) -> Optional[Dict[str, Any]]:
        try:
            return self.info(path, refresh=refresh)
        except Exception:
            return None

    def list_dir_entries(
        self,
        path: str = "/",
        refresh: bool = False,
        max_entries: int = 10000,
    ) -> Optional[Dict[str, Dict[str, Any]]]:
        """分页列出目录下的全部直接子项；超过 max_entries 返回 None 交由上层回退 info()。"""
        normalized = self._normalize_path(path)
        entries: Dict[str, Dict[str, Any]] = {}
        page = 1
        per_page = 200

        while True:
            payload, error = self.list_dir_strict(
                normalized, page=page, per_page=per_page, refresh=refresh,
                quiet_not_found=(page == 1),
            )
            if error is not None or payload is None:
                if page == 1 and self._is_not_found_message(error):
                    return {}
                raise IOError(f"OpenList 列目录失败: {normalized} - {error}")

            content = payload.get('content') or []
            try:
                total = int(payload.get('total') or 0)
            except (TypeError, ValueError):
                total = 0

            if isinstance(content, list):
                for item in content:
                    if not isinstance(item, dict):
                        continue
                    name = item.get('name', '')
                    if not name:
                        continue
                    entries[name] = {
                        "is_dir": bool(item.get("is_dir", False)),
                        "size": int(item.get("size") or 0),
                        "modified": self._parse_modified_ts(item.get("modified")),
                    }
                    if len(entries) > max_entries:
                        return None

            if not content:
                break
            if total and len(entries) >= total:
                break
            if not total and len(content) < per_page:
                break
            page += 1
            if page > 500:
                raise IOError(f"OpenList 列目录分页超出上限: {normalized}")

        return entries

    def ensure_dir(self, path: str):
        """逐级确保远端目录存在；遇到同名文件立即报错。"""
        normalized = self._normalize_path(path)
        if normalized == "/":
            return

        existing = self.info(normalized)
        if existing is not None:
            if existing.get("is_dir"):
                return
            raise IOError(f"OpenList 路径不是目录: {normalized}")

        current = ""
        for part in normalized.strip("/").split("/"):
            current = f"{current}/{part}"
            cur_info = self.info(current)
            if cur_info is not None:
                if cur_info.get("is_dir"):
                    continue
                raise IOError(f"OpenList 路径不是目录: {current}")

            response = self._session.post(
                f"{self.url}/api/fs/mkdir",
                json={"path": current},
                headers=self._get_headers(),
                timeout=self.timeout,
            )
            ok = False
            message = f"HTTP {response.status_code}"
            if response.status_code == 200:
                try:
                    data = response.json()
                except Exception:
                    data = {}
                if isinstance(data, dict) and data.get('code') == 200:
                    ok = True
                elif isinstance(data, dict):
                    message = str(data.get('message') or '未知错误')

            if not ok:
                low_msg = message.lower()
                if 'exist' in low_msg or '已存在' in message:
                    recheck = self.info(current, refresh=True)
                    if recheck is not None and recheck.get("is_dir"):
                        continue
                raise IOError(f"OpenList 创建目录失败: {current} - {message}")

    def upload_file(
        self,
        local_file: Path,
        remote_path: str,
        overwrite: bool = False,
        as_task: bool = False,
    ) -> Dict[str, Any]:
        """流式上传文件至 OpenList（PUT /api/fs/put）并刷新校验。"""
        remote_path = self._normalize_path(remote_path)
        local_file = Path(local_file)
        if not local_file.is_file():
            raise FileNotFoundError(f"本地文件不存在: {local_file}")
        local_size = local_file.stat().st_size

        self.ensure_dir(posixpath.dirname(remote_path))

        existing = self.info(remote_path, refresh=True)
        if existing is not None:
            if existing.get("is_dir"):
                raise IOError(f"OpenList 目标路径是目录: {remote_path}")
            if not overwrite:
                raise FileExistsError(f"OpenList 目标已存在且禁止覆盖: {remote_path}")

        token = self._clean_token(self.token)
        if not token:
            raise IOError("OpenList 缺少有效认证凭据")

        headers = self._auth_headers({
            "File-Path": quote(remote_path, safe="/"),
            "Content-Type": "application/octet-stream",
            "Content-Length": str(local_size),
            "As-Task": "true" if as_task else "false",
            "Overwrite": "true" if overwrite else "false",
        })
        size_allowance = int(local_size // (1024 * 1024)) + 300
        read_timeout = min(14400, max(600, int(self.timeout) * 10, size_allowance))

        try:
            with open(local_file, "rb") as file_obj:
                response = self._session.put(
                    f"{self.url}/api/fs/put",
                    headers=headers,
                    data=file_obj,
                    timeout=(self.timeout, read_timeout),
                    allow_redirects=False,
                )
        except (requests.RequestException, OSError) as exc:
            if not overwrite:
                try:
                    after = self.info(remote_path, refresh=True)
                except Exception:
                    raise OpenListUncertainCommitError(
                        f"OpenList 上传响应丢失且结果不确定: {remote_path}"
                    ) from exc
                if after is None:
                    # 确证远端未落地：抛出普通异常交由上层按 retry_count 安全重试
                    raise exc
                if not after.get("is_dir") and after.get("size") == local_size:
                    return {"status": "reconciled", "size": local_size}
            raise OpenListUncertainCommitError(
                f"OpenList 上传响应丢失且结果不确定: {remote_path}"
            ) from exc

        if response.status_code != 200:
            raise IOError(f"OpenList 上传失败: {remote_path} (HTTP {response.status_code})")

        try:
            data = response.json()
        except Exception as exc:
            raise IOError(f"OpenList 上传响应解析失败: {remote_path} - {exc}") from exc

        if not isinstance(data, dict) or data.get('code') != 200:
            message = data.get('message', '未知错误') if isinstance(data, dict) else '未知错误'
            raise IOError(f"OpenList 上传失败: {remote_path} - {message}")

        if not as_task:
            verified = self.info(remote_path, refresh=True)
            if not verified or verified.get("is_dir") or verified.get("size") != local_size:
                time.sleep(0.4)
                verified = self.info(remote_path, refresh=True)
            if not verified or verified.get("is_dir") or verified.get("size") != local_size:
                raise IOError(f"OpenList 上传校验失败: {remote_path}")

        return {"status": "uploaded", "size": local_size}
    
    def list_dir_strict(
        self,
        path: str,
        page: int = 1,
        per_page: int = 100,
        refresh: bool = False,
        quiet_not_found: bool = False,
    ) -> Tuple[Optional[Dict[str, Any]], Optional[str]]:
        """严格列目录：任何失败都返回 (None, 错误摘要)，绝不伪装成空目录。"""
        try:
            response = self._session.post(
                f"{self.url}/api/fs/list",
                json={
                    "path": path,
                    "page": page,
                    "per_page": per_page,
                    "refresh": refresh
                },
                headers=self._get_headers(),
                timeout=self.timeout
            )
        except Exception as e:
            logging.error(f"❌ 列目录异常: {path} - {e}")
            return None, f"请求异常: {e}"

        if response.status_code != 200:
            logging.warning(f"⚠️ 列目录失败: {path} - HTTP {response.status_code}")
            return None, f"HTTP {response.status_code}"

        try:
            data = response.json()
        except Exception as e:
            logging.warning(f"⚠️ 列目录响应不是 JSON: {path} - {e}")
            return None, f"响应解析失败: {e}"

        if not isinstance(data, dict) or data.get('code') != 200:
            message = data.get('message', '未知错误') if isinstance(data, dict) else '未知错误'
            if not (quiet_not_found and self._is_not_found_message(message)):
                logging.warning(f"⚠️ 列目录失败: {path} - {message}")
            return None, str(message)

        payload = data.get('data')
        if not isinstance(payload, dict):
            payload = {}
        return payload, None

    def list_dir(
        self, 
        path: str, 
        page: int = 1, 
        per_page: int = 100,
        refresh: bool = False
    ) -> Dict[str, Any]:
        """列出目录内容（兼容旧调用：失败时返回空字典）。"""
        payload, error = self.list_dir_strict(
            path, page=page, per_page=per_page, refresh=refresh
        )
        if error is not None or payload is None:
            return {}
        return payload
    
    def get_file_info(self, path: str) -> Optional[Dict[str, Any]]:
        """
        获取文件详细信息
        
        Args:
            path: 文件路径
            
        Returns:
            文件信息字典或 None
        """
        try:
            response = self._session.post(
                f"{self.url}/api/fs/get",
                json={"path": path},
                headers=self._get_headers(),
                timeout=self.timeout
            )
            
            if response.status_code == 200:
                data = response.json()
                if data.get('code') == 200:
                    return data.get('data', {})
                else:
                    logging.warning(f"⚠️ 获取文件信息失败: {path} - {data.get('message')}")
                    return None
            else:
                logging.warning(f"⚠️ 获取文件信息失败: {path} - HTTP {response.status_code}")
                return None
                
        except Exception as e:
            logging.error(f"❌ 获取文件信息异常: {path} - {e}")
            return None
    
    def iter_all_files(
        self,
        root_path: str,
        per_page: int = 100
    ) -> AsyncIterator[OpenListFile]:
        """
        递归遍历目录下的所有文件（同步生成器）
        
        Args:
            root_path: 根目录路径
            per_page: 每页数量
            
        Yields:
            OpenListFile 对象
        """
        def _iter_recursive(path: str):
            page = 1
            while True:
                result = self.list_dir(path, page=page, per_page=per_page)
                
                if not result or 'content' not in result:
                    break
                
                content = result['content']
                if not content:
                    break
                
                for item in content:
                    name = item.get('name', '')
                    is_dir = item.get('is_dir', False)
                    
                    # 构建完整路径
                    full_path = f"{path}/{name}".replace('//', '/')
                    
                    if is_dir:
                        # 递归处理子目录
                        yield from _iter_recursive(full_path)
                    else:
                        # 返回文件信息
                        file_obj = OpenListFile(
                            name=name,
                            path=path,
                            full_path=full_path,
                            is_dir=False,
                            size=item.get('size', 0),
                            modified=item.get('modified', ''),
                            sign=item.get('sign', ''),
                            raw_url=item.get('raw_url', '')
                        )
                        
                        # 构建下载链接
                        if file_obj.sign:
                            download_url = f"{self.url}/d/{file_obj.sign}/{file_obj.name}"
                            if self.public_url:
                                download_url = download_url.replace(self.url, self.public_url)
                            file_obj.download_url = download_url
                        
                        yield file_obj
                
                # 检查是否还有下一页
                total = result.get('total', 0)
                if page * per_page >= total:
                    break
                
                page += 1
        
        yield from _iter_recursive(root_path)
    
    def _build_openlist_file(self, item: Dict[str, Any], parent_path: str) -> Optional[OpenListFile]:
        """把原始条目转换为 OpenListFile，并补齐下载地址。"""
        name = item.get('name', '')
        if not name:
            return None
        full_path = f"{parent_path}/{name}".replace('//', '/')
        file_obj = OpenListFile(
            name=name,
            path=parent_path,
            full_path=full_path,
            is_dir=False,
            size=item.get('size', 0) or 0,
            modified=item.get('modified', '') or '',
            sign=item.get('sign', '') or '',
            raw_url=item.get('raw_url', '') or ''
        )
        if file_obj.sign:
            download_url = f"{self.url}/d/{file_obj.sign}/{quote(file_obj.name)}"
            if self.public_url:
                download_url = download_url.replace(self.url, self.public_url)
            file_obj.download_url = download_url
        if file_obj.raw_url:
            file_obj.download_url = file_obj.download_url or file_obj.raw_url
        return file_obj

    def scan_all_files(
        self,
        root_path: str,
        per_page: int = 100
    ) -> Tuple[List[OpenListFile], bool, List[str], Dict[str, List[Dict[str, Any]]]]:
        """递归分页扫描整个目录树。

        Returns:
            (files, scan_complete, errors, dir_entries)
            dir_entries 按目录缓存原始条目，供额外文件同步复用，避免重复列目录。
        """
        files: List[OpenListFile] = []
        errors: List[str] = []
        dir_entries: Dict[str, List[Dict[str, Any]]] = {}
        scan_complete = True
        visited = set()
        stack = [root_path or "/"]

        while stack:
            current = stack.pop()
            if current in visited:
                continue
            visited.add(current)

            collected: List[Dict[str, Any]] = []
            page = 1
            while True:
                payload, error = self.list_dir_strict(
                    current, page=page, per_page=per_page
                )
                if error is not None or payload is None:
                    errors.append(f"{current} (第 {page} 页): {error}")
                    scan_complete = False
                    break

                content = payload.get('content') or []
                try:
                    total = int(payload.get('total') or 0)
                except (TypeError, ValueError):
                    total = 0

                if isinstance(content, list):
                    collected.extend(item for item in content if isinstance(item, dict))

                if not content:
                    if total and len(collected) < total:
                        errors.append(
                            f"{current}: 分页提前结束 ({len(collected)}/{total})"
                        )
                        scan_complete = False
                    break
                if total and len(collected) >= total:
                    break
                if not total and len(content) < per_page:
                    break

                page += 1
                if page > 1000:
                    errors.append(f"{current}: 分页超出上限")
                    scan_complete = False
                    break

            dir_entries[current] = collected

            for item in collected:
                name = item.get('name', '')
                if not name:
                    continue
                if item.get('is_dir'):
                    child = f"{current}/{name}".replace('//', '/')
                    if child not in visited:
                        stack.append(child)
                    continue
                file_obj = self._build_openlist_file(item, current)
                if file_obj is not None:
                    files.append(file_obj)

        return files, scan_complete, errors, dir_entries

    def download_file(
        self,
        target,
        target_path: Path,
        max_bytes: int = 50 * 1024 * 1024
    ) -> bool:
        """把远端文件真实下载到 target_path（唯一临时文件 + 原子替换）。"""
        target_path = Path(target_path)

        if isinstance(target, OpenListFile):
            name = target.name
            full_path = target.full_path
            download_url = target.download_url
            raw_url = target.raw_url
            sign = target.sign
        elif isinstance(target, dict):
            name = target.get('name', '') or target_path.name
            parent = target.get('_parent') or target_path.parent.as_posix()
            full_path = target.get('full_path') or f"{parent}/{name}".replace('//', '/')
            download_url = target.get('download_url', '') or ''
            raw_url = target.get('raw_url', '') or ''
            sign = target.get('sign', '') or ''
        else:
            logging.warning(f"⚠️ 不支持的下载参数类型: {type(target)!r}")
            return False

        url = download_url or raw_url
        if not url:
            info = self.get_file_info(full_path)
            if isinstance(info, dict):
                url = info.get('raw_url') or ''
                sign = sign or (info.get('sign') or '')
            if not url and sign:
                url = f"{self.url}/d/{sign}/{quote(name)}"
                if self.public_url:
                    url = url.replace(self.url, self.public_url)
        if not url:
            logging.warning(f"⚠️ 无法获取下载地址: {full_path}")
            return False

        temp_path = target_path.parent / f".cg_tmp_{uuid.uuid4().hex[:12]}"
        try:
            target_path.parent.mkdir(parents=True, exist_ok=True)
            with self._session.get(url, stream=True, timeout=self.timeout) as response:
                if response.status_code != 200:
                    logging.warning(f"⚠️ 下载失败: {full_path} - HTTP {response.status_code}")
                    return False
                written = 0
                with open(temp_path, 'wb') as handle:
                    for chunk in response.iter_content(chunk_size=65536):
                        if not chunk:
                            continue
                        written += len(chunk)
                        if written > max_bytes:
                            logging.warning(f"⚠️ 下载超过大小上限: {full_path}")
                            return False
                        handle.write(chunk)
            os.replace(temp_path, target_path)
            return True
        except Exception as e:
            logging.error(f"❌ 下载异常: {full_path} - {e}")
            return False
        finally:
            try:
                if temp_path.exists():
                    temp_path.unlink()
            except OSError:
                pass

    def is_video_file(self, file: OpenListFile) -> bool:
        """判断是否为视频文件"""
        return file.suffix.lower() in self.VIDEO_EXTENSIONS
    
    def is_subtitle_file(self, file: OpenListFile) -> bool:
        """判断是否为字幕文件"""
        return file.suffix.lower() in self.SUBTITLE_EXTENSIONS
    
    def is_image_file(self, file: OpenListFile) -> bool:
        """判断是否为图片文件"""
        return file.suffix.lower() in self.IMAGE_EXTENSIONS
    
    def is_nfo_file(self, file: OpenListFile) -> bool:
        """判断是否为 NFO 文件"""
        return file.suffix.lower() in self.NFO_EXTENSIONS
    
    def test_connection(self) -> bool:
        """
        测试连接是否正常
        
        Returns:
            是否连接成功
        """
        try:
            # 尝试获取用户信息
            response = self._session.get(
                f"{self.url}/api/me",
                headers=self._get_headers(),
                timeout=self.timeout
            )
            
            if response.status_code == 200:
                data = response.json()
                if data.get('code') == 200:
                    logging.info(f"✅ OpenList 连接测试成功: {self.url}")
                    return True
            
            # 如果失败且没有 token，尝试登录
            if not self._token and self.username and self.password:
                return self.login()
            
            return False
            
        except Exception as e:
            logging.error(f"❌ OpenList 连接测试失败: {e}")
            return False

    def remove_files(self, paths: List[str]) -> bool:
        """按父目录分组删除 OpenList 上的文件或目录（兼容 OpenList v3 {dir, names} 格式）。"""
        if not paths:
            return True

        grouped: Dict[str, List[str]] = {}
        for raw_path in paths:
            normalized = self._normalize_path(raw_path)
            if normalized == "/":
                logging.warning("⚠️ 拒绝删除 OpenList 根目录")
                return False
            parent_dir = posixpath.dirname(normalized) or "/"
            name = posixpath.basename(normalized)
            if not name:
                continue
            grouped.setdefault(parent_dir, []).append(name)

        all_ok = True
        for parent_dir, names in grouped.items():
            try:
                response = self._session.post(
                    f"{self.url}/api/fs/remove",
                    json={"dir": parent_dir, "names": names},
                    headers=self._get_headers(),
                    timeout=self.timeout,
                )
                if response.status_code == 200:
                    data = response.json()
                    if isinstance(data, dict) and data.get('code') == 200:
                        logging.info(f"✅ OpenList 删除成功: {parent_dir} ({len(names)} 项)")
                    else:
                        msg = data.get('message', '未知错误') if isinstance(data, dict) else '未知错误'
                        logging.warning(f"⚠️ OpenList 删除失败: {parent_dir} - {msg}")
                        all_ok = False
                else:
                    logging.warning(f"⚠️ OpenList 删除失败: {parent_dir} - HTTP {response.status_code}")
                    all_ok = False
            except Exception as e:
                logging.error(f"❌ OpenList 删除异常: {parent_dir} - {e}")
                all_ok = False
        return all_ok
    
    def close(self):
        """关闭会话"""
        if self._session:
            self._session.close()
    
    def __enter__(self):
        """支持 with 语句"""
        return self
    
    def __exit__(self, exc_type, exc_val, exc_tb):
        """支持 with 语句"""
        self.close()
