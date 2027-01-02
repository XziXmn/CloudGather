package store

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

type sqlExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

type mcpUsagePending struct {
	delta       int
	lastUsed    string
	lastFlushed time.Time
}

const (
	mcpUsageFlushCount    = 20
	mcpUsageFlushInterval = 10 * time.Second
	maxRetainedBackups    = 20
	sqlitePragmaQuery     = "_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)"
)

// DB wraps the SQLite WAL connection and helper methods.
type DB struct {
	sql           *sql.DB
	tx            *sql.Tx
	path          string
	mcpUsageMu    sync.Mutex
	mcpUsage      map[string]*mcpUsagePending
	sysCacheMu    sync.RWMutex
	sysCache      SystemSettings
	sysCacheValid bool
	sysCacheGen   uint64
	sysDirty      bool
}

func (d *DB) conn() sqlExecer {
	if d.tx != nil {
		return d.tx
	}
	return d.sql
}

func (d *DB) withTx(fn func(txd *DB) error) error {
	if d.tx != nil {
		return fn(d)
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	txd := &DB{sql: d.sql, tx: tx, path: d.path}
	if err := fn(txd); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if txd.sysDirty {
		d.InvalidateSystemSettingsCache()
	}
	return nil
}

func buildSQLiteDSN(dbPath string) string {
	if dbPath == ":memory:" {
		return dbPath + "?" + sqlitePragmaQuery
	}
	if strings.HasPrefix(dbPath, "file:") {
		if strings.Contains(dbPath, "?") {
			return dbPath
		}
		return dbPath + "?" + sqlitePragmaQuery
	}
	absPath := dbPath
	if a, err := filepath.Abs(dbPath); err == nil {
		absPath = a
	}
	slash := filepath.ToSlash(absPath)
	u := &url.URL{
		Scheme:   "file",
		RawQuery: sqlitePragmaQuery,
	}
	if strings.HasPrefix(slash, "//") {
		rest := strings.TrimPrefix(slash, "//")
		if idx := strings.IndexByte(rest, '/'); idx >= 0 {
			u.Host = rest[:idx]
			u.Path = rest[idx:]
		} else {
			u.Host = rest
		}
	} else {
		if !strings.HasPrefix(slash, "/") {
			slash = "/" + slash
		}
		u.Path = slash
	}
	return u.String()
}

// Open initializes the SQLite WAL database, applies schema migrations and seeds defaults.
func Open(path string) (*DB, error) {
	if path == "" {
		return nil, fmt.Errorf("database path is required")
	}
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}
	dsn := buildSQLiteDSN(path)
	sqldb, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Single writer pool prevents SQLITE_BUSY under heavy concurrent SSE/engine updates.
	sqldb.SetMaxOpenConns(1)
	sqldb.SetMaxIdleConns(1)
	sqldb.SetConnMaxLifetime(0)

	if _, err := sqldb.Exec(schemaSQL); err != nil {
		_ = sqldb.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}

	db := &DB{sql: sqldb, path: path, mcpUsage: make(map[string]*mcpUsagePending)}
	if err := db.runIncrementalMigrations(); err != nil {
		_ = sqldb.Close()
		return nil, fmt.Errorf("incremental migrations: %w", err)
	}
	if err := db.seedDefaults(); err != nil {
		_ = sqldb.Close()
		return nil, fmt.Errorf("seed defaults: %w", err)
	}
	return db, nil
}

func (d *DB) runIncrementalMigrations() error {
	// Ensure remote_path exists on older file_states tables.
	if err := d.ensureColumn("file_states", "remote_path", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// Idempotent column upgrades for deletion_queue content/identity snapshots.
	dqCols := [][2]string{
		{"source_file_id", "TEXT NOT NULL DEFAULT ''"},
		{"source_size", "INTEGER NOT NULL DEFAULT -1"},
		{"source_mtime_ns", "INTEGER NOT NULL DEFAULT 0"},
		{"source_hash", "TEXT NOT NULL DEFAULT ''"},
		{"source_hash_alg", "TEXT NOT NULL DEFAULT ''"},
		{"target_file_id", "TEXT NOT NULL DEFAULT ''"},
		{"target_hash", "TEXT NOT NULL DEFAULT ''"},
		{"target_hash_alg", "TEXT NOT NULL DEFAULT ''"},
		{"meta_json", "TEXT NOT NULL DEFAULT '{}'"},
	}
	for _, col := range dqCols {
		if err := d.ensureColumn("deletion_queue", col[0], col[1]); err != nil {
			return err
		}
	}
	idxStmts := []string{
		`DROP INDEX IF EXISTS idx_run_logs_id`,
		`CREATE INDEX IF NOT EXISTS idx_run_logs_run_id ON run_logs(run_id)`,
		`CREATE INDEX IF NOT EXISTS idx_run_logs_created ON run_logs(created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_file_states_pipeline_fid ON file_states(pipeline_id, remote_fid)`,
		`CREATE INDEX IF NOT EXISTS idx_file_states_pipeline_status ON file_states(pipeline_id, status)`,
		`CREATE INDEX IF NOT EXISTS idx_media_assets_state_title ON media_assets(state, title)`,
		`CREATE INDEX IF NOT EXISTS idx_deletion_queue_lookup ON deletion_queue(pipeline_id, source_path, status)`,
		`CREATE INDEX IF NOT EXISTS idx_deletion_queue_status_due ON deletion_queue(status, due_at)`,
		`CREATE INDEX IF NOT EXISTS idx_deletion_queue_status_updated ON deletion_queue(status, updated_at)`,
		`CREATE INDEX IF NOT EXISTS idx_undo_journal_created ON undo_journal(created_at)`,
		// Re-ensure subscription indexes on upgraded databases (schemaSQL already executes CREATE TABLE IF NOT EXISTS).
		`CREATE INDEX IF NOT EXISTS idx_subs_due ON subscriptions(status, next_check_at)`,
		`CREATE INDEX IF NOT EXISTS idx_sub_sources_sub ON subscription_sources(subscription_id, status)`,
		`CREATE INDEX IF NOT EXISTS idx_sub_eps_lookup ON subscription_episodes(subscription_id, status, air_date)`,
		`CREATE INDEX IF NOT EXISTS idx_sub_cand_sub ON subscription_candidates(subscription_id, status, score DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_sub_cand_status_updated ON subscription_candidates(status, updated_at)`,
		`CREATE INDEX IF NOT EXISTS idx_sub_offline_active ON subscription_offline_jobs(status, updated_at)`,
		`CREATE INDEX IF NOT EXISTS idx_sub_offline_sub_updated ON subscription_offline_jobs(subscription_id, updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_sub_offline_updated ON subscription_offline_jobs(updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_filter_rule_groups_sort ON filter_rule_groups(sort_order, name)`,
		`CREATE INDEX IF NOT EXISTS idx_sub_history_time ON subscription_history(media_type, completed_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_sub_history_completed ON subscription_history(completed_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_sub_history_orig_completed ON subscription_history(original_sub_id, completed_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_runs_status ON runs(status)`,
		`CREATE INDEX IF NOT EXISTS idx_file_states_fid ON file_states(remote_fid)`,
		`CREATE INDEX IF NOT EXISTS idx_file_states_rel ON file_states(rel_path)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_created_asc ON audit_logs(created_at ASC)`,
	}
	for _, stmt := range idxStmts {
		if _, err := d.sql.Exec(stmt); err != nil {
			log.Printf("migration index warning (%s): %v", stmt, err)
		}
	}

	// Idempotent column upgrades for MoviePilot-style subscription enhancements.
	subNewCols := [][2]string{
		{"poster_url", "TEXT NOT NULL DEFAULT ''"},
		{"backdrop_url", "TEXT NOT NULL DEFAULT ''"},
		{"vote_average", "REAL NOT NULL DEFAULT 0"},
		{"overview", "TEXT NOT NULL DEFAULT ''"},
		{"keyword", "TEXT NOT NULL DEFAULT ''"},
		{"quality", "TEXT NOT NULL DEFAULT ''"},
		{"resolution", "TEXT NOT NULL DEFAULT ''"},
		{"effect", "TEXT NOT NULL DEFAULT ''"},
		{"include_regex", "TEXT NOT NULL DEFAULT ''"},
		{"exclude_regex", "TEXT NOT NULL DEFAULT ''"},
		{"filter_group_ids_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"custom_words", "TEXT NOT NULL DEFAULT ''"},
		{"source_sites_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"start_episode", "INTEGER NOT NULL DEFAULT 1"},
		{"total_episode", "INTEGER NOT NULL DEFAULT 0"},
		{"manual_total_episode", "INTEGER NOT NULL DEFAULT 0"},
		{"lack_episode", "INTEGER NOT NULL DEFAULT 0"},
		{"episode_group", "TEXT NOT NULL DEFAULT ''"},
		{"search_interval_hours", "INTEGER NOT NULL DEFAULT 0"},
		{"best_version_full", "INTEGER NOT NULL DEFAULT 0"},
		{"current_priority", "INTEGER NOT NULL DEFAULT 0"},
		{"original_lang", "TEXT NOT NULL DEFAULT ''"},
		{"douban_id", "TEXT NOT NULL DEFAULT ''"},
		{"last_mirror_status", "TEXT NOT NULL DEFAULT ''"},
		{"last_mirror_note", "TEXT NOT NULL DEFAULT ''"},
		{"last_mirror_at", "TEXT NOT NULL DEFAULT ''"},
	}
	for _, col := range subNewCols {
		if err := d.ensureColumn("subscriptions", col[0], col[1]); err != nil {
			return err
		}
	}
	if err := d.ensureColumn("subscription_offline_jobs", "pre_snapshot_json", "TEXT NOT NULL DEFAULT '{}'"); err != nil {
		return err
	}
	if err := d.ensureColumn("tg_source_channels", "backfill_before_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := d.ensureColumn("tg_source_channels", "backfill_high_id", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := d.ensureColumn("subscription_history", "douban_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := d.ensureColumn("subscription_episodes", "priority", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := d.ensureColumn("subscription_episodes", "missing_strikes", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := d.seedDefaultFilterRuleGroups(); err != nil {
		return err
	}

	// Migrate legacy subscription_candidates with global UNIQUE(fingerprint) to UNIQUE(subscription_id, fingerprint).
	var candDDL string
	if err := d.sql.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='subscription_candidates'`).Scan(&candDDL); err == nil {
		normDDL := strings.ToLower(strings.Join(strings.Fields(candDDL), ""))
		if !strings.Contains(normDDL, "unique(subscription_id,fingerprint)") && strings.Contains(normDDL, "fingerprinttextnotnullunique") {
			if err := d.withTx(func(txd *DB) error {
				stmts := []string{
					`DROP TABLE IF EXISTS subscription_candidates_new`,
					`CREATE TABLE subscription_candidates_new (
  id                  TEXT PRIMARY KEY,
  subscription_id     TEXT NOT NULL,
  fingerprint         TEXT NOT NULL,
  origin              TEXT NOT NULL,
  origin_ref          TEXT NOT NULL DEFAULT '',
  kind                TEXT NOT NULL,
  title               TEXT NOT NULL,
  url                 TEXT NOT NULL,
  pass_code           TEXT NOT NULL DEFAULT '',
  info_hash           TEXT NOT NULL DEFAULT '',
  share_file_ids_json TEXT NOT NULL DEFAULT '[]',
  episodes_json       TEXT NOT NULL DEFAULT '[]',
  has_zh_sub          INTEGER NOT NULL DEFAULT 0,
  quality_rank        INTEGER NOT NULL DEFAULT 3,
  size_bytes          INTEGER NOT NULL DEFAULT 0,
  seeds               INTEGER NOT NULL DEFAULT -1,
  activity_label      TEXT NOT NULL DEFAULT '',
  confidence          REAL NOT NULL DEFAULT 0,
  score               REAL NOT NULL DEFAULT 0,
  status              TEXT NOT NULL DEFAULT 'pending_approval',
  decision_note       TEXT NOT NULL DEFAULT '',
  raw_meta_json       TEXT NOT NULL DEFAULT '{}',
  created_at          TEXT NOT NULL,
  updated_at          TEXT NOT NULL,
  UNIQUE(subscription_id, fingerprint),
  FOREIGN KEY (subscription_id) REFERENCES subscriptions(id) ON DELETE CASCADE
)`,
					`INSERT INTO subscription_candidates_new (id,subscription_id,fingerprint,origin,origin_ref,kind,title,url,pass_code,info_hash,share_file_ids_json,episodes_json,has_zh_sub,quality_rank,size_bytes,seeds,activity_label,confidence,score,status,decision_note,raw_meta_json,created_at,updated_at)
					 SELECT id,subscription_id,fingerprint,origin,origin_ref,kind,title,url,pass_code,info_hash,share_file_ids_json,episodes_json,has_zh_sub,quality_rank,size_bytes,seeds,activity_label,confidence,score,status,decision_note,raw_meta_json,created_at,updated_at FROM subscription_candidates`,
					`DROP TABLE subscription_candidates`,
					`ALTER TABLE subscription_candidates_new RENAME TO subscription_candidates`,
					`CREATE INDEX IF NOT EXISTS idx_sub_cand_sub ON subscription_candidates(subscription_id, status, score DESC)`,
					`CREATE INDEX IF NOT EXISTS idx_sub_cand_status_updated ON subscription_candidates(status, updated_at)`,
				}
				for _, q := range stmts {
					if _, e := txd.conn().Exec(q); e != nil {
						return e
					}
				}
				return nil
			}); err != nil {
				return err
			}
		}
	}

	// Recover stale running/queued rows only via explicit db.RecoverStaleRuns() called by runServe
	// so read-only commands (doctor/cli/mcp) never clobber an active cirro serve instance.
	return nil
}

func (d *DB) ensureColumn(table, colName, ddlDef string) error {
	rows, err := d.sql.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	exists := false
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt sql.NullString
		if serr := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); serr == nil && strings.EqualFold(name, colName) {
			exists = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if exists {
		return nil
	}
	_, err = d.sql.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + colName + ` ` + ddlDef)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return nil
	}
	return err
}

func (d *DB) seedDefaultFilterRuleGroups() error {
	var cnt int
	if err := d.sql.QueryRow(`SELECT COUNT(1) FROM filter_rule_groups`).Scan(&cnt); err != nil {
		return err
	}
	if cnt > 0 {
		return nil
	}
	now := nowISO()
	presets := []struct {
		id, name, mediaType, category, rule string
		defSub, defUpg, order               int
	}{
		{
			id: "rg_1080p_balanced", name: "1080P 中字均衡", mediaType: "", category: "通用",
			rule:   "1080P & CNSUB & !BLU > 4K & CNSUB & !BLU > 1080P & !BLU > 720P & CNSUB",
			defSub: 1, defUpg: 0, order: 10,
		},
		{
			id: "rg_4k_zh", name: "4K 中字优先", mediaType: "", category: "画质",
			rule:   "4K & CNSUB & !BLU > 4K & !BLU > 1080P & CNSUB > 1080P",
			defSub: 0, defUpg: 1, order: 20,
		},
		{
			id: "rg_dolby_remux", name: "高码杜比原盘", mediaType: "", category: "发烧",
			rule:   "4K & REMUX & CNSUB > 4K & DOLBY & CNSUB > 4K & HDR & CNSUB > 1080P & REMUX & CNSUB",
			defSub: 0, defUpg: 0, order: 30,
		},
	}
	for _, p := range presets {
		if _, err := d.sql.Exec(
			`INSERT OR IGNORE INTO filter_rule_groups(id,name,media_type,category,rule_string,is_default_sub,is_default_upgrade,sort_order,created_at,updated_at)
			 VALUES(?,?,?,?,?,?,?,?,?,?)`,
			p.id, p.name, p.mediaType, p.category, p.rule, p.defSub, p.defUpg, p.order, now, now,
		); err != nil {
			return err
		}
	}
	return nil
}

// RecoverStaleRuns marks orphaned 'running' or 'queued' rows as interrupted on daemon startup,
// rolls back pre-delete 'verifying' claims back to 'ready', and blocks uncertain 'deleting' rows
// for manual verification instead of blindly re-running deletion.
func (d *DB) RecoverStaleRuns() error {
	now := nowISO()
	_, err1 := d.sql.Exec(`UPDATE runs SET status='error', error_message=CASE WHEN error_message='' THEN '服务重启，上次运行中断' ELSE error_message END, finished_at=? WHERE status IN ('running', 'queued')`, now)
	_, err2 := d.sql.Exec(`UPDATE pipelines SET status='idle', active_step='' WHERE status IN ('running', 'queued')`)
	_, err3 := d.sql.Exec(`UPDATE deletion_queue SET status='ready', updated_at=? WHERE status='verifying'`, now)
	_, err4 := d.sql.Exec(`UPDATE deletion_queue SET status='blocked', reason='服务在物理删除过程中中断，结果未知，需人工核实', updated_at=? WHERE status='deleting'`, now)
	if err1 != nil {
		return err1
	}
	if err2 != nil {
		return err2
	}
	if err3 != nil {
		return err3
	}
	return err4
}

// DB close hooks allow higher-level packages (e.g. storage driver cache) to clean up
// without introducing a reverse import from store.
var (
	dbCloseHooksMu sync.RWMutex
	dbCloseHooks   []func(*DB)
)

// RegisterDBCloseHook registers a cleanup callback invoked when a root DB is closed.
func RegisterDBCloseHook(fn func(*DB)) {
	if fn == nil {
		return
	}
	dbCloseHooksMu.Lock()
	dbCloseHooks = append(dbCloseHooks, fn)
	dbCloseHooksMu.Unlock()
}

// Close closes the underlying SQLite connection.
func (d *DB) Close() error {
	if d == nil || d.sql == nil {
		return nil
	}
	if d.tx == nil {
		d.FlushMcpUsage()
		_, _ = d.sql.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
		dbCloseHooksMu.RLock()
		hooks := make([]func(*DB), len(dbCloseHooks))
		copy(hooks, dbCloseHooks)
		dbCloseHooksMu.RUnlock()
		for _, fn := range hooks {
			fn(d)
		}
	}
	return d.sql.Close()
}

// Path returns the filesystem path of the SQLite database file.
func (d *DB) Path() string { return d.path }

// SQL exposes the underlying handle for backup VACUUM INTO operations.
func (d *DB) SQL() *sql.DB { return d.sql }

func nowISO() string { return time.Now().UTC().Format(time.RFC3339) }

func shortTime(iso string) string {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return iso
	}
	t = t.Local()
	now := time.Now()
	if t.YearDay() == now.YearDay() && t.Year() == now.Year() {
		return "今天 " + t.Format("15:04")
	}
	if t.YearDay() == now.AddDate(0, 0, -1).YearDay() && t.Year() == now.AddDate(0, 0, -1).Year() {
		return "昨天 " + t.Format("15:04")
	}
	return t.Format("01-02 15:04")
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// HashToken returns SHA-256 hex digest of a secret token.
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// HashPassword produces a salted iterated SHA-256 digest (pure Go, zero CGO).
func HashPassword(raw string) string {
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "pbkdf2v1$") {
		return raw
	}
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	key := derivePasswordKey(raw, salt)
	return "pbkdf2v1$" + hex.EncodeToString(salt) + "$" + hex.EncodeToString(key)
}

func derivePasswordKey(raw string, salt []byte) []byte {
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte(raw))
	sum := h.Sum(nil)
	for i := 0; i < 65536; i++ {
		h.Reset()
		h.Write(sum)
		h.Write(salt)
		sum = h.Sum(nil)
	}
	return sum
}

// VerifyPassword checks raw password against a stored hash (supports legacy plaintext seamlessly).
func VerifyPassword(raw, stored string) bool {
	if stored == "" {
		return false
	}
	if strings.HasPrefix(stored, "pbkdf2v1$") {
		parts := strings.Split(stored, "$")
		if len(parts) != 3 {
			return false
		}
		salt, err := hex.DecodeString(parts[1])
		if err != nil {
			return false
		}
		want, err := hex.DecodeString(parts[2])
		if err != nil {
			return false
		}
		got := derivePasswordKey(raw, salt)
		return subtle.ConstantTimeCompare(got, want) == 1
	}
	return subtle.ConstantTimeCompare([]byte(raw), []byte(stored)) == 1
}

var sensitiveExtraKeys = map[string]bool{
	"rmkey": true, "sid": true, "mobile_url": true,
	"cookie": true, "cookies": true, "set_cookie": true, "phpsessid": true, "cf_clearance": true,
	"token": true, "secret": true, "auth": true, "authorization": true, "bearer": true,
	"client_secret": true, "refresh_token": true, "passcode": true, "pass_code": true, "private_key": true, "access_key": true,
	"password": true, "passwd": true, "pwd": true, "apikey": true, "api_key": true, "api-key": true, "x-api-key": true, "access_token": true,
	"credential": true, "session_id": true,
}

func isSensitiveKey(k string) bool {
	lk := strings.ToLower(strings.TrimSpace(k))
	if lk == "token_expires_at" || lk == "tokenexpiresat" {
		return false
	}
	if sensitiveExtraKeys[lk] {
		return true
	}
	return strings.Contains(lk, "cookie") || strings.Contains(lk, "secret") || strings.Contains(lk, "token") || strings.Contains(lk, "password") || strings.Contains(lk, "apikey") || strings.Contains(lk, "api_key")
}

// SanitizeURLSecrets masks embedded Basic Auth credentials and query/fragment tokens in URLs.
func SanitizeURLSecrets(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	addedScheme := false
	parseTarget := s
	if !strings.Contains(s, "://") && strings.Contains(s, "@") {
		parseTarget = "http://" + s
		addedScheme = true
	}
	u, err := url.Parse(parseTarget)
	if err != nil {
		if at := strings.LastIndexByte(s, '@'); at >= 0 {
			if sc := strings.Index(s[:at], "://"); sc >= 0 {
				s = s[:sc+3] + "<redacted>" + s[at:]
			} else {
				s = "<redacted>" + s[at:]
			}
		}
		if idx := strings.IndexByte(s, '?'); idx >= 0 {
			s = s[:idx] + "?<redacted>"
		}
		if idx := strings.IndexByte(s, '#'); idx >= 0 {
			s = s[:idx]
		}
		return s
	}
	changed := false
	if u.User != nil {
		u.User = url.User("<redacted>")
		changed = true
	}
	hadQuery := u.RawQuery != ""
	if hadQuery {
		u.RawQuery = ""
		changed = true
	}
	if u.Fragment != "" {
		u.Fragment = ""
		changed = true
	}
	if idx := strings.Index(u.Path, "/play/s/"); idx >= 0 {
		rest := u.Path[idx+len("/play/s/"):]
		parts := strings.SplitN(rest, "/", 3)
		if len(parts) >= 2 && parts[0] != "" && parts[1] != "" && (parts[0] != "<redacted>" || parts[1] != "<redacted>") {
			suffix := ""
			if len(parts) == 3 {
				suffix = "/" + parts[2]
			}
			u.Path = u.Path[:idx] + "/play/s/<redacted>/<redacted>" + suffix
			changed = true
		}
	}
	if !changed {
		return s
	}
	out := u.String()
	if addedScheme {
		out = strings.TrimPrefix(out, "http://")
	}
	if hadQuery {
		out += "?<redacted>"
	}
	return out
}

func maskValueRecursive(v any) any {
	switch tv := v.(type) {
	case map[string]any:
		return MaskExtra(tv)
	case []any:
		out := make([]any, len(tv))
		for i, it := range tv {
			out[i] = maskValueRecursive(it)
		}
		return out
	default:
		return v
	}
}

// MaskExtra returns a deep copy of extra with sensitive secret keys masked/removed
// and embedded URL credentials sanitized.
func MaskExtra(extra map[string]any) map[string]any {
	if extra == nil {
		return nil
	}
	out := make(map[string]any, len(extra))
	for k, v := range extra {
		if isSensitiveKey(k) {
			if s, ok := v.(string); ok && s != "" {
				out[k] = ""
			}
			continue
		}
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "notifywebhookurl" || lk == "notify_webhook_url" || lk == "notifymuseurl" || lk == "notify_muse_url" || lk == "external_share_url" || lk == "webhookurl" || lk == "webhook_url" {
			if s, ok := v.(string); ok && s != "" {
				out[k] = SanitizeEndpointURL(s)
				continue
			}
		}
		if lk == "webhookurls" || lk == "webhook_urls" {
			switch tv := v.(type) {
			case []any:
				arr := make([]any, len(tv))
				for i, it := range tv {
					if s, ok := it.(string); ok && s != "" {
						arr[i] = SanitizeEndpointURL(s)
					} else {
						arr[i] = it
					}
				}
				out[k] = arr
				continue
			case []string:
				arr := make([]string, len(tv))
				for i, s := range tv {
					if s != "" {
						arr[i] = SanitizeEndpointURL(s)
					}
				}
				out[k] = arr
				continue
			}
		}
		if isURLSecretKey(k) {
			if s, ok := v.(string); ok && s != "" {
				out[k] = SanitizeURLSecrets(s)
				continue
			}
		}
		out[k] = maskValueRecursive(v)
	}
	return out
}

// MaskPipelineSecrets returns a copy of p with secret keys removed from PluginOverrides,
// Modules, and Workflow node/modifier configs.
func MaskPipelineSecrets(p Pipeline) Pipeline {
	if len(p.PluginOverrides) > 0 {
		ov := make(map[string]map[string]any, len(p.PluginOverrides))
		for k, v := range p.PluginOverrides {
			ov[k] = MaskExtra(v)
		}
		p.PluginOverrides = ov
	}
	if len(p.Modules) > 0 {
		mods := make([]TaskModule, len(p.Modules))
		for i, m := range p.Modules {
			m.Config = MaskExtra(m.Config)
			mods[i] = m
		}
		p.Modules = mods
	}
	if p.Workflow != nil {
		wfCopy := *p.Workflow
		if len(p.Workflow.Nodes) > 0 {
			nodes := make([]WorkflowNode, len(p.Workflow.Nodes))
			for i, n := range p.Workflow.Nodes {
				n.Config = MaskExtra(n.Config)
				if len(n.Modifiers) > 0 {
					ms := make([]WorkflowModifier, len(n.Modifiers))
					for j, md := range n.Modifiers {
						md.Config = MaskExtra(md.Config)
						ms[j] = md
					}
					n.Modifiers = ms
				}
				nodes[i] = n
			}
			wfCopy.Nodes = nodes
		}
		p.Workflow = &wfCopy
	}
	if p.Strm.CustomBase != "" {
		p.Strm.CustomBase = SanitizeURLSecrets(p.Strm.CustomBase)
	}
	if p.Strm.OverrideServer != "" {
		p.Strm.OverrideServer = SanitizeURLSecrets(p.Strm.OverrideServer)
	}
	return p
}

// SanitizeEndpointURL strips userinfo, query, and path tokens from webhook/notification endpoints.
func SanitizeEndpointURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "<redacted>"
	}
	return u.Scheme + "://" + u.Host + "/<redacted>"
}

// SanitizeSystemSettings returns a copy of sys with all secrets and sensitive endpoint URLs redacted.
// secretPlaceholder is used for non-empty secret fields (e.g. "[REDACTED]" for diagnostics, "" for API/MCP).
func SanitizeSystemSettings(sys SystemSettings, secretPlaceholder string) SystemSettings {
	redact := func(v string) string {
		if strings.TrimSpace(v) == "" {
			return ""
		}
		return secretPlaceholder
	}
	sys.AdminPassword = ""
	sys.WebhookToken = "[REDACTED]"
	sys.TmdbAPIKey = redact(sys.TmdbAPIKey)
	sys.BangumiToken = redact(sys.BangumiToken)
	sys.FanartAPIKey = redact(sys.FanartAPIKey)
	sys.MetaAIAPIKey = redact(sys.MetaAIAPIKey)
	sys.TgBridgeToken = redact(sys.TgBridgeToken)
	sys.TgIngestSecret = redact(sys.TgIngestSecret)
	sys.NotifyTGBotToken = redact(sys.NotifyTGBotToken)
	sys.ProxyURL = SanitizeURLSecrets(sys.ProxyURL)
	sys.TmdbAPIBaseURL = SanitizeURLSecrets(sys.TmdbAPIBaseURL)
	sys.TmdbImgBaseURL = SanitizeURLSecrets(sys.TmdbImgBaseURL)
	sys.TgBridgeURL = SanitizeURLSecrets(sys.TgBridgeURL)
	sys.MetaAIBaseURL = SanitizeURLSecrets(sys.MetaAIBaseURL)
	sys.MetaAIProxyURL = SanitizeURLSecrets(sys.MetaAIProxyURL)
	sys.NotifyWebhookURL = SanitizeEndpointURL(sys.NotifyWebhookURL)
	sys.NotifyMuseURL = SanitizeEndpointURL(sys.NotifyMuseURL)
	return sys
}

// IsRedactedPlaceholder reports whether raw is empty or a masking placeholder.
func IsRedactedPlaceholder(raw string) bool {
	return isRedactedPlaceholder(raw)
}

func isRedactedPlaceholder(raw string) bool {
	t := strings.TrimSpace(raw)
	if t == "" {
		return true
	}
	low := strings.ToLower(t)
	return low == "<redacted>" || strings.HasPrefix(low, "[redacted")
}

func isURLSecretKey(k string) bool {
	lk := strings.ToLower(strings.TrimSpace(k))
	return strings.Contains(lk, "proxyurl") || strings.Contains(lk, "proxy_url") ||
		lk == "host" || lk == "public_url" || lk == "publicurl" ||
		lk == "upstream" || lk == "url" || lk == "custombase" || lk == "overrideserver" ||
		lk == "aibaseurl" || lk == "ai_base_url" ||
		lk == "metaaibaseurl" || lk == "meta_ai_base_url" ||
		lk == "metaaiproxyurl" || lk == "meta_ai_proxy_url" ||
		lk == "cfsolverurl" || lk == "cf_solver_url" ||
		lk == "tmdbapibaseurl" || lk == "tmdb_api_base_url" ||
		lk == "tmdbimgbaseurl" || lk == "tmdb_img_base_url" ||
		lk == "webhookurl" || lk == "webhook_url" || lk == "webhookurls" || lk == "webhook_urls" ||
		lk == "mirrorurl" || lk == "mirror_url" ||
		lk == "tgbridgeurl" || lk == "tg_bridge_url" ||
		lk == "notifywebhookurl" || lk == "notify_webhook_url" ||
		lk == "notifymuseurl" || lk == "notify_muse_url" ||
		lk == "endpoint" || lk == "baseurl" || lk == "base_url" ||
		lk == "api_base" || lk == "account_base" || lk == "web_api_base" ||
		lk == "login_api_base" || lk == "external_share_url"
}

// ShouldPreserveURL reports whether curVal is a masked/redacted form of prevVal that must not overwrite it.
func ShouldPreserveURL(prevVal, curVal string) bool {
	return shouldPreserveURL(prevVal, curVal)
}

// ContainsRedactedURLMarker reports whether raw contains any redacted URL placeholder (raw or percent-encoded).
func ContainsRedactedURLMarker(raw string) bool {
	return containsRedactedURLMarker(raw)
}

func containsRedactedURLMarker(raw string) bool {
	low := strings.ToLower(raw)
	return strings.Contains(low, "<redacted>") ||
		strings.Contains(low, "%3credacted%3e") ||
		strings.Contains(low, "[redacted") ||
		strings.Contains(low, "%5bredacted")
}

func shouldPreserveURL(prevVal, curVal string) bool {
	if strings.TrimSpace(prevVal) == "" {
		return false
	}
	if containsRedactedURLMarker(curVal) {
		return true
	}
	return curVal == SanitizeURLSecrets(prevVal) || curVal == SanitizeEndpointURL(prevVal)
}

func scrubDanglingRedactedSlice(key string, list []any) []any {
	urlKey := isURLSecretKey(key)
	out := make([]any, 0, len(list))
	for _, it := range list {
		switch tv := it.(type) {
		case map[string]any:
			scrubDanglingRedacted(tv)
			out = append(out, tv)
		case []any:
			out = append(out, scrubDanglingRedactedSlice(key, tv))
		case string:
			if urlKey && containsRedactedURLMarker(tv) {
				continue
			}
			out = append(out, tv)
		default:
			out = append(out, it)
		}
	}
	return out
}

func scrubDanglingRedacted(m map[string]any) {
	for k, v := range m {
		switch tv := v.(type) {
		case map[string]any:
			scrubDanglingRedacted(tv)
		case []any:
			m[k] = scrubDanglingRedactedSlice(k, tv)
		case []string:
			if isURLSecretKey(k) {
				cleaned := make([]string, 0, len(tv))
				for _, s := range tv {
					if containsRedactedURLMarker(s) {
						continue
					}
					cleaned = append(cleaned, s)
				}
				m[k] = cleaned
			}
		case string:
			if isSensitiveKey(k) && isRedactedPlaceholder(tv) {
				m[k] = ""
			} else if isURLSecretKey(k) && containsRedactedURLMarker(tv) {
				m[k] = ""
			}
		}
	}
}

func mergeRedactedURLSlice(prevSlice, curSlice []any) []any {
	out := make([]any, 0, len(curSlice))
	used := make([]bool, len(prevSlice))
	resolved := make([]string, len(curSlice))
	isResolved := make([]bool, len(curSlice))

	matchesMasked := func(ps, cs string) bool {
		if cs == "" || ps == "" {
			return false
		}
		if cs == SanitizeEndpointURL(ps) || cs == SanitizeURLSecrets(ps) {
			return true
		}
		return sameURLOrigin(ps, cs) && shouldPreserveURL(ps, cs)
	}

	// Phase 1: match same-index entries first so multiple webhooks on the same host keep distinct secrets.
	for i, cv := range curSlice {
		cs, ok := cv.(string)
		if !ok || !containsRedactedURLMarker(cs) {
			continue
		}
		if i < len(prevSlice) {
			if ps, okP := prevSlice[i].(string); okP && ps != "" && matchesMasked(ps, cs) {
				resolved[i] = ps
				isResolved[i] = true
				used[i] = true
			}
		}
	}

	// Phase 2: build FIFO index queues for remaining prevSlice entries keyed by masked forms.
	// Storing indices avoids consuming the same secret twice when masked formats are mixed.
	byMasked := make(map[string][]int, len(prevSlice)*2)
	for i, pv := range prevSlice {
		if used[i] {
			continue
		}
		ps, ok := pv.(string)
		if !ok || strings.TrimSpace(ps) == "" {
			continue
		}
		m1 := SanitizeEndpointURL(ps)
		m2 := SanitizeURLSecrets(ps)
		if m1 != "" {
			byMasked[m1] = append(byMasked[m1], i)
		}
		if m2 != "" && m2 != m1 {
			byMasked[m2] = append(byMasked[m2], i)
		}
	}
	popMasked := func(cs string) (string, bool) {
		q := byMasked[cs]
		for len(q) > 0 {
			idx := q[0]
			q = q[1:]
			if used[idx] {
				continue
			}
			used[idx] = true
			byMasked[cs] = q
			if ps, ok := prevSlice[idx].(string); ok {
				return ps, true
			}
		}
		byMasked[cs] = q
		return "", false
	}

	for i, cv := range curSlice {
		cs, ok := cv.(string)
		if !ok {
			out = append(out, cv)
			continue
		}
		if isResolved[i] {
			out = append(out, resolved[i])
			continue
		}
		if orig, okM := popMasked(cs); okM {
			out = append(out, orig)
			continue
		}
		if containsRedactedURLMarker(cs) {
			// Unmatched redacted placeholder must never be persisted.
			continue
		}
		out = append(out, cs)
	}
	return out
}

// MergeExtraSecrets preserves existing secret keys in Extra when incoming omits, blanks, or redacts them.
func MergeExtraSecrets(prev, cur map[string]any) map[string]any {
	return MergeExtraSecretsRecursive(prev, cur)
}

// MergeExtraSecretsRecursive recursively merges maps while preserving existing secrets and
// preventing redacted URL/secret placeholders from overwriting stored credentials.
func MergeExtraSecretsRecursive(prev, cur map[string]any) map[string]any {
	if prev == nil && cur == nil {
		return nil
	}
	out := make(map[string]any, len(cur)+len(prev))
	for k, v := range cur {
		out[k] = v
	}
	for k, pv := range prev {
		cv, exists := out[k]
		if pm, ok := pv.(map[string]any); ok {
			if cm, ok2 := cv.(map[string]any); ok2 {
				out[k] = MergeExtraSecretsRecursive(pm, cm)
				continue
			}
			if !exists || cv == nil {
				if sub := MergeExtraSecretsRecursive(pm, nil); len(sub) > 0 {
					out[k] = sub
				}
				continue
			}
		}
		if isURLSecretKey(k) {
			if ps, ok := pv.(string); ok && ps != "" {
				if cs, ok2 := cv.(string); ok2 && shouldPreserveURL(ps, cs) {
					out[k] = ps
					continue
				}
			}
			if pSlice, ok := pv.([]any); ok {
				if cSlice, ok2 := cv.([]any); ok2 {
					out[k] = mergeRedactedURLSlice(pSlice, cSlice)
					continue
				}
			}
			if pStrs, ok := pv.([]string); ok {
				pAny := make([]any, len(pStrs))
				for i, s := range pStrs {
					pAny[i] = s
				}
				if cSlice, ok2 := cv.([]any); ok2 {
					out[k] = mergeRedactedURLSlice(pAny, cSlice)
					continue
				}
			}
		}
		if !isSensitiveKey(k) {
			continue
		}
		if !exists || cv == nil || isRedactedPlaceholder(fmt.Sprint(cv)) {
			out[k] = pv
		}
	}
	// Recursively strip any dangling redacted URL/secret placeholders even if prev lacked the key.
	scrubDanglingRedacted(out)
	return out
}

// stripRedactedExtraValues removes redacted placeholders from a fresh extra map while keeping newly entered plaintext credentials.
func stripRedactedExtraValues(cur map[string]any) map[string]any {
	if cur == nil {
		return nil
	}
	out := make(map[string]any, len(cur))
	for k, v := range cur {
		switch tv := v.(type) {
		case map[string]any:
			out[k] = stripRedactedExtraValues(tv)
		case []any:
			if isURLSecretKey(k) {
				cleaned := make([]any, 0, len(tv))
				for _, elem := range tv {
					if es, ok := elem.(string); ok && containsRedactedURLMarker(es) {
						continue
					}
					cleaned = append(cleaned, elem)
				}
				out[k] = cleaned
			} else {
				out[k] = tv
			}
		case []string:
			if isURLSecretKey(k) {
				cleaned := make([]string, 0, len(tv))
				for _, es := range tv {
					if containsRedactedURLMarker(es) {
						continue
					}
					cleaned = append(cleaned, es)
				}
				out[k] = cleaned
			} else {
				out[k] = tv
			}
		case string:
			if isSensitiveKey(k) && isRedactedPlaceholder(tv) {
				continue
			}
			if isURLSecretKey(k) && containsRedactedURLMarker(strings.ToLower(strings.TrimSpace(tv))) {
				out[k] = ""
				continue
			}
			out[k] = tv
		default:
			out[k] = v
		}
	}
	return out
}

// FormatBytes renders bytes as concise human text.
func FormatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit && exp < 4; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

// DriverLabel maps internal driver type to readable Chinese name.
func DriverLabel(t string) string {
	switch t {
	case "local":
		return "本地存储"
	case "openlist":
		return "OpenList"
	case "webdav":
		return "WebDAV"
	case "pan123_oauth", "pan123":
		return "123 云盘"
	case "guangya":
		return "光鸭云盘"
	default:
		return "未支持驱动"
	}
}

func (d *DB) seedDefaults() error {
	var count int
	if err := d.sql.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = 1`).Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		if _, err := d.sql.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES(1, ?)`, nowISO()); err != nil {
			return err
		}
	}

	// Ensure default system settings exist with generated secrets.
	if _, ok, err := d.GetKVRaw("system", "settings"); err != nil {
		return err
	} else if !ok {
		sys := DefaultSystemSettings()
		sys.WebhookToken = "wh_" + randomHex(8)
		if err := d.SetKV("system", "settings", sys); err != nil {
			return err
		}
	}

	// Ensure default MediaWarp settings exist with a random HMAC secret.
	if _, ok, err := d.GetKVRaw("mediawarp", "settings"); err != nil {
		return err
	} else if !ok {
		mw := DefaultMediaWarpSettings()
		mw.SignSecret = "mw_" + randomHex(16)
		if err := d.SetKV("mediawarp", "settings", mw); err != nil {
			return err
		}
	}

	// Seed or refresh metadata of the 13 built-in plugins (4 media plugins + 9 STRM/sync rule plugins).
	if err := d.EnsureDefaultPlugins(); err != nil {
		return err
	}

	// Gently upgrade untouched legacy ext_name default ({stem}.strm -> {short}{(,cloud,)}.strm)
	// only when the plugin is still disabled so user-customized configs are never modified.
	var extNameCfgRaw string
	var extNameEnabled int
	if err := d.sql.QueryRow(`SELECT enabled, config_json FROM plugins WHERE id='ext_name'`).Scan(&extNameEnabled, &extNameCfgRaw); err == nil && extNameEnabled == 0 {
		var cfg map[string]any
		if json.Unmarshal([]byte(extNameCfgRaw), &cfg) == nil {
			if pat, _ := cfg["pattern"].(string); strings.TrimSpace(pat) == "{stem}.strm" {
				cfg["pattern"] = "{short}{(,cloud,)}.strm"
				if upgraded, merr := json.Marshal(cfg); merr == nil {
					_, _ = d.sql.Exec(`UPDATE plugins SET config_json=?, updated_at=? WHERE id='ext_name' AND enabled=0`, string(upgraded), nowISO())
				}
			}
		}
	}

	// Ensure at least one default local storage exists (rooted under db parent/media).
	var sCount int
	if err := d.sql.QueryRow(`SELECT COUNT(*) FROM storages`).Scan(&sCount); err != nil {
		return err
	}
	if sCount == 0 {
		defaultRoot := filepath.Join(filepath.Dir(d.path), "media")
		_ = os.MkdirAll(defaultRoot, 0o755)
		cfg := StorageConfig{RootPath: defaultRoot, Host: "本地目录"}
		raw, _ := json.Marshal(cfg)
		_, err := d.sql.Exec(
			`INSERT OR IGNORE INTO storages(id,name,driver_type,config_json,enabled,health_state,last_ping_ms,used_pct,used_label,mount_guard,last_error,updated_at) VALUES(?,?,?,?,1,'online',1,12,'已就绪',0,'',?)`,
			"local-default", "本地存储", "local", string(raw), nowISO(),
		)
		if err != nil {
			return err
		}
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (d *DB) GetKVRaw(ns, key string) (string, bool, error) {
	var val string
	err := d.conn().QueryRow(`SELECT value_json FROM kv_config WHERE namespace=? AND key=?`, ns, key).Scan(&val)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

func (d *DB) SetKV(ns, key string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = d.conn().Exec(
		`INSERT INTO kv_config(namespace,key,value_json,updated_at) VALUES(?,?,?,?)
		 ON CONFLICT(namespace,key) DO UPDATE SET value_json=excluded.value_json, updated_at=excluded.updated_at`,
		ns, key, string(raw), nowISO(),
	)
	if err == nil && ns == "system" && key == "settings" {
		if d.tx != nil {
			d.sysDirty = true
		} else {
			d.InvalidateSystemSettingsCache()
		}
	}
	return err
}

// InvalidateSystemSettingsCache clears the in-memory SystemSettings snapshot cache.
func (d *DB) InvalidateSystemSettingsCache() {
	if d == nil {
		return
	}
	d.sysCacheMu.Lock()
	d.sysCacheValid = false
	d.sysCacheGen++
	d.sysCacheMu.Unlock()
}

func (d *DB) GetSystemSettings() (SystemSettings, error) {
	var startGen uint64
	if d.tx == nil {
		d.sysCacheMu.RLock()
		if d.sysCacheValid {
			cached := d.sysCache
			d.sysCacheMu.RUnlock()
			return cloneSystemSettings(cached), nil
		}
		startGen = d.sysCacheGen
		d.sysCacheMu.RUnlock()
	}
	out := DefaultSystemSettings()
	raw, ok, err := d.GetKVRaw("system", "settings")
	if err != nil || !ok {
		return out, err
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return out, fmt.Errorf("system settings json corrupted: %w", err)
	}
	if out.DefaultScanConc <= 0 {
		out.DefaultScanConc = 3
	}
	if out.DefaultSubConc <= 0 {
		out.DefaultSubConc = 2
	}
	if out.DefaultDelayMs < 0 {
		out.DefaultDelayMs = 0
	}
	if out.DefaultMaxDeletePct <= 0 {
		out.DefaultMaxDeletePct = 30
	}
	if out.DefaultMinFileCount <= 0 {
		out.DefaultMinFileCount = 100
	}
	if out.DefaultGraceRuns <= 0 {
		out.DefaultGraceRuns = 3
	}
	if out.MetaAITimeoutSec <= 0 {
		out.MetaAITimeoutSec = 30
	} else if out.MetaAITimeoutSec < 5 {
		out.MetaAITimeoutSec = 5
	} else if out.MetaAITimeoutSec > 120 {
		out.MetaAITimeoutSec = 120
	}
	if d.tx == nil {
		d.sysCacheMu.Lock()
		if d.sysCacheGen == startGen {
			d.sysCache = cloneSystemSettings(out)
			d.sysCacheValid = true
		}
		d.sysCacheMu.Unlock()
	}
	return cloneSystemSettings(out), nil
}

func cloneStringSlice(in []string) []string {
	if in == nil {
		return nil
	}
	cp := make([]string, len(in))
	copy(cp, in)
	return cp
}

func clonePathMappings(in []PathMapping) []PathMapping {
	if in == nil {
		return nil
	}
	cp := make([]PathMapping, len(in))
	copy(cp, in)
	return cp
}

func cloneSystemSettings(s SystemSettings) SystemSettings {
	s.MediaExts = cloneStringSlice(s.MediaExts)
	s.CopyExts = cloneStringSlice(s.CopyExts)
	s.SubExts = cloneStringSlice(s.SubExts)
	s.ImgExts = cloneStringSlice(s.ImgExts)
	s.NfoExts = cloneStringSlice(s.NfoExts)
	s.OtherExts = cloneStringSlice(s.OtherExts)
	s.Cd2Mappings = clonePathMappings(s.Cd2Mappings)
	s.MpMappings = clonePathMappings(s.MpMappings)
	if s.DefaultSubscribeConfigs != nil {
		cpMap := make(map[string]DefaultSubscribeConfig, len(s.DefaultSubscribeConfigs))
		for k, v := range s.DefaultSubscribeConfigs {
			v.FilterGroupIDs = cloneStringSlice(v.FilterGroupIDs)
			v.SourceSites = cloneStringSlice(v.SourceSites)
			cpMap[k] = v
		}
		s.DefaultSubscribeConfigs = cpMap
	}
	return s
}

func (d *DB) SaveSystemSettings(s SystemSettings) error {
	if s.MaxRetries < 0 {
		s.MaxRetries = 0
	}
	if s.MaxRetries > 10 {
		s.MaxRetries = 10
	}
	if s.MaxStorages < 1 {
		s.MaxStorages = 1
	}
	if s.MaxStorages > 4 {
		s.MaxStorages = 4
	}
	if s.MaxTasks < 1 {
		s.MaxTasks = 1
	}
	if s.MetaAITimeoutSec <= 0 {
		s.MetaAITimeoutSec = 30
	} else if s.MetaAITimeoutSec < 5 {
		s.MetaAITimeoutSec = 5
	} else if s.MetaAITimeoutSec > 120 {
		s.MetaAITimeoutSec = 120
	}
	err := d.withTx(func(txd *DB) error {
		// Preserve existing secrets & redacted URLs if caller passes a masked/blank struct.
		prev, gerr := txd.GetSystemSettings()
		if gerr != nil {
			return fmt.Errorf("读取既有系统设置失败：%w", gerr)
		}
		{
			if isRedactedPlaceholder(s.AdminPassword) && prev.AdminPassword != "" && s.AuthEnabled {
				s.AdminPassword = prev.AdminPassword
			}
			if isRedactedPlaceholder(s.TmdbAPIKey) && prev.TmdbAPIKey != "" {
				s.TmdbAPIKey = prev.TmdbAPIKey
			}
			if isRedactedPlaceholder(s.BangumiToken) && prev.BangumiToken != "" {
				s.BangumiToken = prev.BangumiToken
			}
			if isRedactedPlaceholder(s.FanartAPIKey) && prev.FanartAPIKey != "" {
				s.FanartAPIKey = prev.FanartAPIKey
			}
			if shouldPreserveURL(prev.ProxyURL, s.ProxyURL) {
				s.ProxyURL = prev.ProxyURL
			}
			if shouldPreserveURL(prev.TgBridgeURL, s.TgBridgeURL) {
				s.TgBridgeURL = prev.TgBridgeURL
			}
			if shouldPreserveURL(prev.MetaAIBaseURL, s.MetaAIBaseURL) {
				s.MetaAIBaseURL = prev.MetaAIBaseURL
			}
			if shouldPreserveURL(prev.MetaAIProxyURL, s.MetaAIProxyURL) {
				s.MetaAIProxyURL = prev.MetaAIProxyURL
			}
			if shouldPreserveURL(prev.NotifyWebhookURL, s.NotifyWebhookURL) {
				s.NotifyWebhookURL = prev.NotifyWebhookURL
			}
			if shouldPreserveURL(prev.NotifyMuseURL, s.NotifyMuseURL) {
				s.NotifyMuseURL = prev.NotifyMuseURL
			}
			if shouldPreserveURL(prev.TmdbAPIBaseURL, s.TmdbAPIBaseURL) {
				s.TmdbAPIBaseURL = prev.TmdbAPIBaseURL
			}
			if shouldPreserveURL(prev.TmdbImgBaseURL, s.TmdbImgBaseURL) {
				s.TmdbImgBaseURL = prev.TmdbImgBaseURL
			}
			aiOriginChanged := prev.MetaAIBaseURL != "" && !sameURLOrigin(prev.MetaAIBaseURL, s.MetaAIBaseURL)
			if isRedactedPlaceholder(s.MetaAIAPIKey) && prev.MetaAIAPIKey != "" && !aiOriginChanged {
				s.MetaAIAPIKey = prev.MetaAIAPIKey
			} else if aiOriginChanged && isRedactedPlaceholder(s.MetaAIAPIKey) {
				s.MetaAIAPIKey = ""
			}
			tgOriginChanged := prev.TgBridgeURL != "" && !sameURLOrigin(prev.TgBridgeURL, s.TgBridgeURL)
			if isRedactedPlaceholder(s.TgBridgeToken) && prev.TgBridgeToken != "" && !tgOriginChanged {
				s.TgBridgeToken = prev.TgBridgeToken
			} else if tgOriginChanged && isRedactedPlaceholder(s.TgBridgeToken) {
				s.TgBridgeToken = ""
			}
			if isRedactedPlaceholder(s.TgIngestSecret) && prev.TgIngestSecret != "" {
				s.TgIngestSecret = prev.TgIngestSecret
			}
			if isRedactedPlaceholder(s.NotifyTGBotToken) && prev.NotifyTGBotToken != "" {
				s.NotifyTGBotToken = prev.NotifyTGBotToken
			}
			if isRedactedPlaceholder(s.WebhookToken) && prev.WebhookToken != "" {
				s.WebhookToken = prev.WebhookToken
			}
		}
		if isRedactedPlaceholder(s.WebhookToken) {
			s.WebhookToken = "wh_" + randomHex(8)
		}
		return txd.SetKV("system", "settings", s)
	})
	if err == nil {
		d.InvalidateSystemSettingsCache()
	}
	return err
}

func (d *DB) GetMediaWarpSettings() (MediaWarpSettings, error) {
	out := DefaultMediaWarpSettings()
	raw, ok, err := d.GetKVRaw("mediawarp", "settings")
	if err != nil || !ok {
		return out, err
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return out, fmt.Errorf("mediawarp settings json corrupted: %w", err)
	}
	var rawFields map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &rawFields) == nil {
		hasAuto := false
		for k := range rawFields {
			if strings.EqualFold(k, "baseUrlAuto") {
				hasAuto = true
				break
			}
		}
		if !hasAuto {
			normBase := strings.TrimRight(strings.TrimSpace(out.BaseURL), "/")
			out.BaseURLAuto = normBase == "" || normBase == "http://127.0.0.1:8086"
		}
	}
	if strings.TrimSpace(out.BaseURL) == "" {
		if envURL := strings.TrimRight(strings.TrimSpace(os.Getenv("CIRRO_PUBLIC_URL")), "/"); envURL != "" {
			if u, uerr := url.Parse(envURL); uerr == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
				out.BaseURL = envURL
			}
		}
	}
	if out.ProxyPort <= 0 {
		out.ProxyPort = 8097
	}
	if out.ImageCacheTTL == "" {
		out.ImageCacheTTL = "72h"
	}
	if out.SubtitleCacheTTL == "" {
		out.SubtitleCacheTTL = "2h"
	}
	if len(out.SubtitleASSStyle) == 0 {
		out.SubtitleASSStyle = DefaultSubtitleASSStyle()
	}
	if out.ImageMemMaxMB < 0 {
		out.ImageMemMaxMB = 0
	}
	if out.ImageDiskMaxMB < 0 {
		out.ImageDiskMaxMB = 0
	}
	if out.SubtitleMemMaxMB < 0 {
		out.SubtitleMemMaxMB = 0
	}
	if out.SubtitleDiskMaxMB < 0 {
		out.SubtitleDiskMaxMB = 0
	}
	return out, nil
}

func (d *DB) SaveMediaWarpSettings(s MediaWarpSettings) error {
	if s.ProxyPort <= 0 || s.ProxyPort > 65535 {
		s.ProxyPort = 8097
	}
	if s.ImageMemMaxMB < 0 {
		s.ImageMemMaxMB = 0
	}
	if s.ImageDiskMaxMB < 0 {
		s.ImageDiskMaxMB = 0
	}
	if s.SubtitleMemMaxMB < 0 {
		s.SubtitleMemMaxMB = 0
	}
	if s.SubtitleDiskMaxMB < 0 {
		s.SubtitleDiskMaxMB = 0
	}
	if s.ImageCacheTTL == "" {
		s.ImageCacheTTL = "72h"
	}
	if s.SubtitleCacheTTL == "" {
		s.SubtitleCacheTTL = "2h"
	}
	if len(s.SubtitleASSStyle) == 0 {
		s.SubtitleASSStyle = DefaultSubtitleASSStyle()
	}
	return d.withTx(func(txd *DB) error {
		prev, perr := txd.GetMediaWarpSettings()
		if perr != nil {
			return fmt.Errorf("读取既有反代配置失败：%w", perr)
		}
		if isRedactedPlaceholder(s.SignSecret) {
			s.SignSecret = prev.SignSecret
		}
		if s.SignSecret == "" {
			s.SignSecret = "mw_" + randomHex(16)
		}
		if shouldPreserveURL(prev.ProxyUpstream, s.ProxyUpstream) {
			s.ProxyUpstream = prev.ProxyUpstream
		}
		if shouldPreserveURL(prev.BaseURL, s.BaseURL) {
			s.BaseURL = prev.BaseURL
		}
		if len(prev.ProxyInstances) > 0 && len(s.ProxyInstances) > 0 {
			prevByID := make(map[string]ProxyInstance, len(prev.ProxyInstances))
			for _, pi := range prev.ProxyInstances {
				if pi.ID != "" {
					prevByID[pi.ID] = pi
				}
			}
			for i := range s.ProxyInstances {
				if ppi, ok := prevByID[s.ProxyInstances[i].ID]; ok {
					if shouldPreserveURL(ppi.Upstream, s.ProxyInstances[i].Upstream) {
						s.ProxyInstances[i].Upstream = ppi.Upstream
					}
				}
			}
		}
		return txd.SetKV("mediawarp", "settings", s)
	})
}

func (d *DB) ListMediaServers() ([]MediaServer, error) {
	raw, ok, err := d.GetKVRaw("media", "servers")
	if err != nil {
		return nil, err
	}
	if !ok {
		return []MediaServer{}, nil
	}
	var list []MediaServer
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, fmt.Errorf("解析媒体服务器列表失败：%w", err)
	}
	if list == nil {
		list = []MediaServer{}
	}
	for i := range list {
		list[i].HasAPIKey = list[i].APIKey != ""
	}
	return list, nil
}

func (d *DB) SaveMediaServers(list []MediaServer) error {
	normHost := func(h string) string {
		s := strings.TrimSpace(h)
		if u, err := url.Parse(s); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			scheme := strings.ToLower(u.Scheme)
			host := strings.ToLower(u.Hostname())
			port := u.Port()
			if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
				port = ""
			}
			hostPort := host
			if strings.Contains(host, ":") {
				hostPort = "[" + host + "]"
			}
			if port != "" {
				hostPort += ":" + port
			}
			return scheme + "://" + hostPort + strings.TrimRight(u.Path, "/")
		}
		return strings.TrimRight(strings.ToLower(s), "/")
	}
	return d.withTx(func(txd *DB) error {
		prev, perr := txd.ListMediaServers()
		if perr != nil {
			return fmt.Errorf("读取既有媒体服务器列表失败：%w", perr)
		}
		prevByID := make(map[string]MediaServer, len(prev))
		for _, s := range prev {
			if s.ID != "" {
				prevByID[s.ID] = s
			}
		}
		cleaned := make([]MediaServer, len(list))
		for i, s := range list {
			if old, ok := prevByID[s.ID]; ok {
				if shouldPreserveURL(old.Host, s.Host) {
					s.Host = old.Host
				}
				if (s.APIKey == "" || isRedactedPlaceholder(s.APIKey)) && old.APIKey != "" && normHost(old.Host) == normHost(s.Host) {
					s.APIKey = old.APIKey
				}
			}
			s.HasAPIKey = false
			cleaned[i] = s
		}
		return txd.SetKV("media", "servers", cleaned)
	})
}

// EnsureDefaultPlugins idempotently inserts any missing built-in plugins and refreshes metadata
// without overwriting existing user-configured enabled flags or plugin configs.
func (d *DB) EnsureDefaultPlugins() error {
	defaults := []PluginItem{
		{ID: "ext_audit", Name: "媒体库检查", Desc: "一键排查所选媒体库缺集、1080p/4K 重片、失效链接与未识别文件", Enabled: true, Config: map[string]any{"auditDir": ""}},
		{ID: "ext_scrape", Name: "元数据管理", Desc: "统一管理影视刮削、剧集补全、演职人员整理、备选语言回退、繁转简与剧集组规则", Enabled: true, Config: map[string]any{"source": "tmdb", "lang": "zh-CN", "tmdbApiKey": "", "tmdbApiBaseUrl": "", "tmdbImgBaseUrl": "", "bangumiToken": "", "fanartApiKey": "", "proxyUrl": "", "imageQuality": "original", "writeNfo": true, "downloadPoster": true, "downloadFanart": true, "downloadClearlogo": true, "downloadSeasonPoster": true, "downloadEpisodeThumb": true, "keepExisting": true, "maxActors": "15", "concurrency": "4", "fallbackLanguages": "zh-CN,zh-SG,zh-HK,zh-TW,ja-JP", "convertToSimplified": true, "blockNonFallbackOverview": false, "preferOriginalPoster": false, "pinyinSortTitle": false, "cleanCollectionSuffix": true, "enhancePerson": false, "mergeSeasonCast": false, "hideNoImageActors": false, "doubanFallback": true, "enableEpisodeGroup": false, "localEpisodeGroup": false, "cleanEpisodeName": true}},
		{ID: "ext_complete", Name: "刮削补全", Desc: "优先复用已有 NFO 的 TMDB/Bangumi ID，按刷新范围补缺三层 NFO、海报、Logo、剧照与缺失字段", Enabled: true, Config: map[string]any{"source": "tmdb", "lang": "zh-CN", "fillNfo": true, "fillPoster": true, "fillFanart": false, "fillClearlogo": true, "fillSeasonPoster": true, "fillEpisodeThumb": true, "fillMissingFields": true, "episodeRefreshScope": "NoOverview,NoImage", "episodeRefreshLookbackDays": "365", "cleanEpisodeName": true, "concurrency": "4"}},
		{ID: "ext_zh", Name: "元数据汉化", Desc: "多级备选语言回退 + 繁转简 + 英文类型汉化 + 番剧 Bangumi / 豆瓣补全 + 内置 AI 翻译兜底", Enabled: true, Config: map[string]any{"lang": "zh-CN", "translateTitle": true, "translatePlot": true, "translateGenre": true, "translateTagline": true, "onlyNonChinese": true, "fallbackBangumi": true, "convertToSimplified": true, "blockNonFallbackOverview": false, "doubanFallback": true, "aiFallback": false, "aiBaseUrl": "", "aiApiKey": "", "aiModel": ""}},
		// 元数据数据源（4 款独立内置插件，便于后续扩展 JAVDB / DMM / TVDB 等新源）
		{ID: "ext_meta_tmdb", Name: "TMDB", Desc: "电影与剧集主元数据来源，支持自定义 API/图片镜像地址与独立代理", Enabled: true, Config: map[string]any{"tmdbApiKey": "", "tmdbApiBaseUrl": "", "tmdbImgBaseUrl": "", "useProxy": true, "proxyUrl": ""}},
		{ID: "ext_meta_bangumi", Name: "Bangumi", Desc: "番剧与动画元数据来源，支持分集信息与中文条目补全，免令牌即可搜索公开条目", Enabled: true, Config: map[string]any{"bangumiToken": "", "useProxy": true, "proxyUrl": ""}},
		{ID: "ext_meta_douban", Name: "豆瓣", Desc: "免密钥中文影视搜索与缺失中文标题/简介补充，适合华语与热门剧集识别", Enabled: true, Config: map[string]any{"fallbackOnMissingZh": true, "useProxy": false, "proxyUrl": ""}},
		{ID: "ext_meta_fanart", Name: "Fanart.tv", Desc: "高清透明标题 Logo（ClearLogo）、横幅与艺术图补充来源，需配置个人密钥", Enabled: true, Config: map[string]any{"fanartApiKey": "", "useProxy": true, "proxyUrl": ""}},
		{ID: "ext_rewrite", Name: "STRM 内容替换", Desc: "生成 STRM 时在签名前替换 URL 或路径内容，支持普通/正则替换", Enabled: false, Config: map[string]any{"from": "", "to": "", "regex": false}},
		{ID: "ext_clean", Name: "非法文件名修正", Desc: "去除非法字符，支持 230 字节兼容性截断并保留 -poster/-thumb/.zh-CN 后缀", Enabled: false, Config: map[string]any{"replace": "_", "trim": true, "compatTruncate": true}},
		{ID: "ext_fnos", Name: "飞牛影视刷新", Desc: "任务完成后通知飞牛影视增量扫描指定媒体库目录", Enabled: true, Config: map[string]any{"debounce": "8", "host": "", "token": ""}},
		{ID: "ext_iso", Name: "Infuse ISO 兼容", Desc: "将蓝光原盘镜像输出为 .iso.strm，避免签名参数干扰 Infuse 识别", Enabled: true, Config: map[string]any{"suffix": ".iso.strm", "stripSignQuery": true}},
		{ID: "ext_skip", Name: "文件名关键词过滤", Desc: "支持过滤/筛选双模式与正则匹配，作用于目录、视频和附属文件", Enabled: true, Config: map[string]any{"mode": "exclude", "words": "预告片, 花絮, Sample, 广告, QQ群", "useRegex": false}},
		{ID: "ext_name", Name: "STRM 重命名", Desc: "缩短冗长影视文件名并在末尾追加网盘名称（如 龙门镖局S01E01(123pan).strm），支持自定义模板与内置 AI 乱名识别", Enabled: false, Config: map[string]any{"pattern": "{short}{(,cloud,)}.strm", "cloudLabel": "", "maxTitleLen": "24", "stripEnglishAlias": true, "useAi": false}},
		{ID: "ext_delay", Name: "任务请求延时", Desc: "在列举目录与复制文件后加入随机延时（失败同样延时），降低网盘风控", Enabled: true, Config: map[string]any{"minMs": "180", "maxMs": "420"}},
		{ID: "ext_scan", Name: "高级扫描过滤设置", Desc: "覆盖全局媒体后缀、伴随后缀与文件大小上下限", Enabled: false, Config: map[string]any{"mediaExts": "", "copyExts": "", "minSizeMB": "0", "maxSizeMB": "0", "ignoreRegex": "(^|/)@eaDir($|/)"}},
		{ID: "ext_thumb", Name: "提取视频封面", Desc: "优先下载网盘预览图，否则自动截取视频画面保存到同目录", Enabled: false, Config: map[string]any{"preferCloudThumb": true, "ffmpegFallback": true, "sec": "12", "width": "640", "template": "{name}.jpg", "userAgent": ""}},
		// 资源搜索（7 款独立内置插件）
		{ID: "ext_src_tg", Name: "Telegram频道", Desc: "公开 Telegram 频道检索与增量监控，覆盖网盘、磁力与秒传", Enabled: true, Config: map[string]any{"mode": "", "baseUrl": "https://t.me/s", "useProxy": true, "proxyUrl": "", "monitorEnabled": true, "monitorIntervalMin": "15", "requestTimeoutSec": "10", "maxPages": "1", "tgBridgeUrl": "", "tgBridgeToken": "", "tgIngestSecret": ""}},
		{ID: "ext_src_gying", Name: "观影", Desc: "检索观影站点影视资源，支持 123盘、光鸭与磁力链接解析", Enabled: true, Config: map[string]any{"baseUrl": "https://www.hgeme.com", "username": "", "password": "", "cookie": "", "useProxy": true, "proxyUrl": "", "minIntervalSec": "3", "maxResults": "6"}},
		{ID: "ext_src_zy4k", Name: "臻影4K", Desc: "检索臻影4K光鸭与123云盘高清资源，支持每日自动签到攒积分", Enabled: true, Config: map[string]any{"baseUrl": "https://www.zy4k.com", "username": "", "password": "", "cookie": "", "autoCheckin": true, "checkinTime": "08:30", "autoUnlock": false, "maxUnlockPoints": "5", "useProxy": false, "proxyUrl": "", "minIntervalSec": "3", "maxResults": "6"}},
		{ID: "ext_src_seedhub", Name: "SeedHub", Desc: "检索 SeedHub 影视与动漫资源，支持自动验证访问并提取链接", Enabled: true, Config: map[string]any{"baseUrl": "https://sidhub.cc", "cfSolverUrl": "", "autoSolveCf": true, "cookie": "", "userAgent": "", "useProxy": true, "proxyUrl": "", "minIntervalSec": "3", "maxResults": "6"}},
		{ID: "ext_src_aipan", Name: "爱盘", Desc: "检索爱盘 4K 磁力与网盘影视资源，支持自动验证访问", Enabled: true, Config: map[string]any{"baseUrl": "https://www.aipan.me", "cfSolverUrl": "", "autoSolveCf": true, "cookie": "", "userAgent": "", "useProxy": true, "proxyUrl": "", "minIntervalSec": "2", "maxResults": "4"}},
		{ID: "ext_src_btbtlb", Name: "两个BT", Desc: "检索两个BT高清电影与剧集，提取 123盘分享与磁力链接", Enabled: true, Config: map[string]any{"baseUrl": "https://www.btbtlb.com", "useProxy": false, "proxyUrl": "", "minIntervalSec": "3", "maxResults": "6"}},
		{ID: "ext_src_nyaa", Name: "Nyaa 动漫", Desc: "检索 Nyaa 番剧与日漫磁力种子，提取做种数与文件体积", Enabled: false, Config: map[string]any{"baseUrl": "https://nyaa.si", "useProxy": true, "proxyUrl": "", "minIntervalSec": "3", "maxResults": "12"}},
	}
	for _, p := range defaults {
		raw, _ := json.Marshal(p.Config)
		_, err := d.sql.Exec(
			`INSERT INTO plugins(id, name, description, enabled, config_json, updated_at) VALUES(?,?,?,?,?,?)
			 ON CONFLICT(id) DO UPDATE SET name=excluded.name, description=excluded.description`,
			p.ID, p.Name, p.Desc, boolInt(p.Enabled), string(raw), nowISO(),
		)
		if err != nil {
			return err
		}
	}
	// Remove retired unreachable resource search plugins idempotently.
	_, _ = d.sql.Exec(`DELETE FROM plugins WHERE id IN ('ext_src_jikepan','ext_src_pansearch','ext_src_hunhepan','ext_src_erxiao')`)
	// Migrate legacy default gying baseUrl to verified hgeme mirror while preserving credentials/cookie.
	var rawGying string
	if err := d.sql.QueryRow(`SELECT config_json FROM plugins WHERE id = 'ext_src_gying'`).Scan(&rawGying); err == nil && rawGying != "" {
		var cfg map[string]any
		if json.Unmarshal([]byte(rawGying), &cfg) == nil {
			if strings.TrimRight(strings.ToLower(strDefault(cfg["baseUrl"], "")), "/") == "https://www.xn--wcv59z.com" {
				cfg["baseUrl"] = "https://www.hgeme.com"
				if b, merr := json.Marshal(cfg); merr == nil {
					_, _ = d.sql.Exec(`UPDATE plugins SET config_json=?, updated_at=? WHERE id='ext_src_gying'`, string(b), nowISO())
				}
			}
		}
	}
	return nil
}
