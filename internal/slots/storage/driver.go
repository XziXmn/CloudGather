package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
	"golang.org/x/sync/singleflight"
)

// ErrMountOffline indicates a mount-guarded local directory lost its marker file.
var ErrMountOffline = errors.New("本地目录已掉盘：未检测到挂载标识文件，请检查硬盘或挂载状态")

// ErrAlreadyExists indicates WriteStream skipped writing because overwrite=false and the destination exists.
var ErrAlreadyExists = errors.New("目标文件已存在，未启用覆盖已跳过写入")

// ErrShortWrite indicates the source stream byte count did not match the declared expected size.
var ErrShortWrite = errors.New("写入字节数与预期大小不一致，已拒绝覆盖目标文件")

// ErrContentMismatch indicates the remote target returned a content digest conflicting with the uploaded stream.
var ErrContentMismatch = errors.New("目标内容摘要与本次上传流不一致")

// ErrPreconditionFailed indicates a conditional overwrite was aborted because the target changed concurrently.
var ErrPreconditionFailed = errors.New("目标文件在上传期间已被并发更新，已拒绝条件覆盖")

// WritePrecondition carries optional version-binding and content verification hooks for safe remote writes.
type WritePrecondition struct {
	ExpectTargetVersion bool
	ExpectedFileID      string
	ExpectedSize        int64
	ExpectedMtimeNs     int64
	ExpectedHash        string
	VerifyContent       func(Entry) error
}

// ConditionalWriter is an optional driver capability enforcing version preconditions and
// content verification before committing or deleting backup copies of overwritten targets.
type ConditionalWriter interface {
	WriteStreamConditional(ctx context.Context, relPath string, size int64, r io.Reader, overwrite bool, precond WritePrecondition) (Entry, error)
}

// strictSizeReader wraps an io.Reader to count transferred bytes and reject short/overlong EOF
// whenever expected >= 0. expected < 0 disables exact-length enforcement while still counting bytes.
type strictSizeReader struct {
	r        io.Reader
	expected int64
	written  int64
	shortErr error
	mu       sync.Mutex
}

func newStrictSizeReader(r io.Reader, expected int64) *strictSizeReader {
	return &strictSizeReader{r: r, expected: expected}
}

func (s *strictSizeReader) Read(p []byte) (int, error) {
	s.mu.Lock()
	expected := s.expected
	written := s.written
	r := s.r
	s.mu.Unlock()

	if expected >= 0 {
		rem := expected - written
		if rem <= 0 {
			var probe [1]byte
			pn, perr := r.Read(probe[:])
			if pn > 0 {
				se := fmt.Errorf("%w: 预期 %d 字节，但底层流仍有未读数据", ErrShortWrite, expected)
				s.mu.Lock()
				s.shortErr = se
				s.mu.Unlock()
				return 0, se
			}
			if perr != nil && perr != io.EOF {
				return 0, perr
			}
			return 0, io.EOF
		}
		if int64(len(p)) > rem {
			p = p[:rem]
		}
	}

	n, err := r.Read(p)
	s.mu.Lock()
	defer s.mu.Unlock()
	if n > 0 {
		s.written += int64(n)
		if s.expected >= 0 && s.written > s.expected {
			s.shortErr = fmt.Errorf("%w: 预期 %d 字节，实际超过 %d 字节", ErrShortWrite, s.expected, s.written)
			return n, s.shortErr
		}
	}
	if err == io.EOF && s.expected >= 0 && s.written != s.expected {
		s.shortErr = fmt.Errorf("%w: 预期 %d 字节，实际 %d 字节", ErrShortWrite, s.expected, s.written)
		return n, s.shortErr
	}
	return n, err
}

func (s *strictSizeReader) Written() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.written
}

func (s *strictSizeReader) ShortErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shortErr
}

// CheckExactEOF probes up to 1 extra byte from the underlying reader when expected >= 0
// to catch overlong streams (and non-empty streams when expected == 0) that net/http
// stops reading once Content-Length bytes have been consumed.
func (s *strictSizeReader) CheckExactEOF() error {
	s.mu.Lock()
	if s.shortErr != nil {
		err := s.shortErr
		s.mu.Unlock()
		return err
	}
	expected := s.expected
	written := s.written
	r := s.r
	s.mu.Unlock()
	if expected < 0 {
		return nil
	}
	if written != expected {
		err := fmt.Errorf("%w: 预期 %d 字节，实际 %d 字节", ErrShortWrite, expected, written)
		s.mu.Lock()
		s.shortErr = err
		s.mu.Unlock()
		return err
	}
	var probe [1]byte
	n, err := r.Read(probe[:])
	if n > 0 {
		se := fmt.Errorf("%w: 预期 %d 字节，但底层流仍有未读数据", ErrShortWrite, expected)
		s.mu.Lock()
		s.shortErr = se
		s.mu.Unlock()
		return se
	}
	if err != nil && err != io.EOF {
		return err
	}
	return nil
}

// IdentityRemover is an optional driver capability that binds deletion strictly to an
// already-verified remote FileID, refusing to delete if the path was swapped concurrently.
type IdentityRemover interface {
	RemoveByID(ctx context.Context, relPath, expectedFileID string) error
}

// Entry represents a file or directory across any storage backend.
type Entry struct {
	ID        string `json:"id"`
	FileID    string `json:"fileId,omitempty"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	IsDir     bool   `json:"isDir"`
	SizeByte  int64  `json:"sizeBytes"`
	Size      string `json:"size"`
	Mtime     string `json:"mtime"`
	MtimeNs   int64  `json:"mtimeNs"`
	ThumbURL  string `json:"thumbUrl,omitempty"`
	Hash      string `json:"hash,omitempty"`
	HashAlg   string `json:"hashAlg,omitempty"`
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

// IsBlockedMetadataHost reports whether host refers to a cloud metadata or reserved/unspecified endpoint.
func IsBlockedMetadataHost(host string) bool {
	return store.IsBlockedProxyHost(host)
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

const maxSharedDrivers = 64

type sharedDriverKey struct {
	db        *store.DB
	storageID string
}

type sharedAfterHooks struct {
	mu  sync.RWMutex
	fns []func(storageID string)
}

func (h *sharedAfterHooks) add(fns ...func(storageID string)) {
	if len(fns) == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, fn := range fns {
		if fn == nil {
			continue
		}
		if len(h.fns) >= 32 {
			continue
		}
		h.fns = append(h.fns, fn)
	}
}

func (h *sharedAfterHooks) fire(storageID string) {
	h.mu.RLock()
	list := make([]func(storageID string), len(h.fns))
	copy(list, h.fns)
	h.mu.RUnlock()
	for _, fn := range list {
		fn(storageID)
	}
}

type sharedDriverEntry struct {
	drv   Driver
	fp    string
	hooks *sharedAfterHooks
}

var (
	sharedDriverMu    sync.Mutex
	sharedDriverGen   uint64
	sharedDrivers     = make(map[sharedDriverKey]sharedDriverEntry)
	sharedDriverOrder []sharedDriverKey
	dbPersistHooks    = make(map[*store.DB]map[string]func(storageID string))
	sharedDriverSF    singleflight.Group
)

func init() {
	store.RegisterDBCloseHook(InvalidateSharedDriversForDB)
}

// RegisterDBPersistHook registers a named token-persistence callback bound to db.
// Duplicate registrations with the same hookKey replace the previous callback without slot growth.
func RegisterDBPersistHook(db *store.DB, hookKey string, fn func(storageID string)) {
	if db == nil || hookKey == "" || fn == nil {
		return
	}
	sharedDriverMu.Lock()
	defer sharedDriverMu.Unlock()
	m := dbPersistHooks[db]
	if m == nil {
		m = make(map[string]func(storageID string))
		dbPersistHooks[db] = m
	}
	m[hookKey] = fn
}

func fireDBPersistHooks(db *store.DB, storageID string) {
	if db == nil {
		return
	}
	sharedDriverMu.Lock()
	m := dbPersistHooks[db]
	if len(m) == 0 {
		sharedDriverMu.Unlock()
		return
	}
	list := make([]func(storageID string), 0, len(m))
	for _, fn := range m {
		list = append(list, fn)
	}
	sharedDriverMu.Unlock()
	for _, fn := range list {
		fn(storageID)
	}
}

// InvalidateSharedDriversForDB drops all cached shared Driver instances and persist hooks bound to db.
func InvalidateSharedDriversForDB(db *store.DB) {
	if db == nil {
		return
	}
	sharedDriverMu.Lock()
	defer sharedDriverMu.Unlock()
	sharedDriverGen++
	delete(dbPersistHooks, db)
	kept := sharedDriverOrder[:0]
	for _, k := range sharedDriverOrder {
		if k.db == db {
			delete(sharedDrivers, k)
			continue
		}
		kept = append(kept, k)
	}
	sharedDriverOrder = kept
}

// stableConfigFingerprint hashes non-volatile storage configuration fields so automatic
// token refresh reuses the shared Driver while explicit config changes trigger recreation.
func stableConfigFingerprint(s store.Storage) string {
	filteredExtra := make(map[string]any, len(s.Config.Extra))
	for k, v := range s.Config.Extra {
		switch k {
		case "refresh_token", "token_expires_at", "access_token", "web_auth_token", "device_id":
			continue
		default:
			filteredExtra[k] = v
		}
	}
	payload := struct {
		DriverType  string         `json:"driverType"`
		RootPath    string         `json:"rootPath"`
		Host        string         `json:"host"`
		Username    string         `json:"username"`
		Password    string         `json:"password"`
		HasToken    bool           `json:"hasToken"`
		HasWebToken bool           `json:"hasWebToken"`
		MountFile   string         `json:"mountFile"`
		MountGuard  bool           `json:"mountGuard"`
		TimeoutSec  int            `json:"timeoutSec"`
		PublicURL   string         `json:"publicUrl"`
		Extra       map[string]any `json:"extra"`
	}{
		DriverType:  s.DriverType,
		RootPath:    s.Config.RootPath,
		Host:        s.Config.Host,
		Username:    s.Config.Username,
		Password:    s.Config.Password,
		HasToken:    strings.TrimSpace(s.Config.Token) != "",
		HasWebToken: strings.TrimSpace(ExtraStr(s.Config.Extra, "web_auth_token", "")) != "",
		MountFile:   s.Config.MountFile,
		MountGuard:  s.MountGuard,
		TimeoutSec:  s.Config.TimeoutSec,
		PublicURL:   s.Config.PublicURL,
		Extra:       filteredExtra,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// InvalidateSharedDriver drops cached Driver instances for storageID (or all entries if empty).
func InvalidateSharedDriver(storageID string) {
	sharedDriverMu.Lock()
	defer sharedDriverMu.Unlock()
	sharedDriverGen++
	if storageID == "" {
		sharedDrivers = make(map[sharedDriverKey]sharedDriverEntry)
		sharedDriverOrder = nil
		return
	}
	kept := sharedDriverOrder[:0]
	for _, k := range sharedDriverOrder {
		if k.storageID == storageID {
			delete(sharedDrivers, k)
			continue
		}
		kept = append(kept, k)
	}
	sharedDriverOrder = kept
}

// OpenDriverWithDB returns a bounded shared driver backed by atomic PatchStorageTokens persistence.
func OpenDriverWithDB(db *store.DB, s store.Storage, afterPersist ...func(storageID string)) (Driver, error) {
	if db == nil || s.ID == "" {
		return OpenDriver(s)
	}
	sid := s.ID
	key := sharedDriverKey{db: db, storageID: sid}
	fp := stableConfigFingerprint(s)

	sharedDriverMu.Lock()
	startGen := sharedDriverGen
	if ent, ok := sharedDrivers[key]; ok && ent.fp == fp {
		ent.hooks.add(afterPersist...)
		drv := ent.drv
		sharedDriverMu.Unlock()
		return drv, nil
	}
	sharedDriverMu.Unlock()

	sfKey := fmt.Sprintf("%p|%s|%s|%d", db, sid, fp, startGen)
	val, err, _ := sharedDriverSF.Do(sfKey, func() (any, error) {
		sharedDriverMu.Lock()
		if ent, ok := sharedDrivers[key]; ok && ent.fp == fp && sharedDriverGen == startGen {
			ent.hooks.add(afterPersist...)
			sharedDriverMu.Unlock()
			return ent, nil
		}
		sharedDriverMu.Unlock()

		hooks := &sharedAfterHooks{}
		hooks.add(afterPersist...)
		drv, oerr := OpenDriverWithPersist(s, func(accessToken, refreshToken string, extraPatch map[string]any) error {
			if perr := db.PatchStorageTokens(sid, "", "", accessToken, refreshToken, extraPatch); perr != nil {
				return perr
			}
			hooks.fire(sid)
			fireDBPersistHooks(db, sid)
			return nil
		})
		if oerr != nil {
			return nil, oerr
		}

		ent := sharedDriverEntry{drv: drv, fp: fp, hooks: hooks}
		sharedDriverMu.Lock()
		if sharedDriverGen != startGen {
			sharedDriverMu.Unlock()
			return ent, nil
		}
		if existing, ok := sharedDrivers[key]; ok && existing.fp == fp {
			existing.hooks.add(afterPersist...)
			sharedDriverMu.Unlock()
			return existing, nil
		}
		if _, existed := sharedDrivers[key]; !existed {
			for len(sharedDriverOrder) >= maxSharedDrivers {
				oldest := sharedDriverOrder[0]
				sharedDriverOrder = sharedDriverOrder[1:]
				delete(sharedDrivers, oldest)
			}
			sharedDriverOrder = append(sharedDriverOrder, key)
		}
		sharedDrivers[key] = ent
		sharedDriverMu.Unlock()
		return ent, nil
	})
	if err != nil {
		return nil, err
	}
	ent := val.(sharedDriverEntry)
	ent.hooks.add(afterPersist...)
	return ent.drv, nil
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
	if strings.ContainsRune(relPath, '\x00') {
		return "", fmt.Errorf("路径包含非法空字节，出于安全已拒绝访问：%s", relPath)
	}
	norm := strings.ReplaceAll(relPath, "\\", "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return "", fmt.Errorf("路径超出存储根目录范围，出于安全已拒绝访问：%s", relPath)
		}
		if runtime.GOOS == "windows" && strings.Contains(seg, ":") {
			return "", fmt.Errorf("路径包含非法冒号字符（疑似 Alternate Data Stream），已拒绝访问：%s", relPath)
		}
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return "", err
	}
	realRoot := resolvePathWithExistingAncestor(absRoot)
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

// ResolvePathWithExistingAncestor resolves symlinks on target or its nearest existing ancestor.
func ResolvePathWithExistingAncestor(absPath string) string {
	return resolvePathWithExistingAncestor(absPath)
}

// resolvePathWithExistingAncestor resolves symlinks on target or its nearest existing ancestor
// so SafeJoin works correctly when rootDir does not exist yet (e.g. /var -> /private/var on macOS).
func resolvePathWithExistingAncestor(absPath string) string {
	if rr, err := filepath.EvalSymlinks(absPath); err == nil {
		return rr
	}
	probe := absPath
	suffix := ""
	for {
		parent := filepath.Dir(probe)
		if parent == probe {
			return absPath
		}
		if suffix == "" {
			suffix = filepath.Base(probe)
		} else {
			suffix = filepath.Join(filepath.Base(probe), suffix)
		}
		probe = parent
		if rr, err := filepath.EvalSymlinks(probe); err == nil {
			return filepath.Join(rr, suffix)
		}
	}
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
