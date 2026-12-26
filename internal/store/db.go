package store

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

// DB wraps the SQLite WAL connection and helper methods.
type DB struct {
	sql  *sql.DB
	path string
}

// Open initializes the SQLite WAL database, applies schema migrations and seeds defaults.
func Open(path string) (*DB, error) {
	if path == "" {
		return nil, fmt.Errorf("database path is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	dsn := path + "?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)"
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

	db := &DB{sql: sqldb, path: path}
	if err := db.seedDefaults(); err != nil {
		_ = sqldb.Close()
		return nil, fmt.Errorf("seed defaults: %w", err)
	}
	return db, nil
}

// Close closes the underlying SQLite connection.
func (d *DB) Close() error {
	if d == nil || d.sql == nil {
		return nil
	}
	return d.sql.Close()
}

// Path returns the filesystem path of the SQLite database file.
func (d *DB) Path() string { return d.path }

// SQL exposes the underlying handle for backup VACUUM INTO operations.
func (d *DB) SQL() *sql.DB { return d.sql }

func nowISO() string { return time.Now().Format(time.RFC3339) }

func shortTime(iso string) string {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return iso
	}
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
		return "本地 / 挂载"
	case "openlist":
		return "OpenList"
	case "webdav":
		return "WebDAV"
	case "pan123":
		return "123 云盘"
	case "guangya":
		return "光鸭云盘"
	case "quark":
		return "夸克网盘"
	case "pan115":
		return "115 网盘"
	case "cloud189":
		return "天翼云盘"
	case "cmcc":
		return "移动云盘"
	case "xunlei":
		return "迅雷网盘"
	case "ani":
		return "番剧直链源"
	default:
		return "动态扩展插槽"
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

	// Seed the 9 built-in middleware extensions if empty.
	var pCount int
	if err := d.sql.QueryRow(`SELECT COUNT(*) FROM plugins`).Scan(&pCount); err != nil {
		return err
	}
	if pCount == 0 {
		defaults := []PluginItem{
			{ID: "ext_name", Name: "自定义链接命名规则", Desc: "按影视模板或规则重写生成的播放链接文件名", Enabled: true, Config: map[string]any{"pattern": "{stem}"}},
			{ID: "ext_clean", Name: "文件名异常字符清洗", Desc: "自动替换或移除不兼容各系统的特殊字符与多余空格", Enabled: true, Config: map[string]any{"replace": "_", "trim": true}},
			{ID: "ext_thumb", Name: "视频封面缩略图抽取", Desc: "调用系统音视频组件自动抓取封面图", Enabled: false, Config: map[string]any{"sec": "12", "width": "640"}},
			{ID: "ext_skip", Name: "跳过关键词过滤", Desc: "匹配指定关键词的文件或目录直接略过处理", Enabled: true, Config: map[string]any{"words": "预告片, 花絮, Sample"}},
			{ID: "ext_scan", Name: "高级扫描过滤规则", Desc: "组合路径正则与大小范围跳过无需扫描的子树", Enabled: false, Config: map[string]any{"regex": "(^|/)@eaDir($|/)"}},
			{ID: "ext_rewrite", Name: "链接内容正则替换", Desc: "批量替换生成链接中的旧域名或历史目录前缀", Enabled: false, Config: map[string]any{"from": "old.nas.local", "to": "media.home.lan"}},
			{ID: "ext_iso", Name: "Infuse 原盘 ISO 兼容修复", Desc: "优化蓝光原盘镜像在 Infuse 下的识别与起播体验", Enabled: true, Config: map[string]any{"mode": "保留目录结构并补充标头"}},
			{ID: "ext_delay", Name: "列举防风控延时", Desc: "在目录请求间加入随机微停顿，降低网盘限流概率", Enabled: true, Config: map[string]any{"minMs": "180", "maxMs": "420"}},
			{ID: "ext_fnos", Name: "飞牛影视自动刷新通知", Desc: "任务完成后自动向飞牛影视发送增量刷新", Enabled: true, Config: map[string]any{"debounce": "8"}},
		}
		for _, p := range defaults {
			raw, _ := json.Marshal(p.Config)
			_, err := d.sql.Exec(
				`INSERT OR IGNORE INTO plugins(id, name, description, enabled, config_json, updated_at) VALUES(?,?,?,?,?,?)`,
				p.ID, p.Name, p.Desc, boolInt(p.Enabled), string(raw), nowISO(),
			)
			if err != nil {
				return err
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
	err := d.sql.QueryRow(`SELECT value_json FROM kv_config WHERE namespace=? AND key=?`, ns, key).Scan(&val)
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
	_, err = d.sql.Exec(
		`INSERT INTO kv_config(namespace,key,value_json,updated_at) VALUES(?,?,?,?)
		 ON CONFLICT(namespace,key) DO UPDATE SET value_json=excluded.value_json, updated_at=excluded.updated_at`,
		ns, key, string(raw), nowISO(),
	)
	return err
}

func (d *DB) GetSystemSettings() (SystemSettings, error) {
	out := DefaultSystemSettings()
	raw, ok, err := d.GetKVRaw("system", "settings")
	if err != nil || !ok {
		return out, err
	}
	_ = json.Unmarshal([]byte(raw), &out)
	return out, nil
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
	if strings.TrimSpace(s.WebhookToken) == "" {
		s.WebhookToken = "wh_" + randomHex(8)
	}
	return d.SetKV("system", "settings", s)
}

func (d *DB) GetMediaWarpSettings() (MediaWarpSettings, error) {
	out := DefaultMediaWarpSettings()
	raw, ok, err := d.GetKVRaw("mediawarp", "settings")
	if err != nil || !ok {
		return out, err
	}
	_ = json.Unmarshal([]byte(raw), &out)
	if out.ProxyPort <= 0 {
		out.ProxyPort = 8097
	}
	return out, nil
}

func (d *DB) SaveMediaWarpSettings(s MediaWarpSettings) error {
	if s.SignSecret == "" {
		prev, _ := d.GetMediaWarpSettings()
		s.SignSecret = prev.SignSecret
	}
	if s.SignSecret == "" {
		s.SignSecret = "mw_" + randomHex(16)
	}
	if s.ProxyPort <= 0 || s.ProxyPort > 65535 {
		s.ProxyPort = 8097
	}
	return d.SetKV("mediawarp", "settings", s)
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
	_ = json.Unmarshal([]byte(raw), &list)
	return list, nil
}

func (d *DB) SaveMediaServers(list []MediaServer) error {
	return d.SetKV("media", "servers", list)
}
