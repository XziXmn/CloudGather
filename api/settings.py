"""
系统设置 API
处理 OpenList 配置等系统设置
"""

import logging
import posixpath
import re
import time
from pathlib import Path
from typing import Optional
from flask import Blueprint, jsonify, request
import requests

from api.context import get_bot_auth, get_scheduler
from core.backup import (
    BackupConflictError,
    create_backup,
    list_backups,
    restore_backup,
    verify_backup,
)
from core.config_migration import (
    DEFAULT_SYSTEM_CONFIG,
    normalize_extensions_config,
    normalize_openlist_config,
    normalize_system_config,
    normalize_webdav_config,
)
from core.config_store import atomic_write_json, safe_load_json
from core.webdav_client import WebDavClient

# 配置文件路径
OPENLIST_CONFIG_PATH = Path('config/openlist.json')
WEBDAV_CONFIG_PATH = Path('config/webdav.json')
EXTENSIONS_CONFIG_PATH = Path('config/extensions.json')
SYSTEM_CONFIG_PATH = Path('config/system.json')

settings_bp = Blueprint('settings', __name__)

# 全局变量，由 init_settings_bp 初始化
_is_docker = False


def init_settings_bp(is_docker: bool, config_dir: Optional[str] = None,
                     bot_auth=None):
    """初始化设置蓝图。

    Args:
        is_docker: 是否运行在 Docker 环境
        config_dir: 可选配置目录；提供时统一改写四个模块级配置路径
        bot_auth: 可选的 Bot 凭据管理器（不传时按配置目录懒加载）
    """
    global _is_docker, OPENLIST_CONFIG_PATH, WEBDAV_CONFIG_PATH
    global EXTENSIONS_CONFIG_PATH, SYSTEM_CONFIG_PATH
    _is_docker = is_docker
    settings_bp.bot_auth = bot_auth
    settings_bp.config_dir = Path(config_dir) if config_dir else None

    if config_dir:
        config_path = Path(config_dir)
        OPENLIST_CONFIG_PATH = config_path / 'openlist.json'
        WEBDAV_CONFIG_PATH = config_path / 'webdav.json'
        EXTENSIONS_CONFIG_PATH = config_path / 'extensions.json'
        SYSTEM_CONFIG_PATH = config_path / 'system.json'

    # 确保配置目录存在
    for path in (OPENLIST_CONFIG_PATH, WEBDAV_CONFIG_PATH, EXTENSIONS_CONFIG_PATH, SYSTEM_CONFIG_PATH):
        try:
            path.parent.mkdir(parents=True, exist_ok=True)
        except OSError:
            pass


def _safe_error(exc: Exception, limit: int = 300) -> str:
    """返回可安全回显给前端的错误摘要：截断并去除 HTML 标签。"""
    message = str(exc or "")
    message = re.sub(r"<[^>]*>", " ", message)
    message = re.sub(r"\s+", " ", message).strip()
    if len(message) > limit:
        message = message[:limit] + "..."
    return message or "未知错误"


def _normalize_identity(url: str, username: str) -> tuple[str, str]:
    """规范化服务器地址与用户名，用于判断凭据是否可复用。"""
    return ((url or "").strip().rstrip("/"), (username or "").strip())


def _sanitize_public_config(config: dict, secret_keys: tuple[str, ...]) -> dict:
    """隐藏敏感字段并给出 has_* 标记。"""
    public = dict(config or {})
    for key in secret_keys:
        value = public.get(key) or ""
        public[key] = ""
        public[f"has_{key}"] = bool(str(value).strip())
    return public


def load_openlist_config() -> dict:
    """加载 OpenList 配置（兼容旧 alist.json 与别名字段，损坏文件会被备份）"""
    if OPENLIST_CONFIG_PATH.exists():
        data, error = safe_load_json(OPENLIST_CONFIG_PATH, default={})
        if error:
            logging.error(error)
        return normalize_openlist_config(data)
    legacy_path = OPENLIST_CONFIG_PATH.with_name('alist.json')
    if legacy_path.exists():
        data, error = safe_load_json(legacy_path, default={})
        if error:
            logging.error(error)
        return normalize_openlist_config(data)
    return {}


def save_openlist_config(config: dict) -> bool:
    """保存 OpenList 配置（原子写入）"""
    if atomic_write_json(OPENLIST_CONFIG_PATH, config):
        return True
    logging.error(f"保存 OpenList 配置失败: {OPENLIST_CONFIG_PATH}")
    return False


def load_webdav_config() -> dict:
    """加载 WebDAV 配置（兼容旧键名，损坏文件会被备份并返回空配置）"""
    data, error = safe_load_json(WEBDAV_CONFIG_PATH, default={})
    if error:
        logging.error(error)
    return normalize_webdav_config(data)


def save_webdav_config(config: dict) -> bool:
    """保存 WebDAV 配置（原子写入）"""
    if atomic_write_json(WEBDAV_CONFIG_PATH, config):
        return True
    logging.error(f"保存 WebDAV 配置失败: {WEBDAV_CONFIG_PATH}")
    return False


def create_webdav_client(config: dict) -> WebDavClient:
    """根据配置创建 WebDAV 客户端"""
    return WebDavClient(
        url=(config.get('url') or '').strip(),
        username=(config.get('username') or '').strip(),
        password=(config.get('password') or '').strip(),
        root_path=(config.get('root_path') or '/').strip() or '/',
        timeout=int(config.get('timeout') or 30)
    )


@settings_bp.route('/settings/openlist', methods=['GET'])
def get_openlist_config():
    """获取 OpenList 配置"""
    config = load_openlist_config()
    # 密码与 Token 永不回显，仅返回是否已配置
    return jsonify({'success': True, 'config': _sanitize_public_config(config, ('password', 'token'))})


@settings_bp.route('/settings/openlist', methods=['POST'])
def save_openlist_config_api():
    """保存 OpenList 配置"""
    try:
        data = request.get_json()
        if not data:
            return jsonify({'success': False, 'error': '无效的请求数据'}), 400
        
        # 验证必需字段
        url = data.get('url', '').strip()
        if not url:
            return jsonify({'success': False, 'error': '服务器地址不能为空'}), 400
        
        # 构建配置对象
        config = {
            'url': url,
            'username': data.get('username', '').strip(),
            'password': data.get('password', '').strip(),
            'token': data.get('token', '').strip(),
            'public_url': data.get('public_url', '').strip()
        }
        
        # 未提供新凭据时，只有服务器地址与用户名都未变才复用旧值；
        # 换了地址/用户名仍复用旧密码会把它发送到另一台服务器。
        old_config = load_openlist_config()
        identity_unchanged = _normalize_identity(config['url'], config['username']) == _normalize_identity(
            old_config.get('url', ''), old_config.get('username', '')
        )
        if identity_unchanged:
            if not config['password']:
                config['password'] = old_config.get('password', '') or ''
            if not config['token']:
                config['token'] = old_config.get('token', '') or ''
        else:
            config['password'] = config['password'] or ''
            config['token'] = config['token'] or ''

        # Token 与密码至少保留一个凭据来源（允许都为空，表示稍后配置）
        config['password'] = config['password'].strip()
        config['token'] = config['token'].strip()
        
        # 保存配置
        if save_openlist_config(config):
            logging.info(f"✅ OpenList 配置已保存: {url}")
            return jsonify({'success': True, 'message': '配置已保存'})
        else:
            return jsonify({'success': False, 'error': '保存配置失败'}), 500
            
    except Exception as e:
        logging.error(f"保存 OpenList 配置异常: {e}")
        return jsonify({'success': False, 'error': _safe_error(e)}), 500


@settings_bp.route('/settings/openlist/test', methods=['POST'])
def test_openlist_connection():
    """测试 OpenList 连接"""
    try:
        data = request.get_json()
        if not data:
            return jsonify({'success': False, 'error': '无效的请求数据'}), 400
        
        url = data.get('url', '').strip()
        username = data.get('username', '').strip()
        password = data.get('password', '').strip()
        token = data.get('token', '').strip()

        # 前端不回显凭据：两者都留空时，只有身份一致才复用已保存凭据
        if not token and not password:
            old_config = load_openlist_config()
            if _normalize_identity(url, username) == _normalize_identity(
                old_config.get('url', ''), old_config.get('username', '')
            ):
                token = (old_config.get('token') or '').strip()
                password = (old_config.get('password') or '').strip()
        
        if not url:
            return jsonify({'success': False, 'error': '服务器地址不能为空'}), 400
        
        # 优先级：如果提供了 token，直接测试 token（即使也提供了用户名密码）
        if token:
            test_result = _test_with_token(url, token)
            if test_result['success']:
                payload = {
                    'success': True,
                    'message': 'Token 验证成功',
                    'latency_ms': test_result.get('latency_ms'),
                }
                if test_result.get('user'):
                    payload['user'] = test_result['user']
                return jsonify(payload)
            else:
                return jsonify({'success': False, 'error': test_result.get('error', 'Token 验证失败')})
        
        # 如果没有 token 但提供了用户名和密码，尝试登录获取 token
        elif username and password:
            login_result = _login_openlist(url, username, password)
            if login_result['success']:
                payload = {
                    'success': True,
                    'message': '用户名密码验证成功',
                    'latency_ms': login_result.get('latency_ms'),
                }
                if login_result.get('user'):
                    payload['user'] = login_result['user']
                return jsonify(payload)
            else:
                return jsonify({'success': False, 'error': login_result.get('error', '登录失败')})
        
        # 如果什么都没提供
        else:
            return jsonify({'success': False, 'error': '请提供 Token 或用户名密码'})
        
    except Exception as e:
        logging.error(f"测试 OpenList 连接异常: {e}")
        return jsonify({'success': False, 'error': _safe_error(e)}), 500


@settings_bp.route('/settings/webdav', methods=['GET'])
def get_webdav_config():
    """获取 WebDAV 配置"""
    config = load_webdav_config()
    return jsonify({'success': True, 'config': _sanitize_public_config(config, ('password',))})


@settings_bp.route('/settings/webdav', methods=['POST'])
def save_webdav_config_api():
    """保存 WebDAV 配置"""
    try:
        data = request.get_json() or {}
        url = data.get('url', '').strip()
        if not url:
            if save_webdav_config({}):
                return jsonify({'success': True, 'message': 'WebDAV 配置已清空'})
            return jsonify({'success': False, 'error': '保存配置失败'}), 500

        config = {
            'url': url,
            'username': data.get('username', '').strip(),
            'password': data.get('password', '').strip(),
            'root_path': data.get('root_path', '/').strip() or '/',
            'timeout': int(data.get('timeout') or 30)
        }
        # 仅当地址与用户名都未变时复用旧密码
        old_config = load_webdav_config()
        identity_unchanged = _normalize_identity(config['url'], config['username']) == _normalize_identity(
            old_config.get('url', ''), old_config.get('username', '')
        )
        if identity_unchanged and not config['password']:
            config['password'] = old_config.get('password', '') or '' 
        if config['timeout'] < 5:
            config['timeout'] = 5
        if config['timeout'] > 300:
            config['timeout'] = 300

        if save_webdav_config(config):
            logging.info(f"✅ WebDAV 配置已保存: {url}")
            return jsonify({'success': True, 'message': '配置已保存'})
        return jsonify({'success': False, 'error': '保存配置失败'}), 500
    except Exception as e:
        logging.error(f"保存 WebDAV 配置异常: {e}")
        return jsonify({'success': False, 'error': _safe_error(e)}), 500


@settings_bp.route('/settings/webdav/test', methods=['POST'])
def test_webdav_connection():
    """测试 WebDAV 连接"""
    try:
        data = request.get_json() or {}
        if not data.get('url', '').strip():
            return jsonify({'success': False, 'error': 'WebDAV 地址不能为空'}), 400
        if not data.get('password', '').strip():
            old_config = load_webdav_config()
            if _normalize_identity(data.get('url', ''), data.get('username', '')) == _normalize_identity(
                old_config.get('url', ''), old_config.get('username', '')
            ):
                data['password'] = old_config.get('password', '')

        client = create_webdav_client(data)
        if client.test_connection():
            return jsonify({'success': True, 'message': 'WebDAV 连接成功'})
        return jsonify({'success': False, 'error': 'WebDAV 根目录不可访问'})
    except Exception as e:
        logging.error(f"测试 WebDAV 连接异常: {e}")
        return jsonify({'success': False, 'error': _safe_error(e)}), 500


@settings_bp.route('/webdav/directories', methods=['GET'])
def api_webdav_directories():
    """列出 WebDAV 远端目录"""
    path = request.args.get('path', '/') or '/'
    try:
        config = load_webdav_config()
        if not config.get('url'):
            return jsonify({'success': False, 'error': '请先保存 WebDAV 配置', 'current_path': path, 'directories': []})
        client = create_webdav_client(config)
        dirs = client.list_dir(path)
        parent_path = posixpath.dirname(path.rstrip('/')) or '/'
        return jsonify({
            'success': True,
            'current_path': path,
            'parent_path': parent_path if parent_path != path else None,
            'directories': dirs
        })
    except Exception as e:
        return jsonify({'success': False, 'error': _safe_error(e), 'current_path': path, 'directories': []})


def create_openlist_client(config: dict):
    """根据配置字典构建 OpenListClient。"""
    from core.openlist_client import OpenListClient

    return OpenListClient(
        url=(config.get('url') or '').strip(),
        username=(config.get('username') or '').strip() or None,
        password=config.get('password') or None,
        token=(config.get('token') or '').strip() or None,
        public_url=(config.get('public_url') or '').strip() or None,
        timeout=15,
    )


def _clean_openlist_token(token: str) -> str:
    raw = str(token or '').strip()
    if raw.lower().startswith('bearer '):
        raw = raw[7:].strip()
    return raw


def _extract_openlist_user(data: dict) -> dict:
    user = data.get('data') if isinstance(data, dict) else {}
    if not isinstance(user, dict):
        user = {}
    return {
        'username': user.get('username') or '',
        'base_path': user.get('base_path') or '/',
        'permission': user.get('permission'),
        'role': user.get('role'),
    }


def _test_with_token(url: str, token: str) -> dict:
    """使用原始 Token 测试连接（不带 Bearer 前缀，并拦截 guest 回落）。"""
    try:
        cleaned = _clean_openlist_token(token)
        headers = {'Authorization': cleaned}
        started = time.monotonic()
        response = requests.get(f"{url}/api/me", headers=headers, timeout=10)
        latency_ms = int((time.monotonic() - started) * 1000)
        
        if response.status_code == 200:
            data = response.json()
            if data.get('code') == 200:
                user = _extract_openlist_user(data)
                if user.get('username') == 'guest':
                    return {
                        'success': False,
                        'error': '当前回落为游客身份，Token 无效或未生效（请填写 OpenList 后台「设置 → 其他」中的令牌）',
                    }
                return {'success': True, 'user': user, 'latency_ms': latency_ms}
            else:
                return {'success': False, 'error': data.get('message', '未知错误')}
        else:
            return {'success': False, 'error': f'HTTP {response.status_code}'}
            
    except requests.exceptions.Timeout:
        return {'success': False, 'error': '连接超时'}
    except requests.exceptions.ConnectionError:
        return {'success': False, 'error': '无法连接到服务器'}
    except Exception as e:
        return {'success': False, 'error': _safe_error(e)}


@settings_bp.route('/openlist/browse', methods=['GET'])
def api_openlist_browse():
    """浏览已配置 OpenList 实例的目录与挂载存储（只读）。"""
    raw_path = (request.args.get('path') or '/').strip() or '/'
    parts = [part for part in raw_path.split('/') if part and part != '.']
    if '..' in parts:
        return jsonify({'success': False, 'error': '路径不允许包含 ..'}), 400
    norm_path = '/' + '/'.join(parts)
    refresh = str(request.args.get('refresh') or '').strip().lower() in ('1', 'true', 'yes')

    config = load_openlist_config()
    url = (config.get('url') or '').strip()
    if not url:
        return jsonify({
            'success': True,
            'configured': False,
            'connected': False,
            'current_path': '/',
            'parent_path': None,
            'total': 0,
            'items': [],
        })

    client = create_openlist_client(config)
    started = time.monotonic()
    payload, err = client.list_dir_strict(norm_path, page=1, per_page=200, refresh=refresh)
    latency_ms = int((time.monotonic() - started) * 1000)

    if err is not None or payload is None:
        return jsonify({
            'success': False,
            'configured': True,
            'connected': False,
            'url': url,
            'current_path': norm_path,
            'latency_ms': latency_ms,
            'items': [],
            'error': err or '读取目录失败',
        })

    raw_items = payload.get('content') or []
    items = []
    for entry in raw_items:
        if not isinstance(entry, dict):
            continue
        name = entry.get('name') or ''
        if not name:
            continue
        is_dir = bool(entry.get('is_dir'))
        full_path = f"{norm_path.rstrip('/')}/{name}" if norm_path != '/' else f"/{name}"
        items.append({
            'name': name,
            'is_dir': is_dir,
            'size': int(entry.get('size') or 0) if not is_dir else 0,
            'modified': entry.get('modified') or '',
            'path': full_path,
        })
    items.sort(key=lambda item: (0 if item['is_dir'] else 1, item['name'].lower()))

    parent_path = posixpath.dirname(norm_path.rstrip('/')) or '/' if norm_path != '/' else None
    return jsonify({
        'success': True,
        'configured': True,
        'connected': True,
        'url': url,
        'current_path': norm_path,
        'parent_path': parent_path,
        'total': int(payload.get('total') or len(items)),
        'latency_ms': latency_ms,
        'items': items,
    })


@settings_bp.route('/openlist/mkdir', methods=['POST'])
def api_openlist_mkdir():
    """在已配置的 OpenList 实例中创建目录（仅管理员路由）。"""
    data = request.get_json(silent=True) or {}
    raw_path = str(data.get('path') or '').strip()
    if not raw_path:
        return jsonify({'success': False, 'error': '目录路径不能为空'}), 400
    parts = [part for part in raw_path.replace('\\', '/').split('/') if part and part != '.']
    if '..' in parts:
        return jsonify({'success': False, 'error': '路径不允许包含 ..'}), 400
    if not parts:
        return jsonify({'success': False, 'error': '不能创建根目录'}), 400
    norm_path = '/' + '/'.join(parts)

    config = load_openlist_config()
    if not (config.get('url') or '').strip():
        return jsonify({'success': False, 'error': '请先配置 OpenList 服务器'}), 400

    client = create_openlist_client(config)
    try:
        client.ensure_dir(norm_path)
        return jsonify({'success': True, 'path': norm_path})
    except Exception as exc:
        return jsonify({'success': False, 'error': _safe_error(exc)}), 400
    finally:
        client.close()


def _login_openlist(url: str, username: str, password: str) -> dict:
    """登录 OpenList"""
    try:
        # 调用登录接口
        login_url = f"{url}/api/auth/login"
        payload = {
            'username': username,
            'password': password
        }
        started = time.monotonic()
        response = requests.post(login_url, json=payload, timeout=10)
        latency_ms = int((time.monotonic() - started) * 1000)
        
        if response.status_code == 200:
            data = response.json()
            if data.get('code') == 200:
                token = data.get('data', {}).get('token')
                if token:
                    result = {'success': True, 'token': token, 'latency_ms': latency_ms}
                    try:
                        me_resp = requests.get(
                            f"{url}/api/me",
                            headers={'Authorization': _clean_openlist_token(token)},
                            timeout=5,
                        )
                        if me_resp.status_code == 200:
                            me_data = me_resp.json()
                            if me_data.get('code') == 200:
                                result['user'] = _extract_openlist_user(me_data)
                    except Exception:
                        pass
                    return result
                else:
                    return {'success': False, 'error': '未返回 Token'}
            else:
                return {'success': False, 'error': data.get('message', '登录失败')}
        else:
            return {'success': False, 'error': f'HTTP {response.status_code}'}
            
    except requests.exceptions.Timeout:
        return {'success': False, 'error': '连接超时'}
    except requests.exceptions.ConnectionError:
        return {'success': False, 'error': '无法连接到服务器'}
    except Exception as e:
        return {'success': False, 'error': _safe_error(e)}


# ========== 文件扩展名设置 ==========

def load_extensions_config() -> dict:
    """加载文件扩展名配置（兼容列表与无点后缀）"""
    data, error = safe_load_json(EXTENSIONS_CONFIG_PATH, default=None)
    if error:
        logging.error(error)
    return normalize_extensions_config(data)


def save_extensions_config(config: dict) -> bool:
    """保存文件扩展名配置（原子写入）"""
    if atomic_write_json(EXTENSIONS_CONFIG_PATH, config):
        return True
    logging.error(f"保存文件扩展名配置失败: {EXTENSIONS_CONFIG_PATH}")
    return False


@settings_bp.route('/settings/extensions', methods=['GET'])
def get_extensions_config():
    """获取文件扩展名配置"""
    config = load_extensions_config()
    return jsonify({'success': True, 'extensions': config})


@settings_bp.route('/settings/extensions', methods=['POST'])
def save_extensions_config_api():
    """保存文件扩展名配置"""
    try:
        data = request.get_json()
        if not data:
            return jsonify({'success': False, 'error': '无效的请求数据'}), 400
        
        # 构建配置对象
        config = {
            'subtitle': data.get('subtitle', '').strip(),
            'image': data.get('image', '').strip(),
            'nfo': data.get('nfo', '').strip(),
            'other': data.get('other', '').strip()
        }
        
        # 验证扩展名格式
        for key, value in config.items():
            if value and key != 'other':  # other 可以为空
                exts = [e.strip() for e in value.split(',') if e.strip()]
                for ext in exts:
                    if not ext.startswith('.'):
                        return jsonify({
                            'success': False, 
                            'error': f'扩展名格式错误: "{ext}" 必须以点开头'
                        }), 400
        
        # 保存配置
        if save_extensions_config(config):
            logging.info(f"✅ 文件扩展名配置已保存")
            return jsonify({'success': True, 'message': '配置已保存'})
        else:
            return jsonify({'success': False, 'error': '保存配置失败'}), 500
            
    except Exception as e:
        logging.error(f"保存文件扩展名配置异常: {e}")
        return jsonify({'success': False, 'error': _safe_error(e)}), 500


# ========== 系统通用设置 ==========

SYSTEM_CONFIG_DEFAULTS = dict(DEFAULT_SYSTEM_CONFIG)


def load_system_config() -> dict:
    """加载系统通用配置，兼容旧键名并补齐安全默认值。"""
    data, error = safe_load_json(SYSTEM_CONFIG_PATH, default=None)
    if error:
        logging.error(error)
    return normalize_system_config(data)


def save_system_config(config: dict) -> bool:
    """保存系统通用配置（原子写入）"""
    if atomic_write_json(SYSTEM_CONFIG_PATH, config):
        return True
    logging.error(f"保存系统配置失败: {SYSTEM_CONFIG_PATH}")
    return False


def _get_bot_manager():
    """获取 Bot 管理器：优先使用注入实例，否则按配置目录懒加载。"""
    manager = get_bot_auth(settings_bp)
    if manager is not None:
        return manager

    config_dir = getattr(settings_bp, 'config_dir', None) or SYSTEM_CONFIG_PATH.parent
    from core.bot_auth import BotAuthManager
    manager = BotAuthManager(Path(config_dir) / 'bot_config.json')
    settings_bp.bot_auth = manager
    return manager


def _get_config_dir() -> Path:
    """当前配置目录（与 init_settings_bp 注入的目录保持一致）。"""
    configured = getattr(settings_bp, 'config_dir', None)
    if configured:
        return Path(configured)
    return SYSTEM_CONFIG_PATH.parent


@settings_bp.route('/settings/bot', methods=['GET'])
def api_get_bot_settings():
    """读取 Bot 设置（凭据只显示前缀，绝不返回摘要）。"""
    manager = _get_bot_manager()
    return jsonify({'success': True, **manager.get_public_config()})


@settings_bp.route('/settings/bot', methods=['POST'])
def api_update_bot_settings():
    """更新 Bot 开关与限流。"""
    manager = _get_bot_manager()
    data = request.get_json(silent=True) or {}
    try:
        config = manager.update_settings(
            enabled=data.get('enabled'),
            rate_limit_per_minute=data.get('rate_limit_per_minute'),
            write_enabled=data.get('write_enabled'),
        )
    except ValueError as exc:
        return jsonify({'success': False, 'error': str(exc)}), 400
    return jsonify({'success': True, **config})


@settings_bp.route('/settings/bot/principals', methods=['POST'])
def api_create_bot_principal():
    """创建 Bot 凭据，明文 token 仅在此响应中出现一次。"""
    manager = _get_bot_manager()
    data = request.get_json(silent=True) or {}
    scopes = data.get('scopes')
    if not scopes and data.get('allow_write'):
        from core.bot_auth import READ_SCOPES, WRITE_SCOPES
        scopes = list(READ_SCOPES) + list(WRITE_SCOPES)
    try:
        principal, token = manager.create_principal(
            name=data.get('name'),
            scopes=scopes,
            allowed_task_ids=data.get('allowed_task_ids'),
        )
    except ValueError as exc:
        return jsonify({'success': False, 'error': str(exc)}), 400
    return jsonify({'success': True, 'principal': principal, 'token': token})


@settings_bp.route('/settings/bot/principals/<principal_id>/rotate', methods=['POST'])
def api_rotate_bot_principal(principal_id: str):
    """轮换凭据，旧 token 立即失效。"""
    manager = _get_bot_manager()
    try:
        result = manager.rotate_principal(principal_id)
    except ValueError as exc:
        return jsonify({'success': False, 'error': str(exc)}), 400
    if result is None:
        return jsonify({'success': False, 'error': '凭据不存在'}), 404
    principal, token = result
    return jsonify({'success': True, 'principal': principal, 'token': token})


@settings_bp.route('/settings/bot/principals/<principal_id>/revoke', methods=['POST'])
def api_revoke_bot_principal(principal_id: str):
    """撤销凭据。"""
    manager = _get_bot_manager()
    principal = manager.revoke_principal(principal_id)
    if principal is None:
        return jsonify({'success': False, 'error': '凭据不存在'}), 404
    return jsonify({'success': True, 'principal': principal})


@settings_bp.route('/settings/bot/principals/<principal_id>', methods=['DELETE'])
def api_delete_bot_principal(principal_id: str):
    """删除凭据。"""
    manager = _get_bot_manager()
    if not manager.delete_principal(principal_id):
        return jsonify({'success': False, 'error': '凭据不存在'}), 404
    return jsonify({'success': True})


@settings_bp.route('/settings/bot/audit', methods=['GET'])
def api_list_bot_audits():
    """列出 Bot 审计日志（最近优先，最多 200 条）。"""
    scheduler = get_scheduler(settings_bp)
    db = getattr(scheduler, 'db', None)
    if db is None or not hasattr(db, 'list_bot_audits'):
        return jsonify({'success': False, 'error': '审计日志不可用'}), 503

    try:
        limit = int(request.args.get('limit', 100))
    except (TypeError, ValueError):
        limit = 100
    limit = max(1, min(200, limit))

    action = (request.args.get('action') or '').strip() or None
    principal_id = (request.args.get('principal_id') or '').strip() or None
    items = db.list_bot_audits(
        limit=limit, principal_id=principal_id, action=action,
    )
    return jsonify({'success': True, 'items': items})


# ==================== 备份与恢复（v1.0.0-rc1） ====================

@settings_bp.route('/backups', methods=['GET'])
def api_list_backups():
    """列出全部可用备份摘要。"""
    config_dir = _get_config_dir()
    return jsonify({'success': True, 'items': list_backups(config_dir)})


@settings_bp.route('/backups', methods=['POST'])
def api_create_backup():
    """创建一份在线备份。"""
    data = request.get_json(silent=True) or {}
    note = data.get('note') or ''
    if not isinstance(note, str):
        return jsonify({'success': False, 'error': '备注必须是字符串'}), 400
    try:
        backup = create_backup(_get_config_dir(), note=note)
    except Exception as exc:
        return jsonify({'success': False, 'error': f'创建备份失败: {exc}'}), 500
    return jsonify({'success': True, 'backup': backup})


@settings_bp.route('/backups/<backup_id>/verify', methods=['POST'])
def api_verify_backup(backup_id: str):
    """校验指定备份的文件摘要与数据库完整性。"""
    config_dir = _get_config_dir()
    try:
        from core.backup import _resolve_backup_dir
        directory = _resolve_backup_dir(config_dir / 'backups', backup_id)
    except ValueError as exc:
        return jsonify({'success': False, 'error': str(exc)}), 400
    if not directory.is_dir():
        return jsonify({'success': False, 'error': '备份不存在'}), 404
    return jsonify({'success': True, 'result': verify_backup(directory)})


@settings_bp.route('/backups/<backup_id>/restore', methods=['POST'])
def api_restore_backup(backup_id: str):
    """恢复备份：必须显式 confirm，且拒绝活动运行期间在线恢复。"""
    data = request.get_json(silent=True) or {}
    if data.get('confirm') is not True:
        return jsonify({'success': False, 'error': '恢复操作需要 confirm=true 确认'}), 400

    config_dir = _get_config_dir()
    scheduler = get_scheduler(settings_bp)
    bot_auth = get_bot_auth(settings_bp)
    try:
        result = restore_backup(
            backup_id, config_dir, scheduler=scheduler, bot_auth=bot_auth,
        )
    except FileNotFoundError as exc:
        return jsonify({'success': False, 'error': str(exc)}), 404
    except BackupConflictError as exc:
        return jsonify({'success': False, 'error': str(exc)}), 409
    except ValueError as exc:
        return jsonify({'success': False, 'error': str(exc)}), 400
    except Exception as exc:
        return jsonify({'success': False, 'error': f'恢复失败: {exc}'}), 500
    return jsonify({'success': True, **result})


@settings_bp.route('/settings/system', methods=['GET'])
def get_system_config():
    """获取系统通用配置"""
    config = load_system_config()
    return jsonify({'success': True, 'config': config})


def _coerce_int(value, minimum: int, maximum: int) -> int:
    try:
        number = int(value)
    except (TypeError, ValueError):
        raise ValueError('必须是整数')
    return max(minimum, min(maximum, number))


def _coerce_float(value, minimum: float, maximum: float) -> float:
    try:
        number = float(value)
    except (TypeError, ValueError):
        raise ValueError('必须是数字')
    return max(minimum, min(maximum, number))


@settings_bp.route('/settings/system', methods=['POST'])
def save_system_config_api():
    """保存系统通用配置（未提供的字段沿用当前值）。"""
    try:
        data = request.get_json(silent=True) or {}
        current = load_system_config()
        config = dict(current)

        try:
            if 'sync_retry_count' in data:
                config['sync_retry_count'] = _coerce_int(data.get('sync_retry_count'), 0, 10)
            if 'max_concurrent_storages' in data:
                config['max_concurrent_storages'] = _coerce_int(
                    data.get('max_concurrent_storages'), 1, 4
                )
            if 'isolate_worker_process' in data:
                value = data.get('isolate_worker_process')
                if isinstance(value, str):
                    value = value.strip().lower() in ('1', 'true', 'yes', 'on')
                config['isolate_worker_process'] = bool(value)
            if 'worker_heartbeat_timeout' in data:
                config['worker_heartbeat_timeout'] = _coerce_float(
                    data.get('worker_heartbeat_timeout'), 1.0, 600.0
                )
            if 'enable_verified_delete' in data:
                value = data.get('enable_verified_delete')
                if isinstance(value, str):
                    value = value.strip().lower() in ('1', 'true', 'yes', 'on')
                config['enable_verified_delete'] = bool(value)
        except ValueError as exc:
            return jsonify({'success': False, 'error': f'配置项格式错误: {exc}'}), 400

        if save_system_config(config):
            logging.info("✅ 系统通用配置已保存")
            scheduler = get_scheduler(settings_bp)
            pool = getattr(scheduler, 'execution_pool', None)
            if pool is not None and hasattr(pool, 'set_max_workers'):
                try:
                    pool.set_max_workers(config['max_concurrent_storages'])
                except Exception:
                    pass
            return jsonify({'success': True, 'message': '配置已保存', 'config': config})
        return jsonify({'success': False, 'error': '保存配置失败'}), 500

    except Exception as e:
        logging.error(f"保存系统配置异常: {e}")
        return jsonify({'success': False, 'error': _safe_error(e)}), 500
