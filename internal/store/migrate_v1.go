package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// MigrationReport summarizes an idempotent V1 -> V2 config import.
type MigrationReport struct {
	FromDir          string `json:"fromDir"`
	ImportedStorages int    `json:"importedStorages"`
	ImportedTasks    int    `json:"importedTasks"`
	FrozenCleanups   int    `json:"frozenCleanups"`
	SkippedExisting  int    `json:"skippedExisting"`
}

// MigrateV1Config imports V1 JSON files idempotently without modifying any original file.
func (d *DB) MigrateV1Config(fromDir string, dryRun bool) (MigrationReport, error) {
	rep := MigrationReport{FromDir: fromDir}

	importStorage := func(filename, id, name, driverType string) error {
		p := filepath.Join(fromDir, filename)
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			return nil
		}
		if _, err := d.GetStorage(id, false); err == nil {
			rep.SkippedExisting++
			return nil
		}
		rep.ImportedStorages++
		if dryRun {
			return nil
		}
		cfg := StorageConfig{
			RootPath:  strDefault(m["root_path"], "/"),
			Host:      firstStr(m, "url", "base_url", "host"),
			Username:  firstStr(m, "username", "user"),
			Password:  firstStr(m, "password"),
			Token:     firstStr(m, "token", "access_token"),
			PublicURL: firstStr(m, "public_url"),
		}
		_, err = d.SaveStorage(Storage{
			ID:         id,
			Name:       name,
			DriverType: driverType,
			Config:     cfg,
			Enabled:    true,
			Status:     "online",
			UsedLabel:  "来自 V1 迁移",
		})
		return err
	}

	if err := importStorage("openlist.json", "openlist-default", "OpenList（V1）", "openlist"); err != nil {
		return rep, err
	}
	if err := importStorage("webdav.json", "webdav-default", "WebDAV（V1）", "webdav"); err != nil {
		return rep, err
	}

	// Import sync tasks.json
	if raw, err := os.ReadFile(filepath.Join(fromDir, "tasks.json")); err == nil {
		var items []map[string]any
		if json.Unmarshal(raw, &items) == nil {
			for i, it := range items {
				id := "v1_sync_" + firstStr(it, "id")
				if id == "v1_sync_" {
					id = fmt.Sprintf("v1_sync_%d", i+1)
				}
				if _, err := d.GetPipeline(id); err == nil {
					rep.SkippedExisting++
					continue
				}
				rep.ImportedTasks++
				if dryRun {
					continue
				}
				p := Pipeline{
					ID:           id,
					Name:         strDefault(it["name"], fmt.Sprintf("V1 备份任务 %d", i+1)),
					Steps:        []string{"backup"},
					Enabled:      boolDefault(it["enabled"], true),
					Status:       "idle",
					ScheduleMode: "cron",
					ScheduleText: strDefault(it["schedule"], "每天 03:17"),
					CronExpr:     strDefault(it["cron"], "17 3 * * *"),
					SrcStorage:   "local-default",
					SrcPath:      firstStr(it, "source", "src_path", "local_path"),
					DstStorage:   strDefault(it["dst_storage"], "webdav-default"),
					DstPath:      firstStr(it, "target", "dst_path", "remote_path"),
					Backup:       BackupOptions{WriteMode: "copy", IfMissing: true, IfSizeDiff: true, IfNewer: true, Threads: 2},
				}
				if _, err := d.SavePipeline(p); err != nil {
					return rep, err
				}
			}
		}
	}

	// Import strm_tasks.json
	if raw, err := os.ReadFile(filepath.Join(fromDir, "strm_tasks.json")); err == nil {
		var items []map[string]any
		if json.Unmarshal(raw, &items) == nil {
			for i, it := range items {
				id := "v1_strm_" + firstStr(it, "id")
				if id == "v1_strm_" {
					id = fmt.Sprintf("v1_strm_%d", i+1)
				}
				if _, err := d.GetPipeline(id); err == nil {
					rep.SkippedExisting++
					continue
				}
				rep.ImportedTasks++
				if dryRun {
					continue
				}
				p := Pipeline{
					ID:           id,
					Name:         strDefault(it["name"], fmt.Sprintf("V1 STRM 任务 %d", i+1)),
					Steps:        []string{"strm", "refresh"},
					Enabled:      boolDefault(it["enabled"], true),
					Status:       "idle",
					ScheduleMode: "cron",
					ScheduleText: "每天 04:12",
					CronExpr:     strDefault(it["cron"], "12 4 * * *"),
					SrcStorage:   strDefault(it["src_storage"], "openlist-default"),
					SrcPath:      firstStr(it, "remote_path", "src_path"),
					DstStorage:   "local-default",
					DstPath:      firstStr(it, "local_path", "dst_path", "output_dir"),
					Strm:         StrmOptions{Format: "fileid", Structure: "tree", Sub: true, Img: true, Nfo: true, KeepLocal: true},
					Refresh:      RefreshOptions{Servers: []string{"飞牛影视"}, Mode: "targeted"},
				}
				if _, err := d.SavePipeline(p); err != nil {
					return rep, err
				}
			}
		}
	}

	// Import delete_queue.json idempotently as frozen review-only items.
	if raw, err := os.ReadFile(filepath.Join(fromDir, "delete_queue.json")); err == nil {
		var items []map[string]any
		if json.Unmarshal(raw, &items) == nil {
			for _, it := range items {
				src := firstStr(it, "path", "source_path")
				if src == "" {
					continue
				}
				var exists int
				_ = d.sql.QueryRow(`SELECT COUNT(*) FROM deletion_queue WHERE origin='v1_legacy_frozen' AND source_path=?`, src).Scan(&exists)
				if exists > 0 {
					rep.SkippedExisting++
					continue
				}
				rep.FrozenCleanups++
				if dryRun {
					continue
				}
				_, _ = d.EnqueueCleanup(CleanupItem{
					TaskID: "v1_legacy",
					Task:   "V1 历史待删（已冻结）",
					File:   src,
					Due:    "需人工复核",
					Status: "blocked",
					Reason: "来自旧版 delete_queue，默认冻结不自动删除",
					Origin: "v1_legacy_frozen",
				})
			}
		}
	}
	return rep, nil
}

func firstStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}
