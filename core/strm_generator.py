"""
STRM 文件生成器核心模块
负责从 OpenList 生成 .strm 文件并同步相关文件（字幕、图片、NFO 等）
"""

import logging
import shutil
import os
import json
from datetime import datetime
from pathlib import Path
from typing import Optional, Callable, Dict, Any, Set, List
from collections import defaultdict

from core.models import StrmTask, StrmMode
from core.openlist_client import OpenListClient, OpenListFile
from core.strm_protection import StrmProtectionManager


class StrmGenerator:
    """STRM 文件生成器"""
    
    def __init__(
        self,
        task: StrmTask,
        log_callback: Optional[Callable[[str], None]] = None,
        db: Any = None
    ):
        """
        初始化生成器
        
        Args:
            task: STRM 任务对象
            log_callback: 日志回调函数
            db: 数据库管理对象
        """
        self.task = task
        self.log_callback = log_callback
        self.db = db
        
        # 统计信息
        self.stats = {
            'total': 0,
            'success': 0,
            'skipped': 0,
            'failed': 0,
            'strm_created': 0,
            'strm_skipped': 0,
            'strm_deleted': 0,
            'extra_synced': 0,  # 字幕、图片、NFO 等额外文件
            'extra_failed': 0,
            'scan_incomplete': False,
            'scan_errors': [],
            'deletion_skipped_reason': None,
        }

        # 本轮远端目录条目缓存：{目录: [原始条目]}，供额外文件同步复用
        self._dir_entries: Dict[str, List[Dict[str, Any]]] = {}

        # 智能保护管理器
        self.protection: Optional[StrmProtectionManager] = None
        if self.task.smart_protection:
            self.protection = StrmProtectionManager(
                target_dir=Path(self.task.target_dir),
                threshold=self.task.smart_protection.get('threshold', 100),
                grace_scans=self.task.smart_protection.get('grace_scans', 3),
                max_delete_ratio=self.task.smart_protection.get('max_delete_ratio', 0.3)
            )
    
    def log(self, message: str):
        """记录日志"""
        if self.log_callback:
            self.log_callback(message)
        else:
            logging.info(message)
    
    def run(self, progress_callback: Optional[Callable[[Dict[str, Any]], None]] = None) -> Dict[str, Any]:
        """
        执行 STRM 生成任务
        
        Args:
            progress_callback: 进度回调函数，接收进度信息字典
            
        Returns:
            执行结果统计信息
        """
        self.log(f"📋 开始执行 STRM 任务: {self.task.name}")
        self.log(f"🔗 源目录: {self.task.source_dir}")
        self.log(f"💾 目标目录: {self.task.target_dir}")
        self.log(f"📝 生成模式: {self.task.mode.value}")
        
        try:
            # 1. 创建 OpenList 客户端
            client = self._create_client()
            if not client:
                raise RuntimeError("创建 OpenList 客户端失败，请检查 OpenList 配置")

            # 2. 测试连接
            if not client.test_connection():
                raise RuntimeError("OpenList 连接测试失败，任务未执行")
            
            # 3. 遍历文件并生成 STRM
            self.log("🔍 开始扫描文件...")

            remote_files, scan_complete, scan_errors, dir_entries = self._scan_remote_files(client)
            self._dir_entries = dir_entries

            video_files: List[OpenListFile] = []
            for file in remote_files:
                if client.is_video_file(file):
                    video_files.append(file)

            if not scan_complete:
                self.stats['scan_incomplete'] = True
                self.stats['scan_errors'] = list(scan_errors or [])[:20]
                self.log(
                    f"⚠️ 远端扫描不完整（{len(scan_errors or [])} 处异常），本轮不做任何删除决策"
                )
                for error in self.stats['scan_errors'][:5]:
                    self.log(f"  ⚠ {error}")

            self.stats['total'] = len(video_files)
            self.log(f"📊 发现 {self.stats['total']} 个视频文件")

            if self.stats['total'] == 0:
                self.log("⚠️ 未发现任何视频文件")
                return self.stats

            # 4. 处理 BDMV 文件（如果有）
            video_files = self._process_bdmv_files(video_files)

            # 5. 收集现有的 .strm 文件
            target_dir = Path(self.task.target_dir)
            existing_strm = self._collect_existing_strm(target_dir)

            # 5.1 扁平化重名保护：不同远端路径映射到同一 .strm 时不能推断缺失
            flatten_collision = self._detect_flatten_collisions(video_files)
            if flatten_collision:
                self.stats['deletion_skipped_reason'] = 'flatten_collision'
                self.log("🛡 检测到扁平化重名冲突，本轮不做任何删除决策")

            # 6. 生成 .strm 文件
            generated_strm = set()
            for idx, file in enumerate(video_files, 1):
                # 更新进度
                if progress_callback:
                    progress_callback({
                        'done': idx,
                        'total': self.stats['total'],
                        'percent': int((idx / self.stats['total']) * 100),
                        'success': self.stats['success'],
                        'skipped': self.stats['skipped'],
                        'failed': self.stats['failed']
                    })
                
                try:
                    strm_path = self._generate_strm_for_file(client, file)
                    if strm_path:
                        generated_strm.add(strm_path)
                        self.stats['success'] += 1
                    else:
                        self.stats['skipped'] += 1
                except Exception as e:
                    self.log(f"❌ 处理失败: {file.full_path} - {e}")
                    self.stats['failed'] += 1
            
            # 7. 删除过时的 .strm 文件（多重安全门控）
            if self.task.sync_server:
                skip_reason = None
                if not scan_complete:
                    skip_reason = 'scan_incomplete'
                elif self.stats['failed'] > 0:
                    skip_reason = 'partial_failure'
                elif flatten_collision:
                    skip_reason = 'flatten_collision'

                if skip_reason:
                    self.stats['deletion_skipped_reason'] = skip_reason
                    self.log(
                        f"🛡 本轮跳过 .strm 删除决策（原因: {skip_reason}），"
                        "不推进任何保护计数"
                    )
                else:
                    self._sync_deletions(
                        existing_strm, generated_strm, scan_complete=scan_complete
                    )
            
            # 8. 同步本地删除到服务器：已暂停
            # 仅凭"本地文件缺失"就删除远端文件存在误删风险（本地目录未挂载、
            # 扫描不完整都会造成假缺失），在完整性复核落地前不执行任何远端删除。
            if getattr(self.task, 'sync_local_delete', False):
                self.log(
                    "🛡 已暂停「同步本地删除到服务器」：本版本不会因本地文件缺失而删除远端文件，"
                    "该功能将在删除复核机制完成后重新开放"
                )
            
            # 9. 输出统计信息
            self.log("=" * 50)
            self.log(f"✅ 任务完成!")
            self.log(f"📊 总计: {self.stats['total']} 个视频文件")
            self.log(f"✅ 成功: {self.stats['success']} 个")
            self.log(f"⏭️ 跳过: {self.stats['skipped']} 个")
            self.log(f"❌ 失败: {self.stats['failed']} 个")
            self.log(f"📝 生成 STRM: {self.stats['strm_created']} 个")
            self.log(f"🗑️ 删除 STRM: {self.stats['strm_deleted']} 个")
            if self.stats['extra_synced'] > 0:
                self.log(f"📎 同步额外文件: {self.stats['extra_synced']} 个")
            if self.stats['extra_failed'] > 0:
                self.log(f"⚠ 额外文件下载失败: {self.stats['extra_failed']} 个")
            if self.stats['scan_incomplete']:
                self.log("⚠ 本轮扫描不完整，已跳过全部删除决策")
            
            return self.stats
            
        except Exception as e:
            self.log(f"❌ 任务执行异常: {e}")
            import traceback
            self.log(traceback.format_exc())
            # 交给调度器标记 ERROR，不能把异常当成功
            raise
    
    def _scan_remote_files(self, client):
        """扫描远端文件，返回 (files, scan_complete, errors, dir_entries)。"""
        if isinstance(client, OpenListClient):
            try:
                return client.scan_all_files(self.task.source_dir)
            except Exception as exc:
                self.log(f"⚠ 递归扫描失败，回退逐项遍历: {exc}")
        files = list(client.iter_all_files(self.task.source_dir))
        return files, True, [], {}

    def _detect_flatten_collisions(self, files: List[OpenListFile]) -> bool:
        """扁平化模式下，不同远端路径映射到同一 .strm 时判定为重名冲突。"""
        if not getattr(self.task, 'flatten_mode', False):
            return False
        target_dir = Path(self.task.target_dir)
        seen: Dict[str, str] = {}
        collision = False
        for file in files:
            strm_path = target_dir / Path(file.name).with_suffix('.strm')
            key = str(strm_path)
            previous = seen.get(key)
            if previous is not None and previous != file.full_path:
                collision = True
                self.log(f"⚠ 扁平化重名冲突: {previous} 与 {file.full_path}")
            else:
                seen[key] = file.full_path
        return collision

    def _remember_generated_strm(self, strm_path: Path):
        """把本任务生成/确认的 .strm 记入 file_cache，作为删除决策的历史映射。"""
        if not self.db or not self.task:
            return
        try:
            stat = strm_path.stat()
            self.db.upsert_file_cache(
                task_id=self.task.id,
                path=str(strm_path),
                size=stat.st_size,
                mtime=stat.st_mtime,
                sync_status='SYNCED',
                synced_at=datetime.now().isoformat(),
                metadata=json.dumps({'type': 'strm'}, ensure_ascii=False),
            )
        except Exception:
            pass

    def _known_generated_strm(self):
        """返回本任务历史上生成过的 .strm 集合；无数据库或查询失败返回 None。"""
        if not self.db or not self.task:
            return None
        try:
            rows = self.db.get_history(self.task.id, limit=5000)
        except Exception:
            return None
        if not rows:
            return None
        known = set()
        for row in rows:
            status = str(row.get('status') or '')
            if status in ('SYNCED', 'SKIPPED'):
                path = str(row.get('path') or '')
                if path:
                    known.add(path)
        return known or None

    def _create_client(self) -> Optional[OpenListClient]:
        """创建 OpenList 客户端"""
        # 从全局配置加载（如果任务未配置）
        from api.settings import load_openlist_config, load_extensions_config
        global_config = load_openlist_config()
        ext_config = load_extensions_config()
        
        url = self.task.openlist_url or global_config.get('url')
        username = self.task.openlist_username or global_config.get('username')
        password = self.task.openlist_password or global_config.get('password')
        token = self.task.openlist_token or global_config.get('token')
        public_url = self.task.openlist_public_url or global_config.get('public_url')
        
        if not url:
            self.log("❌ 未配置 OpenList 服务器地址")
            return None
        
        # 解析自定义扩展名
        subtitle_exts = [e.strip() for e in ext_config.get('subtitle', '').split(',') if e.strip()]
        image_exts = [e.strip() for e in ext_config.get('image', '').split(',') if e.strip()]
        nfo_exts = [e.strip() for e in ext_config.get('nfo', '').split(',') if e.strip()]
        
        return OpenListClient(
            url=url,
            username=username,
            password=password,
            token=token,
            public_url=public_url,
            subtitle_extensions=subtitle_exts,
            image_extensions=image_exts,
            nfo_extensions=nfo_exts
        )
    
    def _process_bdmv_files(self, files: List[OpenListFile]) -> List[OpenListFile]:
        """
        处理 BDMV 蓝光原盘文件
        
        对于 BDMV 结构（/BDMV/STREAM/*.m2ts），收集同一电影的所有 .m2ts 文件，
        选择最大的一个，并使用电影根目录名称作为 .strm 文件名
        
        Args:
            files: 文件列表
            
        Returns:
            处理后的文件列表
        """
        # 识别 BDMV 文件
        bdmv_files = []
        non_bdmv_files = []
        
        for file in files:
            if '/BDMV/STREAM/' in file.full_path and file.suffix.lower() == '.m2ts':
                bdmv_files.append(file)
            else:
                non_bdmv_files.append(file)
        
        if not bdmv_files:
            return files
        
        self.log(f"🎬 发现 {len(bdmv_files)} 个 BDMV 文件，开始处理...")
        
        # 按电影分组（根据 BDMV 前的路径）
        bdmv_groups: Dict[str, List[OpenListFile]] = defaultdict(list)
        for file in bdmv_files:
            # 提取电影根目录：/Movies/Avatar/BDMV/STREAM/00001.m2ts -> /Movies/Avatar
            parts = file.full_path.split('/BDMV/')
            if len(parts) >= 2:
                movie_root = parts[0]
                bdmv_groups[movie_root].append(file)
        
        # 每组选择最大的文件
        selected_bdmv = []
        for movie_root, group in bdmv_groups.items():
            # 按大小排序，选择最大的
            largest = max(group, key=lambda f: f.size)
            # 修改文件名为电影根目录名称
            movie_name = Path(movie_root).name
            largest.name = f"{movie_name}.m2ts"
            selected_bdmv.append(largest)
            
            self.log(f"  📀 {movie_name}: 选择 {largest.size / (1024**3):.2f} GB 的主文件")
        
        return non_bdmv_files + selected_bdmv
    
    def _generate_strm_for_file(
        self,
        client: OpenListClient,
        file: OpenListFile
    ) -> Optional[Path]:
        """
        为单个视频文件生成 .strm 文件
        
        Args:
            client: OpenList 客户端
            file: 视频文件信息
            
        Returns:
            生成的 .strm 文件路径，如果跳过则返回 None
        """
        # 计算目标路径
        if self.task.flatten_mode:
            # 扁平化模式：所有文件放在根目录
            rel_path = file.name
        else:
            # 保持目录结构
            rel_path = file.full_path.replace(self.task.source_dir, '').lstrip('/')
        
        # 生成 .strm 文件路径
        target_dir = Path(self.task.target_dir)
        strm_path = target_dir / Path(rel_path).with_suffix('.strm')
        
        # 检查是否需要跳过
        if not self.task.overwrite and strm_path.exists():
            # 添加历史记录（跳过）
            if self.db:
                self.db.add_history_record(
                    task_id=self.task.id,
                    path=str(strm_path),
                    status="SKIPPED",
                    details="STRM Exists"
                )
                self._remember_generated_strm(strm_path)
            return strm_path
        
        # 确保目标目录存在
        strm_path.parent.mkdir(parents=True, exist_ok=True)
        
        # 生成 .strm 内容
        if self.task.mode == StrmMode.ALIST_URL:
            content = file.download_url
        elif self.task.mode == StrmMode.RAW_URL:
            content = file.raw_url
        elif self.task.mode == StrmMode.ALIST_PATH:
            content = file.full_path
        else:
            content = file.download_url
        
        # 写入 .strm 文件
        try:
            with open(strm_path, 'w', encoding='utf-8') as f:
                f.write(content)
            self.stats['strm_created'] += 1
            
            # 添加历史记录
            if self.db:
                self.db.add_history_record(
                    task_id=self.task.id,
                    path=str(strm_path),
                    status="SYNCED",
                    details="STRM Created"
                )
                self._remember_generated_strm(strm_path)
        except Exception as e:
            self.log(f"❌ 写入 STRM 失败: {strm_path} - {e}")
            raise

        # 同步额外文件（字幕、图片、NFO 等）
        if self.task.subtitle or self.task.image or self.task.nfo:
            self._sync_extra_files(
                client, file, strm_path.parent, dir_entries=self._dir_entries
            )
        
        return strm_path
    
    def _sync_extra_files(
        self,
        client: OpenListClient,
        video_file: OpenListFile,
        target_dir: Path,
        dir_entries: Optional[Dict[str, List[Dict[str, Any]]]] = None
    ):
        """
        同步额外文件（字幕、图片、NFO 等）

        Args:
            client: OpenList 客户端
            video_file: 视频文件信息
            target_dir: 目标目录
            dir_entries: 本轮按目录缓存的远端条目，命中时不再重复列目录
        """
        items = None
        if dir_entries is not None:
            items = dir_entries.get(video_file.path)
        if items is None:
            result = client.list_dir(video_file.path)
            if not result or 'content' not in result:
                return
            items = result['content']

        video_stem = video_file.stem

        for item in items:
            if item.get('is_dir'):
                continue
            
            file_name = item.get('name', '')
            file_path = Path(file_name)
            suffix = file_path.suffix.lower()
            
            # 检查是否为同名文件（去除扩展名比较）
            if file_path.stem != video_stem:
                continue
            
            should_sync = False
            if self.task.subtitle and suffix in client.SUBTITLE_EXTENSIONS:
                should_sync = True
            elif self.task.image and suffix in client.IMAGE_EXTENSIONS:
                should_sync = True
            elif self.task.nfo and suffix in client.NFO_EXTENSIONS:
                should_sync = True
            
            if should_sync:
                target_file = target_dir / file_name
                if target_file.exists() and not self.task.overwrite:
                    continue

                downloader = getattr(client, 'download_file', None)
                if not callable(downloader):
                    self.stats['extra_synced'] += 1
                    continue

                payload = dict(item)
                payload['_parent'] = video_file.path
                payload.setdefault(
                    'full_path',
                    f"{video_file.path}/{file_name}".replace('//', '/')
                )
                if downloader(payload, target_file):
                    self.stats['extra_synced'] += 1
                    self.log(f"  📎 已同步额外文件: {file_name}")
                else:
                    self.stats['extra_failed'] += 1
                    self.stats['failed'] += 1
                    self.log(f"  ❌ 同步额外文件失败: {file_name}")
    
    def _collect_existing_strm(self, target_dir: Path) -> Set[Path]:
        """
        收集目标目录中现有的 .strm 文件
        
        Args:
            target_dir: 目标目录
            
        Returns:
            现有 .strm 文件路径集合
        """
        if not target_dir.exists():
            return set()
        
        return set(target_dir.rglob('*.strm'))
    
    def reconstruct_cache_from_target(self, log_callback: Optional[Callable[[str], None]] = None) -> dict:
        """
        基于目标目录重构 STRM 缓存（Result-driven Reconstruction）
        扫描本地 .strm 文件，恢复其在缓存中的记录。
        """
        stats = {"found": 0, "matched": 0, "updated": 0, "errors": 0}
        if not self.db or not self.task:
            return stats

        if log_callback:
            log_callback(f"🔍 开始重构 STRM 任务缓存: {self.task.id}")
            log_callback(f"📂 扫描目标目录: {self.task.target_dir}")

        batch_records = []
        target_dir = Path(self.task.target_dir)
        try:
            # 遍历目标目录中的 .strm 文件
            for strm_file in target_dir.rglob("*.strm"):
                if not strm_file.is_file():
                    continue
                
                stats["found"] += 1
                try:
                    stats["matched"] += 1
                    
                    # 获取本地 .strm 元数据
                    stat = strm_file.stat()
                    
                    # 构建缓存记录
                    # 对于 STRM，我们直接使用 .strm 文件的绝对路径作为 Key，
                    # 这样与 _generate_strm_for_file 中的 history 上报保持一致。
                    record = {
                        "task_id": self.task.id,
                        "path": str(strm_file),
                        "size": stat.st_size,
                        "mtime": stat.st_mtime,
                        "hash": None,
                        "hash_at": None,
                        "sync_status": "SYNCED",
                        "synced_at": datetime.now().isoformat(),
                        "deleted_at": None,
                        "last_seen_at": datetime.now().isoformat(),
                        "last_error": None,
                        "metadata": json.dumps({"reconstructed": True, "type": "strm"})
                    }
                    batch_records.append(record)
                    
                    # 每 500 条执行一次批量写入
                    if len(batch_records) >= 500:
                        self.db.batch_upsert_file_cache(batch_records)
                        stats["updated"] += len(batch_records)
                        batch_records = []
                        if log_callback:
                            log_callback(f"⏳ 已重构 {stats['updated']} 条记录...")
                except Exception as e:
                    stats["errors"] += 1
                    if log_callback:
                        log_callback(f"⚠ 处理文件失败: {strm_file} - {e}")

            # 写入剩余记录
            if batch_records:
                self.db.batch_upsert_file_cache(batch_records)
                stats["updated"] += len(batch_records)

            # 写入一条审计记录
            self.db.add_history_record(
                task_id=self.task.id,
                path="SYSTEM/MIGRATION",
                status="INFO",
                details=f"Reconstructed {stats['updated']} STRM entries from target directory."
            )

        except Exception as e:
            if log_callback:
                log_callback(f"❌ 重构过程发生严重错误: {e}")
            stats["errors"] += 1

        if log_callback:
            log_callback(f"✅ 重构完成! 扫描:{stats['found']}, 匹配:{stats['matched']}, 更新:{stats['updated']}, 错误:{stats['errors']}")
        
        return stats

    def _sync_deletions(self, existing_strm: Set[Path], generated_strm: Set[Path],
                        scan_complete: bool = True):
        """
        同步删除过时的 .strm 文件

        Args:
            existing_strm: 现有的 .strm 文件集合
            generated_strm: 本次生成的 .strm 文件集合
            scan_complete: 本轮远端扫描是否完整
        """
        if not scan_complete:
            self.log("🛡 扫描不完整，本轮不评估任何 .strm 删除")
            return

        to_delete = existing_strm - generated_strm

        if not to_delete:
            return

        self.log(f"🗑️ 发现 {len(to_delete)} 个过时的 .strm 文件")

        # 历史映射：只允许删除能证明由本任务生成过的 .strm
        known = self._known_generated_strm()
        if known is not None:
            unknown = {path for path in to_delete if str(path) not in known}
            if unknown:
                self.log(f"🛡 保留 {len(unknown)} 个无法证明由本任务生成的 .strm")
                to_delete = to_delete - unknown

        suffix_mode = str(getattr(self.task, 'suffix_mode', 'NONE') or 'NONE').upper()
        if suffix_mode != 'NONE' and known is None:
            self.log("🛡 任务启用了后缀过滤且无历史映射，本轮不删除任何 .strm")
            return

        if not to_delete:
            return

        # 使用智能保护（扫描完整性已在上面校验）
        if self.protection:
            to_delete = self.protection.process(
                to_delete,
                generated_strm,
                total_existing=len(existing_strm),
                scan_complete=scan_complete,
            )
        
        # 执行删除
        for strm_file in to_delete:
            try:
                strm_file.unlink()
                self.stats['strm_deleted'] += 1
                
                # 添加历史记录
                if self.db:
                    self.db.add_history_record(
                        task_id=self.task.id,
                        path=str(strm_file),
                        status="DELETED",
                        details="STRM Outdated"
                    )
                
                self.log(f"  🗑️ 已删除: {strm_file.name}")
            except Exception as e:
                self.log(f"  ❌ 删除失败: {strm_file} - {e}")

    def _sync_local_deletions_to_server(
        self, 
        client: OpenListClient, 
        video_files: List[OpenListFile], 
        existing_strm: Set[Path]
    ):
        """
        将本地删除操作同步到服务器
        
        Args:
            client: OpenList 客户端
            video_files: 服务器上的所有视频文件
            existing_strm: 本地现有的 .strm 文件
        """
        server_files_to_delete = []
        
        # 获取过滤配置
        suffix_mode = getattr(self.task, 'suffix_mode', 'NONE')
        suffix_list = getattr(self.task, 'suffix_list', [])
        
        for file in video_files:
            # 计算对应的本地 .strm 路径
            if self.task.flatten_mode:
                rel_path = file.name
            else:
                rel_path = file.full_path.replace(self.task.source_dir, '').lstrip('/')
            
            target_dir = Path(self.task.target_dir)
            strm_path = target_dir / Path(rel_path).with_suffix('.strm')
            
            # 如果本地 .strm 不存在，说明可能被用户删除了
            if not strm_path.exists():
                # 检查是否匹配忽略规则 (suffix_mode 和 suffix_list)
                # 如果 mode 为 EXCLUDE 且后缀在列表中，则跳过删除（即忽略）
                suffix = file.suffix.lower().lstrip('.')
                if suffix_mode == 'EXCLUDE' and suffix in suffix_list:
                    continue
                # 如果 mode 为 INCLUDE 且后缀不在列表中，也相当于忽略
                if suffix_mode == 'INCLUDE' and suffix not in suffix_list:
                    continue
                
                # 安全检查：如果 strm_path.parent 存在但文件不存在，更有可能是被删除了
                # 如果连 parent 都不存在，可能是因为任务刚创建或目录结构变了，此时不轻易删除服务器文件
                if strm_path.parent.exists():
                    server_files_to_delete.append(file.full_path)
        
        if not server_files_to_delete:
            return
            
        self.log(f"🗑️ 发现 {len(server_files_to_delete)} 个本地已删除的文件，准备同步到服务器...")
        
        # 这里可以使用智能保护阈值来防止误删
        threshold = self.task.smart_protection.get('threshold', 100) if self.task.smart_protection else 100
        if len(server_files_to_delete) > threshold:
            self.log(f"⚠️ 待删除数量 ({len(server_files_to_delete)}) 超过阈值 ({threshold})，智能保护已拦截服务器删除操作。")
            return
            
        # 执行服务器删除
        success_count = 0
        for path in server_files_to_delete:
            if client.remove_files([path]):
                self.log(f"  🗑️ 已从服务器删除: {path}")
                success_count += 1
            else:
                self.log(f"  ❌ 服务器删除失败: {path}")
        
        if success_count > 0:
            self.log(f"✅ 已完成服务器同步删除，共删除 {success_count} 个文件")

