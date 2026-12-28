package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// MigrationReport summarizes an idempotent V1 -> V2 config import.
type MigrationReport struct {
	FromDir                string   `json:"fromDir"`
	ImportedStorages       int      `json:"importedStorages"`
	ImportedTasks          int      `json:"importedTasks"`
	FrozenCleanups         int      `json:"frozenCleanups"`
	SkippedExisting        int      `json:"skippedExisting"`
	SystemSettingsMigrated bool     `json:"systemSettingsMigrated,omitempty"`
	Warnings               []string `json:"warnings,omitempty"`
}

func unwrapConfigObj(raw []byte) map[string]any {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return nil
	}
	if inner, ok := m["config"].(map[string]any); ok {
		return inner
	}
	return m
}

func unwrapList(raw []byte, key string) []map[string]any {
	var arr []map[string]any
	if json.Unmarshal(raw, &arr) == nil {
		return arr
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil {
		if list, ok := obj[key].([]any); ok {
			out := make([]map[string]any, 0, len(list))
			for _, x := range list {
				if m, ok := x.(map[string]any); ok {
					out = append(out, m)
				}
			}
			return out
		}
	}
	return nil
}

func uniqueStorageName(d *DB, base string) (string, error) {
	var cnt int
	if err := d.conn().QueryRow(`SELECT COUNT(*) FROM storages WHERE name=?`, base).Scan(&cnt); err != nil {
		return "", err
	}
	if cnt == 0 {
		return base, nil
	}
	for i := 2; i <= 99; i++ {
		cand := fmt.Sprintf("%s #%d", base, i)
		if err := d.conn().QueryRow(`SELECT COUNT(*) FROM storages WHERE name=?`, cand).Scan(&cnt); err != nil {
			return "", err
		}
		if cnt == 0 {
			return cand, nil
		}
	}
	return fmt.Sprintf("%s-%s", base, randomHex(3)), nil
}

// MigrateV1Config imports V1 JSON files idempotently (supporting both wrapped object & legacy array shapes)
// without modifying any original file.
func (d *DB) MigrateV1Config(fromDir string, dryRun bool) (MigrationReport, error) {
	fromDir = strings.TrimSpace(fromDir)
	if fromDir == "" {
		return MigrationReport{}, fmt.Errorf("V1 配置目录不能为空")
	}
	info, err := os.Stat(fromDir)
	if err != nil {
		return MigrationReport{}, fmt.Errorf("V1 配置目录不存在或无法访问：%w", err)
	}
	if !info.IsDir() {
		return MigrationReport{}, fmt.Errorf("V1 配置路径不是有效目录：%s", fromDir)
	}
	runMigrate := func(txd *DB) (MigrationReport, error) {
		rep := MigrationReport{FromDir: fromDir}
		seenFrozen := make(map[string]bool)

		importStorage := func(filename, id, name, driverType string) error {
			p := filepath.Join(fromDir, filename)
			raw, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			m := unwrapConfigObj(raw)
			if m == nil {
				return nil
			}
			host := firstStr(m, "url", "base_url", "host")
			if host == "" {
				return nil
			}
			if _, err := txd.GetStorage(id, false); err == nil {
				rep.SkippedExisting++
				return nil
			}
			rep.ImportedStorages++
			if dryRun {
				return nil
			}
			safeName, err := uniqueStorageName(txd, name)
			if err != nil {
				return err
			}
			cfg := StorageConfig{
				RootPath:  strDefault(m["root_path"], "/"),
				Host:      host,
				Username:  firstStr(m, "username", "user"),
				Password:  firstStr(m, "password"),
				Token:     firstStr(m, "token", "access_token"),
				PublicURL: firstStr(m, "public_url"),
			}
			_, err = txd.SaveStorage(Storage{
				ID:         id,
				Name:       safeName,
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

		// Import system.json & extensions.json only on first migration (idempotent protection for V2 settings).
		var sysMigratedMarker string
		sysAlreadyMigrated := txd.conn().QueryRow(`SELECT value_json FROM kv_config WHERE namespace='migration' AND key='v1_system_migrated'`).Scan(&sysMigratedMarker) == nil
		sysRaw, sysErr := os.ReadFile(filepath.Join(fromDir, "system.json"))
		extRaw, extErr := os.ReadFile(filepath.Join(fromDir, "extensions.json"))
		if sysErr == nil || extErr == nil {
			if sysAlreadyMigrated {
				rep.SkippedExisting++
			} else {
				sys, err := txd.GetSystemSettings()
				if err != nil {
					return rep, err
				}
				sysDirty := false
				if sysErr == nil {
					if m := unwrapConfigObj(sysRaw); m != nil {
						if v, ok := m["sync_retry_count"].(float64); ok {
							sys.MaxRetries = int(v)
							sysDirty = true
						}
						if v, ok := m["max_concurrent_storages"].(float64); ok {
							sys.MaxStorages = int(v)
							sysDirty = true
						}
						if v, ok := m["enable_verified_delete"].(bool); ok {
							sys.GlobalCleanup = v
							sysDirty = true
						}
					}
				}
				if extErr == nil {
					var obj map[string]any
					if json.Unmarshal(extRaw, &obj) == nil {
						extMap := obj
						if inner, ok := obj["extensions"].(map[string]any); ok {
							extMap = inner
						}
						splitExts := func(s string) []string {
							var out []string
							for _, x := range strings.Split(s, ",") {
								t := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(x)), ".")
								if t != "" {
									out = append(out, t)
								}
							}
							return out
						}
						if s, ok := extMap["subtitle"].(string); ok && s != "" {
							sys.SubExts = splitExts(s)
							sysDirty = true
						}
						if s, ok := extMap["image"].(string); ok && s != "" {
							sys.ImgExts = splitExts(s)
							sysDirty = true
						}
						if s, ok := extMap["nfo"].(string); ok && s != "" {
							sys.NfoExts = splitExts(s)
							sysDirty = true
						}
						if s, ok := extMap["other"].(string); ok && s != "" {
							sys.OtherExts = splitExts(s)
							sysDirty = true
						}
					}
				}
				if sysDirty {
					rep.SystemSettingsMigrated = true
					if !dryRun {
						if err := txd.SaveSystemSettings(sys); err != nil {
							return rep, err
						}
						if _, err := txd.conn().Exec(
							`INSERT OR REPLACE INTO kv_config(namespace,key,value_json,updated_at) VALUES('migration','v1_system_migrated','"true"',?)`,
							nowISO(),
						); err != nil {
							return rep, err
						}
					}
				}
			}
		}

		// Import sync tasks.json (supports both { "tasks": [...], "delete_queue": [...] } and top-level array).
		if raw, err := os.ReadFile(filepath.Join(fromDir, "tasks.json")); err == nil {
			items := unwrapList(raw, "tasks")
			for i, it := range items {
				id := "v1_sync_" + firstStr(it, "id")
				if id == "v1_sync_" {
					id = fmt.Sprintf("v1_sync_%d", i+1)
				}
				if _, err := txd.GetPipeline(id); err == nil {
					rep.SkippedExisting++
					continue
				}
				rep.ImportedTasks++
				if dryRun {
					continue
				}

				dstStorage := strDefault(it["dst_storage"], "openlist-default")
				targetType := strings.ToUpper(firstStr(it, "target_type"))
				switch targetType {
				case "OPENLIST":
					dstStorage = "openlist-default"
				case "WEBDAV":
					dstStorage = "webdav-default"
				case "LOCAL":
					dstStorage = "local-default"
				}

				writeMode := strings.ToLower(firstStr(it, "copy_mode"))
				if writeMode != "hardlink" && writeMode != "symlink" {
					writeMode = "copy"
				}
				cronExpr := firstStr(it, "cron_expression", "cron")
				schedMode := strings.ToLower(firstStr(it, "schedule_type"))
				if schedMode == "interval" {
					if sec, ok := it["interval"].(float64); ok && sec >= 60 && cronExpr == "" {
						if sec >= 3600 {
							cronExpr = fmt.Sprintf("@every %ds", int(sec))
						} else {
							mins := int(sec / 60)
							cronExpr = fmt.Sprintf("*/%d * * * *", mins)
						}
					}
				} else {
					schedMode = "cron"
				}
				if cronExpr == "" {
					cronExpr = "17 3 * * *"
				}
				schedText := strDefault(it["schedule"], cronExpr)

				cleanBase := "synced"
				if strings.ToUpper(firstStr(it, "delete_time_base")) == "FILE_CREATE" {
					cleanBase = "created"
				}
				cleanDays := intVal(it["delete_delay_days"], 0)
				cleanEnabled := boolDefault(it["delete_source"], false)
				threads := intVal(it["thread_count"], 2)
				if threads <= 0 {
					threads = 1
				}
				parentLevels := intVal(it["delete_parent_levels"], 1)
				if parentLevels <= 0 {
					parentLevels = 1
				}

				bOpts := BackupOptions{
					WriteMode:           writeMode,
					IfMissing:           boolDefault(it["rule_not_exists"], true),
					IfSizeDiff:          boolDefault(it["rule_size_diff"], true),
					IfNewer:             boolDefault(it["rule_mtime_newer"], true),
					ForceOverwrite:      boolDefault(it["overwrite_existing"], false),
					SlowMode:            boolDefault(it["is_slow_storage"], false),
					Threads:             threads,
					CleanEnabled:        cleanEnabled,
					CleanDays:           cleanDays,
					CleanBase:           cleanBase,
					RemoveEmptyParent:   boolDefault(it["delete_parent"], false),
					MaxParentDepth:      parentLevels,
					ForceRemoveNonEmpty: boolDefault(it["delete_parent_force"], false),
				}

				mods := []TaskModule{
					{
						ID:      "mod_file_sync_1",
						Type:    "file_sync",
						Enabled: true,
						Order:   0,
						Config: map[string]any{
							"writeMode":      bOpts.WriteMode,
							"ifMissing":      bOpts.IfMissing,
							"ifSizeDiff":     bOpts.IfSizeDiff,
							"ifNewer":        bOpts.IfNewer,
							"forceOverwrite": bOpts.ForceOverwrite,
							"slowMode":       bOpts.SlowMode,
							"threads":        bOpts.Threads,
						},
					},
				}
				if cleanEnabled {
					mods = append(mods, TaskModule{
						ID:      "mod_source_cleanup_2",
						Type:    "source_cleanup",
						Enabled: true,
						Order:   1,
						Config: map[string]any{
							"cleanDays":           cleanDays,
							"cleanBase":           cleanBase,
							"removeEmptyParent":   bOpts.RemoveEmptyParent,
							"maxParentDepth":      parentLevels,
							"forceRemoveNonEmpty": bOpts.ForceRemoveNonEmpty,
						},
					})
				}

				suffixMode := strings.ToLower(firstStr(it, "suffix_mode"))
				if suffixMode == "" || suffixMode == "none" {
					suffixMode = "all"
				}
				var exts []string
				if sl, ok := it["suffix_list"].([]any); ok {
					for _, x := range sl {
						if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
							exts = append(exts, strings.TrimSpace(s))
						}
					}
				}
				minSize := ""
				if mb, ok := it["size_min_bytes"].(float64); ok && mb > 0 {
					minSize = fmt.Sprintf("%.0f", mb/(1024*1024))
				}
				maxSize := ""
				if xb, ok := it["size_max_bytes"].(float64); ok && xb > 0 {
					maxSize = fmt.Sprintf("%.0f", xb/(1024*1024))
				}

				p := Pipeline{
					ID:           id,
					Name:         strDefault(it["name"], fmt.Sprintf("V1 备份任务 %d", i+1)),
					Steps:        []string{"backup"},
					Modules:      mods,
					Enabled:      boolDefault(it["enabled"], true),
					Status:       "idle",
					ScheduleMode: schedMode,
					ScheduleText: schedText,
					CronExpr:     cronExpr,
					SrcStorage:   "local-default",
					SrcPath:      firstStr(it, "source_path", "source", "src_path", "local_path"),
					DstStorage:   dstStorage,
					DstPath:      firstStr(it, "target_path", "target", "dst_path", "remote_path"),
					MountCheck:   boolDefault(it["require_mount_check"], false),
					MountFile:    firstStr(it, "expected_mount_marker"),
					Backup:       bOpts,
					Filter: FilterOptions{
						MinSize: minSize,
						MinUnit: "MB",
						MaxSize: maxSize,
						MaxUnit: "MB",
						ExtMode: suffixMode,
						Exts:    exts,
					},
				}
				if _, err := txd.SavePipeline(p); err != nil {
					return rep, err
				}
			}

			// Embedded delete_queue inside tasks.json
			for _, it := range unwrapList(raw, "delete_queue") {
				src := firstStr(it, "path", "source_path")
				if src == "" {
					continue
				}
				if seenFrozen[src] {
					rep.SkippedExisting++
					continue
				}
				seenFrozen[src] = true
				var exists int
				if err := txd.conn().QueryRow(`SELECT COUNT(*) FROM deletion_queue WHERE origin='v1_legacy_frozen' AND source_path=?`, src).Scan(&exists); err != nil {
					return rep, err
				}
				if exists > 0 {
					rep.SkippedExisting++
					continue
				}
				rep.FrozenCleanups++
				if !dryRun {
					if _, err := txd.EnqueueCleanup(CleanupItem{
						TaskID: "v1_legacy",
						Task:   "V1 历史待删（已冻结）",
						File:   src,
						Due:    "需人工复核",
						Status: "blocked",
						Reason: "来自旧版 delete_queue，默认冻结不自动删除",
						Origin: "v1_legacy_frozen",
					}); err != nil {
						return rep, err
					}
				}
			}
		}

		// Import strm_tasks.json (supports both { "tasks": [...] } and array).
		if raw, err := os.ReadFile(filepath.Join(fromDir, "strm_tasks.json")); err == nil {
			for i, it := range unwrapList(raw, "tasks") {
				id := "v1_strm_" + firstStr(it, "id")
				if id == "v1_strm_" {
					id = fmt.Sprintf("v1_strm_%d", i+1)
				}
				if _, err := txd.GetPipeline(id); err == nil {
					rep.SkippedExisting++
					continue
				}
				rep.ImportedTasks++
				if dryRun {
					continue
				}
				structure := "tree"
				if boolDefault(it["flatten_mode"], false) {
					structure = "flat"
				}
				updateMode := "incremental"
				if boolDefault(it["sync_server"], false) {
					updateMode = "sync"
				}
				cronExpr := firstStr(it, "cron_expression", "cron")
				if cronExpr == "" {
					cronExpr = "12 4 * * *"
				}
				schedText := strDefault(it["schedule"], strDefault(it["cron_expression"], "每天 04:12"))
				taskName := strDefault(it["name"], fmt.Sprintf("V1 STRM 任务 %d", i+1))
				srcStorage := strDefault(it["src_storage"], "openlist-default")
				if _, oerr := txd.GetStorage(srcStorage, false); oerr != nil {
					if srcStorage == "openlist-default" {
						if _, werr := txd.GetStorage("webdav-default", false); werr == nil {
							srcStorage = "webdav-default"
						}
					}
					if _, serr := txd.GetStorage(srcStorage, false); serr != nil {
						rep.Warnings = append(rep.Warnings, fmt.Sprintf("STRM 任务「%s」绑定的源存储 %s 尚未配置，请在存储设置中补全", taskName, srcStorage))
					}
				}
				strmOpts := StrmOptions{
					Format:          "fileid",
					Structure:       structure,
					UpdateMode:      updateMode,
					DirTimeCheck:    true,
					URLEncode:       true,
					BDMVMerge:       true,
					Overwrite:       boolDefault(it["overwrite"], false),
					Sub:             boolDefault(it["subtitle"], true),
					Img:             boolDefault(it["image"], true),
					Nfo:             boolDefault(it["nfo"], true),
					KeepLocal:       true,
					KeepLocalAsset:  true,
					SyncDeleteCloud: updateMode == "sync",
				}
				refreshOpts := RefreshOptions{Servers: []string{}, Mode: "targeted"}
				mods := []TaskModule{
					{
						ID:      "mod_strm_gen_1",
						Type:    "strm_gen",
						Enabled: true,
						Order:   0,
						Config: map[string]any{
							"format":         strmOpts.Format,
							"structure":      strmOpts.Structure,
							"updateMode":     strmOpts.UpdateMode,
							"dirTimeCheck":   strmOpts.DirTimeCheck,
							"urlEncode":      strmOpts.URLEncode,
							"bdmvMerge":      strmOpts.BDMVMerge,
							"overwrite":      strmOpts.Overwrite,
							"sub":            strmOpts.Sub,
							"img":            strmOpts.Img,
							"nfo":            strmOpts.Nfo,
							"keepLocal":      strmOpts.KeepLocal,
							"keepLocalAsset": strmOpts.KeepLocalAsset,
						},
					},
					{
						ID:      "mod_media_refresh_2",
						Type:    "media_refresh",
						Enabled: true,
						Order:   1,
						Config: map[string]any{
							"servers": refreshOpts.Servers,
							"mode":    refreshOpts.Mode,
						},
					},
				}
				p := Pipeline{
					ID:           id,
					Name:         taskName,
					Steps:        []string{"strm", "refresh"},
					Modules:      mods,
					Enabled:      boolDefault(it["enabled"], true),
					Status:       "idle",
					ScheduleMode: "cron",
					ScheduleText: schedText,
					CronExpr:     cronExpr,
					SrcStorage:   srcStorage,
					SrcPath:      firstStr(it, "source_dir", "remote_path", "src_path"),
					DstStorage:   "local-default",
					DstPath:      firstStr(it, "target_dir", "local_path", "dst_path", "output_dir"),
					Strm:         strmOpts,
					Refresh:      refreshOpts,
				}
				if _, err := txd.SavePipeline(p); err != nil {
					return rep, err
				}
			}
		}

		// Standalone delete_queue.json fallback.
		if raw, err := os.ReadFile(filepath.Join(fromDir, "delete_queue.json")); err == nil {
			for _, it := range unwrapList(raw, "delete_queue") {
				src := firstStr(it, "path", "source_path")
				if src == "" {
					continue
				}
				if seenFrozen[src] {
					rep.SkippedExisting++
					continue
				}
				seenFrozen[src] = true
				var exists int
				if err := txd.conn().QueryRow(`SELECT COUNT(*) FROM deletion_queue WHERE origin='v1_legacy_frozen' AND source_path=?`, src).Scan(&exists); err != nil {
					return rep, err
				}
				if exists > 0 {
					rep.SkippedExisting++
					continue
				}
				rep.FrozenCleanups++
				if !dryRun {
					if _, err := txd.EnqueueCleanup(CleanupItem{
						TaskID: "v1_legacy",
						Task:   "V1 历史待删（已冻结）",
						File:   src,
						Due:    "需人工复核",
						Status: "blocked",
						Reason: "来自旧版 delete_queue，默认冻结不自动删除",
						Origin: "v1_legacy_frozen",
					}); err != nil {
						return rep, err
					}
				}
			}
		}
		return rep, nil
	}

	if dryRun {
		return runMigrate(d)
	}
	var rep MigrationReport
	err = d.withTx(func(txd *DB) error {
		var merr error
		rep, merr = runMigrate(txd)
		return merr
	})
	return rep, err
}

func firstStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func intVal(v any, def int) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	default:
		return def
	}
}
