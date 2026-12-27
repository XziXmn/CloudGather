package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// ErrMountOffline indicates a mount-guarded local directory lost its marker file.
var ErrMountOffline = errors.New("storage mount offline: marker check failed")

// Entry represents a file or directory across any storage backend.
type Entry struct {
	ID       string `json:"id"`
	FileID   string `json:"fileId,omitempty"`
	Name     string `json:"name"`
	Path     string `json:"path"`
	IsDir    bool   `json:"isDir"`
	SizeByte int64  `json:"sizeBytes"`
	Size     string `json:"size"`
	Mtime    string `json:"mtime"`
	MtimeNs  int64  `json:"mtimeNs"`
	ThumbURL string `json:"thumbUrl,omitempty"`
	Kind     string `json:"kind"` // folder|video|sub|other
}

// DriverDescriptor drives the frontend storage picker & dynamic form schema.
type DriverDescriptor struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Sub      string          `json:"sub"`
	Auth     string          `json:"auth"` // form|oauth|qr
	ReadOnly bool            `json:"readOnly,omitempty"`
	Schema   json.RawMessage `json:"schema"`
}

// IsReadOnlyDriver reports whether a driver type does not support write/rename/delete operations.
func IsReadOnlyDriver(driverType string) bool {
	switch driverType {
	case "quark_tv", "guangya", "ani":
		return true
	default:
		return false
	}
}

// Driver is the unified storage backend interface.
type Driver interface {
	Type() string
	Ping(ctx context.Context) (int64, error)
	List(ctx context.Context, relPath string) ([]Entry, error)
	Mkdir(ctx context.Context, relPath string) error
	Rename(ctx context.Context, relPath, newName string) error
	Move(ctx context.Context, srcRel, dstDirRel string) error
	Remove(ctx context.Context, relPaths []string) error
	Stat(ctx context.Context, relPath string) (Entry, error)
	OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error)
	WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error)
	ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error)
}

// ListDrivers returns all 13 SmartStrm-aligned storage driver descriptors.
func ListDrivers() []DriverDescriptor {
	return []DriverDescriptor{
		{ID: "local", Name: "本地存储", Sub: "支持实时监听与防掉盘保护", Auth: "form", Schema: json.RawMessage(`[{"k":"root_path","label":"根目录路径","type":"text"},{"k":"mount_file","label":"挂载标识文件（可选）","type":"text"}]`)},
		{ID: "openlist", Name: "OpenList", Sub: "转接各类网盘与远程资源", Auth: "form", Schema: json.RawMessage(`[{"k":"host","label":"服务地址","type":"text"},{"k":"token","label":"访问令牌","type":"password"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "webdav", Name: "WebDAV", Sub: "支持代理解析 / 直链模式", Auth: "form", Schema: json.RawMessage(`[{"k":"host","label":"服务地址","type":"text"},{"k":"username","label":"用户名","type":"text"},{"k":"password","label":"密码","type":"password"},{"k":"root_path","label":"根路径","type":"text"},{"k":"strm_mode","label":"STRM 模式（proxy 代理解析 / direct 直链）","type":"text"}]`)},
		{ID: "quark", Name: "夸克网盘", Sub: "原画代理与移动端转码 302", Auth: "form", Schema: json.RawMessage(`[{"k":"token","label":"Cookie","type":"password"},{"k":"mobile_url","label":"移动端抓包 URL（可选）","type":"text"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "quark_tv", Name: "夸克网盘 TV", Sub: "TV 端扫码登录（只读）", Auth: "qr", ReadOnly: true, Schema: json.RawMessage(`[{"k":"token","label":"授权令牌","type":"password"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "pan115", Name: "115 开放平台", Sub: "官方接口与扫码登录，可设限频", Auth: "qr", Schema: json.RawMessage(`[{"k":"token","label":"AccessToken","type":"password"},{"k":"qps","label":"访问限频（次/秒）","type":"text"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "pan123_oauth", Name: "123 云盘第三方挂载", Sub: "官方 OAuth2 授权，免开发者包", Auth: "oauth", Schema: json.RawMessage(`[{"k":"host","label":"接口地址","type":"text"},{"k":"token","label":"OAuth AccessToken","type":"password"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "pan123", Name: "123 云盘开发者", Sub: "官方开放平台接口", Auth: "oauth", Schema: json.RawMessage(`[{"k":"host","label":"接口地址","type":"text"},{"k":"token","label":"AccessToken","type":"password"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "cloud189", Name: "天翼云盘", Sub: "扫码/账号登录，支持 .cas 秒传", Auth: "qr", Schema: json.RawMessage(`[{"k":"username","label":"账号","type":"text"},{"k":"password","label":"密码","type":"password"},{"k":"cas_family","label":".cas 中转家庭共享（可选）","type":"text"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "cmcc", Name: "移动云盘", Sub: "139 邮箱 Cookie 与 .cas 秒传", Auth: "form", Schema: json.RawMessage(`[{"k":"rmkey","label":"RMKEY","type":"password"},{"k":"sid","label":"Os_SSo_Sid","type":"password"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "guangya", Name: "光鸭云盘", Sub: "OAuth 授权点播直链（只读）", Auth: "oauth", ReadOnly: true, Schema: json.RawMessage(`[{"k":"host","label":"接口地址","type":"text"},{"k":"token","label":"AccessToken","type":"password"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "xunlei", Name: "迅雷网盘", Sub: "原画优先 / 速度优先模式", Auth: "qr", Schema: json.RawMessage(`[{"k":"token","label":"授权令牌","type":"password"},{"k":"strm_mode","label":"STRM 模式（original 原画优先 / speed 速度优先）","type":"text"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "ani", Name: "ANi Open", Sub: "公益番剧直链源（只读）", Auth: "form", ReadOnly: true, Schema: json.RawMessage(`[{"k":"host","label":"接口或镜像地址","type":"text"},{"k":"root_path","label":"根路径","type":"text"}]`)},
	}
}

// OpenDriver instantiates the right driver for a stored connection.
func OpenDriver(s store.Storage) (Driver, error) {
	switch s.DriverType {
	case "local":
		return NewLocalDriver(s.Config.RootPath, s.MountGuard, s.Config.MountFile), nil
	case "openlist":
		return NewOpenListDriver(s.Config), nil
	case "webdav":
		return NewWebDAVDriver(s.Config), nil
	case "pan123", "pan123_oauth":
		return NewPan123Driver(s.Config), nil
	case "guangya":
		return NewGuangyaDriver(s.Config), nil
	case "quark":
		return NewQuarkDriver(s.Config, false), nil
	case "quark_tv":
		return NewQuarkDriver(s.Config, true), nil
	case "pan115":
		return NewPan115Driver(s.Config), nil
	case "cloud189":
		return NewCloud189Driver(s.Config), nil
	case "cmcc":
		return NewCMCCDriver(s.Config), nil
	case "xunlei":
		return NewXunleiDriver(s.Config), nil
	case "ani":
		return NewANiDriver(s.Config), nil
	default:
		if s.Config.Host != "" && strings.HasPrefix(s.Config.Host, "http") {
			return NewOpenListDriver(s.Config), nil
		}
		return nil, fmt.Errorf("未知存储驱动类型: %s", s.DriverType)
	}
}

// SafeJoin resolves relPath safely inside rootDir and blocks both lexical and symlink traversal.
func SafeJoin(rootDir, relPath string) (string, error) {
	norm := strings.ReplaceAll(relPath, "\\", "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return "", fmt.Errorf("path escapes storage root: %s", relPath)
		}
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return "", err
	}
	realRoot := absRoot
	if rr, err := filepath.EvalSymlinks(absRoot); err == nil {
		realRoot = rr
	}
	cleanRel := filepath.Clean("/" + norm)
	cleanRel = strings.TrimPrefix(cleanRel, string(filepath.Separator))
	full := filepath.Join(absRoot, filepath.FromSlash(cleanRel))
	absFull, err := filepath.Abs(full)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(absRoot, absFull)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes storage root: %s", relPath)
	}
	// Resolve symlinks on the target or nearest existing ancestor.
	probe := absFull
	suffix := ""
	for {
		if rp, err := filepath.EvalSymlinks(probe); err == nil {
			resolved := rp
			if suffix != "" {
				resolved = filepath.Join(rp, suffix)
			}
			rrel, err := filepath.Rel(realRoot, resolved)
			if err != nil || rrel == ".." || strings.HasPrefix(rrel, ".."+string(filepath.Separator)) {
				return "", fmt.Errorf("symlink escapes storage root: %s", relPath)
			}
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		if suffix == "" {
			suffix = filepath.Base(probe)
		} else {
			suffix = filepath.Join(filepath.Base(probe), suffix)
		}
		probe = parent
	}
	return absFull, nil
}

// DetectKind classifies filename into folder|video|sub|other.
func DetectKind(name string, isDir bool) string {
	if isDir {
		return "folder"
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".mkv", ".mp4", ".avi", ".mov", ".ts", ".m2ts", ".iso", ".flv", ".wmv", ".strm", ".webm":
		return "video"
	case ".srt", ".ass", ".ssa", ".vtt", ".sup":
		return "sub"
	default:
		return "other"
	}
}

func formatMtime(t time.Time) string {
	now := time.Now()
	if t.YearDay() == now.YearDay() && t.Year() == now.Year() {
		return "今天 " + t.Format("15:04")
	}
	if t.YearDay() == now.AddDate(0, 0, -1).YearDay() && t.Year() == now.AddDate(0, 0, -1).Year() {
		return "昨天 " + t.Format("15:04")
	}
	return t.Format("01-02 15:04")
}
