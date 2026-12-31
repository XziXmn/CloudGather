package storage

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// LocalDriver implements high-reliability local/mounted filesystem access with anti-unmount protection.
type LocalDriver struct {
	root       string
	mountGuard bool
	mountFile  string
}

// NewLocalDriver constructs a LocalDriver anchored at root.
func NewLocalDriver(root string, mountGuard bool, mountFile string) *LocalDriver {
	if root == "" {
		root = "."
	}
	return &LocalDriver{root: root, mountGuard: mountGuard, mountFile: mountFile}
}

func (l *LocalDriver) Type() string    { return "local" }
func (l *LocalDriver) RootDir() string { return l.root }

func (l *LocalDriver) checkMount() error {
	info, err := os.Stat(l.root)
	if err != nil || !info.IsDir() {
		return ErrMountOffline
	}
	if l.mountGuard {
		mf := strings.TrimSpace(l.mountFile)
		if mf == "" {
			return ErrMountOffline
		}
		absRoot, err := filepath.Abs(l.root)
		if err != nil {
			return ErrMountOffline
		}
		markerPath, err := SafeJoin(l.root, mf)
		if err != nil || filepath.Clean(markerPath) == filepath.Clean(absRoot) {
			return ErrMountOffline
		}
		mInfo, err := os.Stat(markerPath)
		if err != nil || mInfo.IsDir() {
			return ErrMountOffline
		}
	}
	return nil
}

func (l *LocalDriver) touchesMountMarker(fullPath string) bool {
	if !l.mountGuard || strings.TrimSpace(l.mountFile) == "" {
		return false
	}
	markerPath, err := SafeJoin(l.root, l.mountFile)
	if err != nil {
		return false
	}
	cleanFull := filepath.Clean(fullPath)
	cleanMarker := filepath.Clean(markerPath)
	if fi1, e1 := os.Stat(cleanFull); e1 == nil {
		if fi2, e2 := os.Stat(cleanMarker); e2 == nil && os.SameFile(fi1, fi2) {
			return true
		}
	}
	cmpFull, cmpMarker := cleanFull, cleanMarker
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		cmpFull = strings.ToLower(cmpFull)
		cmpMarker = strings.ToLower(cmpMarker)
	}
	if cmpFull == cmpMarker {
		return true
	}
	rel, err := filepath.Rel(cmpFull, cmpMarker)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func (l *LocalDriver) Ping(ctx context.Context) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	start := time.Now()
	if err := l.checkMount(); err != nil {
		return 0, err
	}
	return maxInt64(1, time.Since(start).Milliseconds()), nil
}

func (l *LocalDriver) List(ctx context.Context, relPath string) ([]Entry, error) {
	if err := l.checkMount(); err != nil {
		return nil, err
	}
	full, err := SafeJoin(l.root, relPath)
	if err != nil {
		return nil, err
	}
	items, err := os.ReadDir(full)
	if err != nil {
		return nil, err
	}
	cleanBase := path.Clean("/" + strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"))
	if cleanBase == "/" {
		cleanBase = ""
	}
	out := make([]Entry, 0, len(items))
	for _, it := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		childRel := cleanBase + "/" + it.Name()
		if childRel == "" {
			childRel = "/" + it.Name()
		}
		var info os.FileInfo
		var isDir bool
		if it.Type()&os.ModeSymlink != 0 {
			resolved, serr := SafeJoin(l.root, childRel)
			if serr != nil {
				// Skip symlinks pointing outside storage root or dangling.
				continue
			}
			statInfo, serr := os.Stat(resolved)
			if serr != nil {
				continue
			}
			info = statInfo
			isDir = statInfo.IsDir()
		} else {
			statInfo, serr := it.Info()
			if serr != nil {
				continue
			}
			info = statInfo
			isDir = statInfo.IsDir()
		}
		sum := sha1.Sum([]byte(childRel))
		sizeStr := store.FormatBytes(info.Size())
		if isDir {
			sizeStr = "-"
		}
		out = append(out, Entry{
			ID:       "f_" + hex.EncodeToString(sum[:6]),
			FileID:   hex.EncodeToString(sum[:8]),
			Name:     it.Name(),
			Path:     childRel,
			IsDir:    isDir,
			SizeByte: info.Size(),
			Size:     sizeStr,
			Mtime:    formatMtime(info.ModTime()),
			MtimeNs:  info.ModTime().UnixNano(),
			Kind:     DetectKind(it.Name(), isDir),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func (l *LocalDriver) Mkdir(ctx context.Context, relPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := l.checkMount(); err != nil {
		return err
	}
	full, err := SafeJoin(l.root, relPath)
	if err != nil {
		return err
	}
	return os.MkdirAll(full, 0o755)
}

func (l *LocalDriver) Rename(ctx context.Context, relPath, newName string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := l.checkMount(); err != nil {
		return err
	}
	if err := ValidateSafeFilename(newName); err != nil {
		return err
	}
	trimmedRel := strings.TrimRight(strings.ReplaceAll(relPath, "\\", "/"), "/")
	if trimmedRel == "" {
		return fmt.Errorf("安全保护：禁止修改存储根目录")
	}
	src, err := SafeJoin(l.root, trimmedRel)
	if err != nil {
		return err
	}
	if absRoot, rerr := filepath.Abs(l.root); rerr == nil && src == absRoot {
		return fmt.Errorf("安全保护：禁止修改存储根目录")
	}
	if l.touchesMountMarker(src) {
		return fmt.Errorf("安全保护：禁止修改防掉盘标识文件或其父目录")
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		return err
	}
	dstRel := filepath.ToSlash(filepath.Join(filepath.Dir(filepath.FromSlash(trimmedRel)), newName))
	dst, err := SafeJoin(l.root, dstRel)
	if err != nil {
		return err
	}
	if dstInfo, derr := os.Stat(dst); derr == nil {
		if os.SameFile(srcInfo, dstInfo) {
			if filepath.Base(src) == newName {
				return nil
			}
			// Case-only rename on case-insensitive FS (Windows/macOS): hop via temporary name.
			tmp := filepath.Join(filepath.Dir(src), fmt.Sprintf(".cirro_ren_%d_%s", time.Now().UnixNano(), newName))
			if err := os.Rename(src, tmp); err != nil {
				return err
			}
			if err := os.Rename(tmp, dst); err != nil {
				_ = os.Rename(tmp, src)
				return err
			}
			return nil
		}
		return fmt.Errorf("已存在同名文件或目录：%s", newName)
	}
	return os.Rename(src, dst)
}

func (l *LocalDriver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := l.checkMount(); err != nil {
		return err
	}
	src, err := SafeJoin(l.root, strings.TrimRight(strings.ReplaceAll(srcRel, "\\", "/"), "/"))
	if err != nil {
		return err
	}
	if absRoot, rerr := filepath.Abs(l.root); rerr == nil && src == absRoot {
		return fmt.Errorf("安全保护：禁止移动存储根目录")
	}
	if l.touchesMountMarker(src) {
		return fmt.Errorf("安全保护：禁止移动防掉盘标识文件或其父目录")
	}
	dstDir, err := SafeJoin(l.root, dstDirRel)
	if err != nil {
		return err
	}
	// Disallow moving a directory into itself or any of its descendants (case-folded on Windows/macOS).
	cmpSrc, cmpDstDir := src, dstDir
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		cmpSrc = strings.ToLower(cmpSrc)
		cmpDstDir = strings.ToLower(cmpDstDir)
	}
	if rel, rerr := filepath.Rel(cmpSrc, cmpDstDir); rerr == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))) {
		return fmt.Errorf("不能将目录移动到自身或其子目录内")
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(dstDir, filepath.Base(src))
	if _, serr := os.Lstat(dst); serr == nil {
		return fmt.Errorf("目标目录已存在同名文件或目录：%s", filepath.Base(src))
	}
	return os.Rename(src, dst)
}

func (l *LocalDriver) Remove(ctx context.Context, relPaths []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := l.checkMount(); err != nil {
		return err
	}
	if err := ValidateRemovePaths(relPaths); err != nil {
		return err
	}
	absRoot, err := filepath.Abs(l.root)
	if err != nil {
		return err
	}
	for _, rp := range relPaths {
		full, err := SafeJoin(l.root, strings.TrimSpace(rp))
		if err != nil {
			return err
		}
		if full == absRoot {
			return fmt.Errorf("安全保护：禁止删除存储根目录")
		}
		if l.touchesMountMarker(full) {
			return fmt.Errorf("安全保护：禁止删除防掉盘标识文件或其父目录")
		}
		if err := os.RemoveAll(full); err != nil {
			return err
		}
	}
	return nil
}

func (l *LocalDriver) Stat(ctx context.Context, relPath string) (Entry, error) {
	if err := ctx.Err(); err != nil {
		return Entry{}, err
	}
	if err := l.checkMount(); err != nil {
		return Entry{}, err
	}
	normRel := path.Clean("/" + strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"))
	full, err := SafeJoin(l.root, normRel)
	if err != nil {
		return Entry{}, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return Entry{}, err
	}
	sum := sha1.Sum([]byte(normRel))
	szLabel := store.FormatBytes(info.Size())
	if info.IsDir() {
		szLabel = "-"
	}
	return Entry{
		ID:       "f_" + hex.EncodeToString(sum[:6]),
		FileID:   hex.EncodeToString(sum[:8]),
		Name:     info.Name(),
		Path:     normRel,
		IsDir:    info.IsDir(),
		SizeByte: info.Size(),
		Size:     szLabel,
		Mtime:    formatMtime(info.ModTime()),
		MtimeNs:  info.ModTime().UnixNano(),
		Kind:     DetectKind(info.Name(), info.IsDir()),
	}, nil
}

func (l *LocalDriver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if err := l.checkMount(); err != nil {
		return nil, 0, err
	}
	full, err := SafeJoin(l.root, relPath)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(full)
	if err != nil {
		return nil, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	if info.IsDir() {
		_ = f.Close()
		return nil, 0, fmt.Errorf("不能以文件流方式读取目录：%s", relPath)
	}
	return f, info.Size(), nil
}

func (l *LocalDriver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	if err := l.checkMount(); err != nil {
		return Entry{}, err
	}
	absRoot, err := filepath.Abs(l.root)
	if err != nil {
		return Entry{}, err
	}
	full, err := SafeJoin(l.root, relPath)
	if err != nil {
		return Entry{}, err
	}
	if filepath.Clean(full) == filepath.Clean(absRoot) {
		return Entry{}, fmt.Errorf("拒绝写入存储根目录")
	}
	if l.touchesMountMarker(full) {
		return Entry{}, fmt.Errorf("安全保护：禁止覆写防掉盘标识文件")
	}
	targetPerm := os.FileMode(0o644)
	if info, serr := os.Stat(full); serr == nil {
		if info.IsDir() {
			return Entry{}, fmt.Errorf("目标路径是目录，拒绝覆盖写入：%s", relPath)
		}
		if !overwrite {
			return l.Stat(ctx, relPath)
		}
		if info.Mode().Perm() != 0 {
			targetPerm = info.Mode().Perm()
		}
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return Entry{}, err
	}
	out, err := os.CreateTemp(filepath.Dir(full), ".cirro-*.tmp")
	if err != nil {
		return Entry{}, err
	}
	tmp := out.Name()
	if _, err := io.Copy(out, ctxReader{ctx: ctx, r: r}); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return Entry{}, err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return Entry{}, err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return Entry{}, err
	}
	if err := os.Chmod(tmp, targetPerm); err != nil {
		_ = os.Remove(tmp)
		return Entry{}, err
	}
	if err := os.Rename(tmp, full); err != nil {
		_ = os.Remove(tmp)
		return Entry{}, err
	}
	return l.Stat(ctx, relPath)
}

func (l *LocalDriver) ResolveDirectURL(ctx context.Context, relPath, fileID string) (string, time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	if err := l.checkMount(); err != nil {
		return "", 0, err
	}
	full, err := SafeJoin(l.root, relPath)
	if err != nil {
		return "", 0, err
	}
	if _, err := os.Stat(full); err != nil {
		return "", 0, err
	}
	slashPath := filepath.ToSlash(full)
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	return (&url.URL{Scheme: "file", Path: slashPath}).String(), 5 * time.Minute, nil
}

// ParseLocalFileURL decodes an RFC 8089 file:///... (or legacy file://...) URL to a native OS file path.
// It rejects credentials, query/fragment components, NUL bytes, and remote hosts (preventing Windows UNC paths).
func ParseLocalFileURL(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(trimmed), "file://") {
		return "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "file") {
		return "", false
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	p := u.Path
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		isWinDriveHost := runtime.GOOS == "windows" && len(u.Host) == 2 && u.Host[1] == ':' &&
			((u.Host[0] >= 'a' && u.Host[0] <= 'z') || (u.Host[0] >= 'A' && u.Host[0] <= 'Z'))
		if !isWinDriveHost {
			return "", false
		}
		p = u.Host + p
	}
	if strings.ContainsRune(p, '\x00') {
		return "", false
	}
	if strings.HasPrefix(p, "//") || strings.HasPrefix(p, "/\\") || strings.HasPrefix(p, "\\") {
		return "", false
	}
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' &&
		((p[1] >= 'a' && p[1] <= 'z') || (p[1] >= 'A' && p[1] <= 'Z')) && p[2] == ':' {
		p = p[1:]
	}
	if p == "" {
		return "", false
	}
	res := filepath.FromSlash(p)
	if strings.HasPrefix(res, "//") || (runtime.GOOS == "windows" && strings.HasPrefix(res, `\\`)) {
		return "", false
	}
	return res, true
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
