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

func sanitizeV1ID(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
			if b.Len() >= 64 {
				break
			}
		}
	}
	return b.String()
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

// PreviewV1ConfigWithoutDB parses and validates V1 config files in dry-run mode without
// opening or creating a SQLite database file.
func PreviewV1ConfigWithoutDB(fromDir string) (MigrationReport, error) {
	return migrateV1Internal(nil, fromDir, true)
}

// MigrateV1Config imports V1 JSON files idempotently (supporting both wrapped object & legacy array shapes)
// without modifying any original file.
func (d *DB) MigrateV1Config(fromDir string, dryRun bool) (MigrationReport, error) {
	return migrateV1Internal(d, fromDir, dryRun)
}

func migrateV1Internal(d *DB, fromDir string, dryRun bool) (MigrationReport, error) {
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
		plannedStorages := make(map[string]bool)

		readV1File := func(filename string) ([]byte, bool) {
			p := filepath.Join(fromDir, filename)
			fi, serr := os.Lstat(p)
			if serr != nil {
				if !os.IsNotExist(serr) {
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("检查 %s 失败：%v", filename, serr))
				}
				return nil, false
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s 为符号链接，出于安全考虑已跳过", filename))
				return nil, false
			}
			if fi.Size() > 16<<20 {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s 超过 16MB 安全上限，已跳过", filename))
				return nil, false
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				if !os.IsNotExist(err) {
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("读取 %s 失败：%v", filename, err))
				}
				return nil, false
			}
			if !json.Valid(raw) {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s 内容不是有效 JSON，已跳过", filename))
				return nil, false
			}
			return raw, true
		}

		importStorage := func(filename, id, name, driverType string) error {
			raw, ok := readV1File(filename)
			if !ok {
				return nil
			}
			m := unwrapConfigObj(raw)
			if m == nil {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s JSON 结构无效（期望对象），已跳过", filename))
				return nil
			}
			host := firstStr(m, "url", "base_url", "host")
			if host == "" {
				return nil
			}
			if txd != nil {
				if _, err := txd.GetStorage(id, false); err == nil {
					rep.SkippedExisting++
					return nil
				}
			}
			plannedStorages[id] = true
			rep.ImportedStorages++
			if dryRun || txd == nil {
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
		sysAlreadyMigrated := false
		if txd != nil {
			var sysMigratedMarker string
			sysAlreadyMigrated = txd.conn().QueryRow(`SELECT value_json FROM kv_config WHERE namespace='migration' AND key='v1_system_migrated'`).Scan(&sysMigratedMarker) == nil
		}
		sysRaw, hasSys := readV1File("system.json")
		extRaw, hasExt := readV1File("extensions.json")
		if hasSys || hasExt {
			if sysAlreadyMigrated {
				rep.SkippedExisting++
			} else {
				var sys SystemSettings
				if txd != nil {
					var err error
					sys, err = txd.GetSystemSettings()
					if err != nil {
						return rep, err
					}
				}
				sysDirty := false
				if hasSys {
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
					} else {
						rep.Warnings = append(rep.Warnings, "system.json JSON 结构无效（期望对象），已跳过")
					}
				}
				if hasExt {
					var obj map[string]any
					if json.Unmarshal(extRaw, &obj) == nil && obj != nil {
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
						if s, ok := extMap["subtitle"].(string); ok {
							if vals := splitExts(s); len(vals) > 0 {
								sys.SubExts = vals
								sysDirty = true
							}
						}
						if s, ok := extMap["image"].(string); ok {
							if vals := splitExts(s); len(vals) > 0 {
								sys.ImgExts = vals
								sysDirty = true
							}
						}
						if s, ok := extMap["nfo"].(string); ok {
							if vals := splitExts(s); len(vals) > 0 {
								sys.NfoExts = vals
								sysDirty = true
							}
						}
						if s, ok := extMap["other"].(string); ok {
							if vals := splitExts(s); len(vals) > 0 {
								sys.OtherExts = vals
								sysDirty = true
							}
						}
					} else {
						rep.Warnings = append(rep.Warnings, "extensions.json JSON 结构无效（期望对象），已跳过")
					}
				}
				if sysDirty {
					rep.SystemSettingsMigrated = true
					if !dryRun && txd != nil {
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
		if raw, ok := readV1File("tasks.json"); ok {
			items := unwrapList(raw, "tasks")
			for i, it := range items {
				rawID := sanitizeV1ID(firstStr(it, "id"))
				id := "v1_sync_" + rawID
				if rawID == "" {
					id = fmt.Sprintf("v1_sync_%d", i+1)
				}
				if txd != nil {
					if _, err := txd.GetPipeline(id); err == nil {
						rep.SkippedExisting++
						continue
					}
				}
				rep.ImportedTasks++
				if dryRun || txd == nil {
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
					} else if cronExpr == "" {
						schedMode = "cron"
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
				if txd != nil {
					var exists int
					if err := txd.conn().QueryRow(`SELECT COUNT(*) FROM deletion_queue WHERE origin='v1_legacy_frozen' AND source_path=?`, src).Scan(&exists); err != nil {
						return rep, err
					}
					if exists > 0 {
						rep.SkippedExisting++
						continue
					}
				}
				rep.FrozenCleanups++
				if !dryRun && txd != nil {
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
		if raw, ok := readV1File("strm_tasks.json"); ok {
			for i, it := range unwrapList(raw, "tasks") {
				id := "v1_strm_" + firstStr(it, "id")
				if id == "v1_strm_" {
					id = fmt.Sprintf("v1_strm_%d", i+1)
				}
				if txd != nil {
					if _, err := txd.GetPipeline(id); err == nil {
						rep.SkippedExisting++
						continue
					}
				}
				taskName := strDefault(it["name"], fmt.Sprintf("V1 STRM 任务 %d", i+1))
				srcStorage := strDefault(it["src_storage"], "openlist-default")
				hasStorage := func(sid string) bool {
					if plannedStorages[sid] {
						return true
					}
					if txd == nil {
						return false
					}
					_, err := txd.GetStorage(sid, false)
					return err == nil
				}
				if !hasStorage(srcStorage) {
					if srcStorage == "openlist-default" && hasStorage("webdav-default") {
						srcStorage = "webdav-default"
					}
					if !hasStorage(srcStorage) {
						rep.Warnings = append(rep.Warnings, fmt.Sprintf("STRM 任务「%s」绑定的源存储 %s 尚未配置，请在存储设置中补全", taskName, srcStorage))
					}
				}
				rep.ImportedTasks++
				if dryRun || txd == nil {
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
		if raw, ok := readV1File("delete_queue.json"); ok {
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
				if txd != nil {
					var exists int
					if err := txd.conn().QueryRow(`SELECT COUNT(*) FROM deletion_queue WHERE origin='v1_legacy_frozen' AND source_path=?`, src).Scan(&exists); err != nil {
						return rep, err
					}
					if exists > 0 {
						rep.SkippedExisting++
						continue
					}
				}
				rep.FrozenCleanups++
				if !dryRun && txd != nil {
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

	if dryRun || d == nil {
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
