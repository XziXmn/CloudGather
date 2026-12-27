package storage

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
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

func (l *LocalDriver) Type() string { return "local" }

func (l *LocalDriver) checkMount() error {
	info, err := os.Stat(l.root)
	if err != nil || !info.IsDir() {
		return ErrMountOffline
	}
	if l.mountGuard && strings.TrimSpace(l.mountFile) != "" {
		markerPath, err := SafeJoin(l.root, l.mountFile)
		if err != nil {
			return ErrMountOffline
		}
		if _, err := os.Stat(markerPath); err != nil {
			return ErrMountOffline
		}
	}
	return nil
}

func (l *LocalDriver) Ping(ctx context.Context) (int64, error) {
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
	cleanBase := strings.TrimSuffix("/"+strings.TrimPrefix(strings.ReplaceAll(relPath, "\\", "/"), "/"), "/")
	out := make([]Entry, 0, len(items))
	for _, it := range items {
		info, err := it.Info()
		if err != nil {
			continue
		}
		childRel := cleanBase + "/" + it.Name()
		if childRel == "" {
			childRel = "/" + it.Name()
		}
		sum := sha1.Sum([]byte(childRel))
		sizeStr := store.FormatBytes(info.Size())
		if it.IsDir() {
			sub, _ := os.ReadDir(filepath.Join(full, it.Name()))
			sizeStr = fmt.Sprintf("%d 项", len(sub))
		}
		out = append(out, Entry{
			ID:       "f_" + hex.EncodeToString(sum[:6]),
			FileID:   hex.EncodeToString(sum[:8]),
			Name:     it.Name(),
			Path:     childRel,
			IsDir:    it.IsDir(),
			SizeByte: info.Size(),
			Size:     sizeStr,
			Mtime:    formatMtime(info.ModTime()),
			MtimeNs:  info.ModTime().UnixNano(),
			Kind:     DetectKind(it.Name(), it.IsDir()),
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
	if err := l.checkMount(); err != nil {
		return err
	}
	if strings.ContainsAny(newName, `/\`) || newName == "" || newName == "." || newName == ".." {
		return fmt.Errorf("invalid target name: %s", newName)
	}
	src, err := SafeJoin(l.root, relPath)
	if err != nil {
		return err
	}
	if absRoot, rerr := filepath.Abs(l.root); rerr == nil && src == absRoot {
		return fmt.Errorf("refusing to modify storage root directory")
	}
	dstRel := filepath.ToSlash(filepath.Join(filepath.Dir(relPath), newName))
	dst, err := SafeJoin(l.root, dstRel)
	if err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil && src != dst {
		return fmt.Errorf("target already exists: %s", newName)
	}
	return os.Rename(src, dst)
}

func (l *LocalDriver) Move(ctx context.Context, srcRel, dstDirRel string) error {
	if err := l.checkMount(); err != nil {
		return err
	}
	src, err := SafeJoin(l.root, srcRel)
	if err != nil {
		return err
	}
	if absRoot, rerr := filepath.Abs(l.root); rerr == nil && src == absRoot {
		return fmt.Errorf("refusing to modify storage root directory")
	}
	dstDir, err := SafeJoin(l.root, dstDirRel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	return os.Rename(src, filepath.Join(dstDir, filepath.Base(src)))
}

func (l *LocalDriver) Remove(ctx context.Context, relPaths []string) error {
	if err := l.checkMount(); err != nil {
		return err
	}
	absRoot, err := filepath.Abs(l.root)
	if err != nil {
		return err
	}
	for _, rp := range relPaths {
		trimmed := strings.TrimSpace(rp)
		if trimmed == "" || trimmed == "/" || trimmed == "." {
			return fmt.Errorf("refusing to remove storage root directory")
		}
		full, err := SafeJoin(l.root, trimmed)
		if err != nil {
			return err
		}
		if full == absRoot {
			return fmt.Errorf("refusing to remove storage root directory")
		}
		if err := os.RemoveAll(full); err != nil {
			return err
		}
	}
	return nil
}

func (l *LocalDriver) Stat(ctx context.Context, relPath string) (Entry, error) {
	if err := l.checkMount(); err != nil {
		return Entry{}, err
	}
	full, err := SafeJoin(l.root, relPath)
	if err != nil {
		return Entry{}, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return Entry{}, err
	}
	sum := sha1.Sum([]byte(relPath))
	return Entry{
		ID:       "f_" + hex.EncodeToString(sum[:6]),
		FileID:   hex.EncodeToString(sum[:8]),
		Name:     info.Name(),
		Path:     relPath,
		IsDir:    info.IsDir(),
		SizeByte: info.Size(),
		Size:     store.FormatBytes(info.Size()),
		Mtime:    formatMtime(info.ModTime()),
		MtimeNs:  info.ModTime().UnixNano(),
		Kind:     DetectKind(info.Name(), info.IsDir()),
	}, nil
}

func (l *LocalDriver) OpenRead(ctx context.Context, relPath string) (io.ReadCloser, int64, error) {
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
	return f, info.Size(), nil
}

func (l *LocalDriver) WriteStream(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool) (Entry, error) {
	if err := l.checkMount(); err != nil {
		return Entry{}, err
	}
	full, err := SafeJoin(l.root, relPath)
	if err != nil {
		return Entry{}, err
	}
	if !overwrite {
		if _, err := os.Stat(full); err == nil {
			return l.Stat(ctx, relPath)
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
	if _, err := io.Copy(out, r); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return Entry{}, err
	}
	if err := out.Close(); err != nil {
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
	full, err := SafeJoin(l.root, relPath)
	if err != nil {
		return "", 0, err
	}
	if _, err := os.Stat(full); err != nil {
		return "", 0, err
	}
	return "file://" + filepath.ToSlash(full), 5 * time.Minute, nil
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
