package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

/* ---------------- Storages ---------------- */

func (d *DB) ListStorages(includeSecrets bool) ([]Storage, error) {
	rows, err := d.sql.Query(`SELECT id,name,driver_type,config_json,enabled,health_state,last_ping_ms,used_pct,used_label,mount_guard,last_error,updated_at FROM storages ORDER BY rowid ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Storage, 0)
	for rows.Next() {
		var s Storage
		var cfgRaw string
		var en, mg int
		if err := rows.Scan(&s.ID, &s.Name, &s.DriverType, &cfgRaw, &en, &s.Status, &s.LatencyMs, &s.UsedPct, &s.UsedLabel, &mg, &s.LastError, &s.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(cfgRaw), &s.Config)
		s.Enabled = en != 0
		s.MountGuard = mg != 0
		s.TypeLabel = DriverLabel(s.DriverType)
		s.RootPath = s.Config.RootPath
		if s.Config.Host != "" {
			s.Host = s.Config.Host
		} else {
			s.Host = s.TypeLabel
		}
		if s.Status == "offline" {
			s.Latency = "超时"
		} else if s.LatencyMs > 0 {
			s.Latency = fmt.Sprintf("%d ms", s.LatencyMs)
		} else {
			s.Latency = "-"
		}
		if !includeSecrets {
			s.Host = SanitizeURLSecrets(s.Host)
			s.Config.Host = SanitizeURLSecrets(s.Config.Host)
			s.Config.PublicURL = SanitizeURLSecrets(s.Config.PublicURL)
			s.Config.Password = ""
			s.Config.Token = ""
			s.Config.Extra = MaskExtra(s.Config.Extra)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (d *DB) GetStorage(id string, includeSecrets bool) (Storage, error) {
	var s Storage
	var cfgRaw string
	var en, mg int
	err := d.conn().QueryRow(
		`SELECT id,name,driver_type,config_json,enabled,health_state,last_ping_ms,used_pct,used_label,mount_guard,last_error,updated_at FROM storages WHERE id=?`,
		id,
	).Scan(&s.ID, &s.Name, &s.DriverType, &cfgRaw, &en, &s.Status, &s.LatencyMs, &s.UsedPct, &s.UsedLabel, &mg, &s.LastError, &s.UpdatedAt)
	if err != nil {
		return Storage{}, err
	}
	_ = json.Unmarshal([]byte(cfgRaw), &s.Config)
	s.Enabled = en != 0
	s.MountGuard = mg != 0
	s.TypeLabel = DriverLabel(s.DriverType)
	s.RootPath = s.Config.RootPath
	if s.Config.Host != "" {
		s.Host = s.Config.Host
	} else {
		s.Host = s.TypeLabel
	}
	if s.Status == "offline" {
		s.Latency = "超时"
	} else if s.LatencyMs > 0 {
		s.Latency = fmt.Sprintf("%d ms", s.LatencyMs)
	} else {
		s.Latency = "-"
	}
	if !includeSecrets {
		s.Host = SanitizeURLSecrets(s.Host)
		s.Config.Host = SanitizeURLSecrets(s.Config.Host)
		s.Config.PublicURL = SanitizeURLSecrets(s.Config.PublicURL)
		s.Config.Password = ""
		s.Config.Token = ""
		s.Config.Extra = MaskExtra(s.Config.Extra)
	}
	return s, nil
}

func sameStorageFamily(a, b string) bool {
	if a == b {
		return true
	}
	if (a == "pan123" && b == "pan123_oauth") || (a == "pan123_oauth" && b == "pan123") {
		return true
	}
	return false
}

var storageExtraEndpointKeys = []string{
	"api_base", "account_base", "web_api_base", "login_api_base", "external_share_url",
}

func validateStorageEndpointURL(raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	if !strings.Contains(s, "://") {
		return fmt.Errorf("存储服务地址必须使用 http:// 或 https://：%s", s)
	}
	u, err := url.Parse(s)
	if err != nil {
		return fmt.Errorf("存储服务地址格式无效：%w", err)
	}
	sc := strings.ToLower(strings.TrimSpace(u.Scheme))
	if sc != "http" && sc != "https" {
		return fmt.Errorf("存储服务地址仅允许 http/https 协议：%s", sc)
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return fmt.Errorf("存储服务地址缺少主机名")
	}
	if IsBlockedProxyHost(host) {
		return fmt.Errorf("禁止使用保留地址或云元数据地址作为存储端点：%s", host)
	}
	return nil
}

func (d *DB) SaveStorage(s Storage) (Storage, error) {
	if s.ID == "" {
		s.ID = "st_" + randomHex(5)
	}
	if s.Name == "" {
		s.Name = DriverLabel(s.DriverType)
	}
	if s.Status == "" {
		s.Status = "online"
	}
	err := d.withTx(func(txd *DB) error {
		if prev, err := txd.GetStorage(s.ID, true); err == nil {
			// Preserve measured health & capacity stats on regular metadata edits.
			if s.LatencyMs == 0 && prev.LatencyMs > 0 {
				s.LatencyMs = prev.LatencyMs
			}
			if s.UsedPct == 0 && prev.UsedPct > 0 {
				s.UsedPct = prev.UsedPct
			}
			if s.UsedLabel == "" && prev.UsedLabel != "" {
				s.UsedLabel = prev.UsedLabel
			}
			if s.LastError == "" && prev.LastError != "" && s.Status == prev.Status {
				s.LastError = prev.LastError
			}
			if sameStorageFamily(prev.DriverType, s.DriverType) {
				if shouldPreserveURL(prev.Config.Host, s.Config.Host) {
					s.Config.Host = prev.Config.Host
				}
				if shouldPreserveURL(prev.Config.PublicURL, s.Config.PublicURL) {
					s.Config.PublicURL = prev.Config.PublicURL
				}
				if s.Config.Extra != nil && prev.Config.Extra != nil {
					for _, ek := range storageExtraEndpointKeys {
						prevVal, _ := prev.Config.Extra[ek].(string)
						if newVal, ok := s.Config.Extra[ek].(string); ok && shouldPreserveURL(prevVal, newVal) {
							s.Config.Extra[ek] = prevVal
						}
					}
				}
				normOrigin := func(u string) string {
					return strings.TrimRight(strings.TrimSpace(strings.ToLower(u)), "/")
				}
				hostChanged := normOrigin(prev.Config.Host) != normOrigin(s.Config.Host) ||
					(normOrigin(s.Config.PublicURL) != "" && normOrigin(s.Config.PublicURL) != normOrigin(prev.Config.PublicURL))
				if !hostChanged && s.Config.Extra != nil {
					for _, ek := range storageExtraEndpointKeys {
						newRaw, hasNew := s.Config.Extra[ek]
						if !hasNew || newRaw == nil {
							continue
						}
						newStr := normOrigin(fmt.Sprint(newRaw))
						if newStr == "" {
							continue
						}
						var prevStr string
						if prev.Config.Extra != nil {
							if pv, ok := prev.Config.Extra[ek]; ok && pv != nil {
								prevStr = normOrigin(fmt.Sprint(pv))
							}
						}
						if newStr != prevStr {
							hostChanged = true
							break
						}
					}
				}
				if !hostChanged {
					tokenChanged := false
					newTok := strings.TrimSpace(s.Config.Token)
					if newTok != "" && !isRedactedPlaceholder(newTok) && newTok != strings.TrimSpace(prev.Config.Token) {
						tokenChanged = true
					}
					explicitNewExp := false
					if s.Config.Extra != nil {
						if ev, ok := s.Config.Extra["token_expires_at"].(string); ok && strings.TrimSpace(ev) != "" && !isRedactedPlaceholder(ev) {
							explicitNewExp = true
						}
					}
					if isRedactedPlaceholder(s.Config.Password) {
						s.Config.Password = prev.Config.Password
					}
					if isRedactedPlaceholder(s.Config.Token) {
						s.Config.Token = prev.Config.Token
					}
					s.Config.Extra = MergeExtraSecrets(prev.Config.Extra, s.Config.Extra)
					if tokenChanged && !explicitNewExp {
						if s.Config.Extra != nil {
							delete(s.Config.Extra, "token_expires_at")
						}
					}
				} else {
					// Security: when target host/publicURL/extra API base changes, never carry over old credentials,
					// but preserve newly entered plaintext credentials submitted alongside the new host.
					if isRedactedPlaceholder(s.Config.Password) {
						s.Config.Password = ""
					}
					if isRedactedPlaceholder(s.Config.Token) {
						s.Config.Token = ""
					}
					if containsRedactedURLMarker(s.Config.Host) {
						s.Config.Host = ""
					}
					if containsRedactedURLMarker(s.Config.PublicURL) {
						s.Config.PublicURL = ""
					}
					if s.Config.Extra != nil {
						s.Config.Extra = stripRedactedExtraValues(s.Config.Extra)
					}
				}
			} else {
				// Cross-family driver change: do not keep dangling redacted placeholders.
				if isRedactedPlaceholder(s.Config.Password) {
					s.Config.Password = ""
				}
				if isRedactedPlaceholder(s.Config.Token) {
					s.Config.Token = ""
				}
				if containsRedactedURLMarker(s.Config.Host) {
					s.Config.Host = ""
				}
				if containsRedactedURLMarker(s.Config.PublicURL) {
					s.Config.PublicURL = ""
				}
				if s.Config.Extra != nil {
					s.Config.Extra = stripRedactedExtraValues(s.Config.Extra)
				}
			}
		} else {
			// Fresh storage: never persist dangling redacted placeholders.
			if isRedactedPlaceholder(s.Config.Password) {
				s.Config.Password = ""
			}
			if isRedactedPlaceholder(s.Config.Token) {
				s.Config.Token = ""
			}
			if containsRedactedURLMarker(s.Config.Host) {
				s.Config.Host = ""
			}
			if containsRedactedURLMarker(s.Config.PublicURL) {
				s.Config.PublicURL = ""
			}
			if s.Config.Extra != nil {
				s.Config.Extra = stripRedactedExtraValues(s.Config.Extra)
			}
		}
		if !strings.EqualFold(s.DriverType, "local") {
			if err := validateStorageEndpointURL(s.Config.Host); err != nil {
				return err
			}
		}
		if err := validateStorageEndpointURL(s.Config.PublicURL); err != nil {
			return err
		}
		if s.Config.Extra != nil {
			for _, ek := range storageExtraEndpointKeys {
				if rawVal, ok := s.Config.Extra[ek].(string); ok && strings.TrimSpace(rawVal) != "" {
					if err := validateStorageEndpointURL(rawVal); err != nil {
						return err
					}
				}
			}
		}
		if s.Config.RootPath == "" {
			s.Config.RootPath = "/"
		}
		raw, err := json.Marshal(s.Config)
		if err != nil {
			return err
		}
		now := nowISO()
		_, err = txd.conn().Exec(
			`INSERT INTO storages(id,name,driver_type,config_json,enabled,health_state,last_ping_ms,used_pct,used_label,mount_guard,last_error,updated_at)
			 VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
			 ON CONFLICT(id) DO UPDATE SET
			   name=excluded.name, driver_type=excluded.driver_type, config_json=excluded.config_json,
			   enabled=excluded.enabled, health_state=excluded.health_state, last_ping_ms=excluded.last_ping_ms,
			   used_pct=excluded.used_pct, used_label=excluded.used_label, mount_guard=excluded.mount_guard,
			   last_error=excluded.last_error, updated_at=excluded.updated_at`,
			s.ID, s.Name, s.DriverType, string(raw), boolInt(s.Enabled), s.Status, s.LatencyMs, s.UsedPct, s.UsedLabel, boolInt(s.MountGuard), s.LastError, now,
		)
		return err
	})
	if err != nil {
		return s, err
	}
	return d.GetStorage(s.ID, false)
}

// PatchStorageTokens atomically updates only credential/token fields in config_json
// inside a transaction without touching name, enabled, health, or quota columns.
func (d *DB) PatchStorageTokens(id, username, password, accessToken, refreshToken string, extraPatch map[string]any) error {
	return d.withTx(func(txd *DB) error {
		var cfgRaw string
		if err := txd.conn().QueryRow(`SELECT config_json FROM storages WHERE id=?`, id).Scan(&cfgRaw); err != nil {
			return err
		}
		var cfg StorageConfig
		if err := json.Unmarshal([]byte(cfgRaw), &cfg); err != nil {
			return err
		}
		if strings.TrimSpace(username) != "" {
			cfg.Username = strings.TrimSpace(username)
		}
		if password != "" {
			cfg.Password = password
		}
		if accessToken != "" {
			cfg.Token = accessToken
		}
		if refreshToken != "" || len(extraPatch) > 0 {
			if cfg.Extra == nil {
				cfg.Extra = make(map[string]any)
			}
			if refreshToken != "" {
				cfg.Extra["refresh_token"] = refreshToken
			}
			for k, v := range extraPatch {
				cfg.Extra[k] = v
			}
		}
		out, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		_, err = txd.conn().Exec(`UPDATE storages SET config_json=?, updated_at=? WHERE id=?`, string(out), nowISO(), id)
		return err
	})
}

func (d *DB) UpdateStorageHealth(id, status string, latencyMs int64, lastErr string) error {
	_, err := d.sql.Exec(
		`UPDATE storages SET health_state=?, last_ping_ms=?, last_error=?, updated_at=? WHERE id=?`,
		status, latencyMs, lastErr, nowISO(), id,
	)
	return err
}

// UpdateStorageQuota persists measured used percentage and human-readable capacity label.
func (d *DB) UpdateStorageQuota(id string, usedPct int, usedLabel string) error {
	_, err := d.sql.Exec(
		`UPDATE storages SET used_pct=?, used_label=?, updated_at=? WHERE id=?`,
		usedPct, usedLabel, nowISO(), id,
	)
	return err
}

func (d *DB) DeleteStorage(id string) error {
	return d.withTx(func(txd *DB) error {
		var pCnt, sCnt, oCnt int
		if err := txd.conn().QueryRow(
			`SELECT COUNT(*) FROM pipelines WHERE src_storage_id=? OR mid_storage_id=? OR dst_storage_id=?`,
			id, id, id,
		).Scan(&pCnt); err != nil {
			return err
		}
		// Also check Workflow v2 node endpoints stored inside pipelines.options_json.
		pRows, perr := txd.conn().Query(`SELECT id, src_storage_id, mid_storage_id, dst_storage_id, options_json FROM pipelines`)
		if perr != nil {
			return perr
		}
		for pRows.Next() {
			var pid, s1, s2, s3, optRaw string
			if serr := pRows.Scan(&pid, &s1, &s2, &s3, &optRaw); serr != nil {
				_ = pRows.Close()
				return serr
			}
			if s1 == id || s2 == id || s3 == id {
				continue
			}
			var opts PipelineOptions
			if json.Unmarshal([]byte(optRaw), &opts) != nil || opts.Workflow == nil {
				continue
			}
			for _, n := range opts.Workflow.Nodes {
				if (n.Input != nil && n.Input.StorageID == id) || (n.Output != nil && n.Output.StorageID == id) {
					pCnt++
					break
				}
			}
		}
		if rerr := pRows.Err(); rerr != nil {
			_ = pRows.Close()
			return rerr
		}
		_ = pRows.Close()
		if err := txd.conn().QueryRow(
			`SELECT COUNT(*) FROM subscriptions WHERE primary_storage_id=? OR secondary_storage_id=?`,
			id, id,
		).Scan(&sCnt); err != nil {
			return err
		}
		if err := txd.conn().QueryRow(
			`SELECT COUNT(*) FROM subscription_offline_jobs WHERE storage_id=? AND status IN ('pending','running')`,
			id,
		).Scan(&oCnt); err != nil {
			return err
		}
		mwCnt := 0
		mw, merr := txd.GetMediaWarpSettings()
		if merr != nil {
			return merr
		}
		for _, pm := range mw.PathMappings {
			if pm.StorageID == id {
				mwCnt++
			}
		}
		defSubCnt := 0
		sys, serr := txd.GetSystemSettings()
		if serr != nil {
			return serr
		}
		for _, cfg := range sys.DefaultSubscribeConfigs {
			if cfg.PrimaryStorageID == id || cfg.SecondaryStorageID == id {
				defSubCnt++
			}
		}
		var upDelCnt int
		escID := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(id) + ":%"
		if err := txd.conn().QueryRow(
			`SELECT COUNT(*) FROM deletion_queue WHERE status IN ('ready','blocked') AND (source_path LIKE ? ESCAPE '\' OR target_ref LIKE ? ESCAPE '\')`,
			escID, escID,
		).Scan(&upDelCnt); err != nil {
			return err
		}
		if pCnt > 0 || sCnt > 0 || oCnt > 0 || mwCnt > 0 || defSubCnt > 0 || upDelCnt > 0 {
			return fmt.Errorf("存储正在被 %d 个任务、%d 个订阅、%d 个活跃离线任务、%d 条播放映射、%d 条默认订阅模板、%d 条活跃洗版清理项引用，请先解除关联或删除对应条目后再移除", pCnt, sCnt, oCnt, mwCnt, defSubCnt, upDelCnt)
		}
		_, err := txd.conn().Exec(`DELETE FROM storages WHERE id=?`, id)
		return err
	})
}

/* ---------------- Pipelines (Composable Steps) ---------------- */

func (d *DB) ListPipelines() ([]Pipeline, error) {
	rows, err := d.sql.Query(`SELECT id,name,steps_json,enabled,status,active_step,schedule_mode,schedule_text,cron_expr,src_storage_id,src_path,mid_storage_id,mid_path,dst_storage_id,dst_path,options_json,last_run,next_run,updated_at FROM pipelines ORDER BY rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Pipeline, 0)
	for rows.Next() {
		var p Pipeline
		var stepsRaw, optRaw string
		var en int
		if err := rows.Scan(&p.ID, &p.Name, &stepsRaw, &en, &p.Status, &p.ActiveStep, &p.ScheduleMode, &p.ScheduleText, &p.CronExpr, &p.SrcStorage, &p.SrcPath, &p.MidStorage, &p.MidPath, &p.DstStorage, &p.DstPath, &optRaw, &p.LastRun, &p.NextRun, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.Enabled = en != 0
		_ = json.Unmarshal([]byte(stepsRaw), &p.Steps)
		var opts PipelineOptions
		_ = json.Unmarshal([]byte(optRaw), &opts)
		p.MountCheck = opts.MountCheck
		p.MountFile = opts.MountFile
		p.MediaServer = opts.MediaServer
		p.Modules = opts.Modules
		p.Workflow = opts.Workflow
		p.PluginOverrides = opts.PluginOverrides
		p.Backup = opts.Backup
		p.Strm = opts.Strm
		p.Metadata = opts.Metadata
		p.Refresh = opts.Refresh
		p.Filter = opts.Filter
		p.Safety = opts.Safety
		if p.Strm.UpdateMode == "" {
			if p.Strm.SyncDeleteCloud {
				p.Strm.UpdateMode = "sync"
			} else {
				p.Strm.UpdateMode = "incremental"
			}
		}
		if p.Strm.KeepLocalAsset != p.Strm.KeepLocal && p.Strm.KeepLocal {
			p.Strm.KeepLocalAsset = p.Strm.KeepLocal
		}
		if len(p.Steps) == 0 && len(p.Modules) == 0 {
			p.Steps = []string{"backup"}
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (d *DB) GetPipeline(id string) (Pipeline, error) {
	var p Pipeline
	var stepsRaw, optRaw string
	var en int
	err := d.conn().QueryRow(
		`SELECT id,name,steps_json,enabled,status,active_step,schedule_mode,schedule_text,cron_expr,src_storage_id,src_path,mid_storage_id,mid_path,dst_storage_id,dst_path,options_json,last_run,next_run,updated_at FROM pipelines WHERE id=?`,
		id,
	).Scan(&p.ID, &p.Name, &stepsRaw, &en, &p.Status, &p.ActiveStep, &p.ScheduleMode, &p.ScheduleText, &p.CronExpr, &p.SrcStorage, &p.SrcPath, &p.MidStorage, &p.MidPath, &p.DstStorage, &p.DstPath, &optRaw, &p.LastRun, &p.NextRun, &p.UpdatedAt)
	if err != nil {
		return Pipeline{}, err
	}
	p.Enabled = en != 0
	_ = json.Unmarshal([]byte(stepsRaw), &p.Steps)
	var opts PipelineOptions
	_ = json.Unmarshal([]byte(optRaw), &opts)
	p.MountCheck = opts.MountCheck
	p.MountFile = opts.MountFile
	p.MediaServer = opts.MediaServer
	p.Modules = opts.Modules
	p.Workflow = opts.Workflow
	p.PluginOverrides = opts.PluginOverrides
	p.Backup = opts.Backup
	p.Strm = opts.Strm
	p.Metadata = opts.Metadata
	p.Refresh = opts.Refresh
	p.Filter = opts.Filter
	p.Safety = opts.Safety
	if p.Strm.UpdateMode == "" {
		if p.Strm.SyncDeleteCloud {
			p.Strm.UpdateMode = "sync"
		} else {
			p.Strm.UpdateMode = "incremental"
		}
	}
	if p.Strm.KeepLocalAsset != p.Strm.KeepLocal && p.Strm.KeepLocal {
		p.Strm.KeepLocalAsset = p.Strm.KeepLocal
	}
	if len(p.Steps) == 0 && len(p.Modules) == 0 {
		p.Steps = []string{"backup"}
	}
	return p, nil
}

func (d *DB) SavePipeline(p Pipeline) (Pipeline, error) {
	if p.ID == "" {
		p.ID = "t_" + randomHex(5)
	}
	if strings.Contains(p.ID, "::") {
		return p, fmt.Errorf("任务 ID 不能包含保留分隔符 ::")
	}
	if p.Workflow != nil {
		for _, n := range p.Workflow.Nodes {
			if strings.Contains(n.ID, "::") {
				return p, fmt.Errorf("工作流节点 ID 不能包含保留分隔符 ::")
			}
		}
	}
	if strings.TrimSpace(p.Name) == "" {
		p.Name = "未命名任务"
	}
	if len(p.Steps) == 0 && len(p.Modules) == 0 {
		p.Steps = []string{"strm"}
	}
	if len(p.Modules) > 0 && len(p.Steps) == 0 {
		seen := make(map[string]bool)
		for _, m := range p.Modules {
			if !m.Enabled {
				continue
			}
			var leg string
			switch m.Type {
			case "file_sync":
				leg = "backup"
			case "strm_gen", "sidecar_sync", "cover_extract", "filename_fix", "strm_rename", "strm_rewrite", "iso_compat", "keyword_filter", "rate_limit":
				leg = "strm"
			case "metadata_scrape", "metadata_complete", "metadata_zh":
				leg = "metadata"
			case "media_refresh":
				leg = "refresh"
			}
			if leg != "" && !seen[leg] {
				seen[leg] = true
				p.Steps = append(p.Steps, leg)
			}
		}
		if len(p.Steps) == 0 {
			p.Steps = []string{"strm"}
		}
	}
	if p.Strm.UpdateMode == "" {
		if p.Strm.SyncDeleteCloud {
			p.Strm.UpdateMode = "sync"
		} else {
			p.Strm.UpdateMode = "incremental"
		}
	}
	// Single source of truth: UpdateMode controls SyncDeleteCloud; KeepLocalAsset controls KeepLocal.
	p.Strm.SyncDeleteCloud = (p.Strm.UpdateMode == "sync")
	p.Strm.KeepLocal = p.Strm.KeepLocalAsset
	if p.Status == "" {
		if p.Enabled {
			p.Status = "idle"
		} else {
			p.Status = "paused"
		}
	}
	if p.Safety.Override {
		if p.Safety.MaxDeletePct < 0 {
			p.Safety.MaxDeletePct = 0
		}
		if p.Safety.MinFileCount < 0 {
			p.Safety.MinFileCount = 0
		}
		if p.Safety.GraceRuns < 0 {
			p.Safety.GraceRuns = 0
		}
	}
	if p.Backup.Threads <= 0 {
		p.Backup.Threads = 2
	}
	if p.Backup.WriteMode == "" {
		p.Backup.WriteMode = "copy"
	}
	if p.Strm.Format == "" {
		p.Strm.Format = "fileid"
	}
	if p.Strm.Structure == "" {
		p.Strm.Structure = "tree"
	}
	if p.Metadata.Source == "" {
		p.Metadata.Source = "tmdb"
	}
	if p.Metadata.Lang == "" {
		p.Metadata.Lang = "zh-CN"
	}
	if p.Refresh.Mode == "" {
		p.Refresh.Mode = "targeted"
	}
	err := d.withTx(func(txd *DB) error {
		if prev, perr := txd.GetPipeline(p.ID); perr == nil {
			// Recursively preserve existing secrets inside PluginOverrides, Modules, and Workflow nodes.
			if len(prev.PluginOverrides) > 0 {
				if p.PluginOverrides == nil {
					p.PluginOverrides = make(map[string]map[string]any, len(prev.PluginOverrides))
				}
				for pid, prevMap := range prev.PluginOverrides {
					p.PluginOverrides[pid] = MergeExtraSecretsRecursive(prevMap, p.PluginOverrides[pid])
				}
			}
			if len(prev.Modules) > 0 && len(p.Modules) > 0 {
				prevByID := make(map[string]TaskModule, len(prev.Modules))
				prevByType := make(map[string][]TaskModule, len(prev.Modules))
				for _, pm := range prev.Modules {
					if pm.ID != "" {
						prevByID[pm.ID] = pm
					}
					prevByType[pm.Type] = append(prevByType[pm.Type], pm)
				}
				for i := range p.Modules {
					var match *TaskModule
					if p.Modules[i].ID != "" {
						if pm, ok := prevByID[p.Modules[i].ID]; ok {
							match = &pm
						}
					}
					if match == nil && len(prevByType[p.Modules[i].Type]) == 1 {
						pm := prevByType[p.Modules[i].Type][0]
						match = &pm
					}
					if match != nil && len(match.Config) > 0 {
						p.Modules[i].Config = MergeExtraSecretsRecursive(match.Config, p.Modules[i].Config)
					}
				}
			}
			if prev.Workflow != nil && p.Workflow != nil && len(prev.Workflow.Nodes) > 0 && len(p.Workflow.Nodes) > 0 {
				prevNodes := make(map[string]WorkflowNode, len(prev.Workflow.Nodes))
				for _, pn := range prev.Workflow.Nodes {
					if pn.ID != "" {
						prevNodes[pn.ID] = pn
					}
				}
				for i := range p.Workflow.Nodes {
					if pn, ok := prevNodes[p.Workflow.Nodes[i].ID]; ok {
						if len(pn.Config) > 0 {
							p.Workflow.Nodes[i].Config = MergeExtraSecretsRecursive(pn.Config, p.Workflow.Nodes[i].Config)
						}
						if len(pn.Modifiers) > 0 && len(p.Workflow.Nodes[i].Modifiers) > 0 {
							prevMods := make(map[string]WorkflowModifier, len(pn.Modifiers))
							for _, pm := range pn.Modifiers {
								prevMods[pm.ID] = pm
							}
							for j := range p.Workflow.Nodes[i].Modifiers {
								if pm, ok := prevMods[p.Workflow.Nodes[i].Modifiers[j].ID]; ok && len(pm.Config) > 0 {
									p.Workflow.Nodes[i].Modifiers[j].Config = MergeExtraSecretsRecursive(pm.Config, p.Workflow.Nodes[i].Modifiers[j].Config)
								}
							}
						}
					}
				}
			}
		}
		stepsRaw, _ := json.Marshal(p.Steps)
		opts := PipelineOptions{
			MountCheck:      p.MountCheck,
			MountFile:       p.MountFile,
			MediaServer:     p.MediaServer,
			Modules:         p.Modules,
			Workflow:        p.Workflow,
			PluginOverrides: p.PluginOverrides,
			Backup:          p.Backup,
			Strm:            p.Strm,
			Metadata:        p.Metadata,
			Refresh:         p.Refresh,
			Filter:          p.Filter,
			Safety:          p.Safety,
		}
		// Protect live running/queued runtime state from being clobbered by stale config edits.
		var prevStatus, prevStep, prevLast, prevNext string
		if qerr := txd.conn().QueryRow(`SELECT status, active_step, last_run, next_run FROM pipelines WHERE id=?`, p.ID).Scan(&prevStatus, &prevStep, &prevLast, &prevNext); qerr == nil {
			if prevLast != "" {
				p.LastRun = prevLast
			}
			if prevNext != "" && p.NextRun == "" {
				p.NextRun = prevNext
			}
			if prevStatus == "running" || prevStatus == "queued" {
				p.Status = prevStatus
				p.ActiveStep = prevStep
			} else if !p.Enabled {
				p.Status = "paused"
				p.ActiveStep = ""
			} else if p.Status == "running" || p.Status == "queued" || p.Status == "paused" || p.Status == "" {
				p.Status = "idle"
				p.ActiveStep = ""
			}
		}
		optRaw, _ := json.Marshal(opts)
		now := nowISO()
		_, e := txd.conn().Exec(
			`INSERT INTO pipelines(id,name,steps_json,enabled,status,active_step,schedule_mode,schedule_text,cron_expr,src_storage_id,src_path,mid_storage_id,mid_path,dst_storage_id,dst_path,options_json,last_run,next_run,updated_at)
			 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			 ON CONFLICT(id) DO UPDATE SET
			   name=excluded.name, steps_json=excluded.steps_json, enabled=excluded.enabled, status=excluded.status,
			   active_step=excluded.active_step, schedule_mode=excluded.schedule_mode, schedule_text=excluded.schedule_text,
			   cron_expr=excluded.cron_expr, src_storage_id=excluded.src_storage_id, src_path=excluded.src_path,
			   mid_storage_id=excluded.mid_storage_id, mid_path=excluded.mid_path, dst_storage_id=excluded.dst_storage_id,
			   dst_path=excluded.dst_path, options_json=excluded.options_json, last_run=excluded.last_run,
			   next_run=excluded.next_run, updated_at=excluded.updated_at`,
			p.ID, p.Name, string(stepsRaw), boolInt(p.Enabled), p.Status, p.ActiveStep,
			p.ScheduleMode, p.ScheduleText, p.CronExpr, p.SrcStorage, p.SrcPath,
			p.MidStorage, p.MidPath, p.DstStorage, p.DstPath, string(optRaw),
			p.LastRun, p.NextRun, now,
		)
		return e
	})
	if err != nil {
		return p, err
	}
	return d.GetPipeline(p.ID)
}

func (d *DB) UpdatePipelineStatus(id, status, activeStep, lastRun, nextRun string) error {
	_, err := d.sql.Exec(
		`UPDATE pipelines SET status=?, active_step=?, last_run=CASE WHEN ?<>'' THEN ? ELSE last_run END, next_run=CASE WHEN ?<>'' THEN ? ELSE next_run END, updated_at=? WHERE id=?`,
		status, activeStep, lastRun, lastRun, nextRun, nextRun, nowISO(), id,
	)
	return err
}

func extractWorkflowNodeIDs(optionsJSON string) []string {
	if strings.TrimSpace(optionsJSON) == "" {
		return nil
	}
	var opts PipelineOptions
	if err := json.Unmarshal([]byte(optionsJSON), &opts); err != nil || opts.Workflow == nil {
		return nil
	}
	seen := make(map[string]bool, len(opts.Workflow.Nodes))
	out := make([]string, 0, len(opts.Workflow.Nodes))
	for _, n := range opts.Workflow.Nodes {
		nid := strings.TrimSpace(n.ID)
		if nid == "" || seen[nid] {
			continue
		}
		seen[nid] = true
		out = append(out, nid)
	}
	return out
}

func (d *DB) DeletePipeline(id string) error {
	return d.withTx(func(txd *DB) error {
		tx := txd.conn()
		var optRaw string
		if err := tx.QueryRow(`SELECT options_json FROM pipelines WHERE id=?`, id).Scan(&optRaw); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM file_states WHERE pipeline_id=? OR (pipeline_id>=? AND pipeline_id<?)`, id, id+"::", id+":;"); err != nil {
			return err
		}
		for _, nid := range extractWorkflowNodeIDs(optRaw) {
			if _, err := tx.Exec(`DELETE FROM file_states WHERE pipeline_id=?`, id+"_"+nid); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DELETE FROM deletion_queue WHERE pipeline_id=?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE subscriptions SET linked_pipeline_id='' WHERE linked_pipeline_id=?`, id); err != nil {
			return err
		}
		// Clear dangling references inside SystemSettings.DefaultSubscribeConfigs as well.
		if sys, serr := txd.GetSystemSettings(); serr == nil && len(sys.DefaultSubscribeConfigs) > 0 {
			dirty := false
			for mt, cfg := range sys.DefaultSubscribeConfigs {
				if cfg.LinkedPipelineID == id {
					cfg.LinkedPipelineID = ""
					sys.DefaultSubscribeConfigs[mt] = cfg
					dirty = true
				}
			}
			if dirty {
				if err := txd.SaveSystemSettings(sys); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(`DELETE FROM pipelines WHERE id=?`, id); err != nil {
			return err
		}
		return nil
	})
}

/* ---------------- Runs & Logs ---------------- */

func (d *DB) CreateRun(r RunRecord) error {
	if r.ID == "" {
		r.ID = "r_" + randomHex(5)
	}
	if r.Start == "" {
		r.Start = nowISO()
	}
	_, err := d.sql.Exec(
		`INSERT INTO runs(id,pipeline_id,pipeline_name,trigger_source,subpath,status,ok_count,skip_count,fail_count,bytes_total,empty_run,detail,error_message,started_at,finished_at,duration_text)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.TaskID, r.TaskName, r.TriggerSource, r.Subpath, r.Status,
		r.OK, r.Skip, r.Fail, r.BytesTotal, boolInt(r.Empty), r.Detail, r.ErrorMessage,
		r.Start, r.FinishedAt, r.Duration,
	)
	return err
}

func (d *DB) FinishRun(r RunRecord) error {
	empty := r.OK == 0 && r.Fail == 0 && r.BytesTotal == 0
	_, err := d.sql.Exec(
		`UPDATE runs SET status=?, ok_count=?, skip_count=?, fail_count=?, bytes_total=?, empty_run=?, detail=?, error_message=?, finished_at=?, duration_text=? WHERE id=?`,
		r.Status, r.OK, r.Skip, r.Fail, r.BytesTotal, boolInt(empty), r.Detail, r.ErrorMessage, nowISO(), r.Duration, r.ID,
	)
	return err
}

func parseISOToUnixMilli(iso string) int64 {
	s := strings.TrimSpace(iso)
	if s == "" {
		return 0
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UnixMilli()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UnixMilli()
	}
	return 0
}

// FormatRunRecordForDisplay populates derived display fields (Empty, Bytes, Start, Duration)
// so SSE live events match SQLite ListRuns rows 1:1.
func FormatRunRecordForDisplay(r RunRecord) RunRecord {
	if r.Status != "running" && r.Status != "queued" {
		r.Empty = r.OK == 0 && r.Fail == 0 && r.BytesTotal == 0
	}
	r.Bytes = FormatBytes(r.BytesTotal)
	if strings.Contains(r.Start, "T") {
		if r.Timestamp == 0 {
			r.Timestamp = parseISOToUnixMilli(r.Start)
		}
		r.Start = shortTime(r.Start)
	}
	if r.Duration == "" {
		if r.Status == "running" {
			r.Duration = "进行中"
		} else if r.Status == "queued" {
			r.Duration = "排队中"
		}
	}
	return r
}

func (d *DB) ListRuns(limit int) ([]RunRecord, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := d.sql.Query(`SELECT id,pipeline_id,pipeline_name,trigger_source,subpath,status,ok_count,skip_count,fail_count,bytes_total,empty_run,detail,error_message,started_at,finished_at,duration_text FROM runs ORDER BY started_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]RunRecord, 0)
	for rows.Next() {
		var r RunRecord
		var empty int
		var started string
		if err := rows.Scan(&r.ID, &r.TaskID, &r.TaskName, &r.TriggerSource, &r.Subpath, &r.Status, &r.OK, &r.Skip, &r.Fail, &r.BytesTotal, &empty, &r.Detail, &r.ErrorMessage, &started, &r.FinishedAt, &r.Duration); err != nil {
			return nil, err
		}
		r.Empty = empty != 0
		r.Start = started
		r = FormatRunRecordForDisplay(r)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (d *DB) AppendLog(runID, pipelineID, taskLabel, level, msg string) (LiveLogLine, error) {
	now := nowISO()
	res, err := d.sql.Exec(
		`INSERT INTO run_logs(run_id,pipeline_id,task_label,level,message,created_at) VALUES(?,?,?,?,?,?)`,
		runID, pipelineID, taskLabel, level, msg, now,
	)
	if err != nil {
		return LiveLogLine{}, err
	}
	id, _ := res.LastInsertId()
	st := shortTime(now)
	if len(st) >= 5 {
		st = st[len(st)-5:]
	}
	return LiveLogLine{
		ID:        id,
		RunID:     runID,
		TaskID:    pipelineID,
		Task:      taskLabel,
		Level:     level,
		Msg:       msg,
		Time:      st,
		FullTime:  now,
		Timestamp: parseISOToUnixMilli(now),
	}, nil
}

func (d *DB) ListLogs(limit int) ([]LiveLogLine, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := d.sql.Query(`SELECT id,run_id,pipeline_id,task_label,level,message,created_at FROM run_logs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]LiveLogLine, 0)
	for rows.Next() {
		var l LiveLogLine
		if err := rows.Scan(&l.ID, &l.RunID, &l.TaskID, &l.Task, &l.Level, &l.Msg, &l.FullTime); err != nil {
			return nil, err
		}
		l.Timestamp = parseISOToUnixMilli(l.FullTime)
		st := shortTime(l.FullTime)
		if len(st) >= 5 {
			l.Time = st[len(st)-5:]
		} else {
			l.Time = st
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (d *DB) ClearLogs() error {
	_, err := d.sql.Exec(`DELETE FROM run_logs`)
	return err
}

/* ---------------- File States & Deletion Queue ---------------- */

func (d *DB) UpsertFileState(pipelineID, relPath, remoteFID string, size, mtimeNs int64, hash, status string) error {
	return d.UpsertFileStateWithRemote(pipelineID, relPath, remoteFID, "", size, mtimeNs, hash, status)
}

func (d *DB) UpsertFileStateWithRemote(pipelineID, relPath, remoteFID, remotePath string, size, mtimeNs int64, hash, status string) error {
	_, err := d.sql.Exec(
		`INSERT INTO file_states(pipeline_id,rel_path,remote_fid,remote_path,size,mtime_ns,content_hash,status,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(pipeline_id,rel_path) DO UPDATE SET
		   remote_fid=excluded.remote_fid,
		   remote_path=CASE WHEN excluded.remote_path != '' THEN excluded.remote_path ELSE file_states.remote_path END,
		   size=excluded.size, mtime_ns=excluded.mtime_ns,
		   content_hash=excluded.content_hash, status=excluded.status, updated_at=excluded.updated_at`,
		pipelineID, relPath, remoteFID, remotePath, size, mtimeNs, hash, status, nowISO(),
	)
	return err
}

func (d *DB) GetFileState(pipelineID, relPath string) (size, mtimeNs int64, ok bool) {
	err := d.sql.QueryRow(`SELECT size, mtime_ns FROM file_states WHERE pipeline_id=? AND rel_path=?`, pipelineID, relPath).Scan(&size, &mtimeNs)
	return size, mtimeNs, err == nil
}

// GetFileStateErr distinguishes "row not found" from real DB errors (fail-closed deletion support).
func (d *DB) GetFileStateErr(pipelineID, relPath string) (size, mtimeNs int64, exists bool, err error) {
	err = d.sql.QueryRow(`SELECT size, mtime_ns FROM file_states WHERE pipeline_id=? AND rel_path=?`, pipelineID, relPath).Scan(&size, &mtimeNs)
	if err == sql.ErrNoRows {
		return 0, 0, false, nil
	}
	if err != nil {
		return 0, 0, false, err
	}
	return size, mtimeNs, true, nil
}

// GetRemotePathForFileState looks up the original remote video path persisted when a .strm was generated.
func (d *DB) GetRemotePathForFileState(pipelineID, relPath, remoteFID string) (string, error) {
	return d.GetRemotePathForFileStateScoped(pipelineID, "", relPath, remoteFID)
}

// GetRemotePathForFileStateScoped prefers the exact workflow node scope when nodeID is provided.
func (d *DB) GetRemotePathForFileStateScoped(pipelineID, nodeID, relPath, remoteFID string) (string, error) {
	var rp string
	queryExact := func(key, col, val string) (string, error) {
		var out string
		q := fmt.Sprintf(`SELECT remote_path FROM file_states WHERE pipeline_id=? AND %s=? AND remote_path != '' ORDER BY updated_at DESC LIMIT 1`, col)
		err := d.sql.QueryRow(q, key, val).Scan(&out)
		if err == sql.ErrNoRows {
			return "", nil
		}
		return out, err
	}
	if nodeID != "" {
		if relPath != "" {
			if out, err := queryExact(pipelineID+"::"+nodeID, "rel_path", relPath); err != nil || out != "" {
				return out, err
			}
			if out, err := queryExact(pipelineID+"_"+nodeID, "rel_path", relPath); err != nil || out != "" {
				return out, err
			}
		}
		if remoteFID != "" {
			if out, err := queryExact(pipelineID+"::"+nodeID, "remote_fid", remoteFID); err != nil || out != "" {
				return out, err
			}
			if out, err := queryExact(pipelineID+"_"+nodeID, "remote_fid", remoteFID); err != nil || out != "" {
				return out, err
			}
		}
	}
	var optRaw string
	_ = d.sql.QueryRow(`SELECT options_json FROM pipelines WHERE id=?`, pipelineID).Scan(&optRaw)
	var legacyKeys []string
	for _, nid := range extractWorkflowNodeIDs(optRaw) {
		legacyKeys = append(legacyKeys, pipelineID+"_"+nid)
	}
	queryLegacy := func(col, val string) (string, error) {
		if len(legacyKeys) == 0 {
			return "", nil
		}
		placeholders := strings.Repeat("?,", len(legacyKeys))
		placeholders = placeholders[:len(placeholders)-1]
		args := make([]any, 0, len(legacyKeys)+1)
		for _, k := range legacyKeys {
			args = append(args, k)
		}
		args = append(args, val)
		var out string
		q := fmt.Sprintf(`SELECT remote_path FROM file_states WHERE pipeline_id IN (%s) AND %s=? AND remote_path != '' ORDER BY updated_at DESC LIMIT 1`, placeholders, col)
		err := d.sql.QueryRow(q, args...).Scan(&out)
		if err == sql.ErrNoRows {
			return "", nil
		}
		return out, err
	}
	if relPath != "" {
		err := d.sql.QueryRow(`SELECT remote_path FROM file_states WHERE pipeline_id=? AND rel_path=?`, pipelineID, relPath).Scan(&rp)
		if err == nil && rp != "" {
			return rp, nil
		}
		if err != nil && err != sql.ErrNoRows {
			return "", err
		}
		err2 := d.sql.QueryRow(`SELECT remote_path FROM file_states WHERE pipeline_id>=? AND pipeline_id<? AND rel_path=? AND remote_path != '' ORDER BY updated_at DESC LIMIT 1`, pipelineID+"::", pipelineID+":;", relPath).Scan(&rp)
		if err2 == nil && rp != "" {
			return rp, nil
		}
		if err2 != nil && err2 != sql.ErrNoRows {
			return "", err2
		}
		if lrp, lerr := queryLegacy("rel_path", relPath); lerr != nil || lrp != "" {
			return lrp, lerr
		}
	}
	if remoteFID != "" {
		err := d.sql.QueryRow(`SELECT remote_path FROM file_states WHERE pipeline_id=? AND remote_fid=? AND remote_path != '' ORDER BY updated_at DESC LIMIT 1`, pipelineID, remoteFID).Scan(&rp)
		if err == nil && rp != "" {
			return rp, nil
		}
		if err != nil && err != sql.ErrNoRows {
			return "", err
		}
		err2 := d.sql.QueryRow(`SELECT remote_path FROM file_states WHERE pipeline_id>=? AND pipeline_id<? AND remote_fid=? AND remote_path != '' ORDER BY updated_at DESC LIMIT 1`, pipelineID+"::", pipelineID+":;", remoteFID).Scan(&rp)
		if err2 == nil && rp != "" {
			return rp, nil
		}
		if err2 != nil && err2 != sql.ErrNoRows {
			return "", err2
		}
		if lrp, lerr := queryLegacy("remote_fid", remoteFID); lerr != nil || lrp != "" {
			return lrp, lerr
		}
	}
	return "", nil
}

// HasAnyStrmHistory reports whether this pipeline has ever persisted a STRM_SYNCED entry.
func (d *DB) HasAnyStrmHistory(pipelineID string) (bool, error) {
	var exists int
	err := d.sql.QueryRow(`SELECT EXISTS(SELECT 1 FROM file_states WHERE pipeline_id=? AND status='STRM_SYNCED' LIMIT 1)`, pipelineID).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists != 0, nil
}

func (d *DB) EnqueueCleanup(item CleanupItem) (int64, error) {
	if item.Status == "" {
		item.Status = "ready"
	}
	if item.Origin == "" {
		item.Origin = "v2_verified"
	}
	if strings.TrimSpace(item.MetaJSON) == "" {
		item.MetaJSON = "{}"
	}
	var outID int64
	err := d.withTx(func(txd *DB) error {
		ex := txd.conn()
		var existingID int64
		var existingStatus string
		err := ex.QueryRow(
			`SELECT id, status FROM deletion_queue WHERE pipeline_id=? AND source_path=? AND status IN ('ready','verifying','deleting','blocked') ORDER BY id DESC LIMIT 1`,
			item.TaskID, item.File,
		).Scan(&existingID, &existingStatus)
		if err == nil && existingID > 0 {
			// Never silently reopen a blocked item or disturb an in-flight verifying/deleting claim.
			if existingStatus != "ready" {
				outID = existingID
				return nil
			}
			if _, uerr := ex.Exec(
				`UPDATE deletion_queue SET pipeline_name=?, target_ref=?, expected_size=?, expected_hash=?,
					source_file_id=?, source_size=?, source_mtime_ns=?, source_hash=?, source_hash_alg=?,
					target_file_id=?, target_hash=?, target_hash_alg=?, meta_json=?,
					due_at=?, status=?, reason=?, origin=?, updated_at=? WHERE id=? AND status='ready'`,
				item.Task, item.TargetRef, item.ExpectedSize, item.ExpectedHash,
				item.SourceFileID, item.SourceSize, item.SourceMtimeNs, item.SourceHash, item.SourceHashAlg,
				item.TargetFileID, item.TargetHash, item.TargetHashAlg, item.MetaJSON,
				item.Due, item.Status, item.Reason, item.Origin, nowISO(), existingID,
			); uerr != nil {
				return uerr
			}
			outID = existingID
			return nil
		}
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		res, err := ex.Exec(
			`INSERT INTO deletion_queue(pipeline_id,pipeline_name,source_path,target_ref,expected_size,expected_hash,
				source_file_id,source_size,source_mtime_ns,source_hash,source_hash_alg,target_file_id,target_hash,target_hash_alg,meta_json,
				due_at,status,reason,origin,updated_at)
			 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			item.TaskID, item.Task, item.File, item.TargetRef, item.ExpectedSize, item.ExpectedHash,
			item.SourceFileID, item.SourceSize, item.SourceMtimeNs, item.SourceHash, item.SourceHashAlg,
			item.TargetFileID, item.TargetHash, item.TargetHashAlg, item.MetaJSON,
			item.Due, item.Status, item.Reason, item.Origin, nowISO(),
		)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		outID = id
		return nil
	})
	return outID, err
}

func (d *DB) MarkRunRunning(id string) error {
	_, err := d.sql.Exec(`UPDATE runs SET status='running', started_at=? WHERE id=?`, nowISO(), id)
	return err
}

func (d *DB) ClearPipelineFileStates(pipelineID string) error {
	return d.withTx(func(txd *DB) error {
		tx := txd.conn()
		var optRaw string
		_ = tx.QueryRow(`SELECT options_json FROM pipelines WHERE id=?`, pipelineID).Scan(&optRaw)
		if _, err := tx.Exec(`DELETE FROM file_states WHERE pipeline_id=? OR (pipeline_id>=? AND pipeline_id<?)`, pipelineID, pipelineID+"::", pipelineID+":;"); err != nil {
			return err
		}
		for _, nid := range extractWorkflowNodeIDs(optRaw) {
			if _, err := tx.Exec(`DELETE FROM file_states WHERE pipeline_id=?`, pipelineID+"_"+nid); err != nil {
				return err
			}
		}
		return nil
	})
}

func (d *DB) DeleteFileState(pipelineID, relPath string) error {
	_, err := d.sql.Exec(`DELETE FROM file_states WHERE pipeline_id=? AND rel_path=?`, pipelineID, relPath)
	return err
}

const cleanupSelectCols = `id,pipeline_id,pipeline_name,source_path,target_ref,expected_size,expected_hash,source_file_id,source_size,source_mtime_ns,source_hash,source_hash_alg,target_file_id,target_hash,target_hash_alg,meta_json,due_at,status,reason,origin`

func scanCleanupItem(sc interface{ Scan(dest ...any) error }) (CleanupItem, error) {
	var c CleanupItem
	var rawDue string
	if err := sc.Scan(
		&c.ID, &c.TaskID, &c.Task, &c.File, &c.TargetRef, &c.ExpectedSize, &c.ExpectedHash,
		&c.SourceFileID, &c.SourceSize, &c.SourceMtimeNs, &c.SourceHash, &c.SourceHashAlg,
		&c.TargetFileID, &c.TargetHash, &c.TargetHashAlg, &c.MetaJSON,
		&rawDue, &c.Status, &c.Reason, &c.Origin,
	); err != nil {
		return c, err
	}
	c.DueAtISO = rawDue
	c.Due = shortTime(rawDue)
	c.Size = FormatBytes(c.ExpectedSize)
	return c, nil
}

func (d *DB) ListCleanupQueue() ([]CleanupItem, error) {
	rows, err := d.sql.Query(`SELECT ` + cleanupSelectCols + ` FROM deletion_queue WHERE status IN ('ready','verifying','deleting','blocked') ORDER BY CASE WHEN status='ready' THEN 0 WHEN status='verifying' THEN 1 WHEN status='deleting' THEN 2 ELSE 3 END, due_at ASC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CleanupItem, 0)
	for rows.Next() {
		c, err := scanCleanupItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ClaimCleanupForVerify atomically transitions a cleanup item from 'ready' to 'verifying'.
func (d *DB) ClaimCleanupForVerify(id int64) (bool, error) {
	res, err := d.sql.Exec(`UPDATE deletion_queue SET status='verifying', updated_at=? WHERE id=? AND status='ready'`, nowISO(), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// CommitCleanupDelete atomically transitions an item from 'verifying' to 'deleting' right before physical removal.
// Returning false means the item was dismissed or changed concurrently and MUST NOT be deleted.
func (d *DB) CommitCleanupDelete(id int64) (bool, error) {
	res, err := d.sql.Exec(`UPDATE deletion_queue SET status='deleting', updated_at=? WHERE id=? AND status='verifying'`, nowISO(), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// FinishCleanupStatus atomically transitions a cleanup item only if its current status matches fromStatus.
func (d *DB) FinishCleanupStatus(id int64, fromStatus, toStatus, reason string) (bool, error) {
	res, err := d.sql.Exec(`UPDATE deletion_queue SET status=?, reason=?, updated_at=? WHERE id=? AND status=?`, toStatus, reason, nowISO(), id, fromStatus)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// DismissCleanupItem atomically marks a non-finalized cleanup item as dismissed.
// Returns sql.ErrNoRows if absent, (true,"dismissed",nil) if dismissed (or already dismissed),
// and (false, curStatus, nil) if currently deleting or already deleted.
func (d *DB) DismissCleanupItem(id int64, reason string) (bool, string, error) {
	var ok bool
	var cur string
	err := d.withTx(func(txd *DB) error {
		ex := txd.conn()
		if err := ex.QueryRow(`SELECT status FROM deletion_queue WHERE id=?`, id).Scan(&cur); err != nil {
			return err
		}
		if cur == "dismissed" {
			ok = true
			return nil
		}
		if cur == "deleting" || cur == "deleted" {
			ok = false
			return nil
		}
		res, err := ex.Exec(
			`UPDATE deletion_queue SET status='dismissed', reason=?, updated_at=? WHERE id=? AND status IN ('ready','blocked','verifying')`,
			reason, nowISO(), id,
		)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 1 {
			ok = true
			cur = "dismissed"
			return nil
		}
		_ = ex.QueryRow(`SELECT status FROM deletion_queue WHERE id=?`, id).Scan(&cur)
		ok = cur == "dismissed"
		return nil
	})
	return ok, cur, err
}

func (d *DB) UpdateCleanupStatus(id int64, status, reason string) error {
	_, err := d.sql.Exec(`UPDATE deletion_queue SET status=?, reason=?, updated_at=? WHERE id=? AND status NOT IN ('deleted','dismissed','deleting')`, status, reason, nowISO(), id)
	return err
}

func (d *DB) GetCleanupItem(id int64) (CleanupItem, error) {
	return scanCleanupItem(d.sql.QueryRow(`SELECT `+cleanupSelectCols+` FROM deletion_queue WHERE id=?`, id))
}

/* ---------------- Plugins ---------------- */

func (d *DB) ListPlugins() ([]PluginItem, error) {
	// Fetch SystemSettings BEFORE opening sql.Rows to avoid deadlocking SQLite MaxOpenConns(1).
	sys, _ := d.GetSystemSettings()
	rows, err := d.sql.Query(`SELECT id,name,description,enabled,config_json FROM plugins ORDER BY rowid ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PluginItem, 0)
	for rows.Next() {
		var p PluginItem
		var cfgRaw string
		var en int
		if err := rows.Scan(&p.ID, &p.Name, &p.Desc, &en, &cfgRaw); err != nil {
			return nil, err
		}
		p.Enabled = en != 0
		_ = json.Unmarshal([]byte(cfgRaw), &p.Config)
		if p.Config == nil {
			p.Config = map[string]any{}
		}
		// Keep ext_scrape & ext_zh aligned with SystemSettings as single source of truth.
		if p.ID == "ext_scrape" {
			if sys.TmdbLang != "" {
				p.Config["lang"] = sys.TmdbLang
			}
			p.Config["tmdbApiBaseUrl"] = sys.TmdbAPIBaseURL
			p.Config["tmdbImgBaseUrl"] = sys.TmdbImgBaseURL
			p.Config["proxyUrl"] = sys.ProxyURL
			p.Config["tmdbApiKey"] = sys.TmdbAPIKey
			p.Config["bangumiToken"] = sys.BangumiToken
			p.Config["fanartApiKey"] = sys.FanartAPIKey
		} else if p.ID == "ext_zh" {
			p.Config["aiBaseUrl"] = sys.MetaAIBaseURL
			p.Config["aiModel"] = sys.MetaAIModel
			p.Config["aiApiKey"] = sys.MetaAIAPIKey
			if sys.MetaAITranslateEnabled {
				p.Config["aiFallback"] = true
			}
		} else if p.ID == "ext_src_tg" {
			p.Config["tgBridgeUrl"] = sys.TgBridgeURL
			p.Config["tgBridgeToken"] = sys.TgBridgeToken
			p.Config["tgIngestSecret"] = sys.TgIngestSecret
		} else if p.ID == "ext_meta_tmdb" {
			p.Config["tmdbApiKey"] = sys.TmdbAPIKey
			p.Config["tmdbApiBaseUrl"] = sys.TmdbAPIBaseURL
			p.Config["tmdbImgBaseUrl"] = sys.TmdbImgBaseURL
		} else if p.ID == "ext_meta_bangumi" {
			p.Config["bangumiToken"] = sys.BangumiToken
		} else if p.ID == "ext_meta_fanart" {
			p.Config["fanartApiKey"] = sys.FanartAPIKey
		}
		p.Fields = buildPluginFields(p.ID, p.Config)
		out = append(out, p)
	}
	return out, rows.Err()
}

func buildPluginFields(id string, cfg map[string]any) []PluginField {
	if cfg == nil {
		cfg = map[string]any{}
	}
	switch id {
	case "ext_audit":
		return []PluginField{
			{Key: "auditDir", Label: "默认检查子目录（留空扫根目录）", Val: strDefault(cfg["auditDir"], "")},
		}
	case "ext_scrape":
		return []PluginField{
			{Key: "source", Label: "默认识别源（tmdb / douban / bangumi / hybrid）", Val: strDefault(cfg["source"], "tmdb")},
			{Key: "lang", Label: "默认匹配语言", Val: strDefault(cfg["lang"], "zh-CN")},
			{Key: "tmdbApiKey", Label: "TMDB API 密钥", Val: strDefault(cfg["tmdbApiKey"], "")},
			{Key: "tmdbApiBaseUrl", Label: "替代 TMDB API 地址（可选，如 https://api.tmdb.org）", Val: strDefault(cfg["tmdbApiBaseUrl"], "")},
			{Key: "tmdbImgBaseUrl", Label: "替代 TMDB 图片地址（可选，如 https://image.tmdb.org/t/p）", Val: strDefault(cfg["tmdbImgBaseUrl"], "")},
			{Key: "bangumiToken", Label: "Bangumi 访问令牌（可选）", Val: strDefault(cfg["bangumiToken"], "")},
			{Key: "fanartApiKey", Label: "Fanart.tv API 密钥（可选，增强 ClearLogo/Banner）", Val: strDefault(cfg["fanartApiKey"], "")},
			{Key: "proxyUrl", Label: "全局网络代理地址（与设置 → 常规同步）", Val: strDefault(cfg["proxyUrl"], "")},
			{Key: "imageQuality", Label: "图片清晰度档位（original 原图 / balanced 均衡）", Val: strDefault(cfg["imageQuality"], "original")},
			{Key: "fallbackLanguages", Label: "备选语言链（逗号分隔）", Val: strDefault(cfg["fallbackLanguages"], "zh-CN,zh-SG,zh-HK,zh-TW,ja-JP")},
			{Key: "writeNfo", Label: "默认写入标准全字段 NFO 文件", Type: "bool", Val: boolDefault(cfg["writeNfo"], true)},
			{Key: "downloadPoster", Label: "下载海报（poster.jpg）", Type: "bool", Val: boolDefault(cfg["downloadPoster"], true)},
			{Key: "downloadFanart", Label: "下载背景图（fanart.jpg）", Type: "bool", Val: boolDefault(cfg["downloadFanart"], true)},
			{Key: "downloadClearlogo", Label: "下载透明标题 Logo（clearlogo.png）", Type: "bool", Val: boolDefault(cfg["downloadClearlogo"], true)},
			{Key: "downloadSeasonPoster", Label: "下载季海报（seasonXX-poster.jpg）", Type: "bool", Val: boolDefault(cfg["downloadSeasonPoster"], true)},
			{Key: "downloadEpisodeThumb", Label: "下载单集剧照（-thumb.jpg）", Type: "bool", Val: boolDefault(cfg["downloadEpisodeThumb"], true)},
			{Key: "keepExisting", Label: "保留已有刮削不覆盖", Type: "bool", Val: boolDefault(cfg["keepExisting"], true)},
			{Key: "convertToSimplified", Label: "繁体中文自动转简体", Type: "bool", Val: boolDefault(cfg["convertToSimplified"], true)},
			{Key: "blockNonFallbackOverview", Label: "屏蔽非备选语言简介", Type: "bool", Val: boolDefault(cfg["blockNonFallbackOverview"], false)},
			{Key: "preferOriginalPoster", Label: "优先原语言海报", Type: "bool", Val: boolDefault(cfg["preferOriginalPoster"], false)},
			{Key: "pinyinSortTitle", Label: "拼音首字母排序标题", Type: "bool", Val: boolDefault(cfg["pinyinSortTitle"], false)},
			{Key: "cleanCollectionSuffix", Label: "清理合集「（系列）」后缀", Type: "bool", Val: boolDefault(cfg["cleanCollectionSuffix"], true)},
			{Key: "enhancePerson", Label: "演职人员中文别名增强（TMDB）", Type: "bool", Val: boolDefault(cfg["enhancePerson"], false)},
			{Key: "mergeSeasonCast", Label: "合并各季演职人员至剧集", Type: "bool", Val: boolDefault(cfg["mergeSeasonCast"], false)},
			{Key: "hideNoImageActors", Label: "隐藏无头像演职人员", Type: "bool", Val: boolDefault(cfg["hideNoImageActors"], false)},
			{Key: "doubanFallback", Label: "缺中文时用豆瓣补充", Type: "bool", Val: boolDefault(cfg["doubanFallback"], true)},
			{Key: "enableEpisodeGroup", Label: "支持 TMDB 剧集组刮削", Type: "bool", Val: boolDefault(cfg["enableEpisodeGroup"], false)},
			{Key: "localEpisodeGroup", Label: "启用本地剧集组 JSON", Type: "bool", Val: boolDefault(cfg["localEpisodeGroup"], false)},
			{Key: "cleanEpisodeName", Label: "清理分集标题残留季集号", Type: "bool", Val: boolDefault(cfg["cleanEpisodeName"], true)},
			{Key: "maxActors", Label: "演员表最大数量（0 不写演员）", Val: strDefault(cfg["maxActors"], "15")},
			{Key: "concurrency", Label: "并发刮削线程数（1–8）", Val: strDefault(cfg["concurrency"], "4")},
		}
	case "ext_complete":
		return []PluginField{
			{Key: "source", Label: "默认补全源（tmdb / bangumi / hybrid）", Val: strDefault(cfg["source"], "tmdb")},
			{Key: "lang", Label: "默认匹配语言", Val: strDefault(cfg["lang"], "zh-CN")},
			{Key: "fillNfo", Label: "仅补缺 NFO 文件", Type: "bool", Val: boolDefault(cfg["fillNfo"], true)},
			{Key: "fillPoster", Label: "仅补缺海报（poster.jpg）", Type: "bool", Val: boolDefault(cfg["fillPoster"], true)},
			{Key: "fillFanart", Label: "仅补缺背景图（fanart.jpg）", Type: "bool", Val: boolDefault(cfg["fillFanart"], false)},
			{Key: "fillClearlogo", Label: "仅补缺透明 Logo（clearlogo.png）", Type: "bool", Val: boolDefault(cfg["fillClearlogo"], true)},
			{Key: "fillSeasonPoster", Label: "仅补缺季海报（seasonXX-poster.jpg）", Type: "bool", Val: boolDefault(cfg["fillSeasonPoster"], true)},
			{Key: "fillEpisodeThumb", Label: "仅补缺单集剧照（-thumb.jpg）", Type: "bool", Val: boolDefault(cfg["fillEpisodeThumb"], true)},
			{Key: "fillMissingFields", Label: "补齐已有 NFO 的占位标题与空简介", Type: "bool", Val: boolDefault(cfg["fillMissingFields"], true)},
			{Key: "episodeRefreshScope", Label: "剧集刷新范围（NoOverview,NoImage,NonChineseOverview,DefaultEpisodeName）", Val: strDefault(cfg["episodeRefreshScope"], "NoOverview,NoImage")},
			{Key: "episodeRefreshLookbackDays", Label: "剧集刷新回溯天数（0 不限）", Val: strDefault(cfg["episodeRefreshLookbackDays"], "365")},
			{Key: "cleanEpisodeName", Label: "清理分集标题残留季集号", Type: "bool", Val: boolDefault(cfg["cleanEpisodeName"], true)},
			{Key: "concurrency", Label: "并发补全线程数（1–8）", Val: strDefault(cfg["concurrency"], "4")},
		}
	case "ext_zh":
		return []PluginField{
			{Key: "lang", Label: "目标中文区域（zh-CN / zh-TW）", Val: strDefault(cfg["lang"], "zh-CN")},
			{Key: "translateTitle", Label: "汉化影片与单集标题（title）", Type: "bool", Val: boolDefault(cfg["translateTitle"], true)},
			{Key: "translatePlot", Label: "汉化剧情简介（plot）", Type: "bool", Val: boolDefault(cfg["translatePlot"], true)},
			{Key: "translateGenre", Label: "汉化英文类型标签（genre）", Type: "bool", Val: boolDefault(cfg["translateGenre"], true)},
			{Key: "translateTagline", Label: "汉化宣传标语（tagline）", Type: "bool", Val: boolDefault(cfg["translateTagline"], true)},
			{Key: "onlyNonChinese", Label: "仅处理外文条目（含日文假名检测）", Type: "bool", Val: boolDefault(cfg["onlyNonChinese"], true)},
			{Key: "fallbackBangumi", Label: "番剧缺中文时自动回退 Bangumi", Type: "bool", Val: boolDefault(cfg["fallbackBangumi"], true)},
			{Key: "convertToSimplified", Label: "繁体中文自动转简体", Type: "bool", Val: boolDefault(cfg["convertToSimplified"], true)},
			{Key: "blockNonFallbackOverview", Label: "屏蔽非备选语言简介", Type: "bool", Val: boolDefault(cfg["blockNonFallbackOverview"], false)},
			{Key: "doubanFallback", Label: "缺中文时用豆瓣补充", Type: "bool", Val: boolDefault(cfg["doubanFallback"], true)},
			{Key: "aiFallback", Label: "启用内置 AI 翻译兜底（复用「设置 → AI 设置」）", Type: "bool", Val: boolDefault(cfg["aiFallback"], false)},
		}
	case "ext_meta_tmdb":
		return []PluginField{
			{Key: "tmdbApiKey", Label: "TMDB API 密钥", Val: strDefault(cfg["tmdbApiKey"], "")},
			{Key: "tmdbApiBaseUrl", Label: "替代 TMDB API 地址（可选，如 https://api.tmdb.org）", Val: strDefault(cfg["tmdbApiBaseUrl"], "")},
			{Key: "tmdbImgBaseUrl", Label: "替代 TMDB 图片地址（可选，如 https://image.tmdb.org/t/p）", Val: strDefault(cfg["tmdbImgBaseUrl"], "")},
			{Key: "useProxy", Label: "复用全局网络代理", Type: "bool", Val: boolDefault(cfg["useProxy"], true)},
			{Key: "proxyUrl", Label: "独立代理地址（可选，留空跟随全局）", Val: strDefault(cfg["proxyUrl"], "")},
		}
	case "ext_meta_bangumi":
		return []PluginField{
			{Key: "bangumiToken", Label: "Bangumi 访问令牌（可选）", Val: strDefault(cfg["bangumiToken"], "")},
			{Key: "useProxy", Label: "复用全局网络代理", Type: "bool", Val: boolDefault(cfg["useProxy"], true)},
			{Key: "proxyUrl", Label: "独立代理地址（可选，留空跟随全局）", Val: strDefault(cfg["proxyUrl"], "")},
		}
	case "ext_meta_douban":
		return []PluginField{
			{Key: "fallbackOnMissingZh", Label: "缺中文时自动使用豆瓣补充", Type: "bool", Val: boolDefault(cfg["fallbackOnMissingZh"], true)},
			{Key: "useProxy", Label: "复用全局网络代理", Type: "bool", Val: boolDefault(cfg["useProxy"], false)},
			{Key: "proxyUrl", Label: "独立代理地址（可选，留空跟随全局）", Val: strDefault(cfg["proxyUrl"], "")},
		}
	case "ext_meta_fanart":
		return []PluginField{
			{Key: "fanartApiKey", Label: "Fanart.tv API 密钥", Val: strDefault(cfg["fanartApiKey"], "")},
			{Key: "useProxy", Label: "复用全局网络代理", Type: "bool", Val: boolDefault(cfg["useProxy"], true)},
			{Key: "proxyUrl", Label: "独立代理地址（可选，留空跟随全局）", Val: strDefault(cfg["proxyUrl"], "")},
		}
	case "ext_name":
		return []PluginField{
			{Key: "pattern", Label: "文件名模板（例如 {short}{(,cloud,)}.strm 或 {short}{-,cloud}.strm）", Val: strDefault(cfg["pattern"], "{short}{(,cloud,)}.strm")},
			{Key: "cloudLabel", Label: "自定义网盘标签（留空自动识别来源存储，如 123pan / 光鸭）", Val: strDefault(cfg["cloudLabel"], "")},
			{Key: "maxTitleLen", Label: "片名最大字数（0 不截断）", Val: strDefault(cfg["maxTitleLen"], "24")},
			{Key: "stripEnglishAlias", Label: "中文片名去除附带英文译名（纯英文自动保留）", Type: "bool", Val: boolDefault(cfg["stripEnglishAlias"], true)},
			{Key: "useAi", Label: "命名不规范时调用内置 AI 识别片名（复用「设置 → AI 设置」）", Type: "bool", Val: boolDefault(cfg["useAi"], false)},
		}
	case "ext_clean":
		return []PluginField{
			{Key: "replace", Label: "非法字符替换为", Val: strDefault(cfg["replace"], "_")},
			{Key: "trim", Label: "自动去除首尾空格", Type: "bool", Val: boolDefault(cfg["trim"], true)},
			{Key: "compatTruncate", Label: "兼容性截断（230 字节，保留海报与字幕后缀）", Type: "bool", Val: boolDefault(cfg["compatTruncate"], true)},
		}
	case "ext_thumb":
		return []PluginField{
			{Key: "preferCloudThumb", Label: "优先使用网盘预览图", Type: "bool", Val: boolDefault(cfg["preferCloudThumb"], true)},
			{Key: "ffmpegFallback", Label: "无预览图时调用 ffmpeg 抽帧", Type: "bool", Val: boolDefault(cfg["ffmpegFallback"], true)},
			{Key: "sec", Label: "截取时间点（秒）", Val: strDefault(cfg["sec"], "12")},
			{Key: "width", Label: "输出宽度（像素）", Val: strDefault(cfg["width"], "640")},
			{Key: "template", Label: "封面文件名模板", Val: strDefault(cfg["template"], "{name}.jpg")},
			{Key: "userAgent", Label: "自定义 User-Agent（防 CDN 拦截）", Val: strDefault(cfg["userAgent"], "")},
		}
	case "ext_skip":
		return []PluginField{
			{Key: "mode", Label: "模式（exclude 过滤 / include 筛选）", Val: strDefault(cfg["mode"], "exclude")},
			{Key: "words", Label: "关键词列表（逗号分隔）", Val: strDefault(cfg["words"], "预告片, 花絮, Sample, 广告, QQ群")},
			{Key: "useRegex", Label: "启用正则表达式匹配", Type: "bool", Val: boolDefault(cfg["useRegex"], false)},
		}
	case "ext_scan":
		return []PluginField{
			{Key: "mediaExts", Label: "媒体文件后缀（留空继承全局）", Val: strDefault(cfg["mediaExts"], "")},
			{Key: "copyExts", Label: "复制到本地的后缀（留空继承全局）", Val: strDefault(cfg["copyExts"], "")},
			{Key: "minSizeMB", Label: "最小体积（MB，0 不限）", Val: strDefault(cfg["minSizeMB"], "0")},
			{Key: "maxSizeMB", Label: "最大体积（MB，0 不限）", Val: strDefault(cfg["maxSizeMB"], "0")},
			{Key: "ignoreRegex", Label: "排除路径正则", Val: strDefault(cfg["ignoreRegex"], "(^|/)@eaDir($|/)")},
		}
	case "ext_rewrite":
		return []PluginField{
			{Key: "from", Label: "查找内容", Val: strDefault(cfg["from"], "")},
			{Key: "to", Label: "替换为", Val: strDefault(cfg["to"], "")},
			{Key: "regex", Label: "启用正则表达式", Type: "bool", Val: boolDefault(cfg["regex"], false)},
		}
	case "ext_iso":
		return []PluginField{
			{Key: "suffix", Label: "ISO 输出后缀", Val: strDefault(cfg["suffix"], ".iso.strm")},
			{Key: "stripSignQuery", Label: "避开签名参数干扰识别", Type: "bool", Val: boolDefault(cfg["stripSignQuery"], true)},
		}
	case "ext_delay":
		return []PluginField{
			{Key: "minMs", Label: "最小延时（毫秒）", Val: strDefault(cfg["minMs"], "180")},
			{Key: "maxMs", Label: "最大延时（毫秒）", Val: strDefault(cfg["maxMs"], "420")},
		}
	case "ext_fnos":
		return []PluginField{
			{Key: "debounce", Label: "合并等待（秒）", Val: strDefault(cfg["debounce"], "8")},
			{Key: "host", Label: "飞牛影视地址（留空使用媒体服务器配置）", Val: strDefault(cfg["host"], "")},
			{Key: "token", Label: "访问令牌（可选）", Val: strDefault(cfg["token"], "")},
		}
	case "ext_src_tg":
		return []PluginField{
			{Key: "mode", Label: "检索模式（public_web 公开直连 / bridge 外置桥接）", Val: strDefault(cfg["mode"], "public_web")},
			{Key: "baseUrl", Label: "公开频道预览地址", Val: strDefault(cfg["baseUrl"], "https://t.me/s")},
			{Key: "useProxy", Label: "复用全局网络代理", Type: "bool", Val: boolDefault(cfg["useProxy"], true)},
			{Key: "proxyUrl", Label: "独立代理地址（可选，留空跟随全局）", Val: strDefault(cfg["proxyUrl"], "")},
			{Key: "monitorEnabled", Label: "开启公开频道定时增量监控", Type: "bool", Val: boolDefault(cfg["monitorEnabled"], true)},
			{Key: "monitorIntervalMin", Label: "自动检查间隔（分钟）", Val: strDefault(cfg["monitorIntervalMin"], "15")},
			{Key: "requestTimeoutSec", Label: "单频道请求超时（秒）", Val: strDefault(cfg["requestTimeoutSec"], "10")},
			{Key: "maxPages", Label: "单次翻页深度（1–3）", Val: strDefault(cfg["maxPages"], "1")},
			{Key: "tgBridgeUrl", Label: "外置桥接地址（bridge 模式）", Val: strDefault(cfg["tgBridgeUrl"], "")},
			{Key: "tgBridgeToken", Label: "外置桥接密钥（bridge 模式）", Val: strDefault(cfg["tgBridgeToken"], "")},
			{Key: "tgIngestSecret", Label: "外部推送密钥（可选）", Val: strDefault(cfg["tgIngestSecret"], "")},
		}
	case "ext_src_gying":
		return []PluginField{
			{Key: "baseUrl", Label: "观影站点地址", Val: strDefault(cfg["baseUrl"], "https://www.hgeme.com")},
			{Key: "username", Label: "账号用户名", Val: strDefault(cfg["username"], "")},
			{Key: "password", Label: "账号密码", Val: strDefault(cfg["password"], "")},
			{Key: "cookie", Label: "登录 Cookie（可选，填账密后自动获取）", Val: strDefault(cfg["cookie"], "")},
			{Key: "useProxy", Label: "复用全局网络代理", Type: "bool", Val: boolDefault(cfg["useProxy"], true)},
			{Key: "proxyUrl", Label: "独立代理地址（可选，留空跟随全局）", Val: strDefault(cfg["proxyUrl"], "")},
			{Key: "minIntervalSec", Label: "最小请求间隔（秒）", Val: strDefault(cfg["minIntervalSec"], "3")},
			{Key: "maxResults", Label: "单次最多解析条目数", Val: strDefault(cfg["maxResults"], "6")},
		}
	case "ext_src_zy4k":
		return []PluginField{
			{Key: "baseUrl", Label: "站点地址", Val: strDefault(cfg["baseUrl"], "https://www.zy4k.com")},
			{Key: "username", Label: "账号用户名", Val: strDefault(cfg["username"], "")},
			{Key: "password", Label: "账号密码", Val: strDefault(cfg["password"], "")},
			{Key: "cookie", Label: "登录 Cookie（可选，填账密或浏览器复制）", Val: strDefault(cfg["cookie"], "")},
			{Key: "checkinTime", Label: "每日签到时间 (HH:MM)", Val: strDefault(cfg["checkinTime"], "08:30")},
			{Key: "maxUnlockPoints", Label: "自动解锁积分上限", Val: strDefault(cfg["maxUnlockPoints"], "5")},
			{Key: "autoCheckin", Label: "开启每日自动签到", Type: "bool", Val: boolDefault(cfg["autoCheckin"], true)},
			{Key: "autoUnlock", Label: "搜索时自动积分解锁需付费资源", Type: "bool", Val: boolDefault(cfg["autoUnlock"], false)},
			{Key: "useProxy", Label: "复用全局网络代理", Type: "bool", Val: boolDefault(cfg["useProxy"], false)},
			{Key: "proxyUrl", Label: "独立代理地址（可选，留空跟随全局）", Val: strDefault(cfg["proxyUrl"], "")},
			{Key: "minIntervalSec", Label: "最小请求间隔（秒）", Val: strDefault(cfg["minIntervalSec"], "3")},
			{Key: "maxResults", Label: "单次最多解析条目数", Val: strDefault(cfg["maxResults"], "6")},
		}
	case "ext_src_btbtlb":
		return buildSitePluginFields(cfg, "https://www.btbtlb.com", false, "3", "6")
	case "ext_src_seedhub":
		return []PluginField{
			{Key: "baseUrl", Label: "SeedHub 站点地址", Val: strDefault(cfg["baseUrl"], "https://sidhub.cc")},
			{Key: "cfSolverUrl", Label: "无头浏览器过盾地址（Byparr / FlareSolverr）", Val: strDefault(cfg["cfSolverUrl"], "")},
			{Key: "autoSolveCf", Label: "遇 Cloudflare 验证时自动过盾并复用 Cookie", Type: "bool", Val: boolDefault(cfg["autoSolveCf"], true)},
			{Key: "cookie", Label: "访问 Cookie（自动过盾后写入，也可手动粘贴）", Val: strDefault(cfg["cookie"], "")},
			{Key: "userAgent", Label: "自定义 User-Agent（自动过盾后同步，建议与浏览器一致）", Val: strDefault(cfg["userAgent"], "")},
			{Key: "useProxy", Label: "复用全局网络代理", Type: "bool", Val: boolDefault(cfg["useProxy"], true)},
			{Key: "proxyUrl", Label: "独立代理地址（可选，留空跟随全局）", Val: strDefault(cfg["proxyUrl"], "")},
			{Key: "minIntervalSec", Label: "最小请求间隔（秒）", Val: strDefault(cfg["minIntervalSec"], "3")},
			{Key: "maxResults", Label: "单次最多解析条目数", Val: strDefault(cfg["maxResults"], "6")},
		}
	case "ext_src_aipan":
		return []PluginField{
			{Key: "baseUrl", Label: "爱盘站点地址", Val: strDefault(cfg["baseUrl"], "https://www.aipan.me")},
			{Key: "cfSolverUrl", Label: "无头浏览器过盾地址（Byparr / FlareSolverr）", Val: strDefault(cfg["cfSolverUrl"], "")},
			{Key: "autoSolveCf", Label: "遇 Cloudflare 验证时自动过盾并复用 Cookie", Type: "bool", Val: boolDefault(cfg["autoSolveCf"], true)},
			{Key: "cookie", Label: "访问 Cookie（自动过盾后写入，也可手动粘贴）", Val: strDefault(cfg["cookie"], "")},
			{Key: "userAgent", Label: "自定义 User-Agent（自动过盾后同步，建议与浏览器一致）", Val: strDefault(cfg["userAgent"], "")},
			{Key: "useProxy", Label: "复用全局网络代理", Type: "bool", Val: boolDefault(cfg["useProxy"], true)},
			{Key: "proxyUrl", Label: "独立代理地址（可选，留空跟随全局）", Val: strDefault(cfg["proxyUrl"], "")},
			{Key: "minIntervalSec", Label: "最小请求间隔（秒）", Val: strDefault(cfg["minIntervalSec"], "2")},
			{Key: "maxResults", Label: "单次最多解析条目数", Val: strDefault(cfg["maxResults"], "4")},
		}
	case "ext_src_nyaa":
		return buildSitePluginFields(cfg, "https://nyaa.si", true, "3", "12")
	default:
		out := make([]PluginField, 0, len(cfg))
		for k, v := range cfg {
			out = append(out, PluginField{Key: k, Label: k, Val: v})
		}
		return out
	}
}

func buildSitePluginFields(cfg map[string]any, defURL string, defProxy bool, defInterval, defMax string) []PluginField {
	return []PluginField{
		{Key: "baseUrl", Label: "站点地址", Val: strDefault(cfg["baseUrl"], defURL)},
		{Key: "useProxy", Label: "复用全局网络代理", Type: "bool", Val: boolDefault(cfg["useProxy"], defProxy)},
		{Key: "proxyUrl", Label: "独立代理地址（可选，留空跟随全局）", Val: strDefault(cfg["proxyUrl"], "")},
		{Key: "minIntervalSec", Label: "最小请求间隔（秒）", Val: strDefault(cfg["minIntervalSec"], defInterval)},
		{Key: "maxResults", Label: "单次最多返回条目数", Val: strDefault(cfg["maxResults"], defMax)},
	}
}

func strDefault(v any, def string) string {
	switch tv := v.(type) {
	case string:
		return tv
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case float64:
		if tv == float64(int64(tv)) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	default:
		return def
	}
}
func boolDefault(v any, def bool) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return def
}

// SameURLOrigin compares scheme + host case-insensitively (empty or unparseable falls back to trimmed literal compare).
func SameURLOrigin(a, b string) bool {
	return sameURLOrigin(a, b)
}

func sameURLOrigin(a, b string) bool {
	ua, errA := url.Parse(strings.TrimSpace(a))
	ub, errB := url.Parse(strings.TrimSpace(b))
	if errA != nil || errB != nil || ua.Host == "" || ub.Host == "" {
		return strings.EqualFold(strings.TrimRight(strings.TrimSpace(a), "/"), strings.TrimRight(strings.TrimSpace(b), "/"))
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

func (d *DB) SavePlugin(id string, enabled bool, cfg map[string]any) error {
	if cfg == nil {
		cfg = map[string]any{}
	}
	// For ext_scrape & ext_zh, SystemSettings is the single source of truth for secrets & endpoints.
	// Never keep stale plaintext secret copies in plugins.config_json to prevent rollback overwrites.
	var newTmdbKey, newBangumiTok, newFanartKey, newLang, newProxy string
	var newTmdbAPIBase, newTmdbImgBase string
	var newAIBase, newAIKey, newAIModel string
	var newAIFallback bool
	var newTgBridgeURL, newTgBridgeTok, newTgIngestSec string
	hasTgBridgeURL := false
	hasProxyField := false
	hasTmdbAPIBase, hasTmdbImgBase := false, false
	hasAIBase, hasAIModel, hasAIKey, hasAIFallback := false, false, false, false
	if id == "ext_scrape" {
		clean := make(map[string]any, len(cfg))
		for k, v := range cfg {
			lk := strings.ToLower(strings.TrimSpace(k))
			switch lk {
			case "tmdbapikey", "tmdb_api_key":
				newTmdbKey = strings.TrimSpace(strDefault(v, ""))
			case "tmdbapibaseurl", "tmdb_api_base_url":
				if s, isStr := v.(string); isStr {
					hasTmdbAPIBase = true
					newTmdbAPIBase = strings.TrimSpace(s)
				}
			case "tmdbimgbaseurl", "tmdb_img_base_url":
				if s, isStr := v.(string); isStr {
					hasTmdbImgBase = true
					newTmdbImgBase = strings.TrimSpace(s)
				}
			case "bangumitoken", "bangumi_token":
				newBangumiTok = strings.TrimSpace(strDefault(v, ""))
			case "fanartapikey", "fanart_api_key":
				newFanartKey = strings.TrimSpace(strDefault(v, ""))
			case "lang":
				newLang = strings.TrimSpace(strDefault(v, ""))
				clean[k] = v
			case "proxyurl", "proxy_url":
				if s, isStr := v.(string); isStr {
					hasProxyField = true
					newProxy = strings.TrimSpace(s)
				}
			default:
				clean[k] = v
			}
		}
		cfg = clean
	} else if id == "ext_zh" {
		clean := make(map[string]any, len(cfg))
		for k, v := range cfg {
			lk := strings.ToLower(strings.TrimSpace(k))
			switch lk {
			case "aiapikey", "ai_api_key", "metaaiapikey", "meta_ai_api_key":
				if s, isStr := v.(string); isStr {
					hasAIKey = true
					newAIKey = strings.TrimSpace(s)
				}
			case "aibaseurl", "ai_base_url", "metaaibaseurl", "meta_ai_base_url":
				if s, isStr := v.(string); isStr {
					hasAIBase = true
					newAIBase = strings.TrimSpace(s)
				}
			case "aimodel", "ai_model", "metaaimodel", "meta_ai_model":
				if s, isStr := v.(string); isStr {
					hasAIModel = true
					newAIModel = strings.TrimSpace(s)
				}
				clean[k] = v
			case "aifallback", "ai_fallback":
				if b, isBool := v.(bool); isBool {
					hasAIFallback = true
					newAIFallback = b
				}
				clean[k] = v
			default:
				clean[k] = v
			}
		}
		cfg = clean
	} else if id == "ext_meta_tmdb" || id == "ext_meta_bangumi" || id == "ext_meta_douban" || id == "ext_meta_fanart" {
		clean := make(map[string]any, len(cfg))
		for k, v := range cfg {
			lk := strings.ToLower(strings.TrimSpace(k))
			switch lk {
			case "tmdbapikey", "tmdb_api_key":
				if id == "ext_meta_tmdb" {
					newTmdbKey = strings.TrimSpace(strDefault(v, ""))
					continue
				}
			case "tmdbapibaseurl", "tmdb_api_base_url":
				if id == "ext_meta_tmdb" {
					if s, isStr := v.(string); isStr {
						hasTmdbAPIBase = true
						newTmdbAPIBase = strings.TrimSpace(s)
					}
					continue
				}
			case "tmdbimgbaseurl", "tmdb_img_base_url":
				if id == "ext_meta_tmdb" {
					if s, isStr := v.(string); isStr {
						hasTmdbImgBase = true
						newTmdbImgBase = strings.TrimSpace(s)
					}
					continue
				}
			case "bangumitoken", "bangumi_token":
				if id == "ext_meta_bangumi" {
					newBangumiTok = strings.TrimSpace(strDefault(v, ""))
					continue
				}
			case "fanartapikey", "fanart_api_key":
				if id == "ext_meta_fanart" {
					newFanartKey = strings.TrimSpace(strDefault(v, ""))
					continue
				}
			case "proxyurl", "proxy_url":
				if s, isStr := v.(string); isStr {
					hasProxyField = true
					newProxy = strings.TrimSpace(s)
					if newProxy != "" && !isRedactedPlaceholder(newProxy) && !containsRedactedURLMarker(newProxy) {
						cleanProxy, verr := ValidateProxyURL(newProxy)
						if verr != nil {
							return verr
						}
						clean["proxyUrl"] = cleanProxy
					} else if containsRedactedURLMarker(newProxy) {
						// Preserve marker so MergeExtraSecrets restores the stored URL via shouldPreserveURL
						// (and wipes any dangling marker when no previous URL existed).
						clean["proxyUrl"] = newProxy
					} else if newProxy == "" {
						clean["proxyUrl"] = ""
					}
					continue
				}
			}
			clean[k] = v
		}
		cfg = clean
	} else if id == "ext_src_tg" {
		clean := make(map[string]any, len(cfg))
		for k, v := range cfg {
			lk := strings.ToLower(strings.TrimSpace(k))
			switch lk {
			case "tgbridgetoken", "tg_bridge_token":
				newTgBridgeTok = strings.TrimSpace(strDefault(v, ""))
			case "tgingestsecret", "tg_ingest_secret":
				newTgIngestSec = strings.TrimSpace(strDefault(v, ""))
			case "tgbridgeurl", "tg_bridge_url":
				if s, isStr := v.(string); isStr {
					hasTgBridgeURL = true
					newTgBridgeURL = strings.TrimSpace(s)
				}
			default:
				clean[k] = v
			}
		}
		cfg = clean
	}
	return d.withTx(func(txd *DB) error {
		var prevRaw string
		var prev map[string]any
		if err := txd.conn().QueryRow(`SELECT config_json FROM plugins WHERE id=?`, id).Scan(&prevRaw); err == nil && prevRaw != "" {
			_ = json.Unmarshal([]byte(prevRaw), &prev)
		}
		clearCookie := false
		if v, ok := cfg["clearCookie"]; ok {
			if b, isBool := v.(bool); isBool && b {
				clearCookie = true
			}
			delete(cfg, "clearCookie")
		}
		if rawCk, ok := cfg["cookie"].(string); ok && strings.TrimSpace(rawCk) == "__CLEAR__" {
			clearCookie = true
			cfg["cookie"] = ""
		}
		incomingNonEmptyCookie := false
		if rawCk, ok := cfg["cookie"].(string); ok && strings.TrimSpace(rawCk) != "" && !isRedactedPlaceholder(rawCk) {
			incomingNonEmptyCookie = true
		}
		pluginOriginChanged := false
		if prev != nil {
			for _, ek := range []string{"baseUrl", "host", "aiBaseUrl"} {
				if newBase, ok := cfg[ek].(string); ok && strings.TrimSpace(newBase) != "" {
					oldBase := strDefault(prev[ek], "")
					if oldBase != "" && !sameURLOrigin(oldBase, newBase) {
						pluginOriginChanged = true
						break
					}
				}
			}
		}
		if strings.HasPrefix(id, "ext_src_") && pluginOriginChanged && !incomingNonEmptyCookie {
			clearCookie = true
		}
		if prev != nil {
			if pluginOriginChanged {
				// Do not inherit old sensitive credentials when plugin endpoint origin changes,
				// but preserve unchanged URL fields (e.g. proxyUrl / cfSolverUrl) sent back redacted.
				prevClean := make(map[string]any, len(prev))
				for pk, pv := range prev {
					if isSensitiveKey(pk) {
						continue
					}
					prevClean[pk] = pv
				}
				cfgClean := make(map[string]any, len(cfg))
				for ck, cv := range cfg {
					if isSensitiveKey(ck) {
						if sv, ok := cv.(string); ok && isRedactedPlaceholder(sv) {
							continue
						}
					}
					cfgClean[ck] = cv
				}
				cfg = MergeExtraSecrets(prevClean, cfgClean)
			} else {
				cfg = MergeExtraSecrets(prev, cfg)
			}
		} else {
			cfg = MergeExtraSecrets(nil, cfg)
		}
		if clearCookie {
			cfg["cookie"] = ""
		}
		// Preserve runtime check-in status fields unless endpoint origin changed.
		if prev != nil && !pluginOriginChanged {
			for pk, pv := range prev {
				if strings.HasPrefix(pk, "lastCheckin") {
					if _, exists := cfg[pk]; !exists {
						cfg[pk] = pv
					}
				}
			}
		}
		raw, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		res, err := txd.conn().Exec(`UPDATE plugins SET enabled=?, config_json=?, updated_at=? WHERE id=?`, boolInt(enabled), string(raw), nowISO(), id)
		if err != nil {
			return err
		}
		if aff, aerr := res.RowsAffected(); aerr == nil && aff == 0 {
			return fmt.Errorf("内置插件不存在：%s", id)
		}
		if id == "ext_scrape" {
			sys, serr := txd.GetSystemSettings()
			if serr != nil {
				return serr
			}
			dirty := false
			if newTmdbKey != "" && !isRedactedPlaceholder(newTmdbKey) {
				sys.TmdbAPIKey = newTmdbKey
				dirty = true
			}
			if newBangumiTok != "" && !isRedactedPlaceholder(newBangumiTok) {
				sys.BangumiToken = newBangumiTok
				dirty = true
			}
			if newFanartKey != "" && !isRedactedPlaceholder(newFanartKey) {
				sys.FanartAPIKey = newFanartKey
				dirty = true
			}
			if newLang != "" {
				sys.TmdbLang = newLang
				dirty = true
			}
			if hasProxyField && !shouldPreserveURL(sys.ProxyURL, newProxy) && !containsRedactedURLMarker(newProxy) {
				cleanProxy, verr := ValidateProxyURL(newProxy)
				if verr != nil {
					return verr
				}
				sys.ProxyURL = cleanProxy
				dirty = true
			}
			if hasTmdbAPIBase && !shouldPreserveURL(sys.TmdbAPIBaseURL, newTmdbAPIBase) && !containsRedactedURLMarker(newTmdbAPIBase) {
				if newTmdbAPIBase != "" {
					cleanBase, verr := validateTMDBEndpointURL(newTmdbAPIBase)
					if verr != nil {
						return fmt.Errorf("替代 TMDB API 地址无效：%w", verr)
					}
					sys.TmdbAPIBaseURL = cleanBase
				} else {
					sys.TmdbAPIBaseURL = ""
				}
				dirty = true
			}
			if hasTmdbImgBase && !shouldPreserveURL(sys.TmdbImgBaseURL, newTmdbImgBase) && !containsRedactedURLMarker(newTmdbImgBase) {
				if newTmdbImgBase != "" {
					cleanImg, verr := validateTMDBEndpointURL(newTmdbImgBase)
					if verr != nil {
						return fmt.Errorf("替代 TMDB 图片地址无效：%w", verr)
					}
					sys.TmdbImgBaseURL = cleanImg
				} else {
					sys.TmdbImgBaseURL = ""
				}
				dirty = true
			}
			if dirty {
				if serr := txd.SaveSystemSettings(sys); serr != nil {
					return serr
				}
			}
		} else if id == "ext_meta_tmdb" || id == "ext_meta_bangumi" || id == "ext_meta_fanart" {
			sys, serr := txd.GetSystemSettings()
			if serr != nil {
				return serr
			}
			dirty := false
			if id == "ext_meta_tmdb" {
				if newTmdbKey != "" && !isRedactedPlaceholder(newTmdbKey) {
					sys.TmdbAPIKey = newTmdbKey
					dirty = true
				}
				if hasTmdbAPIBase && !shouldPreserveURL(sys.TmdbAPIBaseURL, newTmdbAPIBase) && !containsRedactedURLMarker(newTmdbAPIBase) {
					if newTmdbAPIBase != "" {
						cleanBase, verr := validateTMDBEndpointURL(newTmdbAPIBase)
						if verr != nil {
							return fmt.Errorf("替代 TMDB API 地址无效：%w", verr)
						}
						sys.TmdbAPIBaseURL = cleanBase
					} else {
						sys.TmdbAPIBaseURL = ""
					}
					dirty = true
				}
				if hasTmdbImgBase && !shouldPreserveURL(sys.TmdbImgBaseURL, newTmdbImgBase) && !containsRedactedURLMarker(newTmdbImgBase) {
					if newTmdbImgBase != "" {
						cleanImg, verr := validateTMDBEndpointURL(newTmdbImgBase)
						if verr != nil {
							return fmt.Errorf("替代 TMDB 图片地址无效：%w", verr)
						}
						sys.TmdbImgBaseURL = cleanImg
					} else {
						sys.TmdbImgBaseURL = ""
					}
					dirty = true
				}
			} else if id == "ext_meta_bangumi" {
				if newBangumiTok != "" && !isRedactedPlaceholder(newBangumiTok) {
					sys.BangumiToken = newBangumiTok
					dirty = true
				}
			} else if id == "ext_meta_fanart" {
				if newFanartKey != "" && !isRedactedPlaceholder(newFanartKey) {
					sys.FanartAPIKey = newFanartKey
					dirty = true
				}
			}
			if dirty {
				if serr := txd.SaveSystemSettings(sys); serr != nil {
					return serr
				}
			}
		} else if id == "ext_zh" {
			sys, serr := txd.GetSystemSettings()
			if serr != nil {
				return serr
			}
			dirty := false
			if hasAIKey && !isRedactedPlaceholder(newAIKey) {
				sys.MetaAIAPIKey = newAIKey
				dirty = true
			}
			if hasAIBase && !shouldPreserveURL(sys.MetaAIBaseURL, newAIBase) && !containsRedactedURLMarker(newAIBase) {
				if sys.MetaAIBaseURL != "" && !sameURLOrigin(sys.MetaAIBaseURL, newAIBase) && (!hasAIKey || newAIKey == "" || isRedactedPlaceholder(newAIKey)) {
					sys.MetaAIAPIKey = ""
				}
				sys.MetaAIBaseURL = newAIBase
				dirty = true
			}
			if hasAIModel {
				sys.MetaAIModel = newAIModel
				dirty = true
			}
			if hasAIFallback {
				sys.MetaAITranslateEnabled = newAIFallback
				dirty = true
			}
			if dirty {
				if serr := txd.SaveSystemSettings(sys); serr != nil {
					return serr
				}
			}
		} else if id == "ext_src_tg" {
			sys, serr := txd.GetSystemSettings()
			if serr != nil {
				return serr
			}
			dirty := false
			if hasTgBridgeURL && !shouldPreserveURL(sys.TgBridgeURL, newTgBridgeURL) && !containsRedactedURLMarker(newTgBridgeURL) {
				if sys.TgBridgeURL != "" && !sameURLOrigin(sys.TgBridgeURL, newTgBridgeURL) && (newTgBridgeTok == "" || isRedactedPlaceholder(newTgBridgeTok)) {
					sys.TgBridgeToken = ""
				}
				sys.TgBridgeURL = newTgBridgeURL
				dirty = true
			}
			if newTgBridgeTok != "" && !isRedactedPlaceholder(newTgBridgeTok) {
				sys.TgBridgeToken = newTgBridgeTok
				dirty = true
			}
			if newTgIngestSec != "" && !isRedactedPlaceholder(newTgIngestSec) {
				sys.TgIngestSecret = newTgIngestSec
				dirty = true
			}
			if dirty {
				if serr := txd.SaveSystemSettings(sys); serr != nil {
					return serr
				}
			}
		}
		return nil
	})
}

// PatchPluginConfigKeys atomically updates specific keys in a plugin's config_json without
// clobbering concurrent admin changes to other fields or enabled state.
func (d *DB) PatchPluginConfigKeys(id string, patch map[string]any) error {
	if len(patch) == 0 {
		return nil
	}
	return d.withTx(func(txd *DB) error {
		var prevRaw string
		if err := txd.conn().QueryRow(`SELECT config_json FROM plugins WHERE id=?`, id).Scan(&prevRaw); err != nil {
			return err
		}
		cfg := map[string]any{}
		if strings.TrimSpace(prevRaw) != "" {
			if err := json.Unmarshal([]byte(prevRaw), &cfg); err != nil {
				return fmt.Errorf("插件 %s 配置 JSON 已损坏，拒绝覆盖：%w", id, err)
			}
		}
		for k, v := range patch {
			cfg[k] = v
		}
		raw, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		_, err = txd.conn().Exec(`UPDATE plugins SET config_json=?, updated_at=? WHERE id=?`, string(raw), nowISO(), id)
		return err
	})
}

// SyncExtZhAIFallback updates only the aiFallback field inside ext_zh plugin config_json.
func (d *DB) SyncExtZhAIFallback(enabled bool) error {
	return d.withTx(func(txd *DB) error {
		var raw string
		if err := txd.conn().QueryRow(`SELECT config_json FROM plugins WHERE id='ext_zh'`).Scan(&raw); err != nil {
			if err == sql.ErrNoRows {
				return nil
			}
			return err
		}
		cfg := map[string]any{}
		if strings.TrimSpace(raw) != "" {
			if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
				return fmt.Errorf("ext_zh 配置 JSON 已损坏，拒绝覆盖：%w", err)
			}
		}
		cfg["aiFallback"] = enabled
		out, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		_, err = txd.conn().Exec(`UPDATE plugins SET config_json=?, updated_at=? WHERE id='ext_zh'`, string(out), nowISO())
		return err
	})
}

/* ---------------- MediaAssetGraph + FTS5 ---------------- */

func (d *DB) ReplaceMediaAssets(assets []MediaAsset) error {
	return d.ReplaceMediaAssetsUnderPrefix("", assets)
}

func splitVirtualScope(p string) (sid, rel string, isVirtual bool) {
	trimmed := strings.TrimSpace(p)
	idx := strings.IndexByte(trimmed, ':')
	// Windows drive letters have idx == 1 (e.g. "C:\..."). Cloud virtual prefixes use "<storageID>:/...".
	if idx <= 1 {
		return "", "", false
	}
	prefix := trimmed[:idx]
	if strings.ContainsAny(prefix, `/\`) {
		return "", "", false
	}
	rest := trimmed[idx+1:]
	if rest != "" && !strings.HasPrefix(rest, "/") && !strings.HasPrefix(rest, `\`) {
		return "", "", false
	}
	rest = strings.ReplaceAll(rest, `\`, `/`)
	cleanRel := path.Clean("/" + strings.TrimPrefix(rest, "/"))
	return strings.ToLower(strings.TrimSpace(prefix)), cleanRel, true
}

func normPathForOS(p string) string {
	s := strings.TrimRight(strings.ReplaceAll(filepath.Clean(strings.TrimSpace(p)), `\`, `/`), "/")
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		s = strings.ToLower(s)
	}
	return s
}

func (d *DB) ReplaceMediaAssetsUnderPrefix(scopePrefix string, assets []MediaAsset) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var delIDs []string
	rawScope := strings.TrimSpace(scopePrefix)
	scopeSID, scopeRel, isVirtScope := splitVirtualScope(rawScope)
	cleanScope := normPathForOS(rawScope)
	isLocalRoot := !isVirtScope && (rawScope == "/" || rawScope == `\`)
	if rawScope == "" {
		if _, err := tx.Exec(`DELETE FROM media_assets`); err != nil {
			return err
		}
		delIDs = []string{"__all__"}
	} else {
		rows, qerr := tx.Query(`SELECT id, local_path FROM media_assets`)
		if qerr != nil {
			return qerr
		}
		for rows.Next() {
			var id, lp string
			if serr := rows.Scan(&id, &lp); serr != nil {
				_ = rows.Close()
				return serr
			}
			if isVirtScope {
				recSID, recRel, recVirt := splitVirtualScope(lp)
				if !recVirt || recSID != scopeSID {
					continue
				}
				if scopeRel == "/" || recRel == scopeRel || strings.HasPrefix(recRel, scopeRel+"/") {
					delIDs = append(delIDs, id)
				}
				continue
			}
			if _, _, recVirt := splitVirtualScope(lp); recVirt {
				continue
			}
			if isLocalRoot {
				delIDs = append(delIDs, id)
				continue
			}
			norm := normPathForOS(lp)
			if norm == cleanScope || strings.HasPrefix(norm, cleanScope+"/") {
				delIDs = append(delIDs, id)
			}
		}
		if rerr := rows.Err(); rerr != nil {
			_ = rows.Close()
			return rerr
		}
		_ = rows.Close()
		const batchSize = 200
		for i := 0; i < len(delIDs); i += batchSize {
			end := i + batchSize
			if end > len(delIDs) {
				end = len(delIDs)
			}
			chunk := delIDs[i:end]
			placeholders := strings.TrimRight(strings.Repeat("?,", len(chunk)), ",")
			args := make([]any, len(chunk))
			for j, id := range chunk {
				args[j] = id
			}
			if _, derr := tx.Exec(`DELETE FROM media_assets WHERE id IN (`+placeholders+`)`, args...); derr != nil {
				return derr
			}
		}
	}
	if len(assets) > 0 {
		stmt, err := tx.Prepare(
			`INSERT INTO media_assets(id,media_type,title,original_title,year,season_num,episode_num,quality,local_path,strm_target,state,detail,updated_at)
			 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		)
		if err != nil {
			return err
		}
		defer stmt.Close()
		now := nowISO()
		for _, a := range assets {
			if a.ID == "" {
				a.ID = "ma_" + randomHex(5)
			}
			if _, err := stmt.Exec(
				a.ID, a.MediaType, a.Title, a.OriginalTitle, a.Year, a.SeasonNum, a.EpisodeNum, a.Quality, a.LocalPath, a.StrmTarget, a.State, a.Detail, now,
			); err != nil {
				return err
			}
		}
	}
	if len(delIDs) > 0 || len(assets) > 0 {
		if _, err := tx.Exec(`INSERT INTO media_assets_fts(media_assets_fts) VALUES('rebuild')`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetMediaAssetStats returns full aggregate counts across all media_assets rows (unbounded by LIMIT 200).
func (d *DB) GetMediaAssetStats() (map[string]int, error) {
	stats := map[string]int{"total": 0, "ok": 0, "duplicate": 0, "deadLink": 0, "unmatched": 0, "missing": 0}
	rows, err := d.sql.Query(`SELECT state, COUNT(*) FROM media_assets GROUP BY state`)
	if err != nil {
		return stats, err
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var cnt int
		if err := rows.Scan(&st, &cnt); err != nil {
			return stats, err
		}
		stats["total"] += cnt
		switch st {
		case "OK":
			stats["ok"] += cnt
		case "DUPLICATE":
			stats["duplicate"] += cnt
		case "DEAD_LINK":
			stats["deadLink"] += cnt
		case "UNMATCHED":
			stats["unmatched"] += cnt
		case "MISSING":
			stats["missing"] += cnt
		}
	}
	return stats, rows.Err()
}

func hasNonASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return true
		}
	}
	return false
}

func escapeSQLiteLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func (d *DB) ListMediaAssets(stateFilter, query string) ([]MediaAsset, error) {
	var rows *sql.Rows
	var err error
	q := strings.TrimSpace(query)
	if q != "" {
		runLike := func() (*sql.Rows, error) {
			pat := "%" + escapeSQLiteLike(q) + "%"
			if stateFilter != "" && stateFilter != "ALL" {
				return d.sql.Query(
					`SELECT id,media_type,title,original_title,year,season_num,episode_num,quality,local_path,strm_target,state,detail,updated_at
					 FROM media_assets
					 WHERE state=? AND (title LIKE ? ESCAPE '\' OR original_title LIKE ? ESCAPE '\' OR local_path LIKE ? ESCAPE '\')
					 ORDER BY title ASC LIMIT 200`,
					stateFilter, pat, pat, pat,
				)
			}
			return d.sql.Query(
				`SELECT id,media_type,title,original_title,year,season_num,episode_num,quality,local_path,strm_target,state,detail,updated_at
				 FROM media_assets
				 WHERE title LIKE ? ESCAPE '\' OR original_title LIKE ? ESCAPE '\' OR local_path LIKE ? ESCAPE '\'
				 ORDER BY CASE state
				   WHEN 'DEAD_LINK' THEN 1
				   WHEN 'MISSING' THEN 2
				   WHEN 'DUPLICATE' THEN 3
				   WHEN 'UNMATCHED' THEN 4
				   ELSE 5
				 END, title ASC LIMIT 200`,
				pat, pat, pat,
			)
		}
		if hasNonASCII(q) {
			rows, err = runLike()
		} else {
			safeQ := `"` + strings.ReplaceAll(q, `"`, `""`) + `"*`
			if stateFilter != "" && stateFilter != "ALL" {
				rows, err = d.sql.Query(
					`SELECT m.id,m.media_type,m.title,m.original_title,m.year,m.season_num,m.episode_num,m.quality,m.local_path,m.strm_target,m.state,m.detail,m.updated_at
					 FROM media_assets m JOIN media_assets_fts f ON m.rowid = f.rowid
					 WHERE media_assets_fts MATCH ? AND m.state=? ORDER BY m.title ASC LIMIT 200`,
					safeQ, stateFilter,
				)
			} else {
				rows, err = d.sql.Query(
					`SELECT m.id,m.media_type,m.title,m.original_title,m.year,m.season_num,m.episode_num,m.quality,m.local_path,m.strm_target,m.state,m.detail,m.updated_at
					 FROM media_assets m JOIN media_assets_fts f ON m.rowid = f.rowid
					 WHERE media_assets_fts MATCH ? ORDER BY CASE m.state
					   WHEN 'DEAD_LINK' THEN 1
					   WHEN 'MISSING' THEN 2
					   WHEN 'DUPLICATE' THEN 3
					   WHEN 'UNMATCHED' THEN 4
					   ELSE 5
					 END, m.title ASC LIMIT 200`,
					safeQ,
				)
			}
			if err != nil {
				rows, err = runLike()
			}
		}
	} else if stateFilter != "" && stateFilter != "ALL" {
		rows, err = d.sql.Query(
			`SELECT id,media_type,title,original_title,year,season_num,episode_num,quality,local_path,strm_target,state,detail,updated_at
			 FROM media_assets WHERE state=? ORDER BY title ASC LIMIT 200`,
			stateFilter,
		)
	} else {
		rows, err = d.sql.Query(
			`SELECT id,media_type,title,original_title,year,season_num,episode_num,quality,local_path,strm_target,state,detail,updated_at
			 FROM media_assets ORDER BY CASE state
			   WHEN 'DEAD_LINK' THEN 1
			   WHEN 'MISSING' THEN 2
			   WHEN 'DUPLICATE' THEN 3
			   WHEN 'UNMATCHED' THEN 4
			   ELSE 5
			 END, title ASC LIMIT 200`,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MediaAsset, 0)
	for rows.Next() {
		var a MediaAsset
		if err := rows.Scan(&a.ID, &a.MediaType, &a.Title, &a.OriginalTitle, &a.Year, &a.SeasonNum, &a.EpisodeNum, &a.Quality, &a.LocalPath, &a.StrmTarget, &a.State, &a.Detail, &a.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListMediaAssetsByStorage filters media_assets in SQL by storageId/state/query, distinguishing
// real virtual storage prefixes ("<knownStorageID>:/...") from local paths containing colons (e.g. "Re:Zero").
func (d *DB) ListMediaAssetsByStorage(storageID, stateFilter, query string, limit int) (items []MediaAsset, counts map[string]int, truncated bool, err error) {
	if limit <= 0 {
		limit = 200
	}
	sid := strings.ToLower(strings.TrimSpace(storageID))
	st := strings.TrimSpace(stateFilter)
	q := strings.TrimSpace(query)

	var whereParts []string
	var args []any

	if sid != "" && !strings.EqualFold(sid, "all") {
		if sid == "local" {
			// Match all non-virtual paths (exclude both registered non-local storages and any historical deleted "<id>:/..." prefixes).
			exclSet := make(map[string]bool)
			rows, serr := d.sql.Query(`SELECT id FROM storages WHERE LOWER(driver_type) <> 'local'`)
			if serr != nil {
				return nil, nil, false, serr
			}
			for rows.Next() {
				var rid string
				if scErr := rows.Scan(&rid); scErr == nil {
					rid = strings.ToLower(strings.TrimSpace(rid))
					if rid != "" {
						exclSet[rid] = true
					}
				}
			}
			_ = rows.Close()
			if vRows, verr := d.sql.Query(`SELECT DISTINCT local_path FROM media_assets WHERE local_path LIKE '%:/%' OR local_path LIKE '%:\%'`); verr == nil {
				for vRows.Next() {
					var lp string
					if scErr := vRows.Scan(&lp); scErr == nil {
						if vsid, _, ok := splitVirtualScope(lp); ok && vsid != "" {
							exclSet[vsid] = true
						}
					}
				}
				_ = vRows.Close()
			}
			for rid := range exclSet {
				whereParts = append(whereParts, `LOWER(local_path) NOT LIKE ? ESCAPE '\' AND LOWER(local_path) NOT LIKE ? ESCAPE '\'`)
				args = append(args, escapeSQLiteLike(rid)+":/%", escapeSQLiteLike(rid)+":\\%")
			}
		} else {
			whereParts = append(whereParts, `(LOWER(local_path) LIKE ? ESCAPE '\' OR LOWER(local_path) LIKE ? ESCAPE '\')`)
			args = append(args, escapeSQLiteLike(sid)+":/%", escapeSQLiteLike(sid)+":\\%")
		}
	}

	// Build counts across all states within the storage scope (before stateFilter).
	countWhere := ""
	if len(whereParts) > 0 {
		countWhere = " WHERE " + strings.Join(whereParts, " AND ")
	}
	counts = map[string]int{"TOTAL": 0}
	cRows, cerr := d.sql.Query(`SELECT state, COUNT(*) FROM media_assets`+countWhere+` GROUP BY state`, args...)
	if cerr != nil {
		return nil, nil, false, cerr
	}
	for cRows.Next() {
		var s string
		var cnt int
		if scErr := cRows.Scan(&s, &cnt); scErr == nil {
			counts[s] = cnt
			counts["TOTAL"] += cnt
		}
	}
	_ = cRows.Close()
	if err = cRows.Err(); err != nil {
		return nil, nil, false, err
	}

	qWhereParts := append([]string(nil), whereParts...)
	qArgs := append([]any(nil), args...)
	if st != "" && st != "ALL" {
		qWhereParts = append(qWhereParts, `state=?`)
		qArgs = append(qArgs, st)
	}
	if q != "" {
		pat := "%" + escapeSQLiteLike(q) + "%"
		qWhereParts = append(qWhereParts, `(title LIKE ? ESCAPE '\' OR original_title LIKE ? ESCAPE '\' OR local_path LIKE ? ESCAPE '\')`)
		qArgs = append(qArgs, pat, pat, pat)
	}
	whereSQL := ""
	if len(qWhereParts) > 0 {
		whereSQL = " WHERE " + strings.Join(qWhereParts, " AND ")
	}
	qArgs = append(qArgs, limit+1)
	rows, qerr := d.sql.Query(
		`SELECT id,media_type,title,original_title,year,season_num,episode_num,quality,local_path,strm_target,state,detail,updated_at
		 FROM media_assets`+whereSQL+`
		 ORDER BY CASE state
		   WHEN 'DEAD_LINK' THEN 1
		   WHEN 'MISSING' THEN 2
		   WHEN 'DUPLICATE' THEN 3
		   WHEN 'UNMATCHED' THEN 4
		   ELSE 5
		 END, title ASC LIMIT ?`,
		qArgs...,
	)
	if qerr != nil {
		return nil, nil, false, qerr
	}
	defer rows.Close()
	items = make([]MediaAsset, 0)
	for rows.Next() {
		var a MediaAsset
		if serr := rows.Scan(&a.ID, &a.MediaType, &a.Title, &a.OriginalTitle, &a.Year, &a.SeasonNum, &a.EpisodeNum, &a.Quality, &a.LocalPath, &a.StrmTarget, &a.State, &a.Detail, &a.UpdatedAt); serr != nil {
			return nil, nil, false, serr
		}
		items = append(items, a)
	}
	if err = rows.Err(); err != nil {
		return nil, nil, false, err
	}
	if len(items) > limit {
		truncated = true
		items = items[:limit]
	}
	return items, counts, truncated, nil
}

func (d *DB) ListMcpClients() ([]McpClient, error) {
	rows, err := d.sql.Query(`SELECT id,name,token_hash,token_mask,perms_json,last_used,calls,created_at FROM mcp_clients ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	out := make([]McpClient, 0)
	for rows.Next() {
		var c McpClient
		var pr string
		if err := rows.Scan(&c.ID, &c.Name, &c.TokenHash, &c.Mask, &pr, &c.LastUsed, &c.Calls, &c.CreatedAt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = json.Unmarshal([]byte(pr), &c.Perms)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	d.mcpUsageMu.Lock()
	for i := range out {
		if p, ok := d.mcpUsage[out[i].ID]; ok && p != nil {
			out[i].Calls += p.delta
			if p.lastUsed != "" {
				out[i].LastUsed = p.lastUsed
			}
		}
	}
	d.mcpUsageMu.Unlock()
	return out, nil
}

func (d *DB) CreateMcpClient(name string, perms []string) (McpClient, string, error) {
	if strings.TrimSpace(name) == "" {
		name = "外部 AI 客户端"
	}
	if len(perms) == 0 {
		perms = []string{"read"}
	}
	rawKey := "mcp_ck_" + randomHex(20)
	mask := rawKey[:10] + "••••••" + rawKey[len(rawKey)-4:]
	id := "mc_" + randomHex(5)
	pr, _ := json.Marshal(perms)
	now := nowISO()
	_, err := d.sql.Exec(
		`INSERT INTO mcp_clients(id,name,token_hash,token_mask,perms_json,last_used,calls,created_at) VALUES(?,?,?,?,?,'未使用',0,?)`,
		id, name, HashToken(rawKey), mask, string(pr), now,
	)
	if err != nil {
		return McpClient{}, "", err
	}
	return McpClient{ID: id, Name: name, Mask: mask, Perms: perms, LastUsed: "未使用", Calls: 0, CreatedAt: now}, rawKey, nil
}

func (d *DB) recordMcpUse(id string) (pendingDelta int, lastUsed string) {
	now := time.Now()
	stamp := shortTime(now.Format(time.RFC3339))
	var flushDelta int
	var flushLast string

	d.mcpUsageMu.Lock()
	if d.mcpUsage == nil {
		d.mcpUsage = make(map[string]*mcpUsagePending)
	}
	p := d.mcpUsage[id]
	if p == nil {
		p = &mcpUsagePending{}
		d.mcpUsage[id] = p
	}
	p.delta++
	p.lastUsed = stamp
	pendingDelta = p.delta
	lastUsed = p.lastUsed
	if p.lastFlushed.IsZero() || p.delta >= mcpUsageFlushCount || now.Sub(p.lastFlushed) >= mcpUsageFlushInterval {
		flushDelta = p.delta
		flushLast = p.lastUsed
		p.delta = 0
		p.lastFlushed = now
		pendingDelta = 0
	}
	d.mcpUsageMu.Unlock()

	if flushDelta > 0 {
		if _, err := d.sql.Exec(`UPDATE mcp_clients SET calls=calls+?, last_used=? WHERE id=?`, flushDelta, flushLast, id); err != nil {
			d.mcpUsageMu.Lock()
			if cur := d.mcpUsage[id]; cur != nil {
				cur.delta += flushDelta
				if cur.lastUsed == "" {
					cur.lastUsed = flushLast
				}
			}
			d.mcpUsageMu.Unlock()
			pendingDelta += flushDelta
		} else {
			pendingDelta = flushDelta
		}
	}
	return pendingDelta, lastUsed
}

// ResetMcpUsage clears in-memory buffered MCP client usage counters (e.g. after backup restore).
func (d *DB) ResetMcpUsage() {
	if d == nil {
		return
	}
	d.mcpUsageMu.Lock()
	d.mcpUsage = make(map[string]*mcpUsagePending)
	d.mcpUsageMu.Unlock()
}

// FlushMcpUsage persists buffered MCP client usage counters to SQLite.
func (d *DB) FlushMcpUsage() {
	type item struct {
		id       string
		delta    int
		lastUsed string
	}
	now := time.Now()
	var batch []item
	d.mcpUsageMu.Lock()
	for id, p := range d.mcpUsage {
		if p != nil && p.delta > 0 {
			batch = append(batch, item{id: id, delta: p.delta, lastUsed: p.lastUsed})
			p.delta = 0
			p.lastFlushed = now
		}
	}
	d.mcpUsageMu.Unlock()

	for _, it := range batch {
		if _, err := d.sql.Exec(`UPDATE mcp_clients SET calls=calls+?, last_used=? WHERE id=?`, it.delta, it.lastUsed, it.id); err != nil {
			d.mcpUsageMu.Lock()
			if cur := d.mcpUsage[it.id]; cur != nil {
				cur.delta += it.delta
				if cur.lastUsed == "" {
					cur.lastUsed = it.lastUsed
				}
			}
			d.mcpUsageMu.Unlock()
		}
	}
}

func (d *DB) AuthenticateMcpToken(rawKey string) (McpClient, bool) {
	hash := HashToken(strings.TrimSpace(rawKey))
	var c McpClient
	var pr string
	err := d.sql.QueryRow(`SELECT id,name,token_hash,token_mask,perms_json,last_used,calls,created_at FROM mcp_clients WHERE token_hash=?`, hash).
		Scan(&c.ID, &c.Name, &c.TokenHash, &c.Mask, &pr, &c.LastUsed, &c.Calls, &c.CreatedAt)
	if err != nil {
		return McpClient{}, false
	}
	_ = json.Unmarshal([]byte(pr), &c.Perms)
	delta, lastUsed := d.recordMcpUse(c.ID)
	c.Calls += delta
	if lastUsed != "" {
		c.LastUsed = lastUsed
	}
	return c, true
}

func (d *DB) RevokeMcpClient(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("client id 不能为空")
	}
	res, err := d.sql.Exec(`DELETE FROM mcp_clients WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, aerr := res.RowsAffected(); aerr == nil && n == 0 {
		return sql.ErrNoRows
	}
	d.mcpUsageMu.Lock()
	delete(d.mcpUsage, id)
	d.mcpUsageMu.Unlock()
	return nil
}

/* ---------------- Audit & UndoJournal (No Approval Queue) ---------------- */

func (d *DB) RecordAuditAndUndo(actor, actorKind, scope, action, opID string, undoPayload any) (string, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	now := nowISO()
	undoID := ""
	if undoPayload != nil {
		undoID = "un_" + randomHex(5)
		raw, err := json.Marshal(undoPayload)
		if err != nil {
			return "", err
		}
		if _, err := tx.Exec(
			`INSERT INTO undo_journal(id,operation_id,actor,payload_json,undone_at,created_at) VALUES(?,?,?,?,'',?)`,
			undoID, opID, actor, string(raw), now,
		); err != nil {
			return "", err
		}
	}
	aid := "au_" + randomHex(5)
	if _, err := tx.Exec(
		`INSERT INTO audit_logs(id,actor,actor_kind,scope,action,undo_id,undone,created_at) VALUES(?,?,?,?,?,?,0,?)`,
		aid, actor, actorKind, scope, action, undoID, now,
	); err != nil {
		return "", err
	}
	return aid, tx.Commit()
}

func (d *DB) ListAuditLogs(limit int) ([]AuditEntry, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := d.sql.Query(`SELECT a.id,a.actor,a.actor_kind,a.scope,a.action,a.undo_id,a.undone,a.created_at,COALESCE(u.payload_json,'')
		FROM audit_logs a LEFT JOIN undo_journal u ON a.undo_id = u.id
		ORDER BY a.created_at DESC, a.rowid DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AuditEntry, 0)
	for rows.Next() {
		var a AuditEntry
		var undone int
		var created, payloadJSON string
		if err := rows.Scan(&a.ID, &a.Actor, &a.Kind, &a.Scope, &a.Action, &a.UndoID, &undone, &created, &payloadJSON); err != nil {
			return nil, err
		}
		a.Time = shortTime(created)
		a.Timestamp = parseISOToUnixMilli(created)
		a.Undone = undone != 0
		trimmedPayload := strings.TrimSpace(payloadJSON)
		a.Reversible = a.UndoID != "" && !a.Undone && trimmedPayload != "" && trimmedPayload != "{}" && trimmedPayload != "null"
		out = append(out, a)
	}
	return out, rows.Err()
}

func (d *DB) GetUndoByAuditID(auditID string) (UndoEntry, error) {
	var undoID string
	if err := d.sql.QueryRow(`SELECT undo_id FROM audit_logs WHERE id=?`, auditID).Scan(&undoID); err != nil {
		return UndoEntry{}, err
	}
	if undoID == "" {
		return UndoEntry{}, sql.ErrNoRows
	}
	var u UndoEntry
	err := d.sql.QueryRow(`SELECT id,operation_id,actor,payload_json,undone_at,created_at FROM undo_journal WHERE id=?`, undoID).
		Scan(&u.ID, &u.OperationID, &u.Actor, &u.PayloadJSON, &u.UndoneAt, &u.CreatedAt)
	return u, err
}

func (d *DB) MarkAuditUndone(auditID, undoID string) error {
	return d.MarkAuditUndoneWithActor(auditID, undoID, "", "")
}

func (d *DB) MarkAuditUndoneWithActor(auditID, undoID, actor, actorKind string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	now := nowISO()
	var origAction string
	_ = tx.QueryRow(`SELECT action FROM audit_logs WHERE id=?`, auditID).Scan(&origAction)
	if _, err := tx.Exec(`UPDATE audit_logs SET undone=1 WHERE id=?`, auditID); err != nil {
		return err
	}
	res, err := tx.Exec(`UPDATE undo_journal SET undone_at=?, payload_json='{}' WHERE id=? AND undone_at=''`, now, undoID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("该操作已撤销，无需重复操作")
	}
	if strings.TrimSpace(actor) != "" {
		if strings.TrimSpace(actorKind) == "" {
			actorKind = "human"
		}
		aid := "au_" + randomHex(5)
		desc := "撤销了操作"
		if origAction != "" {
			desc = "撤销了操作：" + origAction
		}
		_, _ = tx.Exec(
			`INSERT INTO audit_logs(id,actor,actor_kind,scope,action,undo_id,undone,created_at) VALUES(?,?,?,?,?,?,0,?)`,
			aid, actor, actorKind, "操作撤销", desc, "", now,
		)
	}
	return tx.Commit()
}

// PruneOldRecords trims unbounded operational tables to prevent SQLite & backup bloat.
func (d *DB) PruneOldRecords() {
	d.FlushMcpUsage()

	now := time.Now().UTC()
	logCutoff := now.AddDate(0, 0, -14).Format(time.RFC3339)
	queueCutoff := now.AddDate(0, 0, -30).Format(time.RFC3339)
	auditCutoff := now.AddDate(0, 0, -90).Format(time.RFC3339)
	undoPayloadCutoff := now.AddDate(0, 0, -7).Format(time.RFC3339)

	deleteBatched := func(label, query string, args ...any) {
		for i := 0; i < 20; i++ {
			res, err := d.sql.Exec(query, args...)
			if err != nil {
				log.Printf("[store] PruneOldRecords 裁剪失败 (%s): %v", label, err)
				return
			}
			if n, _ := res.RowsAffected(); n < 1000 {
				return
			}
		}
	}

	deleteBatched("run_logs_age", `DELETE FROM run_logs WHERE id IN (SELECT id FROM run_logs WHERE created_at < ? LIMIT 1000)`, logCutoff)
	deleteBatched("run_logs_cap", `DELETE FROM run_logs WHERE id IN (SELECT id FROM run_logs WHERE id < (SELECT id FROM run_logs ORDER BY id DESC LIMIT 1 OFFSET 9999) LIMIT 1000)`)
	deleteBatched("runs", `DELETE FROM runs WHERE id IN (SELECT id FROM runs WHERE status NOT IN ('running','queued') AND started_at < ? AND id NOT IN (SELECT id FROM runs ORDER BY started_at DESC LIMIT 500) LIMIT 1000)`, queueCutoff)
	deleteBatched("deletion_queue", `DELETE FROM deletion_queue WHERE id IN (SELECT id FROM deletion_queue WHERE status IN ('deleted','dismissed') AND updated_at < ? LIMIT 1000)`, queueCutoff)
	deleteBatched("subscription_candidates", `DELETE FROM subscription_candidates WHERE id IN (SELECT id FROM subscription_candidates WHERE status IN ('executed','rejected','failed') AND updated_at < ? LIMIT 1000)`, queueCutoff)
	deleteBatched("subscription_offline_jobs", `DELETE FROM subscription_offline_jobs WHERE id IN (SELECT id FROM subscription_offline_jobs WHERE status IN ('completed','failed','cancelled','archived') AND updated_at < ? LIMIT 1000)`, queueCutoff)
	deleteBatched("subscription_history", `DELETE FROM subscription_history WHERE id IN (SELECT id FROM subscription_history WHERE id NOT IN (SELECT id FROM subscription_history ORDER BY completed_at DESC, rowid DESC LIMIT 500) LIMIT 1000)`)
	deleteBatched("undo_journal_payload", `UPDATE undo_journal SET payload_json='{}' WHERE id IN (SELECT id FROM undo_journal WHERE created_at < ? AND payload_json != '{}' LIMIT 1000)`, undoPayloadCutoff)
	deleteBatched("audit_logs", `DELETE FROM audit_logs WHERE id IN (SELECT id FROM audit_logs WHERE created_at < ? LIMIT 1000)`, auditCutoff)
	deleteBatched("undo_journal", `DELETE FROM undo_journal WHERE id IN (SELECT id FROM undo_journal WHERE created_at < ? LIMIT 1000)`, auditCutoff)
	deleteBatched("metadata_cache", `DELETE FROM metadata_cache WHERE cache_key IN (SELECT cache_key FROM metadata_cache WHERE expires_at <= ? LIMIT 1000)`, now.Format(time.RFC3339))

	d.pruneOldBackups(maxRetainedBackups)
	if _, err := d.sql.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		log.Printf("[store] PruneOldRecords checkpoint 失败: %v", err)
	}
}

/* ---------------- Persistent Metadata Cache ---------------- */

func (d *DB) GetMetadataCache(key string) (string, bool) {
	if d == nil || strings.TrimSpace(key) == "" {
		return "", false
	}
	var payload, expiresAt string
	err := d.conn().QueryRow(`SELECT payload, expires_at FROM metadata_cache WHERE cache_key=?`, key).Scan(&payload, &expiresAt)
	if err != nil {
		return "", false
	}
	if expiresAt != "" && expiresAt <= nowISO() {
		return "", false
	}
	return payload, true
}

func (d *DB) SetMetadataCache(key, provider, payload string, ttl time.Duration) error {
	if d == nil || strings.TrimSpace(key) == "" {
		return nil
	}
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	now := time.Now().UTC()
	exp := now.Add(ttl).Format(time.RFC3339)
	_, err := d.conn().Exec(
		`INSERT INTO metadata_cache(cache_key, provider, payload, expires_at, updated_at)
		 VALUES(?,?,?,?,?)
		 ON CONFLICT(cache_key) DO UPDATE SET provider=excluded.provider, payload=excluded.payload, expires_at=excluded.expires_at, updated_at=excluded.updated_at`,
		key, provider, payload, exp, now.Format(time.RFC3339),
	)
	return err
}

func (d *DB) ClearMetadataCache() (int64, error) {
	if d == nil {
		return 0, nil
	}
	res, err := d.sql.Exec(`DELETE FROM metadata_cache`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (d *DB) CountMetadataCache() int {
	if d == nil {
		return 0
	}
	var cnt int
	_ = d.conn().QueryRow(`SELECT COUNT(*) FROM metadata_cache WHERE expires_at > ?`, nowISO()).Scan(&cnt)
	return cnt
}

// PruneAIBackups immediately enforces the max-3 retention quota for AI-triggered ("ai-") snapshots.
func (d *DB) PruneAIBackups() {
	d.pruneBackupsByQuery(`SELECT id, path FROM backups WHERE id LIKE 'ai-%' ORDER BY created_at DESC, rowid DESC LIMIT -1 OFFSET ?`, 3)
}

func (d *DB) pruneOldBackups(keep int) {
	if keep <= 0 {
		return
	}
	d.pruneBackupsByQuery(`SELECT id, path FROM backups WHERE id NOT LIKE 'ai-%' ORDER BY created_at DESC, rowid DESC LIMIT -1 OFFSET ?`, keep)
	d.pruneBackupsByQuery(`SELECT id, path FROM backups WHERE id LIKE 'ai-%' ORDER BY created_at DESC, rowid DESC LIMIT -1 OFFSET ?`, 3)
}

func (d *DB) pruneBackupsByQuery(query string, keep int) {
	type staleBackup struct {
		id   string
		path string
	}
	rows, err := d.sql.Query(query, keep)
	if err != nil {
		return
	}
	var stale []staleBackup
	for rows.Next() {
		var sb staleBackup
		if err := rows.Scan(&sb.id, &sb.path); err == nil {
			stale = append(stale, sb)
		}
	}
	_ = rows.Close()
	if len(stale) == 0 {
		return
	}

	backupDir := filepath.Join(filepath.Dir(d.path), "backups")
	absDir, derr := filepath.Abs(backupDir)
	if derr == nil {
		if evalDir, eerr := filepath.EvalSymlinks(absDir); eerr == nil {
			absDir = evalDir
		}
	}

	for _, sb := range stale {
		if derr == nil && sb.path != "" && strings.ToLower(filepath.Ext(sb.path)) == ".db" {
			if absPath, perr := filepath.Abs(sb.path); perr == nil {
				isSym := false
				if fi, lerr := os.Lstat(absPath); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
					isSym = true
				}
				if !isSym {
					parent := filepath.Dir(absPath)
					if evalParent, eerr := filepath.EvalSymlinks(parent); eerr == nil {
						absPath = filepath.Join(evalParent, filepath.Base(absPath))
					}
					if rel, rerr := filepath.Rel(absDir, absPath); rerr == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
						if rerr := os.Remove(absPath); rerr != nil && !os.IsNotExist(rerr) {
							continue
						}
					}
				}
			}
		}
		_, _ = d.sql.Exec(`DELETE FROM backups WHERE id=?`, sb.id)
	}
}

/* ---------------- Backups ---------------- */

func (d *DB) SaveBackupMeta(b BackupSnapshot) error {
	_, err := d.sql.Exec(
		`INSERT INTO backups(id,path,version,size_bytes,sha256,note,verified,created_at) VALUES(?,?,?,?,?,?,?,?)`,
		b.ID, b.Path, b.Ver, b.SizeByte, b.SHA256, b.Note, boolInt(b.Verified), nowISO(),
	)
	return err
}

func (d *DB) ListBackups() ([]BackupSnapshot, error) {
	rows, err := d.sql.Query(`SELECT id,path,version,size_bytes,sha256,note,verified,created_at FROM backups ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BackupSnapshot, 0)
	for rows.Next() {
		var b BackupSnapshot
		var v int
		var created string
		if err := rows.Scan(&b.ID, &b.Path, &b.Ver, &b.SizeByte, &b.SHA256, &b.Note, &v, &created); err != nil {
			return nil, err
		}
		b.Verified = v != 0
		b.Time = shortTime(created)
		b.Size = FormatBytes(b.SizeByte)
		out = append(out, b)
	}
	return out, rows.Err()
}

func (d *DB) GetBackupByID(id string) (BackupSnapshot, error) {
	var b BackupSnapshot
	var v int
	err := d.sql.QueryRow(`SELECT id,path,version,size_bytes,sha256,note,verified,created_at FROM backups WHERE id=?`, id).
		Scan(&b.ID, &b.Path, &b.Ver, &b.SizeByte, &b.SHA256, &b.Note, &v, &b.Time)
	b.Verified = v != 0
	b.Size = FormatBytes(b.SizeByte)
	return b, err
}

func (d *DB) UpdateBackupVerified(id string, verified bool) error {
	_, err := d.sql.Exec(`UPDATE backups SET verified=? WHERE id=?`, boolInt(verified), id)
	return err
}

func (d *DB) DeleteBackupByID(id string) (BackupSnapshot, error) {
	b, err := d.GetBackupByID(id)
	if err != nil {
		return BackupSnapshot{}, err
	}
	if _, err := d.sql.Exec(`DELETE FROM backups WHERE id=?`, id); err != nil {
		return BackupSnapshot{}, err
	}
	return b, nil
}

/* ---------------- Proxy & 302 Logs ---------------- */

func (d *DB) AppendProxyLog(rec ProxyLogRecord) (int64, error) {
	if rec.Timestamp == 0 {
		rec.Timestamp = time.Now().UnixMilli()
	}
	res, err := d.sql.Exec(
		`INSERT INTO proxy_logs(ts,time_text,level,kind,instance,method,path,client,status,cache_tag,duration_ms,detail) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.Timestamp, rec.Time, rec.Level, rec.Kind, rec.Instance, rec.Method, rec.Path, rec.Client, rec.Status, rec.Cache, rec.DurationMs, rec.Detail,
	)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if id > 0 && id%100 == 0 {
		_, _ = d.sql.Exec(`DELETE FROM proxy_logs WHERE id < (SELECT id FROM proxy_logs ORDER BY id DESC LIMIT 1 OFFSET 1999)`)
	}
	return id, nil
}

// AppendProxyLogsBatch inserts multiple proxy logs inside a single SQLite transaction
// and trims stale rows periodically to keep table size bounded.
func (d *DB) AppendProxyLogsBatch(records []ProxyLogRecord) error {
	if len(records) == 0 {
		return nil
	}
	return d.withTx(func(txd *DB) error {
		var lastID int64
		for _, rec := range records {
			ts := rec.Timestamp
			if ts == 0 {
				ts = time.Now().UnixMilli()
			}
			res, ierr := txd.conn().Exec(
				`INSERT INTO proxy_logs(ts,time_text,level,kind,instance,method,path,client,status,cache_tag,duration_ms,detail) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
				ts, rec.Time, rec.Level, rec.Kind, rec.Instance, rec.Method, rec.Path, rec.Client, rec.Status, rec.Cache, rec.DurationMs, rec.Detail,
			)
			if ierr != nil {
				return ierr
			}
			if id, _ := res.LastInsertId(); id > lastID {
				lastID = id
			}
		}
		if lastID > 0 && (len(records) >= 50 || lastID%100 < int64(len(records))) {
			_, _ = txd.conn().Exec(`DELETE FROM proxy_logs WHERE id < (SELECT id FROM proxy_logs ORDER BY id DESC LIMIT 1 OFFSET 1999)`)
		}
		return nil
	})
}

func (d *DB) ListProxyLogs(kind, level, query string, limit int) ([]ProxyLogRecord, error) {
	if limit <= 0 {
		limit = 300
	}
	if limit > 1000 {
		limit = 1000
	}
	var conds []string
	var args []any

	k := strings.ToLower(strings.TrimSpace(kind))
	if k != "" && k != "all" {
		switch k {
		case "alert":
			conds = append(conds, `(LOWER(kind) IN ('blocked','system'))`)
		case "302":
			conds = append(conds, `(LOWER(kind) = '302' OR UPPER(cache_tag) = '302')`)
		default:
			conds = append(conds, `LOWER(kind) = ?`)
			args = append(args, k)
		}
	}
	lv := strings.ToLower(strings.TrimSpace(level))
	if lv != "" && lv != "all" {
		conds = append(conds, `LOWER(level) = ?`)
		args = append(args, lv)
	}
	if q := strings.ToLower(strings.TrimSpace(query)); q != "" {
		like := "%" + escapeSQLiteLike(q) + "%"
		conds = append(conds, `(LOWER(path) LIKE ? ESCAPE '\' OR LOWER(instance) LIKE ? ESCAPE '\' OR LOWER(client) LIKE ? ESCAPE '\' OR LOWER(detail) LIKE ? ESCAPE '\' OR LOWER(cache_tag) LIKE ? ESCAPE '\' OR CAST(status AS TEXT) LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like, like, like, like)
	}

	sqlStr := `SELECT id,ts,time_text,level,kind,instance,method,path,client,status,cache_tag,duration_ms,detail FROM proxy_logs`
	if len(conds) > 0 {
		sqlStr += ` WHERE ` + strings.Join(conds, ` AND `)
	}
	sqlStr += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := d.sql.Query(sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ProxyLogRecord, 0)
	for rows.Next() {
		var r ProxyLogRecord
		if err := rows.Scan(&r.ID, &r.Timestamp, &r.Time, &r.Level, &r.Kind, &r.Instance, &r.Method, &r.Path, &r.Client, &r.Status, &r.Cache, &r.DurationMs, &r.Detail); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (d *DB) ClearProxyLogs() error {
	_, err := d.sql.Exec(`DELETE FROM proxy_logs`)
	return err
}
