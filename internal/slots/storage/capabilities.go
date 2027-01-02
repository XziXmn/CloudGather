package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Standard sentinel errors returned by optional storage capabilities.
var (
	ErrNotSupported              = errors.New("当前存储驱动或模式不支持此操作")
	ErrSelfShare                 = errors.New("无法转存当前账号自己创建的分享（code=204）")
	ErrSensitiveFilename         = errors.New("文件名包含平台敏感词被拦截（code=166）")
	ErrShareChannelNotConfigured = errors.New("未配置分享转存通道或授权令牌")
	ErrShareExpired              = errors.New("分享链接已过期、被取消或无权访问")
)

// TokenPersistFunc persists refreshed tokens back to the caller's store without creating import cycles.
type TokenPersistFunc func(accessToken, refreshToken string, extraPatch map[string]any) error

// DriverConfig is the store-agnostic narrow configuration passed to decoupled provider packages.
type DriverConfig struct {
	StorageID      string
	DriverType     string
	RootPath       string
	Host           string
	Username       string
	Password       string
	Token          string
	MountFile      string
	MountGuard     bool
	TimeoutSec     int
	PublicURL      string
	Extra          map[string]any
	HTTPClient     *http.Client
	StreamClient   *http.Client
	OnTokenPersist TokenPersistFunc
}

// Capabilities describes the live feature matrix of a storage instance.
type Capabilities struct {
	CanWrite          bool   `json:"canWrite"`
	CanShare          bool   `json:"canShare"`
	CanOffline        bool   `json:"canOffline"`
	CanQuota          bool   `json:"canQuota"`
	CanRapidUpload    bool   `json:"canRapidUpload"`
	RealUploadEnabled *bool  `json:"realUploadEnabled,omitempty"`
	UploadLimitNote   string `json:"uploadLimitNote,omitempty"`
	Mode              string `json:"mode,omitempty"`
}

// CapabilityReporter may be implemented by drivers whose capabilities depend on runtime config.
type CapabilityReporter interface {
	Capabilities() Capabilities
}

// CapabilitiesOf inspects a live Driver instance and falls back to type-level defaults.
func CapabilitiesOf(drv Driver) Capabilities {
	if drv == nil {
		return Capabilities{}
	}
	if r, ok := drv.(CapabilityReporter); ok {
		return r.Capabilities()
	}
	return CapabilitiesForConfig(DriverConfig{DriverType: drv.Type()})
}

// ShareRef identifies a parsed public share link for guangya or pan123.
type ShareRef struct {
	Provider  string `json:"provider"` // guangya | pan123
	RawURL    string `json:"rawUrl"`
	ShareID   string `json:"shareId"`
	PassCode  string `json:"passCode,omitempty"`
	ShareCode string `json:"shareCode,omitempty"`
}

// ShareEntry represents a file or directory inside a public share.
type ShareEntry struct {
	FileID   string `json:"fileId"`
	ParentID string `json:"parentId,omitempty"`
	Name     string `json:"name"`
	RelPath  string `json:"relPath"`
	IsDir    bool   `json:"isDir"`
	SizeByte int64  `json:"sizeBytes"`
	Mtime    string `json:"mtime,omitempty"`
}

// ShareListOptions controls share pagination and recursive traversal limits.
type ShareListOptions struct {
	ParentID string `json:"parentId,omitempty"`
	Cursor   string `json:"cursor,omitempty"`
	PageSize int    `json:"pageSize,omitempty"`
	MaxDepth int    `json:"maxDepth,omitempty"`
	MaxItems int    `json:"maxItems,omitempty"`
}

// ShareListResult holds listed share entries and truncation metadata.
type ShareListResult struct {
	Entries    []ShareEntry `json:"entries"`
	NextCursor string       `json:"nextCursor,omitempty"`
	Truncated  bool         `json:"truncated,omitempty"`
}

// ShareSaveResult summarizes a targeted incremental share transfer.
type ShareSaveResult struct {
	TaskID     string            `json:"taskId,omitempty"`
	SavedCount int               `json:"savedCount"`
	RenamedMap map[string]string `json:"renamedMap,omitempty"`
	Completed  bool              `json:"completed"`
}

// ShareDriver provides share URL parsing, traversal, search, and targeted saving.
type ShareDriver interface {
	ParseShareURL(rawURL, passCode string) (ShareRef, error)
	ListShare(ctx context.Context, ref ShareRef, opts ShareListOptions) (ShareListResult, error)
	SearchShare(ctx context.Context, ref ShareRef, keyword string, page, pageSize int) ([]ShareEntry, bool, error)
	SaveShare(ctx context.Context, ref ShareRef, fileIDs []string, dstDirRel string) (ShareSaveResult, error)
}

// OfflineFileItem represents one selectable subfile inside a resolved magnet/torrent.
type OfflineFileItem struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	Size  int64  `json:"sizeBytes"`
}

// OfflineResolveResult holds metadata extracted prior to creating an offline download task.
type OfflineResolveResult struct {
	ResolvedURL      string            `json:"resolvedUrl"`
	ResType          string            `json:"resType,omitempty"`
	Title            string            `json:"title,omitempty"`
	Files            []OfflineFileItem `json:"files,omitempty"`
	RecommendIndexes []int             `json:"recommendIndexes,omitempty"`
}

// OfflineTask tracks one cloud offline download job.
type OfflineTask struct {
	TaskID    string `json:"taskId"`
	Name      string `json:"name"`
	URL       string `json:"url,omitempty"`
	Status    string `json:"status"` // pending|running|completed|failed|deleted
	Progress  int    `json:"progress"`
	FileID    string `json:"fileId,omitempty"`
	ParentID  string `json:"parentId,omitempty"`
	ErrorMsg  string `json:"errorMsg,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

// OfflineCreateRequest configures creation of a cloud offline download task.
type OfflineCreateRequest struct {
	URL         string `json:"url"`
	ResType     string `json:"resType,omitempty"`
	DstDirRel   string `json:"dstDirRel"`
	NewName     string `json:"newName,omitempty"`
	FileIndexes []int  `json:"fileIndexes,omitempty"`
}

// OfflineDriver provides cloud magnet/URL offline download operations.
type OfflineDriver interface {
	ResolveOffline(ctx context.Context, rawURL string) (OfflineResolveResult, error)
	CreateOfflineTask(ctx context.Context, req OfflineCreateRequest) (OfflineTask, error)
	ListOfflineTasks(ctx context.Context, page, pageSize int) ([]OfflineTask, bool, error)
	GetOfflineTask(ctx context.Context, taskID string) (OfflineTask, error)
	DeleteOfflineTask(ctx context.Context, taskIDs []string, deleteFiles bool) error
}

// QuotaInfo describes cloud storage capacity and optional traffic notes.
type QuotaInfo struct {
	TotalBytes      int64     `json:"totalBytes"`
	UsedBytes       int64     `json:"usedBytes"`
	FreeBytes       int64     `json:"freeBytes"`
	UploadLimitNote string    `json:"uploadLimitNote,omitempty"`
	CheckedAt       time.Time `json:"checkedAt"`
}

// QuotaDriver queries storage space usage.
type QuotaDriver interface {
	GetQuota(ctx context.Context) (QuotaInfo, error)
}

// RapidUploadProbe describes zero-traffic instant-upload hash probing.
type RapidUploadProbe struct {
	Name      string `json:"name"`
	SizeByte  int64  `json:"sizeBytes"`
	MD5       string `json:"md5,omitempty"`
	GCID      string `json:"gcid,omitempty"`
	SHA1      string `json:"sha1,omitempty"`
	CID       string `json:"cid,omitempty"`
	DstDirRel string `json:"dstDirRel"`
	Overwrite bool   `json:"overwrite,omitempty"`
}

// RapidUploadResult reports whether instant upload matched without transferring file bytes.
type RapidUploadResult struct {
	Matched bool   `json:"matched"`
	FileID  string `json:"fileId,omitempty"`
}

// RapidUploadDriver performs zero-traffic instant upload checks ONLY.
// Implementations MUST NOT fall back to multipart/real byte uploads on miss.
type RapidUploadDriver interface {
	CheckRapidUpload(ctx context.Context, probe RapidUploadProbe) (RapidUploadResult, error)
}

/* ---------------- Pluggable Cloud Authentication Contracts ---------------- */

// QRStartResult carries the upstream QR session state and encoded URL content.
type QRStartResult struct {
	SessionData  map[string]string `json:"sessionData,omitempty"`
	QRContent    string            `json:"qrContent"`
	ExpiresInSec int               `json:"expiresInSec,omitempty"`
	Message      string            `json:"message,omitempty"`
}

// QRPollResult reports live scan status and issued credentials upon authorization.
type QRPollResult struct {
	Status       string         `json:"status"` // pending|scanned|authorized|cancelled|expired|failed
	Message      string         `json:"message,omitempty"`
	Token        string         `json:"token,omitempty"`
	RefreshToken string         `json:"refreshToken,omitempty"`
	Extra        map[string]any `json:"extra,omitempty"`
}

// SMSSendResult holds captcha/verification session tokens returned after requesting an SMS code.
type SMSSendResult struct {
	VerificationID string `json:"verificationId,omitempty"`
	CaptchaToken   string `json:"captchaToken,omitempty"`
	DeviceID       string `json:"deviceId,omitempty"`
	CaptchaURL     string `json:"captchaUrl,omitempty"`
	Message        string `json:"message,omitempty"`
}

// LoginResult holds tokens issued by password or SMS verification login.
type LoginResult struct {
	Token        string         `json:"token"`
	RefreshToken string         `json:"refreshToken,omitempty"`
	Extra        map[string]any `json:"extra,omitempty"`
	Message      string         `json:"message,omitempty"`
}

// CloudAuthProvider abstracts interactive login flows implemented by provider subpackages.
type CloudAuthProvider interface {
	StartQRLogin(ctx context.Context, cfg map[string]string) (*QRStartResult, error)
	PollQRLogin(ctx context.Context, state map[string]string) (*QRPollResult, error)
	LoginPassword(ctx context.Context, username, password string, extra map[string]string) (*LoginResult, error)
	SendSMSCode(ctx context.Context, phone string, extra map[string]string) (*SMSSendResult, error)
	VerifySMSLogin(ctx context.Context, phone, code string, extra map[string]string) (*LoginResult, error)
}

/* ---------------- Exported helpers for decoupled provider subpackages ---------------- */

// ExtraStr reads a trimmed string key from a DriverConfig.Extra map.
func ExtraStr(extra map[string]any, key, def string) string {
	if extra == nil {
		return def
	}
	v, ok := extra[key]
	if !ok || v == nil {
		return def
	}
	if s, ok := v.(string); ok {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
		return def
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "" || s == "<nil>" {
		return def
	}
	return s
}

// FormatBytes formats a byte count into human-readable units without importing internal/store.
func FormatBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 5; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

// ParseAnyTimeNs parses RFC3339, unix timestamps, or common date formats into unix nanoseconds.
func ParseAnyTimeNs(raw string) int64 { return parseAnyTimeNs(raw) }

// NewTraceparent generates a W3C traceparent header value.
func NewTraceparent() string { return newTraceparent() }

// SanitizeNetErr strips sensitive query parameters/userinfo from network error messages.
func SanitizeNetErr(err error) error { return sanitizeNetErr(err) }

// JoinRemote joins a root path and relative path safely without escaping root.
func JoinRemote(root, rel string) string { return joinRemote(root, rel) }

// NewHTTPClient returns a bounded-timeout HTTP client for metadata/JSON API calls.
func NewHTTPClient(timeoutSec int) *http.Client { return httpClient(timeoutSec) }

// NewHTTPClientForOrigin returns a bounded-timeout HTTP client whose SSRF policy matches rawURL.
func NewHTTPClientForOrigin(rawURL string, timeoutSec int) *http.Client {
	return httpClientFor(timeoutSec, isPrivateOrLoopbackHost(rawURL))
}

// MaxInt64 returns the larger of a and b.
func MaxInt64(a, b int64) int64 { return maxInt64(a, b) }

// DrainAndClose discards up to 64 KiB from rc so HTTP keep-alive connections can be reused, then closes rc.
func DrainAndClose(rc io.ReadCloser) {
	if rc == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(rc, 64<<10))
	_ = rc.Close()
}

// ParseRetryAfter parses an integer Retry-After header value in seconds, capped at 30s.
func ParseRetryAfter(val string) time.Duration {
	s := strings.TrimSpace(val)
	if s == "" {
		return 0
	}
	if secs, err := strconv.Atoi(s); err == nil && secs > 0 {
		if secs > 30 {
			secs = 30
		}
		return time.Duration(secs) * time.Second
	}
	return 0
}

// HasDotDotSegment reports whether p contains any ".." path segment after normalizing backslashes.
func HasDotDotSegment(p string) bool {
	for _, seg := range strings.Split(strings.ReplaceAll(p, "\\", "/"), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}
