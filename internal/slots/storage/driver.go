package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// ErrMountOffline indicates a mount-guarded local directory lost its marker file.
var ErrMountOffline = errors.New("本地目录已掉盘：未检测到挂载标识文件，请检查硬盘或挂载状态")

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
	return driverType == "guangya"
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

// ListDrivers returns the 6 kept storage driver descriptors (base + 123pan + guangya).
func ListDrivers() []DriverDescriptor {
	return []DriverDescriptor{
		{ID: "local", Name: "本地存储", Sub: "支持实时监听与防掉盘保护", Auth: "form", Schema: json.RawMessage(`[{"k":"root_path","label":"根目录路径","type":"text"},{"k":"mount_file","label":"挂载标识文件（可选）","type":"text"}]`)},
		{ID: "openlist", Name: "OpenList", Sub: "支持账密自动登录与令牌，转接各类网盘", Auth: "form", Schema: json.RawMessage(`[{"k":"host","label":"服务地址","type":"text"},{"k":"username","label":"用户名（与令牌二选一）","type":"text"},{"k":"password","label":"密码","type":"password"},{"k":"token","label":"访问令牌（可选）","type":"password"},{"k":"public_url","label":"外网直链地址（可选）","type":"text"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "webdav", Name: "WebDAV", Sub: "支持代理解析 / 直链模式", Auth: "form", Schema: json.RawMessage(`[{"k":"host","label":"服务地址","type":"text"},{"k":"username","label":"用户名","type":"text"},{"k":"password","label":"密码","type":"password"},{"k":"root_path","label":"根路径","type":"text"},{"k":"strm_mode","label":"STRM 模式（proxy 代理解析 / direct 直链）","type":"text"}]`)},
		{ID: "pan123_oauth", Name: "123 云盘第三方挂载", Sub: "官方 OAuth2 授权，免开发者包", Auth: "oauth", Schema: json.RawMessage(`[{"k":"host","label":"接口地址","type":"text"},{"k":"token","label":"OAuth AccessToken","type":"password"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "pan123", Name: "123 云盘开发者", Sub: "填写开放平台密钥，自动刷新令牌", Auth: "oauth", Schema: json.RawMessage(`[{"k":"host","label":"接口地址","type":"text"},{"k":"client_id","label":"Client ID（可选）","type":"text"},{"k":"client_secret","label":"Client Secret（可选）","type":"password"},{"k":"token","label":"AccessToken（可选）","type":"password"},{"k":"root_path","label":"根路径","type":"text"}]`)},
		{ID: "guangya", Name: "光鸭云盘", Sub: "官方授权直链播放（只读）", Auth: "oauth", ReadOnly: true, Schema: json.RawMessage(`[{"k":"host","label":"接口地址","type":"text"},{"k":"token","label":"AccessToken","type":"password"},{"k":"root_path","label":"根路径","type":"text"}]`)},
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
	default:
		return nil, fmt.Errorf("当前版本仅支持 本地/OpenList/WebDAV/123 云盘/光鸭云盘，不支持驱动：%s", s.DriverType)
	}
}

// ValidateSafeFilename rejects empty names, dot segments, slashes, Windows illegal chars, and control characters.
func ValidateSafeFilename(name string) error {
	if name == "" || strings.TrimSpace(name) == "" || name == "." || name == ".." {
		return fmt.Errorf("文件名不能为空或为 . / ..")
	}
	for _, r := range name {
		if r < 0x20 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return fmt.Errorf("文件名包含非法字符：%s", name)
		}
	}
	return nil
}

// ValidateRemovePaths guards against deleting empty or root storage paths across all drivers.
func ValidateRemovePaths(relPaths []string) error {
	if len(relPaths) == 0 {
		return fmt.Errorf("待删除路径列表不能为空")
	}
	for _, rp := range relPaths {
		trimmed := strings.TrimSpace(strings.ReplaceAll(rp, "\\", "/"))
		if trimmed == "" || trimmed == "/" || trimmed == "." {
			return fmt.Errorf("安全保护：禁止删除存储根目录")
		}
		for _, seg := range strings.Split(trimmed, "/") {
			if seg == ".." {
				return fmt.Errorf("路径超出存储根目录范围，出于安全已拒绝删除：%s", rp)
			}
		}
		if path.Clean("/"+trimmed) == "/" {
			return fmt.Errorf("安全保护：禁止删除存储根目录")
		}
	}
	return nil
}

// SafeJoin resolves relPath safely inside rootDir and blocks both lexical and symlink traversal.
func SafeJoin(rootDir, relPath string) (string, error) {
	norm := strings.ReplaceAll(relPath, "\\", "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return "", fmt.Errorf("路径超出存储根目录范围，出于安全已拒绝访问：%s", relPath)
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
		return "", fmt.Errorf("路径超出存储根目录范围，出于安全已拒绝访问：%s", relPath)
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
				return "", fmt.Errorf("符号链接超出存储根目录范围，出于安全已拒绝访问：%s", relPath)
			}
			break
		}
		if info, lerr := os.Lstat(probe); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("检测到悬空符号链接，出于安全已拒绝访问：%s", relPath)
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
	case ".mkv", ".mp4", ".avi", ".mov", ".ts", ".m2ts", ".iso", ".flv", ".wmv", ".strm", ".webm", ".rmvb":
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
