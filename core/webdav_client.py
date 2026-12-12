"""
WebDAV 最小客户端

v0.8.1 加固点：
- 路径越界与特殊字符编码；
- 逐 propstat 解析 207（只接受 2xx 属性页）；
- 跨 origin 重定向绝不转发凭据；
- MKCOL 405 核对资源类型；
- 临时对象以操作 ID 关联（`.cg_part_<op_id>`），默认禁止覆盖；
- MOVE 响应丢失时先核对正式对象与临时对象，无法判定时抛不确定提交错误。
"""

import posixpath
import re
import uuid
import xml.etree.ElementTree as ET
from email.utils import parsedate_to_datetime
from pathlib import Path
from typing import Optional
from urllib.parse import quote, unquote, urljoin, urlsplit

import requests


class WebDavUncertainCommitError(IOError):
    """MOVE 响应丢失且无法判定正式对象是否已落地。"""


class WebDavClient:
    """基于 requests 的 WebDAV 客户端"""

    REDIRECT_STATUSES = {301, 302, 303, 307, 308}
    MAX_REDIRECTS = 3

    def __init__(
        self,
        url: str,
        username: str = "",
        password: str = "",
        root_path: str = "/",
        timeout: int = 30,
    ):
        self.url = url.rstrip("/")
        self.root_path = self._normalize_path(root_path)
        self.timeout = timeout
        self.session = requests.Session()
        if username or password:
            self.session.auth = (username, password)

    # ==================== 公共接口 ====================

    def test_connection(self) -> bool:
        """确认配置根是集合目录（不是同名文件，也不是空响应）。"""
        try:
            info = self.info("/")
        except Exception:
            return False
        return bool(info and info.get("is_dir"))

    def list_dir(self, path: str = "/") -> list[dict]:
        """列出一级子目录"""
        response = self._request(
            "PROPFIND",
            path,
            headers={"Depth": "1"},
            data=self._propfind_body(),
        )
        if response.status_code == 404:
            return []
        self._raise_for_status(response, {207})

        base_path = self._decoded_path(self._url(path)).rstrip("/")
        dirs = []
        for item in self._parse_multistatus(response.text):
            href_path = self._decoded_path(item["href"]).rstrip("/")
            if href_path == base_path or not item["is_dir"]:
                continue
            dirs.append({
                "name": posixpath.basename(href_path),
                "path": self._relative_from_base(href_path),
            })
        return sorted(dirs, key=lambda item: item["name"].lower())

    def list_dir_entries(self, path: str = "/", max_bytes: int = 8 * 1024 * 1024) -> Optional[dict]:
        """一次 PROPFIND（Depth 1）列出目录下的文件与子目录。

        返回 {name: {"is_dir", "size", "modified", "href"}}。
        目录不存在返回 {}；非 207 响应抛 HTTPError（绝不静默当作 404）；
        响应体超过 max_bytes 返回 None，由调用方回退到逐文件 info()。
        """
        response = self._request(
            "PROPFIND",
            path,
            headers={"Depth": "1"},
            data=self._propfind_body(),
        )
        if response.status_code == 404:
            return {}
        self._raise_for_status(response, {207})

        body = getattr(response, "content", None)
        if body is None:
            body = (getattr(response, "text", "") or "").encode("utf-8")
        if len(body) > max_bytes:
            return None

        base_path = self._decoded_path(self._url(path)).rstrip("/")
        entries = {}
        for item in self._parse_multistatus(response.text):
            href_path = self._decoded_path(item["href"]).rstrip("/")
            if href_path == base_path:
                continue
            name = posixpath.basename(href_path)
            if not name:
                continue
            entries[name] = {
                "is_dir": item["is_dir"],
                "size": item["size"],
                "modified": item["modified"],
                "etag": item.get("etag"),
                "href": item["href"],
            }
        return entries

    def info(self, path: str) -> Optional[dict]:
        """获取文件或目录信息，不存在返回 None"""
        response = self._request(
            "PROPFIND",
            path,
            headers={"Depth": "0"},
            data=self._propfind_body(),
        )
        if response.status_code == 404:
            return None
        self._raise_for_status(response, {207})
        items = self._parse_multistatus(response.text)
        return items[0] if items else None

    def ensure_dir(self, path: str):
        """逐级创建远端目录；405 时必须确认同名资源确实是目录。"""
        normalized = self._normalize_path(path)
        if normalized == "/":
            return

        current = ""
        for part in normalized.strip("/").split("/"):
            current = f"{current}/{part}"
            response = self._request("MKCOL", current)
            status = getattr(response, "status_code", 0)
            if status in {200, 201, 204}:
                continue
            if status == 405:
                info = self._safe_info(current)
                if info is not None and info.get("is_dir"):
                    continue
                raise IOError(f"WebDAV 路径不是目录，无法创建: {current}")
            self._raise_for_status(response, {200, 201, 204})

    def delete(self, path: str) -> bool:
        """删除远端资源；不存在视为已达成目标。"""
        response = self._request("DELETE", path)
        if getattr(response, "status_code", 0) == 404:
            return True
        self._raise_for_status(response, {200, 202, 204, 404})
        return True

    def upload_file(
        self,
        local_file: Path,
        remote_path: str,
        overwrite: bool = False,
        op_id: Optional[str] = None,
    ) -> dict:
        """上传到本次操作专属临时名，再 MOVE 到正式名。

        Returns:
            {"status": "uploaded" | "reconciled", "op_id", "size", "etag"}
        """
        remote_path = self._normalize_path(remote_path)
        op_id = op_id or uuid.uuid4().hex[:12]
        part_path = f"{remote_path}.cg_part_{op_id}"
        local_file = Path(local_file)
        local_size = local_file.stat().st_size

        self.ensure_dir(posixpath.dirname(remote_path))

        try:
            with open(local_file, "rb") as file_obj:
                put_response = self._request("PUT", part_path, data=file_obj)
            self._raise_for_status(put_response, set(range(200, 300)))
        except Exception:
            self._try_delete(part_path)
            raise

        try:
            move_response = self._request(
                "MOVE",
                part_path,
                headers={
                    "Destination": self._url(remote_path),
                    "Overwrite": "T" if overwrite else "F",
                },
            )
        except (requests.RequestException, OSError) as exc:
            return self._reconcile_lost_move(
                part_path, remote_path, local_size, overwrite, op_id, exc
            )

        if getattr(move_response, "status_code", 0) == 412:
            self._try_delete(part_path)
            raise FileExistsError(f"WebDAV 目标已存在且禁止覆盖: {remote_path}")
        self._raise_for_status(move_response, {200, 201, 204})

        info = self.info(remote_path)
        if not info or info.get("is_dir") or info.get("size") != local_size:
            raise IOError(f"WebDAV 上传校验失败: {remote_path}")
        return {
            "status": "uploaded",
            "op_id": op_id,
            "size": local_size,
            "etag": info.get("etag"),
        }

    # ==================== 内部实现 ====================

    def _reconcile_lost_move(self, part_path: str, remote_path: str, local_size: int,
                             overwrite: bool, op_id: str, exc: Exception) -> dict:
        """MOVE 响应丢失：先核对两个对象，绝不盲目重传或静默当成功。"""
        part_info = self._safe_info(part_path)
        final_info = self._safe_info(remote_path)

        if part_info is not None:
            # 临时对象仍在：本次 MOVE 未生效，清掉临时对象后允许上层重传该文件
            self._try_delete(part_path)
            raise exc

        if (
            not overwrite
            and final_info is not None
            and not final_info.get("is_dir")
            and final_info.get("size") == local_size
        ):
            # 新增文件的 MOVE 已在服务端落地，只是响应丢了
            return {
                "status": "reconciled",
                "op_id": op_id,
                "size": local_size,
                "etag": final_info.get("etag"),
            }

        raise WebDavUncertainCommitError(
            f"WebDAV MOVE 响应丢失且结果不确定: {remote_path}"
        ) from exc

    def _safe_info(self, path: str) -> Optional[dict]:
        try:
            return self.info(path)
        except Exception:
            return None

    def _try_delete(self, path: str) -> bool:
        try:
            self.delete(path)
            return True
        except Exception:
            return False

    def _request(self, method: str, path: str, **kwargs):
        """发出请求；重定向只允许同源，绝不把凭据送到另一台主机。"""
        url = self._url(path)
        kwargs.setdefault("allow_redirects", False)

        for _ in range(self.MAX_REDIRECTS + 1):
            response = self.session.request(
                method,
                url,
                timeout=self.timeout,
                **kwargs,
            )
            status = getattr(response, "status_code", 0)
            if status not in self.REDIRECT_STATUSES:
                return response

            headers = getattr(response, "headers", None) or {}
            location = headers.get("Location") if hasattr(headers, "get") else None
            if not location:
                return response

            next_url = urljoin(url, location)
            if not self._same_origin(self.url, next_url):
                raise requests.HTTPError(
                    "WebDAV 拒绝跨主机重定向转发凭据", response=response
                )
            url = next_url

        raise requests.HTTPError("WebDAV 重定向次数过多", response=response)

    def _url(self, path: str) -> str:
        self._validate_relative_path(path)
        remote_path = self._normalize_path(
            posixpath.join(self.root_path, str(path).lstrip("/"))
        )
        self._assert_within_root(remote_path)
        if remote_path == "/":
            return self.url
        encoded = "/".join(quote(part, safe="") for part in remote_path.strip("/").split("/"))
        return f"{self.url}/{encoded}"

    def _assert_within_root(self, remote_path: str):
        root = self.root_path
        if root == "/":
            return
        if remote_path == root or remote_path.startswith(root + "/"):
            return
        raise ValueError(f"WebDAV 路径超出配置根目录: {remote_path}")

    def _relative_from_base(self, href_path: str) -> str:
        """把已解码的 href 路径转换为相对配置根的路径。"""
        base_path = self._decoded_path(self.url).rstrip("/")
        rel_path = href_path
        if base_path and rel_path.startswith(base_path):
            remainder = rel_path[len(base_path):]
            if not remainder or remainder.startswith("/"):
                rel_path = remainder
        elif base_path and rel_path == base_path:
            rel_path = ""

        if self.root_path != "/":
            if rel_path == self.root_path:
                rel_path = ""
            elif rel_path.startswith(self.root_path + "/"):
                rel_path = rel_path[len(self.root_path):]
        return self._normalize_path(rel_path)

    @classmethod
    def _decoded_path(cls, url: str) -> str:
        return unquote(cls._path_from_url(url))

    @staticmethod
    def _path_from_url(url: str) -> str:
        return urlsplit(url).path or "/"

    @staticmethod
    def _validate_relative_path(path: str):
        normalized = str(path or "").replace("\\", "/")
        for part in normalized.split("/"):
            if part == "..":
                raise ValueError(f"WebDAV 路径不允许越界: {path}")

    @classmethod
    def _normalize_path(cls, path: str) -> str:
        cls._validate_relative_path(path)
        normalized = posixpath.normpath("/" + str(path or "/").replace("\\", "/").strip("/"))
        return "/" if normalized == "/." else normalized

    @staticmethod
    def _same_origin(base_url: str, other_url: str) -> bool:
        def origin(raw_url: str):
            parts = urlsplit(raw_url)
            scheme = (parts.scheme or "").lower()
            host = (parts.hostname or "").lower()
            port = parts.port
            if port is None:
                port = 443 if scheme == "https" else 80
            return scheme, host, port

        return origin(base_url) == origin(other_url)

    @staticmethod
    def _propfind_body() -> str:
        return """<?xml version="1.0" encoding="utf-8"?>
<propfind xmlns="DAV:">
  <prop>
    <resourcetype/>
    <getcontentlength/>
    <getlastmodified/>
    <getetag/>
  </prop>
</propfind>"""

    @classmethod
    def _parse_multistatus(cls, body: str) -> list[dict]:
        """逐 propstat 解析 207：只合并 2xx 属性页，失败页跳过。"""
        root = ET.fromstring(body)
        items = []
        for response in root.findall("{DAV:}response"):
            href = response.findtext("{DAV:}href", default="")
            merged = {"is_dir": False, "size": None, "modified": None, "etag": None}
            has_prop = False
            valid = False

            for propstat in response.findall("{DAV:}propstat"):
                prop = propstat.find("{DAV:}prop")
                if prop is None:
                    continue
                has_prop = True

                status_node = propstat.find("{DAV:}status")
                if status_node is not None:
                    code = cls._status_code(status_node.text or "")
                    if code is None or not (200 <= code < 300):
                        continue

                valid = True
                resourcetype = prop.find("{DAV:}resourcetype")
                if resourcetype is not None and resourcetype.find("{DAV:}collection") is not None:
                    merged["is_dir"] = True

                size_text = prop.findtext("{DAV:}getcontentlength")
                if size_text and str(size_text).strip().isdigit():
                    merged["size"] = int(str(size_text).strip())

                if merged["modified"] is None:
                    modified_text = prop.findtext("{DAV:}getlastmodified")
                    if modified_text:
                        merged["modified"] = cls._parse_modified(modified_text)

                if merged["etag"] is None:
                    etag_text = prop.findtext("{DAV:}getetag")
                    if etag_text:
                        merged["etag"] = str(etag_text).strip().strip('"')

            if not has_prop or not valid:
                continue
            items.append({"href": href, **merged})
        return items

    @staticmethod
    def _status_code(text: str) -> Optional[int]:
        match = re.search(r"\s(\d{3})\b", text or "")
        return int(match.group(1)) if match else None

    @staticmethod
    def _parse_modified(value: Optional[str]) -> Optional[float]:
        if not value:
            return None
        try:
            return parsedate_to_datetime(value).timestamp()
        except Exception:
            return None

    @staticmethod
    def _raise_for_status(response, expected: set[int]):
        if response.status_code not in expected:
            raise requests.HTTPError(
                f"WebDAV {response.request.method} HTTP {response.status_code}",
                response=response,
            )
