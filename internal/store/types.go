package store

// StorageConfig holds connection metadata for any storage driver.
type StorageConfig struct {
	RootPath   string         `json:"root_path"`
	Host       string         `json:"host,omitempty"`
	Username   string         `json:"username,omitempty"`
	Password   string         `json:"password,omitempty"`
	Token      string         `json:"token,omitempty"`
	MountFile  string         `json:"mount_file,omitempty"`
	TimeoutSec int            `json:"timeout_sec,omitempty"`
	PublicURL  string         `json:"public_url,omitempty"`
	Extra      map[string]any `json:"extra,omitempty"`
}

// Storage mirrors the storages table for API/MCP responses (secret fields masked on output).
type Storage struct {
	ID         string        `json:"id"`
	Name       string        `json:"name"`
	DriverType string        `json:"type"`
	TypeLabel  string        `json:"typeLabel"`
	Config     StorageConfig `json:"config"`
	Enabled    bool          `json:"enabled"`
	Status     string        `json:"status"` // online|limited|offline
	LatencyMs  int64         `json:"latencyMs"`
	Latency    string        `json:"latency"`
	UsedPct    int           `json:"usedPct"`
	UsedLabel  string        `json:"usedLabel"`
	MountGuard bool          `json:"mountGuard"`
	RootPath   string        `json:"rootPath"`
	Host       string        `json:"host"`
	LastError  string        `json:"lastError,omitempty"`
	UpdatedAt  string        `json:"updatedAt"`
}

// BackupOptions configures the backup building block.
type BackupOptions struct {
	WriteMode           string `json:"writeMode"` // copy|hardlink|symlink
	IfMissing           bool   `json:"ifMissing"`
	IfSizeDiff          bool   `json:"ifSizeDiff"`
	IfNewer             bool   `json:"ifNewer"`
	ForceOverwrite      bool   `json:"forceOverwrite"`
	SlowMode            bool   `json:"slowMode"`
	Threads             int    `json:"threads"`
	CleanEnabled        bool   `json:"cleanEnabled"`
	CleanDays           int    `json:"cleanDays"`
	CleanBase           string `json:"cleanBase"` // synced|created
	RemoveEmptyParent   bool   `json:"removeEmptyParent"`
	MaxParentDepth      int    `json:"maxParentDepth"`
	ForceRemoveNonEmpty bool   `json:"forceRemoveNonEmpty"`
}

// TaskModule represents one composable, reorderable execution module in a task.
type TaskModule struct {
	ID      string         `json:"id"`
	Type    string         `json:"type"` // file_sync|strm_gen|sidecar_sync|metadata_scrape|metadata_complete|metadata_zh|cover_extract|strm_rename|strm_rewrite|iso_compat|filename_fix|keyword_filter|rate_limit|media_refresh|source_cleanup
	Enabled bool           `json:"enabled"`
	Order   int            `json:"order"`
	Config  map[string]any `json:"config,omitempty"`
}

// WorkflowEndpoint describes one node's input or output location in Workflow v2.
type WorkflowEndpoint struct {
	Mode      string `json:"mode"` // explicit | prev
	StorageID string `json:"storageId,omitempty"`
	Path      string `json:"path,omitempty"`
}

// WorkflowModifier represents a rule/sidecar modifier attached to an action node.
type WorkflowModifier struct {
	ID      string         `json:"id"`
	Type    string         `json:"type"`
	Enabled bool           `json:"enabled"`
	Config  map[string]any `json:"config,omitempty"`
}

// WorkflowNode is a first-class pipeline step with explicit/chained I/O and attached modifiers.
type WorkflowNode struct {
	ID        string             `json:"id"`
	Type      string             `json:"type"`
	Enabled   bool               `json:"enabled"`
	Input     *WorkflowEndpoint  `json:"input,omitempty"`
	Output    *WorkflowEndpoint  `json:"output,omitempty"`
	Config    map[string]any     `json:"config,omitempty"`
	Modifiers []WorkflowModifier `json:"modifiers,omitempty"`
}

// WorkflowSpec is the canonical Workflow JSON v2 contract shared by UI canvas, engine, and MCP.
type WorkflowSpec struct {
	Version int            `json:"version"`
	Nodes   []WorkflowNode `json:"nodes"`
}

// StrmOptions configures the STRM generation building block.
type StrmOptions struct {
	OverrideServer  string   `json:"overrideServer"`
	Format          string   `json:"format"` // fileid|path|direct|custom
	CustomBase      string   `json:"customBase"`
	Structure       string   `json:"structure"`  // tree|flat
	UpdateMode      string   `json:"updateMode"` // incremental|sync
	DirTimeCheck    bool     `json:"dirTimeCheck"`
	URLEncode       bool     `json:"urlEncode"`
	BDMVMerge       bool     `json:"bdmvMerge"`
	Overwrite       bool     `json:"overwrite"`
	CompareContent  bool     `json:"compareContent,omitempty"`
	PreserveMtime   bool     `json:"preserveMtime,omitempty"`
	Sub             bool     `json:"sub"`
	Img             bool     `json:"img"`
	Nfo             bool     `json:"nfo"`
	Other           bool     `json:"other"`
	KeepLocal       bool     `json:"keepLocal"`
	KeepLocalAsset  bool     `json:"keepLocalAsset"`
	SyncDeleteCloud bool     `json:"syncDeleteCloud"`
	SyncDeleteLocal bool     `json:"syncDeleteLocal"`
	MediaExts       []string `json:"mediaExts,omitempty"`
	CopyExts        []string `json:"copyExts,omitempty"`
}

// MetadataOptions configures NFO/poster scraping.
type MetadataOptions struct {
	Source         string `json:"source"` // tmdb|bangumi
	Lang           string `json:"lang"`
	WriteNfo       bool   `json:"writeNfo"`
	DownloadPoster bool   `json:"downloadPoster"`
	KeepExisting   bool   `json:"keepExisting"`
}

// RefreshOptions configures media server targeted refresh.
type RefreshOptions struct {
	Servers []string `json:"servers"`
	Mode    string   `json:"mode"` // targeted|library
}

// FilterOptions configures scan filtering & anti-rate-limit pacing.
type FilterOptions struct {
	Override     bool     `json:"override,omitempty"`
	MinSize      string   `json:"minSize"`
	MinUnit      string   `json:"minUnit"`
	MaxSize      string   `json:"maxSize"`
	MaxUnit      string   `json:"maxUnit"`
	ExtMode      string   `json:"extMode"` // all|include|exclude
	Exts         []string `json:"exts"`
	IgnoreRegex  string   `json:"ignoreRegex"`
	SkipKeywords []string `json:"skipKeywords"`
	ScanConc     int      `json:"scanConc"`
	SubConc      int      `json:"subConc"`
	DelayMs      int      `json:"delayMs"`
	Jitter       bool     `json:"jitter"`
}

// SafetyOptions configures five-fold anti-accidental-deletion guardrails.
type SafetyOptions struct {
	Override          bool `json:"override,omitempty"`
	BlockOnError      bool `json:"blockOnError"`
	BlockFlatConflict bool `json:"blockFlatConflict"`
	MaxDeletePct      int  `json:"maxDeletePct"`
	MinFileCount      int  `json:"minFileCount"`
	GraceRuns         int  `json:"graceRuns"`
}

// PipelineOptions bundles per-step options in pipelines.options_json.
type PipelineOptions struct {
	MountCheck      bool                      `json:"mountCheck"`
	MountFile       string                    `json:"mountFile"`
	MediaServer     string                    `json:"mediaServer"`
	Modules         []TaskModule              `json:"modules,omitempty"`
	Workflow        *WorkflowSpec             `json:"workflow,omitempty"`
	PluginOverrides map[string]map[string]any `json:"pluginOverrides,omitempty"`
	Backup          BackupOptions             `json:"backup"`
	Strm            StrmOptions               `json:"strm"`
	Metadata        MetadataOptions           `json:"metadata"`
	Refresh         RefreshOptions            `json:"refresh"`
	Filter          FilterOptions             `json:"filter"`
	Safety          SafetyOptions             `json:"safety"`
}

// Pipeline represents a composable multi-module task.
type Pipeline struct {
	ID              string                    `json:"id"`
	Name            string                    `json:"name"`
	Steps           []string                  `json:"steps"` // legacy projection: backup|strm|metadata|refresh
	Modules         []TaskModule              `json:"modules"`
	Workflow        *WorkflowSpec             `json:"workflow,omitempty"`
	PluginOverrides map[string]map[string]any `json:"pluginOverrides,omitempty"`
	ActiveStep      string                    `json:"activeStep,omitempty"`
	Enabled         bool                      `json:"enabled"`
	Status          string                    `json:"status"` // running|idle|queued|offline|error|paused
	ScheduleMode    string                    `json:"scheduleMode"`
	ScheduleText    string                    `json:"scheduleText"`
	CronExpr        string                    `json:"cronExpr"`
	SrcStorage      string                    `json:"srcStorage"`
	SrcPath         string                    `json:"srcPath"`
	MidStorage      string                    `json:"midStorage"`
	MidPath         string                    `json:"midPath"`
	DstStorage      string                    `json:"dstStorage"`
	DstPath         string                    `json:"dstPath"`
	MediaServer     string                    `json:"mediaServer"`
	MountCheck      bool                      `json:"mountCheck"`
	MountFile       string                    `json:"mountFile"`
	Backup          BackupOptions             `json:"backup"`
	Strm            StrmOptions               `json:"strm"`
	Metadata        MetadataOptions           `json:"metadata"`
	Refresh         RefreshOptions            `json:"refresh"`
	Filter          FilterOptions             `json:"filter"`
	Safety          SafetyOptions             `json:"safety"`
	LastRun         string                    `json:"lastRun"`
	NextRun         string                    `json:"nextRun"`
	UpdatedAt       string                    `json:"updatedAt"`
}

// RunRecord captures one pipeline execution batch.
type RunRecord struct {
	ID            string `json:"id"`
	TaskID        string `json:"taskId"`
	TaskName      string `json:"taskName"`
	TriggerSource string `json:"triggerSource"`
	Subpath       string `json:"subpath,omitempty"`
	Status        string `json:"status"`
	OK            int    `json:"ok"`
	Skip          int    `json:"skip"`
	Fail          int    `json:"fail"`
	BytesTotal    int64  `json:"bytesTotal"`
	Bytes         string `json:"bytes"`
	Empty         bool   `json:"empty"`
	Detail        string `json:"detail"`
	ErrorMessage  string `json:"errorMessage,omitempty"`
	Start         string `json:"start"`
	Timestamp     int64  `json:"ts,omitempty"`
	FinishedAt    string `json:"finishedAt,omitempty"`
	Duration      string `json:"duration"`
}

// LiveLogLine is a structured execution log row.
type LiveLogLine struct {
	ID        int64  `json:"id"`
	RunID     string `json:"runId,omitempty"`
	TaskID    string `json:"taskId,omitempty"`
	Task      string `json:"task"`
	Level     string `json:"lvl"`
	Msg       string `json:"msg"`
	Time      string `json:"t"`
	FullTime  string `json:"fullTime"`
	Timestamp int64  `json:"ts,omitempty"`
}

// CleanupItem is a delayed source cleanup candidate awaiting verification.
type CleanupItem struct {
	ID            int64  `json:"id"`
	TaskID        string `json:"taskId"`
	Task          string `json:"task"`
	File          string `json:"file"`
	TargetRef     string `json:"targetRef"`
	ExpectedSize  int64  `json:"expectedSize"`
	ExpectedHash  string `json:"expectedHash,omitempty"`
	SourceFileID  string `json:"sourceFileId,omitempty"`
	SourceSize    int64  `json:"sourceSize"`
	SourceMtimeNs int64  `json:"sourceMtimeNs,omitempty"`
	SourceHash    string `json:"sourceHash,omitempty"`
	SourceHashAlg string `json:"sourceHashAlg,omitempty"`
	TargetFileID  string `json:"targetFileId,omitempty"`
	TargetHash    string `json:"targetHash,omitempty"`
	TargetHashAlg string `json:"targetHashAlg,omitempty"`
	MetaJSON      string `json:"metaJson,omitempty"`
	Size          string `json:"size"`
	Due           string `json:"due"`
	DueAtISO      string `json:"dueAtIso,omitempty"`
	Status        string `json:"status"` // ready|verifying|deleting|blocked|deleted|dismissed
	Reason        string `json:"reason"`
	Origin        string `json:"origin"`
}

// UpgradeReplacementRef identifies one newly landed replacement file for a subscription upgrade cleanup item.
type UpgradeReplacementRef struct {
	StorageID string `json:"storageId"`
	Path      string `json:"path"`
	FileID    string `json:"fileId,omitempty"`
	Size      int64  `json:"size"`
	Hash      string `json:"hash,omitempty"`
	HashAlg   string `json:"hashAlg,omitempty"`
	Episode   int    `json:"episode,omitempty"`
}

// UpgradeCleanupMeta stores multi-episode coverage and all replacement references for a replaced old file.
type UpgradeCleanupMeta struct {
	CoveredEpisodes []int                   `json:"coveredEpisodes,omitempty"`
	ReplacementRefs []UpgradeReplacementRef `json:"replacementRefs,omitempty"`
}

// UpgradeDeletionInput captures both the old file identity snapshot and replacement target metadata.
type UpgradeDeletionInput struct {
	SubID           string
	SubTitle        string
	OldStorageID    string
	OldPath         string
	OldFileID       string
	OldSize         int64 // -1 when unknown
	OldMtimeNs      int64
	OldHash         string
	OldHashAlg      string
	NewStorageID    string
	NewPath         string
	NewFileID       string
	NewSize         int64 // -1 when unknown
	NewHash         string
	NewHashAlg      string
	Reason          string
	GraceHours      int
	CoveredEpisodes []int
	ReplacementRefs []UpgradeReplacementRef
}

// PluginField defines a dynamic schema-driven config field.
type PluginField struct {
	Key   string `json:"k"`
	Label string `json:"label"`
	Type  string `json:"type,omitempty"` // text|bool|number
	Val   any    `json:"val"`
}

// PluginItem represents a pipeline middleware extension.
type PluginItem struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Desc    string         `json:"desc"`
	Enabled bool           `json:"enabled"`
	Fields  []PluginField  `json:"fields"`
	Config  map[string]any `json:"config,omitempty"`
}

// MediaAsset captures one scanned media or STRM item in MediaAssetGraph.
type MediaAsset struct {
	ID            string `json:"id"`
	MediaType     string `json:"mediaType"`
	Title         string `json:"title"`
	OriginalTitle string `json:"originalTitle,omitempty"`
	Year          int    `json:"year,omitempty"`
	SeasonNum     int    `json:"seasonNum,omitempty"`
	EpisodeNum    int    `json:"episodeNum,omitempty"`
	Quality       string `json:"quality,omitempty"`
	LocalPath     string `json:"localPath"`
	StrmTarget    string `json:"strmTarget,omitempty"`
	State         string `json:"state"` // OK|UNMATCHED|DUPLICATE|DEAD_LINK|MISSING
	Detail        string `json:"detail,omitempty"`
	UpdatedAt     string `json:"updatedAt"`
}

// McpClient is an external AI client credential with 4-level permissions.
type McpClient struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	TokenHash string   `json:"-"`
	Mask      string   `json:"mask"`
	Perms     []string `json:"perms"` // read|run|config|clean
	LastUsed  string   `json:"lastUsed"`
	Calls     int      `json:"calls"`
	CreatedAt string   `json:"createdAt"`
}

// UndoEntry persists reversal metadata for one mutating operation.
type UndoEntry struct {
	ID          string `json:"id"`
	OperationID string `json:"operationId"`
	Actor       string `json:"actor"`
	PayloadJSON string `json:"payloadJson"`
	UndoneAt    string `json:"undoneAt,omitempty"`
	CreatedAt   string `json:"createdAt"`
}

// AuditEntry is a unified human/AI audit record.
type AuditEntry struct {
	ID         string `json:"id"`
	Actor      string `json:"actor"`
	Kind       string `json:"kind"` // human|ai|system
	Time       string `json:"time"`
	Timestamp  int64  `json:"ts,omitempty"`
	Action     string `json:"action"`
	Scope      string `json:"scope"`
	UndoID     string `json:"undoId,omitempty"`
	Reversible bool   `json:"reversible"`
	Undone     bool   `json:"undone"`
}

// ProxyLogRecord is a persisted STRM 302 / playback reverse-proxy / cache event.
type ProxyLogRecord struct {
	ID         int64  `json:"id"`
	Timestamp  int64  `json:"ts,omitempty"`
	Time       string `json:"time"`
	Level      string `json:"level"`
	Kind       string `json:"kind"`
	Instance   string `json:"instance"`
	Method     string `json:"method"`
	Path       string `json:"path"`
	Client     string `json:"client,omitempty"`
	Status     int    `json:"status"`
	Cache      string `json:"cache,omitempty"`
	DurationMs int64  `json:"durationMs"`
	Detail     string `json:"detail,omitempty"`
}

// BackupSnapshot represents a verified SQLite hot backup file.
type BackupSnapshot struct {
	ID       string `json:"id"`
	Path     string `json:"-"`
	Time     string `json:"time"`
	Ver      string `json:"ver"`
	Size     string `json:"size"`
	SizeByte int64  `json:"sizeBytes"`
	SHA256   string `json:"sha256"`
	Note     string `json:"note"`
	Verified bool   `json:"verified"`
}

// MediaServer describes a connected Emby/Jellyfin/fnOS/Plex endpoint.
type MediaServer struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"type"` // fnos|emby|jellyfin|plex
	Host        string `json:"host"`
	APIKey      string `json:"apiKey,omitempty"`
	HasAPIKey   bool   `json:"hasApiKey,omitempty"`
	AutoRefresh bool   `json:"autoRefresh"`
	Status      string `json:"status"` // online|idle|error
}

// PathMapping maps a media server path prefix to a Cirro storage prefix.
type PathMapping struct {
	ServerPrefix  string `json:"serverPrefix"`
	StorageID     string `json:"storageId"`
	StoragePrefix string `json:"storagePrefix"`
}

// ProxyInstance defines one independent playback reverse-proxy listener bound to a media server or custom upstream.
type ProxyInstance struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Enabled       bool   `json:"enabled"`
	Bind          string `json:"bind,omitempty"`
	Port          int    `json:"port"`
	MediaServerID string `json:"mediaServerId,omitempty"`
	Upstream      string `json:"upstream"`
	ServerType    string `json:"serverType,omitempty"` // emby|jellyfin|fnos|plex|custom
}

// MediaWarpSettings holds full STRM proxy + multi-port playback reverse proxy + cache settings.
type MediaWarpSettings struct {
	// STRM proxy (302 direct-link gateway)
	Enabled     bool   `json:"enabled"`
	SignEnabled bool   `json:"signEnabled"`
	SignSecret  string `json:"signSecret,omitempty"`
	TTL         string `json:"ttl"` // 1h|6h|24h|7d
	LanBypass   bool   `json:"lanBypass"`
	LinkMode    string `json:"linkMode"` // fileid|path
	BaseURL     string `json:"baseUrl"`
	BaseURLAuto bool   `json:"baseUrlAuto"`

	// Multi-port playback reverse proxy (MediaWarp)
	ProxyEnabled     bool            `json:"proxyEnabled"`
	ProxyBind        string          `json:"proxyBind,omitempty"`
	ProxyPort        int             `json:"proxyPort"`
	ProxyUpstream    string          `json:"proxyUpstream"`
	ProxyInstances   []ProxyInstance `json:"proxyInstances,omitempty"`
	DisableTranscode bool            `json:"disableTranscode"`
	ForceDirectPlay  bool            `json:"forceDirectPlay"`
	Prewarm          bool            `json:"prewarm"`
	InfuseIsoFix     bool            `json:"infuseIsoFix"`
	PathMappings     []PathMapping   `json:"pathMappings"`

	// Client filter
	ClientFilterMode string   `json:"clientFilterMode"` // off|whitelist|blacklist
	ClientFilterList []string `json:"clientFilterList"`

	// Image cache (L1 memory LRU + L2 disk persistence)
	ImageCacheEnabled bool   `json:"imageCacheEnabled"`
	ImageCacheTTL     string `json:"imageCacheTtl"` // e.g. 10m|24h|72h|7d
	ImageMemMaxMB     int    `json:"imageMemMaxMb"`
	ImageDiskEnabled  bool   `json:"imageDiskEnabled"`
	ImageDiskMaxMB    int    `json:"imageDiskMaxMb"`
	ImageOriginal     bool   `json:"imageOriginal"`      // strip maxWidth/quality params to cache single original
	CacheDir          string `json:"cacheDir,omitempty"` // empty -> <dataDir>/mediawarp-cache

	// STRM direct-link optimization
	StrmFinalURL bool `json:"strmFinalUrl"` // follow intermediate HTTP 302 hops before returning CDN URL

	// Subtitle cache & dynamic transcode (SRT/VTT -> ASS)
	SubtitleCacheEnabled        bool     `json:"subtitleCacheEnabled"`
	SubtitleCacheTTL            string   `json:"subtitleCacheTtl"` // e.g. 30m|2h|24h|7d
	SubtitleMemMaxMB            int      `json:"subtitleMemMaxMb"`
	SubtitleDiskEnabled         bool     `json:"subtitleDiskEnabled"`
	SubtitleDiskMaxMB           int      `json:"subtitleDiskMaxMb"`
	SubtitleTranscodeEnabled    bool     `json:"subtitleTranscodeEnabled"`
	SubtitleSRT2ASS             bool     `json:"subtitleSrt2Ass"`
	SubtitleVTT2ASS             bool     `json:"subtitleVtt2Ass"`
	SubtitleRewritePlaybackInfo bool     `json:"subtitleRewritePlaybackInfo"`
	SubtitleASSStyle            []string `json:"subtitleAssStyle"`
}

// DefaultSubtitleASSStyle returns the upstream MediaWarp default ASS style lines.
func DefaultSubtitleASSStyle() []string {
	return []string{
		"Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding",
		"Style: Default,楷体,20,&H03FFFFFF,&H00FFFFFF,&H00000000,&H02000000,-1,0,0,0,100,100,0,0,1,1.5,0.5,2,10,10,12,1",
	}
}

// SystemSettings stores global scheduler, STRM, metadata, webhook, concurrency and appearance prefs.
type SystemSettings struct {
	SchedulerRunning       bool          `json:"schedulerRunning"`
	MaxRetries             int           `json:"maxRetries"`
	MaxStorages            int           `json:"maxStorages"`
	MaxTasks               int           `json:"maxTasks"`
	HeartbeatGuard         bool          `json:"heartbeatGuard"`
	GlobalCleanup          bool          `json:"globalCleanup"`
	ProxyURL               string        `json:"proxyUrl"`
	StrmRootDir            string        `json:"strmRootDir"`
	MediaExts              []string      `json:"mediaExts"`
	MediaMinSizeMB         int           `json:"mediaMinSizeMb"`
	CopyExts               []string      `json:"copyExts"`
	URLEncode              bool          `json:"urlEncode"`
	SubExts                []string      `json:"subExts"`
	ImgExts                []string      `json:"imgExts"`
	NfoExts                []string      `json:"nfoExts"`
	OtherExts              []string      `json:"otherExts"`
	TmdbAPIKey             string        `json:"tmdbApiKey,omitempty"`
	TmdbLang               string        `json:"tmdbLang"`
	TmdbAPIBaseURL         string        `json:"tmdbApiBaseUrl,omitempty"`
	TmdbImgBaseURL         string        `json:"tmdbImgBaseUrl,omitempty"`
	BangumiToken           string        `json:"bangumiToken,omitempty"`
	FanartAPIKey           string        `json:"fanartApiKey,omitempty"`
	MetaAIBaseURL          string        `json:"metaAiBaseUrl,omitempty"`
	MetaAIAPIKey           string        `json:"metaAiApiKey,omitempty"`
	MetaAIModel            string        `json:"metaAiModel,omitempty"`
	MetaAITranslateEnabled bool          `json:"metaAiTranslateEnabled"`
	MetaAIScrapeEnabled    bool          `json:"metaAiScrapeEnabled"`
	MetaAISubReviewEnabled bool          `json:"metaAiSubReviewEnabled"`
	MetaAIUseProxy         bool          `json:"metaAiUseProxy"`
	MetaAIProxyURL         string        `json:"metaAiProxyUrl,omitempty"`
	MetaAITimeoutSec       int           `json:"metaAiTimeoutSec,omitempty"`
	AuthEnabled            bool          `json:"authEnabled"`
	AdminPassword          string        `json:"adminPassword,omitempty"`
	McpEnabled             bool          `json:"mcpEnabled"`
	WebhookToken           string        `json:"webhookToken"`
	WebhookDebounceSec     int           `json:"webhookDebounceSec"`
	WebhookDelaySec        int           `json:"webhookDelaySec"`
	EmbyStrmPrefix         string        `json:"embyStrmPrefix"`
	Cd2Enabled             bool          `json:"cd2Enabled"`
	Cd2Mappings            []PathMapping `json:"cd2Mappings"`
	MpEnabled              bool          `json:"mpEnabled"`
	MpMappings             []PathMapping `json:"mpMappings"`
	EmbyDeleteSync         bool          `json:"embyDeleteSync"`
	EmbyDeletePrefix       string        `json:"embyDeletePrefix"`
	// Global default scan/filter & anti-accidental-deletion policies
	DefaultScanConc          int    `json:"defaultScanConc"`
	DefaultSubConc           int    `json:"defaultSubConc"`
	DefaultDelayMs           int    `json:"defaultDelayMs"`
	DefaultJitter            bool   `json:"defaultJitter"`
	DefaultIgnoreRegex       string `json:"defaultIgnoreRegex"`
	DefaultBlockOnError      bool   `json:"defaultBlockOnError"`
	DefaultBlockFlatConflict bool   `json:"defaultBlockFlatConflict"`
	DefaultMaxDeletePct      int    `json:"defaultMaxDeletePct"`
	DefaultMinFileCount      int    `json:"defaultMinFileCount"`
	DefaultGraceRuns         int    `json:"defaultGraceRuns"`
	// Subscription discovery (TG bridge / hgeme) & outbound quiet notifier
	TgBridgeURL             string                            `json:"tgBridgeUrl,omitempty"`
	TgBridgeToken           string                            `json:"tgBridgeToken,omitempty"`
	TgIngestSecret          string                            `json:"tgIngestSecret,omitempty"`
	HgemeScriptPath         string                            `json:"hgemeScriptPath,omitempty"`
	NotifyWebhookURL        string                            `json:"notifyWebhookUrl,omitempty"`
	NotifyMuseURL           string                            `json:"notifyMuseUrl,omitempty"`
	NotifyMuseChatID        string                            `json:"notifyMuseChatId,omitempty"`
	NotifyTGBotToken        string                            `json:"notifyTgBotToken,omitempty"`
	NotifyTGChatID          string                            `json:"notifyTgChatId,omitempty"`
	DefaultSubscribeConfigs map[string]DefaultSubscribeConfig `json:"defaultSubscribeConfigs,omitempty"`
}

// DefaultMediaWarpSettings returns sane defaults for MediaWarp.
func DefaultMediaWarpSettings() MediaWarpSettings {
	return MediaWarpSettings{
		Enabled:          true,
		SignEnabled:      true,
		SignSecret:       "change-me-on-first-boot",
		TTL:              "6h",
		LanBypass:        true,
		LinkMode:         "fileid",
		BaseURL:          "http://127.0.0.1:8086",
		BaseURLAuto:      true,
		ProxyEnabled:     false,
		ProxyBind:        "0.0.0.0",
		ProxyPort:        8097,
		ProxyUpstream:    "http://127.0.0.1:8096",
		DisableTranscode: true,
		ForceDirectPlay:  true,
		Prewarm:          true,
		InfuseIsoFix:     true,
		PathMappings: []PathMapping{
			{ServerPrefix: "/media", StorageID: "local-default", StoragePrefix: "/"},
		},
		ClientFilterMode: "off",
		ClientFilterList: []string{"Infuse", "VidHub", "SenPlayer", "Fileball", "PotPlayer"},

		ImageCacheEnabled: true,
		ImageCacheTTL:     "72h",
		ImageMemMaxMB:     64,
		ImageDiskEnabled:  true,
		ImageDiskMaxMB:    512,

		SubtitleCacheEnabled:        true,
		SubtitleCacheTTL:            "2h",
		SubtitleMemMaxMB:            16,
		SubtitleDiskEnabled:         true,
		SubtitleDiskMaxMB:           128,
		SubtitleTranscodeEnabled:    true,
		SubtitleSRT2ASS:             true,
		SubtitleVTT2ASS:             true,
		SubtitleRewritePlaybackInfo: true,
		SubtitleASSStyle:            DefaultSubtitleASSStyle(),
	}
}

// DefaultSystemSettings returns sane defaults for global settings.
func DefaultSystemSettings() SystemSettings {
	return SystemSettings{
		SchedulerRunning:         true,
		MaxRetries:               3,
		MaxStorages:              2,
		MaxTasks:                 4,
		HeartbeatGuard:           true,
		GlobalCleanup:            false,
		ProxyURL:                 DefaultProxyURL,
		StrmRootDir:              "/strm",
		MediaExts:                []string{"mkv", "mp4", "mov", "avi", "ts", "m2ts", "iso", "flv", "wmv", "webm", "rmvb"},
		MediaMinSizeMB:           0,
		CopyExts:                 []string{"srt", "ass", "ssa", "vtt", "jpg", "jpeg", "png", "webp", "nfo"},
		URLEncode:                true,
		SubExts:                  []string{"srt", "ass", "ssa", "vtt"},
		ImgExts:                  []string{"jpg", "jpeg", "png", "webp"},
		NfoExts:                  []string{"nfo"},
		OtherExts:                []string{"xml"},
		TmdbLang:                 "zh-CN",
		MetaAIUseProxy:           true,
		MetaAITimeoutSec:         30,
		AuthEnabled:              false,
		McpEnabled:               true,
		WebhookToken:             "",
		WebhookDebounceSec:       2,
		WebhookDelaySec:          0,
		EmbyStrmPrefix:           "/strm",
		Cd2Enabled:               false,
		Cd2Mappings:              []PathMapping{},
		MpEnabled:                false,
		MpMappings:               []PathMapping{},
		EmbyDeleteSync:           false,
		EmbyDeletePrefix:         "/strm/",
		DefaultScanConc:          3,
		DefaultSubConc:           2,
		DefaultDelayMs:           300,
		DefaultJitter:            true,
		DefaultIgnoreRegex:       "(^|/)@eaDir($|/)",
		DefaultBlockOnError:      true,
		DefaultBlockFlatConflict: true,
		DefaultMaxDeletePct:      30,
		DefaultMinFileCount:      100,
		DefaultGraceRuns:         3,
	}
}

// CloudOfflinePostJob tracks post-download cloud organize & scrape for standalone offline tasks.
type CloudOfflinePostJob struct {
	ID            string   `json:"id"`
	StorageID     string   `json:"storageId"`
	RemoteTaskID  string   `json:"remoteTaskId"`
	Title         string   `json:"title,omitempty"`
	SourceURL     string   `json:"sourceUrl,omitempty"`
	TargetDir     string   `json:"targetDir"`
	PreFiles      []string `json:"preFiles,omitempty"`
	AutoOrganize  bool     `json:"autoOrganize"`
	AutoScrape    bool     `json:"autoScrape"`
	Status        string   `json:"status"` // pending|running|organizing|completed|failed
	Progress      int      `json:"progress"`
	LastError     string   `json:"lastError,omitempty"`
	ResultSummary string   `json:"resultSummary,omitempty"`
	CreatedAt     string   `json:"createdAt"`
	UpdatedAt     string   `json:"updatedAt"`
}
