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
	ThumbURL  string `json:"thumbUrl,omitempty"`
	Hash      string `json:"hash,omitempty"`
	S3KeyFlag string `json:"s3KeyFlag,omitempty"`
	Kind      string `json:"kind"` // folder|video|sub|other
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

// IsReadOnlyDriver reports whether a driver type defaults to read-only when no instance config is available.
// Prefer DriverCapabilities(s) or CapabilitiesOf(drv) for accurate runtime capability checks.
func IsReadOnlyDriver(driverType string) bool {
	if !HasDriver(driverType) {
		return driverType == "guangya"
	}
	return !CapabilitiesForConfig(DriverConfig{DriverType: driverType}).CanWrite
}

// ConfigFromStorage converts a store.Storage into a decoupled DriverConfig.
func ConfigFromStorage(s store.Storage, onPersist TokenPersistFunc) DriverConfig {
	return DriverConfig{
		StorageID:      s.ID,
		DriverType:     s.DriverType,
		RootPath:       s.Config.RootPath,
		Host:           s.Config.Host,
		Username:       s.Config.Username,
		Password:       s.Config.Password,
		Token:          s.Config.Token,
		MountFile:      s.Config.MountFile,
		MountGuard:     s.MountGuard,
		TimeoutSec:     s.Config.TimeoutSec,
		PublicURL:      s.Config.PublicURL,
		Extra:          s.Config.Extra,
		OnTokenPersist: onPersist,
	}
}

// DriverCapabilities returns the live capability matrix for a stored connection.
func DriverCapabilities(s store.Storage) Capabilities {
	return CapabilitiesForConfig(ConfigFromStorage(s, nil))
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

// ListDrivers returns all registered storage driver descriptors in deterministic order.
func ListDrivers() []DriverDescriptor {
	return RegisteredDescriptors()
}

// OpenDriver instantiates the registered driver for a stored connection.
func OpenDriver(s store.Storage) (Driver, error) {
	return OpenDriverWithPersist(s, nil)
}

// OpenDriverWithPersist instantiates a registered driver with an optional token refresh callback.
func OpenDriverWithPersist(s store.Storage, onPersist TokenPersistFunc) (Driver, error) {
	return OpenDriverWithConfig(ConfigFromStorage(s, onPersist))
}

// OpenDriverWithDB instantiates a driver backed by automatic token refresh persistence into DB.
func OpenDriverWithDB(db *store.DB, s store.Storage, afterPersist ...func(storageID string)) (Driver, error) {
	if db == nil || s.ID == "" {
		return OpenDriver(s)
	}
	sid := s.ID
	return OpenDriverWithPersist(s, func(accessToken, refreshToken string, extraPatch map[string]any) error {
		cur, err := db.GetStorage(sid, true)
		if err != nil {
			return err
		}
		if accessToken != "" {
			cur.Config.Token = accessToken
		}
		if refreshToken != "" || len(extraPatch) > 0 {
			if cur.Config.Extra == nil {
				cur.Config.Extra = make(map[string]any)
			}
			if refreshToken != "" {
				cur.Config.Extra["refresh_token"] = refreshToken
			}
			for k, v := range extraPatch {
				cur.Config.Extra[k] = v
			}
		}
		if _, err := db.SaveStorage(cur); err != nil {
			return err
		}
		for _, fn := range afterPersist {
			if fn != nil {
				fn(sid)
			}
		}
		return nil
	})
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
