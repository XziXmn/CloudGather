"""旧版本配置文件兼容与自动迁移全场景测试。"""

import json
import shutil
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from api.settings import (
    load_extensions_config,
    load_openlist_config,
    load_system_config,
    load_webdav_config,
)
from core.backup import create_backup, restore_backup
from core.config_migration import CONFIG_SCHEMA_VERSION, migrate_config_dir
from core.models import ScheduleType, StrmMode, TaskStatus
from main import create_app


class LegacyConfigMigrationTests(unittest.TestCase):
    def setUp(self):
        self.temp_dir = Path(tempfile.mkdtemp(prefix="cg_legacy_"))
        self.cfg_dir = self.temp_dir / "config"
        self.log_dir = self.temp_dir / "logs"
        self.src_dir = self.temp_dir / "src"
        self.dst_dir = self.temp_dir / "dst"
        self.cfg_dir.mkdir(parents=True, exist_ok=True)
        self.log_dir.mkdir(parents=True, exist_ok=True)
        self.src_dir.mkdir(parents=True, exist_ok=True)
        self.dst_dir.mkdir(parents=True, exist_ok=True)

    def tearDown(self):
        shutil.rmtree(self.temp_dir, ignore_errors=True)

    def test_v01_array_bom_tasks_auto_migrate_and_infer_rule(self):
        legacy_tasks = [
            {
                "name": "老版本任务",
                "source_dir": str(self.src_dir),
                "target_dir": str(self.dst_dir),
                "interval_seconds": 600,
                "schedule_type": "cron",
                "cron_expression": "0 4 * * *",
                "status": "completed",
                "verify_md5": True,
                "suffix_list": ".mkv, .mp4; ass",
            }
        ]
        # 写入带 UTF-8 BOM 的顶层数组格式
        raw = json.dumps(legacy_tasks, ensure_ascii=False).encode("utf-8-sig")
        (self.cfg_dir / "tasks.json").write_bytes(raw)

        app = create_app(
            config_dir=str(self.cfg_dir),
            log_dir=str(self.log_dir),
            start_scheduler=False,
            enable_scheduler_lock=False,
        )
        try:
            sched = app.extensions["cloudgather"]["scheduler"]
            self.assertTrue(sched.config_migration_result["migrated"])
            self.assertIsNotNone(sched.config_migration_result["backup_dir"])
            self.assertTrue(Path(sched.config_migration_result["backup_dir"]).is_dir())
            self.assertEqual(len(sched.tasks), 1)
            task = next(iter(sched.tasks.values()))
            self.assertEqual(task.schedule_type, ScheduleType.CRON)
            self.assertEqual(task.status, TaskStatus.IDLE)
            self.assertEqual(task.interval, 600)
            self.assertTrue(task.rule_not_exists)
            self.assertEqual(task.suffix_list, ["mkv", "mp4", "ass"])

            migrated_doc = json.loads((self.cfg_dir / "tasks.json").read_text(encoding="utf-8"))
            self.assertEqual(migrated_doc["schema_version"], CONFIG_SCHEMA_VERSION)
            self.assertEqual(migrated_doc["tasks"][0]["id"], task.id)

            # /api/status 暴露 config_migration 摘要
            client = app.test_client()
            st = client.get("/api/status").get_json()
            self.assertTrue(st["config_migration"]["migrated"])
        finally:
            app.extensions["cloudgather"]["cleanup"]()

    def test_v05_delete_queue_migrates_to_frozen_legacy_v2_and_clears_json(self):
        doc = {
            "schema_version": 1,
            "tasks": [
                {
                    "id": "legacy-t1",
                    "name": "旧清源任务",
                    "source_path": str(self.src_dir),
                    "target_path": str(self.dst_dir),
                    "enabled": True,
                    "delete_source": True,
                }
            ],
            "delete_queue": [
                {
                    "task_id": "legacy-t1",
                    "source_path": str(self.src_dir / "a.mkv"),
                    "delete_at": "2025-01-01T00:00:00",
                    "delete_parent": False,
                    "time_base": "SYNC_COMPLETE",
                },
                {
                    "task_id": "legacy-t1",
                    "source_path": str(self.src_dir / "b.mkv"),
                    "delete_at": "2025-01-02T00:00:00",
                    "delete_parent": True,
                    "time_base": "FILE_CREATE",
                },
            ],
        }
        (self.cfg_dir / "tasks.json").write_text(json.dumps(doc, ensure_ascii=False), encoding="utf-8")

        app = create_app(
            config_dir=str(self.cfg_dir),
            log_dir=str(self.log_dir),
            start_scheduler=False,
            enable_scheduler_lock=False,
        )
        try:
            sched = app.extensions["cloudgather"]["scheduler"]
            rows = sched.db.list_delete_records_v2(task_id="legacy-t1")
            self.assertEqual(len(rows), 2)
            self.assertTrue(all(r["state"] == "FROZEN_LEGACY" for r in rows))

            saved = json.loads((self.cfg_dir / "tasks.json").read_text(encoding="utf-8"))
            self.assertEqual(saved["delete_queue"], [])
        finally:
            app.extensions["cloudgather"]["cleanup"]()

    def test_v06_strm_raw_url_and_alist_aliases(self):
        doc = {
            "schema_version": 1,
            "tasks": [
                {
                    "id": "strm-legacy-1",
                    "name": "旧STRM任务",
                    "source_dir": "/123网盘/电影",
                    "target_dir": str(self.dst_dir),
                    "mode": "RawURL",
                    "alist_url": "http://127.0.0.1:5244",
                    "alist_username": "admin",
                    "alist_token": "Bearer legacy-token-abc",
                    "alist_public_url": "https://pan.example.com",
                    "smart_protection": {"threshold": 50},
                }
            ],
        }
        (self.cfg_dir / "strm_tasks.json").write_text(json.dumps(doc, ensure_ascii=False), encoding="utf-8")

        app = create_app(
            config_dir=str(self.cfg_dir),
            log_dir=str(self.log_dir),
            start_scheduler=False,
            enable_scheduler_lock=False,
        )
        try:
            sched = app.extensions["cloudgather"]["scheduler"]
            self.assertEqual(len(sched.strm_tasks), 1)
            st = sched.strm_tasks["strm-legacy-1"]
            self.assertEqual(st.mode, StrmMode.RAW_URL)
            self.assertEqual(st.openlist_url, "http://127.0.0.1:5244")
            self.assertEqual(st.openlist_token, "legacy-token-abc")
            self.assertEqual(st.openlist_public_url, "https://pan.example.com")
            self.assertEqual(st.smart_protection["threshold"], 50)
            self.assertEqual(st.smart_protection["grace_scans"], 3)
            self.assertEqual(st.smart_protection["max_delete_ratio"], 0.3)
        finally:
            app.extensions["cloudgather"]["cleanup"]()

    def test_settings_files_migration_and_alist_json_compat(self):
        (self.cfg_dir / "alist.json").write_text(json.dumps({
            "server_url": "http://10.0.0.2:5244",
            "token": "Bearer alist-raw-token",
            "public_host": "https://alist.example.com",
        }), encoding="utf-8")
        (self.cfg_dir / "webdav.json").write_text(json.dumps({
            "url": "https://dav.example.com",
            "username": "u",
            "password": "p",
            "root": "/nas",
            "timeout": 999,
        }), encoding="utf-8")
        (self.cfg_dir / "extensions.json").write_text(json.dumps({
            "subtitle": ["srt", ".ASS", "srt"],
            "image": "jpg, .png",
        }), encoding="utf-8")
        (self.cfg_dir / "system.json").write_text(json.dumps({
            "retry_count": 5,
            "max_workers": 9,
            "isolate_worker_process": "true",
        }), encoding="utf-8")

        app = create_app(
            config_dir=str(self.cfg_dir),
            log_dir=str(self.log_dir),
            start_scheduler=False,
            enable_scheduler_lock=False,
        )
        try:
            # 原 alist.json 保留，同时生成规范 openlist.json
            self.assertTrue((self.cfg_dir / "alist.json").is_file())
            self.assertTrue((self.cfg_dir / "openlist.json").is_file())
            ol = load_openlist_config()
            self.assertEqual(ol["url"], "http://10.0.0.2:5244")
            self.assertEqual(ol["token"], "alist-raw-token")
            self.assertEqual(ol["public_url"], "https://alist.example.com")

            wd = load_webdav_config()
            self.assertEqual(wd["root_path"], "/nas")
            self.assertEqual(wd["timeout"], 300)

            ext = load_extensions_config()
            self.assertEqual(ext["subtitle"], ".srt,.ass")
            self.assertEqual(ext["image"], ".jpg,.png")
            self.assertEqual(ext["nfo"], ".nfo")

            sys_cfg = load_system_config()
            self.assertEqual(sys_cfg["sync_retry_count"], 5)
            self.assertEqual(sys_cfg["max_concurrent_storages"], 4)
            self.assertTrue(sys_cfg["isolate_worker_process"])
            self.assertFalse(sys_cfg["enable_verified_delete"])
        finally:
            app.extensions["cloudgather"]["cleanup"]()

    def test_idempotency_and_corrupt_file_isolation(self):
        (self.cfg_dir / "tasks.json").write_text(json.dumps([
            {"name": "t", "source_path": str(self.src_dir), "target_path": str(self.dst_dir)}
        ]), encoding="utf-8")
        (self.cfg_dir / "webdav.json").write_text("{broken json", encoding="utf-8")

        res1 = migrate_config_dir(self.cfg_dir)
        self.assertTrue(res1["migrated"])
        self.assertIn("tasks.json", res1["migrated_files"])
        self.assertTrue(res1["warnings"])
        # 损坏文件保留且生成 .corrupt.* 副本
        self.assertEqual((self.cfg_dir / "webdav.json").read_text(encoding="utf-8"), "{broken json")
        corrupt_copies = list(self.cfg_dir.glob("webdav.json.corrupt.*"))
        self.assertEqual(len(corrupt_copies), 1)

        # 修复损坏文件后先跑一次，第二次迁移必须幂等（无写入、无新备份）
        (self.cfg_dir / "webdav.json").unlink()
        res2 = migrate_config_dir(self.cfg_dir)
        self.assertFalse(res2["migrated"])
        self.assertIsNone(res2["backup_dir"])
        self.assertEqual(res2["migrated_files"], [])

    def test_restore_legacy_backup_auto_migrates(self):
        # 构造一份含旧 tasks.json 和 RawURL strm_tasks.json 的备份
        legacy_dir = self.temp_dir / "legacy_src"
        legacy_dir.mkdir(parents=True, exist_ok=True)
        (legacy_dir / "tasks.json").write_text(json.dumps([
            {"name": "备份恢复旧任务", "source_path": str(self.src_dir), "target_path": str(self.dst_dir)}
        ]), encoding="utf-8")
        (legacy_dir / "strm_tasks.json").write_text(json.dumps({
            "schema_version": 1,
            "tasks": [
                {
                    "id": "strm-bak-1",
                    "name": "备份恢复STRM",
                    "source_dir": "/123网盘/剧集",
                    "target_dir": str(self.dst_dir),
                    "mode": "RawURL",
                }
            ],
        }), encoding="utf-8")
        backups_dir = self.cfg_dir / "backups"
        bak = create_backup(legacy_dir, backups_dir=backups_dir, note="old-v06")

        app = create_app(
            config_dir=str(self.cfg_dir),
            log_dir=str(self.log_dir),
            start_scheduler=False,
            enable_scheduler_lock=False,
        )
        try:
            sched = app.extensions["cloudgather"]["scheduler"]
            res = restore_backup(
                bak["backup_id"],
                config_dir=self.cfg_dir,
                backups_dir=backups_dir,
                scheduler=sched,
                create_safety_backup=False,
            )
            self.assertTrue(res["restored"])
            self.assertEqual(len(sched.tasks), 1)
            self.assertTrue(next(iter(sched.tasks.values())).rule_not_exists)
            self.assertEqual(sched.strm_tasks["strm-bak-1"].mode, StrmMode.RAW_URL)
        finally:
            app.extensions["cloudgather"]["cleanup"]()


if __name__ == "__main__":
    unittest.main(verbosity=2)
