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
	Kind     string `json:"kind"` // folder|video|sub|other
}

// DriverDescriptor drives the frontend storage picker & dynamic form schema.
type DriverDescriptor struct {
	ID     string          `json:"id"`
	Name   string          `json:"name"`
	Sub    string          `json:"sub"`
	Auth   string          `json:"auth"` // form|oauth|qr
	Schema json.RawMessage `json:"schema"`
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

// ListDrivers returns all 12 supported storage driver descriptors.
func ListDrivers() []DriverDescriptor {
	return []DriverDescriptor{
		{ID: "local", Name: "本地 / 挂载", Sub: "含防脱盘保护", Auth: "form", Schema: json.RawMessage(`[{"k":"root_path","label":"根目录路径","type":"text"},{"k":"mount_file","label":"挂载标识文件","type":"text"}]`)},
		{ID: "openlist", Name: "OpenList", Sub: "万能聚合网关", Auth: "form", Schema: json.RawMessage(`[{"k":"host","label":"服务地址","type":"text"},{"k":"token","label":"访问令牌","type":"password"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "webdav", Name: "WebDAV", Sub: "标准协议", Auth: "form", Schema: json.RawMessage(`[{"k":"host","label":"服务地址","type":"text"},{"k":"username","label":"用户名","type":"text"},{"k":"password","label":"密码","type":"password"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "pan123", Name: "123 云盘", Sub: "开放授权 / 账号", Auth: "oauth", Schema: json.RawMessage(`[{"k":"host","label":"接口地址","type":"text"},{"k":"token","label":"AccessToken","type":"password"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "guangya", Name: "光鸭云盘", Sub: "开放平台授权", Auth: "oauth", Schema: json.RawMessage(`[{"k":"host","label":"接口地址","type":"text"},{"k":"token","label":"AccessToken","type":"password"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "quark", Name: "夸克网盘", Sub: "含 TV 端扫码", Auth: "qr", Schema: json.RawMessage(`[{"k":"token","label":"Cookie/令牌","type":"password"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "pan115", Name: "115 网盘", Sub: "App 扫码接入", Auth: "qr", Schema: json.RawMessage(`[{"k":"token","label":"Cookie/令牌","type":"password"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "cloud189", Name: "天翼云盘", Sub: "账号或扫码", Auth: "qr", Schema: json.RawMessage(`[{"k":"username","label":"账号","type":"text"},{"k":"password","label":"密码","type":"password"}]`)},
		{ID: "cmcc", Name: "移动云盘", Sub: "账号授权", Auth: "form", Schema: json.RawMessage(`[{"k":"token","label":"令牌","type":"password"}]`)},
		{ID: "xunlei", Name: "迅雷网盘", Sub: "扫码接入", Auth: "qr", Schema: json.RawMessage(`[{"k":"token","label":"令牌","type":"password"}]`)},
		{ID: "ani", Name: "番剧直链源", Sub: "ANi 类扩展", Auth: "form", Schema: json.RawMessage(`[{"k":"host","label":"订阅地址","type":"text"}]`)},
		{ID: "custom_slot", Name: "动态扩展插槽", Sub: "按驱动描述渲染", Auth: "form", Schema: json.RawMessage(`[{"k":"host","label":"接口地址","type":"text"},{"k":"token","label":"令牌","type":"password"}]`)},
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
	case "pan123":
		return NewPan123Driver(s.Config), nil
	case "guangya":
		return NewGuangyaDriver(s.Config), nil
	default:
		// Graceful fallback for extension drivers configured with a local cache or HTTP endpoint.
		if s.Config.Host != "" && strings.HasPrefix(s.Config.Host, "http") {
			return NewOpenListDriver(s.Config), nil
		}
		return nil, fmt.Errorf("driver %s requires credentials or external authorization", s.DriverType)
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
