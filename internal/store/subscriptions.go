package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"time"
)

// Subscription represents one tracked TV/anime/variety/movie/adult/other/custom_* subscription.
type Subscription struct {
	ID                   string   `json:"id"`
	Title                string   `json:"title"`
	Aliases              []string `json:"aliases"`
	MediaType            string   `json:"mediaType"` // tv|anime|variety|movie|adult|other|custom_*
	Year                 int      `json:"year"`
	SeasonNum            int      `json:"seasonNum"`
	TMDBID               int      `json:"tmdbId"`
	BangumiID            int      `json:"bgmId"`
	DoubanID             string   `json:"doubanId"`
	IMDBID               string   `json:"imdbId"`
	PrimaryStorageID     string   `json:"primaryStorageId"`
	PrimaryDstPath       string   `json:"primaryDstPath"`
	SecondaryStorageID   string   `json:"secondaryStorageId"`
	SecondaryDstPath     string   `json:"secondaryDstPath"`
	RoutingPolicy        string   `json:"routingPolicy"` // prefer_primary|match_source_drive|mirror_both
	LinkedPipelineID     string   `json:"linkedPipelineId"`
	AutoMode             string   `json:"autoMode"` // auto|ask_first
	ZhOnly               bool     `json:"zhOnly"`
	MinQuality           string   `json:"minQuality"` // all|4k|1080p|720p
	MinSeeds             int      `json:"minSeeds"`
	AllowUpgrade         bool     `json:"allowUpgrade"`
	ScheduleOverrideJSON string   `json:"scheduleOverrideJson"`
	PosterURL            string   `json:"posterUrl"`
	BackdropURL          string   `json:"backdropUrl"`
	VoteAverage          float64  `json:"voteAverage"`
	Overview             string   `json:"overview"`
	Keyword              string   `json:"keyword"`
	Quality              string   `json:"quality"`
	Resolution           string   `json:"resolution"`
	Effect               string   `json:"effect"`
	IncludeRegex         string   `json:"includeRegex"`
	ExcludeRegex         string   `json:"excludeRegex"`
	FilterGroupIDs       []string `json:"filterGroupIds"`
	CustomWords          string   `json:"customWords"`
	SourceSites          []string `json:"sourceSites"`
	StartEpisode         int      `json:"startEpisode"`
	TotalEpisode         int      `json:"totalEpisode"`
	ManualTotalEpisode   bool     `json:"manualTotalEpisode"`
	LackEpisode          int      `json:"lackEpisode"`
	EpisodeGroup         string   `json:"episodeGroup"`
	SearchIntervalHours  int      `json:"searchIntervalHours"`
	BestVersionFull      bool     `json:"bestVersionFull"`
	CurrentPriority      int      `json:"currentPriority"`
	OriginalLang         string   `json:"originalLang"`
	Status               string   `json:"status"`      // airing|completed|paused
	WindowState          string   `json:"windowState"` // UPCOMING|WINDOW_ACTIVE|CAUGHT_UP|MISSING_ALERT|COMPLETED
	WindowRetryCount     int      `json:"windowRetryCount"`
	LastCheckAt          string   `json:"lastCheckAt"`
	NextCheckAt          string   `json:"nextCheckAt"`
	LastError            string   `json:"lastError"`
	LastMirrorStatus     string   `json:"lastMirrorStatus"`
	LastMirrorNote       string   `json:"lastMirrorNote"`
	LastMirrorAt         string   `json:"lastMirrorAt"`
	CreatedAt            string   `json:"createdAt"`
	UpdatedAt            string   `json:"updatedAt"`
}

// SubscriptionSource represents a bound recurring share or detail page source.
type SubscriptionSource struct {
	ID             string `json:"id"`
	SubscriptionID string `json:"subscriptionId"`
	SourceType     string `json:"sourceType"` // share_guangya|share_123|hgeme_detail|magnet_set
	SourceURL      string `json:"sourceUrl"`
	PassCode       string `json:"passCode"`
	Label          string `json:"label"`
	SnapshotJSON   string `json:"snapshotJson"`
	Status         string `json:"status"` // active|expired|disabled_self_share|manual_disabled
	FailCount      int    `json:"failCount"`
	LastCheckedAt  string `json:"lastCheckedAt"`
	LastNewItemAt  string `json:"lastNewItemAt"`
	LastError      string `json:"lastError"`
	CreatedAt      string `json:"createdAt"`
	UpdatedAt      string `json:"updatedAt"`
}

// SubscriptionEpisode tracks one episode's air date and landed verification state.
type SubscriptionEpisode struct {
	ID              string `json:"id"`
	SubscriptionID  string `json:"subscriptionId"`
	SeasonNum       int    `json:"seasonNum"`
	EpisodeNum      int    `json:"episodeNum"`
	Title           string `json:"title"`
	AirDate         string `json:"airDate"`
	Status          string `json:"status"` // upcoming|missing|offline_pending|saved|verified
	TargetStorageID string `json:"targetStorageId"`
	LandedPath      string `json:"landedPath"`
	LandedFileID    string `json:"landedFileId"`
	LandedSize      int64  `json:"landedSize"`
	QualityRank     int    `json:"qualityRank"` // 0=4K 1=1080P 2=720P 3=其他 9=未知
	HasZhSub        bool   `json:"hasZhSub"`
	Priority        int    `json:"priority"` // 0..100 rule-group priority (100 = top tier)
	MissingStrikes  int    `json:"missingStrikes"`
	SourceOrigin    string `json:"sourceOrigin"`
	UpdatedAt       string `json:"updatedAt"`
}

// FilterRuleGroup stores one reusable priority/filter rule expression (MoviePilot style).
type FilterRuleGroup struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	MediaType        string `json:"mediaType"` // ''|movie|tv|anime|variety|adult|other|custom_*
	Category         string `json:"category"`
	RuleString       string `json:"ruleString"`
	IsDefaultSub     bool   `json:"isDefaultSub"`
	IsDefaultUpgrade bool   `json:"isDefaultUpgrade"`
	SortOrder        int    `json:"sortOrder"`
	CreatedAt        string `json:"createdAt"`
	UpdatedAt        string `json:"updatedAt"`
}

// SubscriptionHistory archives a completed or manually archived subscription snapshot.
type SubscriptionHistory struct {
	ID                 string         `json:"id"`
	OriginalSubID      string         `json:"originalSubId"`
	Title              string         `json:"title"`
	Aliases            []string       `json:"aliases"`
	MediaType          string         `json:"mediaType"`
	Year               int            `json:"year"`
	SeasonNum          int            `json:"seasonNum"`
	TMDBID             int            `json:"tmdbId"`
	BangumiID          int            `json:"bgmId"`
	DoubanID           string         `json:"doubanId"`
	IMDBID             string         `json:"imdbId"`
	PosterURL          string         `json:"posterUrl"`
	BackdropURL        string         `json:"backdropUrl"`
	VoteAverage        float64        `json:"voteAverage"`
	Overview           string         `json:"overview"`
	EpisodeGroup       string         `json:"episodeGroup"`
	StartEpisode       int            `json:"startEpisode"`
	TotalEpisode       int            `json:"totalEpisode"`
	PrimaryStorageID   string         `json:"primaryStorageId"`
	PrimaryDstPath     string         `json:"primaryDstPath"`
	SecondaryStorageID string         `json:"secondaryStorageId"`
	SecondaryDstPath   string         `json:"secondaryDstPath"`
	RoutingPolicy      string         `json:"routingPolicy"`
	LinkedPipelineID   string         `json:"linkedPipelineId"`
	AllowUpgrade       bool           `json:"allowUpgrade"`
	BestVersionFull    bool           `json:"bestVersionFull"`
	FinalPriority      int            `json:"finalPriority"`
	FilterSnapshot     map[string]any `json:"filterSnapshot"`
	ArchiveReason      string         `json:"archiveReason"` // completed|manual
	CompletedAt        string         `json:"completedAt"`
}

// DefaultSubscribeConfig defines field-level defaults applied when creating a subscription of a given mediaType.
type DefaultSubscribeConfig struct {
	Label               string   `json:"label,omitempty"`
	PrimaryStorageID    string   `json:"primaryStorageId"`
	PrimaryDstPath      string   `json:"primaryDstPath"`
	SecondaryStorageID  string   `json:"secondaryStorageId"`
	SecondaryDstPath    string   `json:"secondaryDstPath"`
	RoutingPolicy       string   `json:"routingPolicy"`
	LinkedPipelineID    string   `json:"linkedPipelineId"`
	AutoMode            string   `json:"autoMode"`
	ZhOnly              bool     `json:"zhOnly"`
	MinQuality          string   `json:"minQuality"`
	MinSeeds            int      `json:"minSeeds"`
	Quality             string   `json:"quality"`
	Resolution          string   `json:"resolution"`
	Effect              string   `json:"effect"`
	IncludeRegex        string   `json:"includeRegex"`
	ExcludeRegex        string   `json:"excludeRegex"`
	FilterGroupIDs      []string `json:"filterGroupIds"`
	CustomWords         string   `json:"customWords"`
	SourceSites         []string `json:"sourceSites"`
	SearchIntervalHours int      `json:"searchIntervalHours"`
	AllowUpgrade        bool     `json:"allowUpgrade"`
	BestVersionFull     bool     `json:"bestVersionFull"`
}

// SubscriptionCandidate persists a discovered candidate resource for auto/AI/human decisioning.
type SubscriptionCandidate struct {
	ID             string         `json:"id"`
	SubscriptionID string         `json:"subscriptionId"`
	Fingerprint    string         `json:"fingerprint"`
	Origin         string         `json:"origin"` // old_share|old_detail|tg|hgeme
	OriginRef      string         `json:"originRef"`
	Sharer         string         `json:"sharer,omitempty"`
	Kind           string         `json:"kind"` // share_guangya|share_123|magnet
	Title          string         `json:"title"`
	URL            string         `json:"url"`
	PassCode       string         `json:"passCode"`
	InfoHash       string         `json:"infoHash"`
	ShareFileIDs   []string       `json:"shareFileIds"`
	Episodes       []int          `json:"episodes"`
	HasZhSub       bool           `json:"hasZhSub"`
	QualityRank    int            `json:"qualityRank"`
	SizeBytes      int64          `json:"sizeBytes"`
	Seeds          int            `json:"seeds"`
	ActivityLabel  string         `json:"activityLabel"`
	Confidence     float64        `json:"confidence"`
	Score          float64        `json:"score"`
	Status         string         `json:"status"` // pending_approval|needs_ai_review|approved|executed|rejected|failed
	DecisionNote   string         `json:"decisionNote"`
	RawMeta        map[string]any `json:"rawMeta"`
	CreatedAt      string         `json:"createdAt"`
	UpdatedAt      string         `json:"updatedAt"`
}

// SubscriptionOfflineJob tracks one asynchronous cloud magnet/URL offline download.
type SubscriptionOfflineJob struct {
	ID             string `json:"id"`
	SubscriptionID string `json:"subscriptionId"`
	CandidateID    string `json:"candidateId"`
	StorageID      string `json:"storageId"`
	Provider       string `json:"provider"` // guangya|pan123
	RemoteTaskID   string `json:"remoteTaskId"`
	MagnetURL      string `json:"magnetUrl"`
	TargetDir      string `json:"targetDir"`
	Episodes       []int  `json:"episodes"`
	Status         string `json:"status"` // pending|running|completed|failed|archived
	Progress        int    `json:"progress"`
	LastError       string `json:"lastError"`
	PreSnapshotJSON string `json:"preSnapshotJson,omitempty"`
	CreatedAt       string `json:"createdAt"`
	UpdatedAt      string `json:"updatedAt"`
}

// TGSourceChannel configures one Telegram channel in the searchable resource pool.
type TGSourceChannel struct {
	ID            string   `json:"id"`
	ChatRef       string   `json:"chatRef"`
	Title         string   `json:"title"`
	DriveTags     []string `json:"driveTags"`
	Priority      int      `json:"priority"`
	Enabled       bool     `json:"enabled"`
	LastCursorISO    string   `json:"lastCursorIso"`
	BackfillBeforeID string   `json:"backfillBeforeId,omitempty"`
	BackfillHighID   int64    `json:"backfillHighId,omitempty"`
	LastCheckedAt    string   `json:"lastCheckedAt"`
	LastError     string   `json:"lastError"`
	UpdatedAt     string   `json:"updatedAt"`
}

func scanSubscription(sc interface{ Scan(dest ...any) error }) (Subscription, error) {
	var s Subscription
	var aliasesRaw, fgsRaw, sitesRaw string
	var zhInt, upgInt, manTotalInt, fullInt int
	err := sc.Scan(
		&s.ID, &s.Title, &aliasesRaw, &s.MediaType, &s.Year, &s.SeasonNum,
		&s.TMDBID, &s.BangumiID, &s.DoubanID, &s.IMDBID,
		&s.PrimaryStorageID, &s.PrimaryDstPath, &s.SecondaryStorageID, &s.SecondaryDstPath,
		&s.RoutingPolicy, &s.LinkedPipelineID, &s.AutoMode, &zhInt, &s.MinQuality, &s.MinSeeds, &upgInt,
		&s.ScheduleOverrideJSON,
		&s.PosterURL, &s.BackdropURL, &s.VoteAverage, &s.Overview,
		&s.Keyword, &s.Quality, &s.Resolution, &s.Effect,
		&s.IncludeRegex, &s.ExcludeRegex, &fgsRaw, &s.CustomWords, &sitesRaw,
		&s.StartEpisode, &s.TotalEpisode, &manTotalInt, &s.LackEpisode,
		&s.EpisodeGroup, &s.SearchIntervalHours, &fullInt, &s.CurrentPriority, &s.OriginalLang,
		&s.Status, &s.WindowState, &s.WindowRetryCount,
		&s.LastCheckAt, &s.NextCheckAt, &s.LastError,
		&s.LastMirrorStatus, &s.LastMirrorNote, &s.LastMirrorAt,
		&s.CreatedAt, &s.UpdatedAt,
	)
	if err != nil {
		return Subscription{}, err
	}
	_ = json.Unmarshal([]byte(aliasesRaw), &s.Aliases)
	if s.Aliases == nil {
		s.Aliases = []string{}
	}
	_ = json.Unmarshal([]byte(fgsRaw), &s.FilterGroupIDs)
	if s.FilterGroupIDs == nil {
		s.FilterGroupIDs = []string{}
	}
	_ = json.Unmarshal([]byte(sitesRaw), &s.SourceSites)
	if s.SourceSites == nil {
		s.SourceSites = []string{}
	}
	if s.StartEpisode <= 0 {
		s.StartEpisode = 1
	}
	s.ZhOnly = zhInt != 0
	s.AllowUpgrade = upgInt != 0
	s.ManualTotalEpisode = manTotalInt != 0
	s.BestVersionFull = fullInt != 0
	return s, nil
}

const subSelectCols = `id,title,aliases_json,media_type,year,season_num,tmdb_id,bgm_id,douban_id,imdb_id,
	primary_storage_id,primary_dst_path,secondary_storage_id,secondary_dst_path,
	routing_policy,linked_pipeline_id,auto_mode,zh_only,min_quality,min_seeds,allow_upgrade,
	schedule_override_json,
	poster_url,backdrop_url,vote_average,overview,
	keyword,quality,resolution,effect,
	include_regex,exclude_regex,filter_group_ids_json,custom_words,source_sites_json,
	start_episode,total_episode,manual_total_episode,lack_episode,
	episode_group,search_interval_hours,best_version_full,current_priority,original_lang,
	status,window_state,window_retry_count,
	last_check_at,next_check_at,last_error,last_mirror_status,last_mirror_note,last_mirror_at,created_at,updated_at`

func (d *DB) ListSubscriptions() ([]Subscription, error) {
	rows, err := d.sql.Query(`SELECT ` + subSelectCols + ` FROM subscriptions ORDER BY updated_at DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Subscription, 0)
	for rows.Next() {
		s, err := scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (d *DB) ListDueSubscriptions(nowISO string) ([]Subscription, error) {
	rows, err := d.sql.Query(
		`SELECT `+subSelectCols+` FROM subscriptions WHERE status='airing' AND (next_check_at='' OR next_check_at<=?) ORDER BY next_check_at ASC`,
		nowISO,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Subscription, 0)
	for rows.Next() {
		s, err := scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (d *DB) GetSubscription(id string) (Subscription, error) {
	row := d.conn().QueryRow(`SELECT `+subSelectCols+` FROM subscriptions WHERE id=?`, id)
	return scanSubscription(row)
}

func (d *DB) SaveSubscription(s Subscription) (Subscription, error) {
	if strings.TrimSpace(s.Title) == "" {
		return Subscription{}, fmt.Errorf("订阅剧名不能为空")
	}
	if strings.TrimSpace(s.PrimaryStorageID) == "" || strings.TrimSpace(s.PrimaryDstPath) == "" {
		return Subscription{}, fmt.Errorf("必须指定主存储 ID 与主目标目录")
	}
	now := nowISO()
	if s.ID == "" {
		s.ID = "sub_" + randomHex(5)
	}
	if s.CreatedAt == "" {
		s.CreatedAt = now
	}
	s.UpdatedAt = now
	if s.MediaType == "" {
		s.MediaType = "tv"
	}
	if s.SeasonNum <= 0 {
		s.SeasonNum = 1
	}
	if s.RoutingPolicy == "" {
		s.RoutingPolicy = "prefer_primary"
	}
	if s.AutoMode != "ask_first" && s.AutoMode != "auto" {
		s.AutoMode = "auto"
	}
	if s.MinQuality == "" {
		s.MinQuality = "1080p"
	}
	if s.ScheduleOverrideJSON == "" {
		s.ScheduleOverrideJSON = "{}"
	}
	if s.Status == "" {
		s.Status = "airing"
	}
	if s.WindowState == "" {
		s.WindowState = "UPCOMING"
	}
	if s.Aliases == nil {
		s.Aliases = []string{}
	}
	if s.FilterGroupIDs == nil {
		s.FilterGroupIDs = []string{}
	}
	if s.SourceSites == nil {
		s.SourceSites = []string{}
	}
	if s.StartEpisode <= 0 {
		s.StartEpisode = 1
	}
	if s.TotalEpisode < 0 {
		s.TotalEpisode = 0
	}
	if s.SearchIntervalHours < 0 {
		s.SearchIntervalHours = 0
	} else if s.SearchIntervalHours > 8760 {
		s.SearchIntervalHours = 8760
	}
	aliasesRaw, _ := json.Marshal(s.Aliases)
	fgsRaw, _ := json.Marshal(s.FilterGroupIDs)
	sitesRaw, _ := json.Marshal(s.SourceSites)
	zhInt, upgInt, manTotalInt, fullInt := 0, 0, 0, 0
	if s.ZhOnly {
		zhInt = 1
	}
	if s.AllowUpgrade {
		upgInt = 1
	}
	if s.ManualTotalEpisode {
		manTotalInt = 1
	}
	if s.BestVersionFull {
		fullInt = 1
	}
	_, err := d.conn().Exec(`INSERT INTO subscriptions(`+subSelectCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			title=excluded.title, aliases_json=excluded.aliases_json, media_type=excluded.media_type,
			year=excluded.year, season_num=excluded.season_num, tmdb_id=excluded.tmdb_id, bgm_id=excluded.bgm_id, douban_id=excluded.douban_id, imdb_id=excluded.imdb_id,
			primary_storage_id=excluded.primary_storage_id, primary_dst_path=excluded.primary_dst_path,
			secondary_storage_id=excluded.secondary_storage_id, secondary_dst_path=excluded.secondary_dst_path,
			routing_policy=excluded.routing_policy, linked_pipeline_id=excluded.linked_pipeline_id,
			auto_mode=excluded.auto_mode, zh_only=excluded.zh_only, min_quality=excluded.min_quality,
			min_seeds=excluded.min_seeds, allow_upgrade=excluded.allow_upgrade,
			schedule_override_json=excluded.schedule_override_json,
			poster_url=excluded.poster_url, backdrop_url=excluded.backdrop_url,
			vote_average=excluded.vote_average, overview=excluded.overview,
			keyword=excluded.keyword, quality=excluded.quality, resolution=excluded.resolution, effect=excluded.effect,
			include_regex=excluded.include_regex, exclude_regex=excluded.exclude_regex,
			filter_group_ids_json=excluded.filter_group_ids_json, custom_words=excluded.custom_words,
			source_sites_json=excluded.source_sites_json,
			start_episode=excluded.start_episode, total_episode=excluded.total_episode,
			manual_total_episode=excluded.manual_total_episode, lack_episode=excluded.lack_episode,
			episode_group=excluded.episode_group, search_interval_hours=excluded.search_interval_hours,
			best_version_full=excluded.best_version_full, current_priority=excluded.current_priority,
			original_lang=excluded.original_lang,
			status=excluded.status,
			window_state=excluded.window_state, window_retry_count=excluded.window_retry_count,
			last_check_at=excluded.last_check_at, next_check_at=excluded.next_check_at,
			last_error=excluded.last_error,
			last_mirror_status=CASE WHEN excluded.last_mirror_at<>'' THEN excluded.last_mirror_status ELSE subscriptions.last_mirror_status END,
			last_mirror_note=CASE WHEN excluded.last_mirror_at<>'' THEN excluded.last_mirror_note ELSE subscriptions.last_mirror_note END,
			last_mirror_at=CASE WHEN excluded.last_mirror_at<>'' THEN excluded.last_mirror_at ELSE subscriptions.last_mirror_at END,
			updated_at=excluded.updated_at`,
		s.ID, s.Title, string(aliasesRaw), s.MediaType, s.Year, s.SeasonNum,
		s.TMDBID, s.BangumiID, s.DoubanID, s.IMDBID,
		s.PrimaryStorageID, s.PrimaryDstPath, s.SecondaryStorageID, s.SecondaryDstPath,
		s.RoutingPolicy, s.LinkedPipelineID, s.AutoMode, zhInt, s.MinQuality, s.MinSeeds, upgInt,
		s.ScheduleOverrideJSON,
		s.PosterURL, s.BackdropURL, s.VoteAverage, s.Overview,
		s.Keyword, s.Quality, s.Resolution, s.Effect,
		s.IncludeRegex, s.ExcludeRegex, string(fgsRaw), s.CustomWords, string(sitesRaw),
		s.StartEpisode, s.TotalEpisode, manTotalInt, s.LackEpisode,
		s.EpisodeGroup, s.SearchIntervalHours, fullInt, s.CurrentPriority, s.OriginalLang,
		s.Status, s.WindowState, s.WindowRetryCount,
		s.LastCheckAt, s.NextCheckAt, s.LastError,
		s.LastMirrorStatus, s.LastMirrorNote, s.LastMirrorAt,
		s.CreatedAt, s.UpdatedAt,
	)
	if err != nil {
		return Subscription{}, err
	}
	return s, nil
}

func (d *DB) UpdateSubscriptionRuntime(id, status, windowState string, retryCount int, lastCheck, nextCheck, lastErr string) error {
	if status == "" {
		_, err := d.sql.Exec(
			`UPDATE subscriptions SET window_state=?, window_retry_count=?, last_check_at=?, next_check_at=?, last_error=?, updated_at=? WHERE id=?`,
			windowState, retryCount, lastCheck, nextCheck, lastErr, nowISO(), id,
		)
		return err
	}
	_, err := d.sql.Exec(
		`UPDATE subscriptions SET status=?, window_state=?, window_retry_count=?, last_check_at=?, next_check_at=?, last_error=?, updated_at=? WHERE id=?`,
		status, windowState, retryCount, lastCheck, nextCheck, lastErr, nowISO(), id,
	)
	return err
}

// UpdateSubscriptionMirrorStatus persists the outcome of the latest secondary-drive mirror attempt.
func (d *DB) UpdateSubscriptionMirrorStatus(id, status, note string) error {
	now := nowISO()
	_, err := d.sql.Exec(
		`UPDATE subscriptions SET last_mirror_status=?, last_mirror_note=?, last_mirror_at=?, updated_at=? WHERE id=?`,
		strings.TrimSpace(status), strings.TrimSpace(note), now, now, id,
	)
	return err
}

func (d *DB) DeleteSubscription(id string) error {
	return d.withTx(func(txd *DB) error {
		if _, err := txd.conn().Exec(`DELETE FROM deletion_queue WHERE pipeline_id=? AND origin='sub_upgrade' AND status IN ('ready','blocked')`, id); err != nil {
			return err
		}
		_, err := txd.conn().Exec(`DELETE FROM subscriptions WHERE id=?`, id)
		return err
	})
}

/* ---------------- Sources ---------------- */

// RestoreDeletedSubscription atomically restores a deleted subscription alongside its sources and episodes.
func (d *DB) RestoreDeletedSubscription(sub Subscription, sources []SubscriptionSource, episodes []SubscriptionEpisode) (Subscription, error) {
	var saved Subscription
	err := d.withTx(func(txd *DB) error {
		var serr error
		saved, serr = txd.SaveSubscription(sub)
		if serr != nil {
			return serr
		}
		for _, src := range sources {
			if _, uerr := txd.UpsertSubscriptionSource(src); uerr != nil {
				return fmt.Errorf("source %s: %w", src.ID, uerr)
			}
		}
		for _, ep := range episodes {
			if eerr := txd.UpsertSubscriptionEpisode(ep); eerr != nil {
				return fmt.Errorf("episode S%dE%d: %w", ep.SeasonNum, ep.EpisodeNum, eerr)
			}
		}
		return nil
	})
	if err != nil {
		return Subscription{}, err
	}
	return saved, nil
}

func (d *DB) ListSubscriptionSources(subID string) ([]SubscriptionSource, error) {
	rows, err := d.sql.Query(`SELECT id,subscription_id,source_type,source_url,pass_code,label,snapshot_json,status,fail_count,last_checked_at,last_new_item_at,last_error,created_at,updated_at
		FROM subscription_sources WHERE subscription_id=? ORDER BY created_at ASC`, subID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SubscriptionSource, 0)
	for rows.Next() {
		var s SubscriptionSource
		if err := rows.Scan(&s.ID, &s.SubscriptionID, &s.SourceType, &s.SourceURL, &s.PassCode, &s.Label, &s.SnapshotJSON, &s.Status, &s.FailCount, &s.LastCheckedAt, &s.LastNewItemAt, &s.LastError, &s.CreatedAt, &s.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (d *DB) UpsertSubscriptionSource(s SubscriptionSource) (SubscriptionSource, error) {
	now := nowISO()
	if s.ID == "" {
		s.ID = "src_" + randomHex(5)
	}
	if s.SnapshotJSON == "" {
		s.SnapshotJSON = "{}"
	}
	if s.Status == "" {
		s.Status = "active"
	}
	if s.CreatedAt == "" {
		s.CreatedAt = now
	}
	s.UpdatedAt = now
	_, err := d.conn().Exec(`INSERT INTO subscription_sources(id,subscription_id,source_type,source_url,pass_code,label,snapshot_json,status,fail_count,last_checked_at,last_new_item_at,last_error,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(subscription_id, source_type, source_url) DO UPDATE SET
			pass_code=CASE WHEN excluded.pass_code!='' THEN excluded.pass_code ELSE subscription_sources.pass_code END,
			label=CASE WHEN excluded.label!='' THEN excluded.label ELSE subscription_sources.label END,
			status=CASE WHEN subscription_sources.status IN ('disabled_self_share','expired') THEN subscription_sources.status ELSE excluded.status END,
			updated_at=excluded.updated_at`,
		s.ID, s.SubscriptionID, s.SourceType, s.SourceURL, s.PassCode, s.Label, s.SnapshotJSON, s.Status, s.FailCount, s.LastCheckedAt, s.LastNewItemAt, s.LastError, s.CreatedAt, s.UpdatedAt,
	)
	if err != nil {
		return SubscriptionSource{}, err
	}
	var out SubscriptionSource
	if qerr := d.conn().QueryRow(
		`SELECT id,subscription_id,source_type,source_url,pass_code,label,snapshot_json,status,fail_count,last_checked_at,last_new_item_at,last_error,created_at,updated_at
		 FROM subscription_sources WHERE subscription_id=? AND source_type=? AND source_url=?`,
		s.SubscriptionID, s.SourceType, s.SourceURL,
	).Scan(&out.ID, &out.SubscriptionID, &out.SourceType, &out.SourceURL, &out.PassCode, &out.Label, &out.SnapshotJSON, &out.Status, &out.FailCount, &out.LastCheckedAt, &out.LastNewItemAt, &out.LastError, &out.CreatedAt, &out.UpdatedAt); qerr != nil {
		return s, nil
	}
	return out, nil
}

func (d *DB) UpdateSubscriptionSourceState(id, status, snapshotJSON string, failCount int, lastChecked, lastNewItem, lastErr string) error {
	_, err := d.sql.Exec(
		`UPDATE subscription_sources SET status=?, snapshot_json=?, fail_count=?, last_checked_at=?, last_new_item_at=?, last_error=?, updated_at=? WHERE id=?`,
		status, snapshotJSON, failCount, lastChecked, lastNewItem, lastErr, nowISO(), id,
	)
	return err
}

func (d *DB) DeleteSubscriptionSource(id string) error {
	_, err := d.sql.Exec(`DELETE FROM subscription_sources WHERE id=?`, id)
	return err
}

/* ---------------- Episodes ---------------- */

func (d *DB) ListSubscriptionEpisodes(subID string) ([]SubscriptionEpisode, error) {
	rows, err := d.sql.Query(`SELECT id,subscription_id,season_num,episode_num,title,air_date,status,target_storage_id,landed_path,landed_file_id,landed_size,quality_rank,has_zh_sub,priority,missing_strikes,source_origin,updated_at
		FROM subscription_episodes WHERE subscription_id=? ORDER BY season_num ASC, episode_num ASC`, subID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SubscriptionEpisode, 0)
	for rows.Next() {
		var e SubscriptionEpisode
		var zhInt int
		if err := rows.Scan(&e.ID, &e.SubscriptionID, &e.SeasonNum, &e.EpisodeNum, &e.Title, &e.AirDate, &e.Status, &e.TargetStorageID, &e.LandedPath, &e.LandedFileID, &e.LandedSize, &e.QualityRank, &zhInt, &e.Priority, &e.MissingStrikes, &e.SourceOrigin, &e.UpdatedAt); err != nil {
			return nil, err
		}
		e.HasZhSub = zhInt != 0
		out = append(out, e)
	}
	return out, rows.Err()
}

func (d *DB) UpsertSubscriptionEpisode(e SubscriptionEpisode) error {
	if e.ID == "" {
		e.ID = fmt.Sprintf("ep_%s_%d_%d", e.SubscriptionID, e.SeasonNum, e.EpisodeNum)
	}
	if e.Status == "" {
		e.Status = "upcoming"
	}
	if e.QualityRank == 0 && e.LandedPath == "" {
		e.QualityRank = 9
	}
	e.UpdatedAt = nowISO()
	zhInt := 0
	if e.HasZhSub {
		zhInt = 1
	}
	return d.withTx(func(txd *DB) error {
		_, err := txd.conn().Exec(`INSERT INTO subscription_episodes(id,subscription_id,season_num,episode_num,title,air_date,status,target_storage_id,landed_path,landed_file_id,landed_size,quality_rank,has_zh_sub,priority,source_origin,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(subscription_id, season_num, episode_num) DO UPDATE SET
				title=CASE WHEN excluded.title!='' THEN excluded.title ELSE subscription_episodes.title END,
				air_date=CASE WHEN excluded.air_date!='' THEN excluded.air_date ELSE subscription_episodes.air_date END,
				status=CASE WHEN subscription_episodes.status IN ('verified','saved','offline_pending') THEN subscription_episodes.status ELSE excluded.status END,
				updated_at=excluded.updated_at`,
			e.ID, e.SubscriptionID, e.SeasonNum, e.EpisodeNum, e.Title, e.AirDate, e.Status, e.TargetStorageID, e.LandedPath, e.LandedFileID, e.LandedSize, e.QualityRank, zhInt, e.Priority, e.SourceOrigin, e.UpdatedAt,
		)
		if err != nil {
			return err
		}
		if e.SeasonNum > 0 {
			_, _ = txd.conn().Exec(
				`UPDATE subscription_episodes SET
					title=CASE WHEN title='' THEN COALESCE((SELECT title FROM subscription_episodes WHERE subscription_id=? AND season_num=0 AND episode_num=?),'') ELSE title END,
					air_date=CASE WHEN air_date='' THEN COALESCE((SELECT air_date FROM subscription_episodes WHERE subscription_id=? AND season_num=0 AND episode_num=?),'') ELSE air_date END
				 WHERE subscription_id=? AND season_num=? AND episode_num=?`,
				e.SubscriptionID, e.EpisodeNum, e.SubscriptionID, e.EpisodeNum, e.SubscriptionID, e.SeasonNum, e.EpisodeNum,
			)
			_, err = txd.conn().Exec(`DELETE FROM subscription_episodes WHERE subscription_id=? AND season_num=0 AND episode_num=? AND status NOT IN ('verified','saved','offline_pending')`, e.SubscriptionID, e.EpisodeNum)
		}
		return err
	})
}

func (d *DB) MarkEpisodeVerified(subID string, seasonNum, epNum int, storageID, landedPath, landedFileID string, size int64, qualityRank int, hasZh bool, origin string) error {
	return d.MarkEpisodeVerifiedWithPriority(subID, seasonNum, epNum, storageID, landedPath, landedFileID, size, qualityRank, hasZh, 0, origin)
}

func (d *DB) MarkEpisodeVerifiedWithPriority(subID string, seasonNum, epNum int, storageID, landedPath, landedFileID string, size int64, qualityRank int, hasZh bool, priority int, origin string) error {
	id := fmt.Sprintf("ep_%s_%d_%d", subID, seasonNum, epNum)
	zhInt := 0
	if hasZh {
		zhInt = 1
	}
	if priority < 0 {
		priority = 0
	} else if priority > 100 {
		priority = 100
	}
	now := nowISO()
	return d.withTx(func(txd *DB) error {
		_, err := txd.conn().Exec(`INSERT INTO subscription_episodes(id,subscription_id,season_num,episode_num,title,air_date,status,target_storage_id,landed_path,landed_file_id,landed_size,quality_rank,has_zh_sub,priority,source_origin,updated_at)
			VALUES(?,?,?,?,'','','verified',?,?,?,?,?,?,?,?,?)
			ON CONFLICT(subscription_id, season_num, episode_num) DO UPDATE SET
				status='verified',
				target_storage_id=CASE
					WHEN subscription_episodes.status='verified' AND (
						excluded.priority < subscription_episodes.priority
						OR (excluded.priority = subscription_episodes.priority AND (
							excluded.quality_rank > subscription_episodes.quality_rank
							OR (excluded.quality_rank = subscription_episodes.quality_rank AND excluded.has_zh_sub = 0 AND subscription_episodes.has_zh_sub != 0)
						))
					) THEN subscription_episodes.target_storage_id
					WHEN excluded.target_storage_id!='' THEN excluded.target_storage_id
					ELSE subscription_episodes.target_storage_id
				END,
				landed_path=CASE
					WHEN subscription_episodes.status='verified' AND (
						excluded.priority < subscription_episodes.priority
						OR (excluded.priority = subscription_episodes.priority AND (
							excluded.quality_rank > subscription_episodes.quality_rank
							OR (excluded.quality_rank = subscription_episodes.quality_rank AND excluded.has_zh_sub = 0 AND subscription_episodes.has_zh_sub != 0)
						))
					) THEN subscription_episodes.landed_path
					WHEN excluded.landed_path!='' THEN excluded.landed_path
					ELSE subscription_episodes.landed_path
				END,
				landed_file_id=CASE
					WHEN subscription_episodes.status='verified' AND (
						excluded.priority < subscription_episodes.priority
						OR (excluded.priority = subscription_episodes.priority AND (
							excluded.quality_rank > subscription_episodes.quality_rank
							OR (excluded.quality_rank = subscription_episodes.quality_rank AND excluded.has_zh_sub = 0 AND subscription_episodes.has_zh_sub != 0)
						))
					) THEN subscription_episodes.landed_file_id
					WHEN excluded.landed_path!='' THEN excluded.landed_file_id
					ELSE subscription_episodes.landed_file_id
				END,
				landed_size=CASE
					WHEN subscription_episodes.status='verified' AND (
						excluded.priority < subscription_episodes.priority
						OR (excluded.priority = subscription_episodes.priority AND (
							excluded.quality_rank > subscription_episodes.quality_rank
							OR (excluded.quality_rank = subscription_episodes.quality_rank AND excluded.has_zh_sub = 0 AND subscription_episodes.has_zh_sub != 0)
						))
					) THEN subscription_episodes.landed_size
					WHEN excluded.landed_path!='' AND excluded.landed_path!=subscription_episodes.landed_path THEN CASE WHEN excluded.landed_size>0 THEN excluded.landed_size ELSE 0 END
					WHEN excluded.landed_path!='' AND excluded.landed_size>0 THEN excluded.landed_size
					ELSE subscription_episodes.landed_size
				END,
				missing_strikes=0,
				quality_rank=CASE
					WHEN subscription_episodes.status='verified' AND (
						excluded.priority < subscription_episodes.priority
						OR (excluded.priority = subscription_episodes.priority AND (
							excluded.quality_rank > subscription_episodes.quality_rank
							OR (excluded.quality_rank = subscription_episodes.quality_rank AND excluded.has_zh_sub = 0 AND subscription_episodes.has_zh_sub != 0)
						))
					) THEN subscription_episodes.quality_rank
					ELSE excluded.quality_rank
				END,
				has_zh_sub=CASE
					WHEN subscription_episodes.status='verified' AND (
						excluded.priority < subscription_episodes.priority
						OR (excluded.priority = subscription_episodes.priority AND (
							excluded.quality_rank > subscription_episodes.quality_rank
							OR (excluded.quality_rank = subscription_episodes.quality_rank AND excluded.has_zh_sub = 0 AND subscription_episodes.has_zh_sub != 0)
						))
					) THEN subscription_episodes.has_zh_sub
					ELSE excluded.has_zh_sub
				END,
				priority=CASE WHEN excluded.priority>subscription_episodes.priority THEN excluded.priority ELSE subscription_episodes.priority END,
				source_origin=CASE
					WHEN subscription_episodes.status='verified' AND (
						excluded.priority < subscription_episodes.priority
						OR (excluded.priority = subscription_episodes.priority AND (
							excluded.quality_rank > subscription_episodes.quality_rank
							OR (excluded.quality_rank = subscription_episodes.quality_rank AND excluded.has_zh_sub = 0 AND subscription_episodes.has_zh_sub != 0)
						))
					) THEN subscription_episodes.source_origin
					WHEN excluded.source_origin!='' THEN excluded.source_origin
					ELSE subscription_episodes.source_origin
				END,
				updated_at=excluded.updated_at`,
			id, subID, seasonNum, epNum, storageID, landedPath, landedFileID, size, qualityRank, zhInt, priority, origin, now,
		)
		if err != nil {
			return err
		}
		if seasonNum > 0 {
			_, _ = txd.conn().Exec(
				`UPDATE subscription_episodes SET
					title=CASE WHEN title='' THEN COALESCE((SELECT title FROM subscription_episodes WHERE subscription_id=? AND season_num=0 AND episode_num=?),'') ELSE title END,
					air_date=CASE WHEN air_date='' THEN COALESCE((SELECT air_date FROM subscription_episodes WHERE subscription_id=? AND season_num=0 AND episode_num=?),'') ELSE air_date END
				 WHERE subscription_id=? AND season_num=? AND episode_num=?`,
				subID, epNum, subID, epNum, subID, seasonNum, epNum,
			)
			_, err = txd.conn().Exec(`DELETE FROM subscription_episodes WHERE subscription_id=? AND season_num=0 AND episode_num=?`, subID, epNum)
		}
		return err
	})
}

func (d *DB) UpdateSubscriptionProgress(id string, lackEpisode, currentPriority, totalEpisode int, updateTotal bool) error {
	if lackEpisode < 0 {
		lackEpisode = 0
	}
	if currentPriority < 0 {
		currentPriority = 0
	} else if currentPriority > 100 {
		currentPriority = 100
	}
	if updateTotal {
		_, err := d.sql.Exec(
			`UPDATE subscriptions SET lack_episode=?, current_priority=?, total_episode=?, updated_at=? WHERE id=?`,
			lackEpisode, currentPriority, totalEpisode, nowISO(), id,
		)
		return err
	}
	_, err := d.sql.Exec(
		`UPDATE subscriptions SET lack_episode=?, current_priority=?, updated_at=? WHERE id=?`,
		lackEpisode, currentPriority, nowISO(), id,
	)
	return err
}

func (d *DB) UpdateSubscriptionMetadata(id, posterURL, backdropURL string, voteAverage float64, overview string, totalEpisode int, updateTotal bool) error {
	if updateTotal && totalEpisode > 0 {
		_, err := d.sql.Exec(
			`UPDATE subscriptions SET
				poster_url=CASE WHEN ?!='' THEN ? ELSE poster_url END,
				backdrop_url=CASE WHEN ?!='' THEN ? ELSE backdrop_url END,
				vote_average=CASE WHEN ?>0 THEN ? ELSE vote_average END,
				overview=CASE WHEN ?!='' THEN ? ELSE overview END,
				total_episode=?, updated_at=? WHERE id=?`,
			posterURL, posterURL, backdropURL, backdropURL, voteAverage, voteAverage, overview, overview, totalEpisode, nowISO(), id,
		)
		return err
	}
	_, err := d.sql.Exec(
		`UPDATE subscriptions SET
			poster_url=CASE WHEN ?!='' THEN ? ELSE poster_url END,
			backdrop_url=CASE WHEN ?!='' THEN ? ELSE backdrop_url END,
			vote_average=CASE WHEN ?>0 THEN ? ELSE vote_average END,
			overview=CASE WHEN ?!='' THEN ? ELSE overview END,
			updated_at=? WHERE id=?`,
		posterURL, posterURL, backdropURL, backdropURL, voteAverage, voteAverage, overview, overview, nowISO(), id,
	)
	return err
}

// UpdateSubscriptionOriginalLang persists TMDB original_language without overwriting unrelated fields.
func (d *DB) UpdateSubscriptionOriginalLang(id, lang string) error {
	lang = strings.TrimSpace(lang)
	if lang == "" {
		return nil
	}
	_, err := d.sql.Exec(`UPDATE subscriptions SET original_lang=?, updated_at=? WHERE id=?`, lang, nowISO(), id)
	return err
}

// UpdateSubscriptionScheduleOverride atomically updates only schedule_override_json.
func (d *DB) UpdateSubscriptionScheduleOverride(id, overrideJSON string) error {
	if strings.TrimSpace(overrideJSON) == "" {
		overrideJSON = "{}"
	}
	_, err := d.sql.Exec(`UPDATE subscriptions SET schedule_override_json=?, updated_at=? WHERE id=?`, overrideJSON, nowISO(), id)
	return err
}

// ResetSubscriptionProgress clears episode landing facts, candidates, source snapshots, active offline jobs
// and queued upgrade deletions while preserving manual_total_episode, rules and bound sources.
func (d *DB) ResetSubscriptionProgress(id string) error {
	return d.withTx(func(txd *DB) error {
		now := nowISO()
		today := time.Now().UTC().Format("2006-01-02")
		var totalEp, startEp int
		var mediaType string
		if err := txd.conn().QueryRow(`SELECT total_episode, start_episode, media_type FROM subscriptions WHERE id=?`, id).Scan(&totalEp, &startEp, &mediaType); err != nil {
			return err
		}
		if startEp <= 0 {
			startEp = 1
		}
		lack := 0
		if totalEp >= startEp {
			lack = totalEp - startEp + 1
		}
		isSingle := strings.EqualFold(mediaType, "movie") || strings.EqualFold(mediaType, "adult")
		if isSingle {
			if _, err := txd.conn().Exec(
				`UPDATE subscription_episodes SET status='missing', target_storage_id='', landed_path='', landed_file_id='', landed_size=0, quality_rank=9, has_zh_sub=0, priority=0, missing_strikes=0, source_origin='', updated_at=? WHERE subscription_id=?`,
				now, id,
			); err != nil {
				return err
			}
		} else {
			if _, err := txd.conn().Exec(
				`UPDATE subscription_episodes SET status=CASE WHEN air_date='' OR air_date<=? THEN 'missing' ELSE 'upcoming' END, target_storage_id='', landed_path='', landed_file_id='', landed_size=0, quality_rank=9, has_zh_sub=0, priority=0, missing_strikes=0, source_origin='', updated_at=? WHERE subscription_id=?`,
				today, now, id,
			); err != nil {
				return err
			}
		}
		if _, err := txd.conn().Exec(`DELETE FROM subscription_candidates WHERE subscription_id=?`, id); err != nil {
			return err
		}
		if _, err := txd.conn().Exec(`UPDATE subscription_sources SET snapshot_json='{}', updated_at=? WHERE subscription_id=?`, now, id); err != nil {
			return err
		}
		if _, err := txd.conn().Exec(`UPDATE subscription_offline_jobs SET status='failed', last_error='订阅已重置', updated_at=? WHERE subscription_id=? AND status IN ('pending','running')`, now, id); err != nil {
			return err
		}
		if _, err := txd.conn().Exec(`DELETE FROM deletion_queue WHERE origin='sub_upgrade' AND pipeline_id=? AND status IN ('ready','blocked')`, id); err != nil {
			return err
		}
		var missingCnt int
		_ = txd.conn().QueryRow(`SELECT COUNT(*) FROM subscription_episodes WHERE subscription_id=? AND status='missing'`, id).Scan(&missingCnt)
		windowState := "UPCOMING"
		if missingCnt > 0 || lack > 0 || isSingle {
			windowState = "WINDOW_ACTIVE"
		}
		if _, err := txd.conn().Exec(
			`UPDATE subscriptions SET status='airing', window_state=?, window_retry_count=0, current_priority=0, lack_episode=?, last_error='', next_check_at='', updated_at=? WHERE id=?`,
			windowState, lack, now, id,
		); err != nil {
			return err
		}
		return nil
	})
}

func (d *DB) SetEpisodeStatus(subID string, seasonNum, epNum int, status string) error {
	id := fmt.Sprintf("ep_%s_%d_%d", subID, seasonNum, epNum)
	return d.withTx(func(txd *DB) error {
		_, err := txd.conn().Exec(
			`INSERT INTO subscription_episodes(id,subscription_id,season_num,episode_num,title,air_date,status,target_storage_id,landed_path,landed_file_id,landed_size,quality_rank,has_zh_sub,priority,source_origin,updated_at)
			 VALUES(?,?,?,?,'','',?,'','','',0,9,0,0,'',?)
			 ON CONFLICT(subscription_id, season_num, episode_num) DO UPDATE SET
			 status=CASE WHEN subscription_episodes.status='verified' THEN subscription_episodes.status ELSE excluded.status END,
			 updated_at=excluded.updated_at`,
			id, subID, seasonNum, epNum, status, nowISO(),
		)
		if err != nil {
			return err
		}
		if seasonNum > 0 {
			_, _ = txd.conn().Exec(
				`UPDATE subscription_episodes SET
					title=CASE WHEN title='' THEN COALESCE((SELECT title FROM subscription_episodes WHERE subscription_id=? AND season_num=0 AND episode_num=?),'') ELSE title END,
					air_date=CASE WHEN air_date='' THEN COALESCE((SELECT air_date FROM subscription_episodes WHERE subscription_id=? AND season_num=0 AND episode_num=?),'') ELSE air_date END
				 WHERE subscription_id=? AND season_num=? AND episode_num=?`,
				subID, epNum, subID, epNum, subID, seasonNum, epNum,
			)
			_, err = txd.conn().Exec(`DELETE FROM subscription_episodes WHERE subscription_id=? AND season_num=0 AND episode_num=? AND status<>'verified'`, subID, epNum)
		}
		return err
	})
}

// MarkEpisodeMissingAfterVerify atomically rolls back a verified episode to missing ONLY when
// its landed_path matches the exact path confirmed gone via a complete scan + os.ErrNotExist Stat.
func (d *DB) MarkEpisodeMissingAfterVerify(subID string, seasonNum, epNum int, expectedLandedPath string) (bool, error) {
	res, err := d.sql.Exec(
		`UPDATE subscription_episodes
		 SET status='missing', target_storage_id='', landed_path='', landed_file_id='', landed_size=0,
		     quality_rank=9, has_zh_sub=0, priority=0, missing_strikes=0, source_origin='', updated_at=?
		 WHERE subscription_id=? AND season_num=? AND episode_num=? AND status='verified' AND landed_path=?`,
		nowISO(), subID, seasonNum, epNum, expectedLandedPath,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// IncrementEpisodeMissingStrikes increments missing_strikes for a verified episode still at expectedLandedPath.
func (d *DB) IncrementEpisodeMissingStrikes(subID string, seasonNum, epNum int, expectedLandedPath string) (int, error) {
	if _, err := d.sql.Exec(
		`UPDATE subscription_episodes
		 SET missing_strikes=missing_strikes+1, updated_at=?
		 WHERE subscription_id=? AND season_num=? AND episode_num=? AND status='verified' AND landed_path=?`,
		nowISO(), subID, seasonNum, epNum, expectedLandedPath,
	); err != nil {
		return 0, err
	}
	var strikes int
	err := d.sql.QueryRow(
		`SELECT missing_strikes FROM subscription_episodes WHERE subscription_id=? AND season_num=? AND episode_num=?`,
		subID, seasonNum, epNum,
	).Scan(&strikes)
	return strikes, err
}

// ResetEpisodeMissingStrikes clears missing_strikes once an episode is confirmed present again.
func (d *DB) ResetEpisodeMissingStrikes(subID string, seasonNum, epNum int) error {
	_, err := d.sql.Exec(
		`UPDATE subscription_episodes SET missing_strikes=0 WHERE subscription_id=? AND season_num=? AND episode_num=? AND missing_strikes>0`,
		subID, seasonNum, epNum,
	)
	return err
}

/* ---------------- Candidates ---------------- */

func scanCandidate(sc interface{ Scan(dest ...any) error }) (SubscriptionCandidate, error) {
	var c SubscriptionCandidate
	var fidsRaw, epsRaw, rawMeta string
	var zhInt int
	err := sc.Scan(
		&c.ID, &c.SubscriptionID, &c.Fingerprint, &c.Origin, &c.OriginRef, &c.Kind,
		&c.Title, &c.URL, &c.PassCode, &c.InfoHash, &fidsRaw, &epsRaw, &zhInt,
		&c.QualityRank, &c.SizeBytes, &c.Seeds, &c.ActivityLabel, &c.Confidence, &c.Score,
		&c.Status, &c.DecisionNote, &rawMeta, &c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		return SubscriptionCandidate{}, err
	}
	c.HasZhSub = zhInt != 0
	_ = json.Unmarshal([]byte(fidsRaw), &c.ShareFileIDs)
	_ = json.Unmarshal([]byte(epsRaw), &c.Episodes)
	_ = json.Unmarshal([]byte(rawMeta), &c.RawMeta)
	if c.Sharer == "" && c.RawMeta != nil {
		if sv, ok := c.RawMeta["sharer"].(string); ok && strings.TrimSpace(sv) != "" {
			c.Sharer = strings.TrimSpace(sv)
		}
	}
	return c, nil
}

const candSelectCols = `id,subscription_id,fingerprint,origin,origin_ref,kind,title,url,pass_code,info_hash,share_file_ids_json,episodes_json,has_zh_sub,quality_rank,size_bytes,seeds,activity_label,confidence,score,status,decision_note,raw_meta_json,created_at,updated_at`

func (d *DB) ListSubscriptionCandidates(subID, statusFilter string) ([]SubscriptionCandidate, error) {
	var rows *sql.Rows
	var err error
	if statusFilter != "" {
		rows, err = d.sql.Query(`SELECT `+candSelectCols+` FROM subscription_candidates WHERE subscription_id=? AND status=? ORDER BY score DESC, created_at DESC`, subID, statusFilter)
	} else {
		rows, err = d.sql.Query(`SELECT `+candSelectCols+` FROM subscription_candidates WHERE subscription_id=? ORDER BY score DESC, created_at DESC`, subID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SubscriptionCandidate, 0)
	for rows.Next() {
		c, err := scanCandidate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (d *DB) GetSubscriptionCandidate(id string) (SubscriptionCandidate, error) {
	row := d.sql.QueryRow(`SELECT `+candSelectCols+` FROM subscription_candidates WHERE id=?`, id)
	return scanCandidate(row)
}

func (d *DB) UpsertSubscriptionCandidate(c SubscriptionCandidate) (SubscriptionCandidate, bool, error) {
	now := nowISO()
	if c.ID == "" {
		c.ID = "cand_" + randomHex(5)
	}
	if c.Status == "" {
		c.Status = "pending_approval"
	}
	if c.CreatedAt == "" {
		c.CreatedAt = now
	}
	c.UpdatedAt = now
	fidsRaw, _ := json.Marshal(c.ShareFileIDs)
	epsRaw, _ := json.Marshal(c.Episodes)
	rawMeta := c.RawMeta
	if sh := strings.TrimSpace(c.Sharer); sh != "" {
		existing := ""
		if rawMeta != nil {
			if sv, ok := rawMeta["sharer"].(string); ok {
				existing = strings.TrimSpace(sv)
			}
		}
		if existing == "" {
			cloned := make(map[string]any, len(rawMeta)+1)
			for k, v := range rawMeta {
				cloned[k] = v
			}
			cloned["sharer"] = sh
			rawMeta = cloned
		}
	}
	metaRaw, _ := json.Marshal(rawMeta)
	zhInt := 0
	if c.HasZhSub {
		zhInt = 1
	}
	var outCand SubscriptionCandidate
	var outInserted bool
	err := d.withTx(func(txd *DB) error {
		conn := txd.conn()
		res, err := conn.Exec(`INSERT OR IGNORE INTO subscription_candidates(`+candSelectCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			c.ID, c.SubscriptionID, c.Fingerprint, c.Origin, c.OriginRef, c.Kind,
			c.Title, c.URL, c.PassCode, c.InfoHash, string(fidsRaw), string(epsRaw), zhInt,
			c.QualityRank, c.SizeBytes, c.Seeds, c.ActivityLabel, c.Confidence, c.Score,
			c.Status, c.DecisionNote, string(metaRaw), c.CreatedAt, c.UpdatedAt,
		)
		if err != nil {
			return err
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			existing, gerr := scanCandidate(conn.QueryRow(`SELECT `+candSelectCols+` FROM subscription_candidates WHERE subscription_id=? AND fingerprint=?`, c.SubscriptionID, c.Fingerprint))
			if gerr == nil {
				// When a previously failed candidate is re-submitted after cooldown, reset it to the new status
				// and refresh updated_at so it re-enters review instead of staying stuck on failed forever.
				if existing.Status == "failed" && c.Status != "" && c.Status != "failed" {
					if ures, uerr := conn.Exec(
						`UPDATE subscription_candidates SET status=?, decision_note=?, confidence=?, score=?, quality_rank=?, size_bytes=?, seeds=?, activity_label=?, episodes_json=?, has_zh_sub=?, raw_meta_json=?, updated_at=? WHERE id=? AND status='failed'`,
						c.Status, c.DecisionNote, c.Confidence, c.Score, c.QualityRank, c.SizeBytes, c.Seeds, c.ActivityLabel, string(epsRaw), zhInt, string(metaRaw), now, existing.ID,
					); uerr == nil {
						if n, _ := ures.RowsAffected(); n > 0 {
							if updated, uget := scanCandidate(conn.QueryRow(`SELECT `+candSelectCols+` FROM subscription_candidates WHERE id=?`, existing.ID)); uget == nil {
								outCand = updated
								outInserted = true
								return nil
							}
						}
					}
				}
				outCand = existing
				outInserted = false
				return nil
			}
		}
		outCand = c
		outInserted = affected > 0
		return nil
	})
	if err != nil {
		return SubscriptionCandidate{}, false, err
	}
	return outCand, outInserted, nil
}

func (d *DB) UpdateCandidateDecision(id, status, note string) error {
	_, err := d.sql.Exec(`UPDATE subscription_candidates SET status=?, decision_note=?, updated_at=? WHERE id=?`, status, note, nowISO(), id)
	return err
}

/* ---------------- Offline Jobs ---------------- */

func scanOfflineJob(sc interface{ Scan(dest ...any) error }) (SubscriptionOfflineJob, error) {
	var j SubscriptionOfflineJob
	var epsRaw string
	err := sc.Scan(&j.ID, &j.SubscriptionID, &j.CandidateID, &j.StorageID, &j.Provider, &j.RemoteTaskID, &j.MagnetURL, &j.TargetDir, &epsRaw, &j.Status, &j.Progress, &j.LastError, &j.PreSnapshotJSON, &j.CreatedAt, &j.UpdatedAt)
	if err != nil {
		return SubscriptionOfflineJob{}, err
	}
	_ = json.Unmarshal([]byte(epsRaw), &j.Episodes)
	return j, nil
}

const offlineSelectCols = `id,subscription_id,candidate_id,storage_id,provider,remote_task_id,magnet_url,target_dir,episodes_json,status,progress,last_error,pre_snapshot_json,created_at,updated_at`

func (d *DB) ListOfflineJobsBySubscription(subID string, limit int) ([]SubscriptionOfflineJob, error) {
	if limit <= 0 {
		limit = 100
	}
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(subID) != "" {
		rows, err = d.sql.Query(`SELECT `+offlineSelectCols+` FROM subscription_offline_jobs WHERE subscription_id=? ORDER BY updated_at DESC LIMIT ?`, subID, limit)
	} else {
		rows, err = d.sql.Query(`SELECT `+offlineSelectCols+` FROM subscription_offline_jobs ORDER BY updated_at DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SubscriptionOfflineJob, 0)
	for rows.Next() {
		j, err := scanOfflineJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (d *DB) ListActiveOfflineJobs() ([]SubscriptionOfflineJob, error) {
	rows, err := d.sql.Query(`SELECT ` + offlineSelectCols + ` FROM subscription_offline_jobs WHERE status IN ('pending','running') ORDER BY updated_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SubscriptionOfflineJob, 0)
	for rows.Next() {
		j, err := scanOfflineJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (d *DB) GetOfflineJob(id string) (SubscriptionOfflineJob, error) {
	return scanOfflineJob(d.sql.QueryRow(`SELECT `+offlineSelectCols+` FROM subscription_offline_jobs WHERE id=?`, id))
}

func (d *DB) CreateOfflineJob(j SubscriptionOfflineJob) (SubscriptionOfflineJob, error) {
	now := nowISO()
	if j.ID == "" {
		j.ID = "off_" + randomHex(5)
	}
	if j.Status == "" {
		j.Status = "pending"
	}
	if j.CreatedAt == "" {
		j.CreatedAt = now
	}
	j.UpdatedAt = now
	epsRaw, _ := json.Marshal(j.Episodes)
	if strings.TrimSpace(j.PreSnapshotJSON) == "" {
		j.PreSnapshotJSON = "{}"
	}
	_, err := d.sql.Exec(`INSERT INTO subscription_offline_jobs(`+offlineSelectCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		j.ID, j.SubscriptionID, j.CandidateID, j.StorageID, j.Provider, j.RemoteTaskID, j.MagnetURL, j.TargetDir, string(epsRaw), j.Status, j.Progress, j.LastError, j.PreSnapshotJSON, j.CreatedAt, j.UpdatedAt,
	)
	return j, err
}

func (d *DB) UpdateOfflineJob(id, status string, progress int, lastErr string) error {
	_, err := d.sql.Exec(`UPDATE subscription_offline_jobs SET status=?, progress=?, last_error=?, updated_at=? WHERE id=?`, status, progress, lastErr, nowISO(), id)
	return err
}

/* ---------------- TG Source Channels ---------------- */

func (d *DB) ListTGSourceChannels(onlyEnabled bool) ([]TGSourceChannel, error) {
	q := `SELECT id,chat_ref,title,drive_tags_json,priority,enabled,last_cursor_iso,backfill_before_id,backfill_high_id,last_checked_at,last_error,updated_at FROM tg_source_channels`
	if onlyEnabled {
		q += ` WHERE enabled=1`
	}
	q += ` ORDER BY priority ASC, chat_ref ASC`
	rows, err := d.sql.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TGSourceChannel, 0)
	for rows.Next() {
		var c TGSourceChannel
		var tagsRaw string
		var enInt int
		if err := rows.Scan(&c.ID, &c.ChatRef, &c.Title, &tagsRaw, &c.Priority, &enInt, &c.LastCursorISO, &c.BackfillBeforeID, &c.BackfillHighID, &c.LastCheckedAt, &c.LastError, &c.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(tagsRaw), &c.DriveTags)
		c.Enabled = enInt != 0
		out = append(out, c)
	}
	return out, rows.Err()
}

// UpdateTGChannelBackfillState persists the TG public channel backfill cursor and optional committed high watermark.
func (d *DB) UpdateTGChannelBackfillState(id, beforeID string, highID int64, lastCursorISO, lastCheckedAt, lastErr string) error {
	_, err := d.sql.Exec(
		`UPDATE tg_source_channels SET
			backfill_before_id=?,
			backfill_high_id=?,
			last_cursor_iso=CASE WHEN ?<>'' THEN ? ELSE last_cursor_iso END,
			last_checked_at=CASE WHEN ?<>'' THEN ? ELSE last_checked_at END,
			last_error=?,
			updated_at=?
		 WHERE id=?`,
		strings.TrimSpace(beforeID), highID,
		lastCursorISO, lastCursorISO,
		lastCheckedAt, lastCheckedAt,
		lastErr, nowISO(), id,
	)
	return err
}

func (d *DB) UpsertTGSourceChannel(c TGSourceChannel) (TGSourceChannel, error) {
	c.ChatRef = strings.TrimSpace(c.ChatRef)
	if c.ChatRef == "" {
		return TGSourceChannel{}, fmt.Errorf("频道标识 chatRef 不能为空")
	}
	if c.ID == "" {
		c.ID = "tgc_" + randomHex(5)
	}
	if len(c.DriveTags) == 0 {
		c.DriveTags = []string{"guangya", "123", "magnet"}
	}
	if c.Priority < 0 {
		c.Priority = 100
	}
	c.UpdatedAt = nowISO()
	tagsRaw, _ := json.Marshal(c.DriveTags)
	enInt := 0
	if c.Enabled {
		enInt = 1
	}
	var out TGSourceChannel
	err := d.withTx(func(txd *DB) error {
		if c.ID != "" {
			res, uerr := txd.conn().Exec(
				`UPDATE tg_source_channels SET chat_ref=?, title=?, drive_tags_json=?, priority=?, enabled=?,
				 last_cursor_iso=CASE WHEN ?!='' THEN ? ELSE last_cursor_iso END,
				 last_checked_at=CASE WHEN ?!='' THEN ? ELSE last_checked_at END,
				 last_error=?, updated_at=? WHERE id=?`,
				c.ChatRef, c.Title, string(tagsRaw), c.Priority, enInt,
				c.LastCursorISO, c.LastCursorISO,
				c.LastCheckedAt, c.LastCheckedAt,
				c.LastError, c.UpdatedAt, c.ID,
			)
			if uerr != nil {
				if strings.Contains(strings.ToLower(uerr.Error()), "unique") {
					return fmt.Errorf("频道 %s 已存在", c.ChatRef)
				}
				return uerr
			}
			if n, rerr := res.RowsAffected(); rerr == nil && n > 0 {
				var outTags string
				var outEn int
				if qerr := txd.conn().QueryRow(
					`SELECT id,chat_ref,title,drive_tags_json,priority,enabled,last_cursor_iso,backfill_before_id,backfill_high_id,last_checked_at,last_error,updated_at
					 FROM tg_source_channels WHERE id=?`,
					c.ID,
				).Scan(&out.ID, &out.ChatRef, &out.Title, &outTags, &out.Priority, &outEn, &out.LastCursorISO, &out.BackfillBeforeID, &out.BackfillHighID, &out.LastCheckedAt, &out.LastError, &out.UpdatedAt); qerr != nil {
					out = c
					return nil
				}
				_ = json.Unmarshal([]byte(outTags), &out.DriveTags)
				out.Enabled = outEn != 0
				return nil
			}
		}
		_, ierr := txd.conn().Exec(`INSERT INTO tg_source_channels(id,chat_ref,title,drive_tags_json,priority,enabled,last_cursor_iso,last_checked_at,last_error,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(chat_ref) DO UPDATE SET
				title=excluded.title,
				drive_tags_json=excluded.drive_tags_json,
				priority=excluded.priority,
				enabled=excluded.enabled,
				last_cursor_iso=CASE WHEN excluded.last_cursor_iso!='' THEN excluded.last_cursor_iso ELSE tg_source_channels.last_cursor_iso END,
				last_checked_at=CASE WHEN excluded.last_checked_at!='' THEN excluded.last_checked_at ELSE tg_source_channels.last_checked_at END,
				last_error=excluded.last_error,
				updated_at=excluded.updated_at`,
			c.ID, c.ChatRef, c.Title, string(tagsRaw), c.Priority, enInt, c.LastCursorISO, c.LastCheckedAt, c.LastError, c.UpdatedAt,
		)
		if ierr != nil {
			return ierr
		}
		var outTags string
		var outEn int
		if qerr := txd.conn().QueryRow(
			`SELECT id,chat_ref,title,drive_tags_json,priority,enabled,last_cursor_iso,backfill_before_id,backfill_high_id,last_checked_at,last_error,updated_at
			 FROM tg_source_channels WHERE chat_ref=?`,
			c.ChatRef,
		).Scan(&out.ID, &out.ChatRef, &out.Title, &outTags, &out.Priority, &outEn, &out.LastCursorISO, &out.BackfillBeforeID, &out.BackfillHighID, &out.LastCheckedAt, &out.LastError, &out.UpdatedAt); qerr != nil {
			out = c
			return nil
		}
		_ = json.Unmarshal([]byte(outTags), &out.DriveTags)
		out.Enabled = outEn != 0
		return nil
	})
	if err != nil {
		return TGSourceChannel{}, err
	}
	return out, nil
}

// UpdateTGChannelPollState updates only poll cursor/health columns without touching user config or resurrecting deleted channels.
func (d *DB) UpdateTGChannelPollState(id, cursorISO, checkedAt, lastErr string) error {
	if strings.TrimSpace(id) == "" {
		return nil
	}
	_, err := d.sql.Exec(
		`UPDATE tg_source_channels SET
		 last_cursor_iso=CASE WHEN ?!='' THEN ? ELSE last_cursor_iso END,
		 last_checked_at=CASE WHEN ?!='' THEN ? ELSE last_checked_at END,
		 last_error=?, updated_at=? WHERE id=?`,
		cursorISO, cursorISO, checkedAt, checkedAt, lastErr, nowISO(), id,
	)
	return err
}

func (d *DB) DeleteTGSourceChannel(id string) error {
	_, err := d.sql.Exec(`DELETE FROM tg_source_channels WHERE id=? OR chat_ref=?`, id, id)
	return err
}

/* ---------------- Safe Deletion Queue Helper ---------------- */

// EnqueueDeletionItem appends an old file (e.g. replaced during subscription quality upgrade)
// into deletion_queue so it strictly goes through delayed grace-period verification.
func (d *DB) EnqueueDeletionItem(pipelineID, pipelineName, storageID, sourcePath, reason string, expectedSize int64, graceHours int) error {
	return d.EnqueueUpgradeDeletionItem(pipelineID, pipelineName, storageID, sourcePath, storageID, sourcePath, reason, expectedSize, graceHours)
}

// EnqueueUpgradeDeletionItem enqueues a replaced cloud episode file without an old file snapshot
// (kept for backward compatibility; consume-side verification fails closed unless snapshot fields exist).
func (d *DB) EnqueueUpgradeDeletionItem(subID, subTitle, oldStorageID, oldPath, newStorageID, newPath, reason string, expectedSize int64, graceHours int) error {
	return d.EnqueueUpgradeDeletionWithSnapshot(UpgradeDeletionInput{
		SubID:        subID,
		SubTitle:     subTitle,
		OldStorageID: oldStorageID,
		OldPath:      oldPath,
		OldSize:      -1,
		NewStorageID: newStorageID,
		NewPath:      newPath,
		NewSize:      expectedSize,
		Reason:       reason,
		GraceHours:   graceHours,
	})
}

func mergeUpgradeMeta(existingRaw string, addEps []int, addRefs []UpgradeReplacementRef) string {
	var meta UpgradeCleanupMeta
	if strings.TrimSpace(existingRaw) != "" {
		_ = json.Unmarshal([]byte(existingRaw), &meta)
	}
	epSeen := make(map[int]bool, len(meta.CoveredEpisodes))
	for _, ep := range meta.CoveredEpisodes {
		epSeen[ep] = true
	}
	for _, ep := range addEps {
		if ep > 0 && !epSeen[ep] {
			epSeen[ep] = true
			meta.CoveredEpisodes = append(meta.CoveredEpisodes, ep)
		}
	}
	refSeen := make(map[string]int, len(meta.ReplacementRefs))
	for i, r := range meta.ReplacementRefs {
		refSeen[r.StorageID+"|"+r.Path] = i
	}
	for _, r := range addRefs {
		if strings.TrimSpace(r.StorageID) == "" || strings.TrimSpace(r.Path) == "" {
			continue
		}
		key := r.StorageID + "|" + r.Path
		if idx, ok := refSeen[key]; ok {
			// Same-path re-upgrade: refresh fingerprint fields to the latest validated object snapshot.
			if r.FileID != "" {
				meta.ReplacementRefs[idx].FileID = r.FileID
			}
			if r.Hash != "" {
				meta.ReplacementRefs[idx].Hash = r.Hash
				meta.ReplacementRefs[idx].HashAlg = r.HashAlg
			}
			if r.Size > 0 {
				meta.ReplacementRefs[idx].Size = r.Size
			}
		} else {
			refSeen[key] = len(meta.ReplacementRefs)
			meta.ReplacementRefs = append(meta.ReplacementRefs, r)
		}
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// EnqueueUpgradeDeletionWithSnapshot enqueues a replaced cloud episode file with both old-object
// identity snapshot and replacement refs. Duplicate enqueues never reopen 'blocked' rows.
func (d *DB) EnqueueUpgradeDeletionWithSnapshot(in UpgradeDeletionInput) error {
	graceHours := in.GraceHours
	if graceHours <= 0 {
		graceHours = 72
	}
	now := time.Now().UTC()
	due := now.Add(time.Duration(graceHours) * time.Hour).Format(time.RFC3339)
	nowStr := now.Format(time.RFC3339)
	srcRef := in.OldStorageID + ":" + in.OldPath
	targetRef := in.NewStorageID + ":" + in.NewPath
	refs := in.ReplacementRefs
	if len(refs) == 0 && strings.TrimSpace(in.NewStorageID) != "" && strings.TrimSpace(in.NewPath) != "" {
		refs = []UpgradeReplacementRef{{
			StorageID: in.NewStorageID,
			Path:      in.NewPath,
			FileID:    in.NewFileID,
			Size:      in.NewSize,
			Hash:      in.NewHash,
			HashAlg:   in.NewHashAlg,
		}}
	}
	return d.withTx(func(txd *DB) error {
		ex := txd.conn()
		var existingID int64
		var existingStatus, existingMeta string
		err := ex.QueryRow(
			`SELECT id, status, meta_json FROM deletion_queue WHERE pipeline_id=? AND source_path=? AND status IN ('ready','verifying','deleting','blocked') ORDER BY id DESC LIMIT 1`,
			in.SubID, srcRef,
		).Scan(&existingID, &existingStatus, &existingMeta)
		if err == nil && existingID > 0 {
			if existingStatus == "verifying" || existingStatus == "deleting" {
				return nil
			}
			if existingStatus == "blocked" {
				// Never silently reset a blocked cleanup item back to ready.
				merged := mergeUpgradeMeta(existingMeta, in.CoveredEpisodes, refs)
				_, err := ex.Exec(`UPDATE deletion_queue SET meta_json=?, updated_at=? WHERE id=? AND status='blocked'`, merged, nowStr, existingID)
				return err
			}
			merged := mergeUpgradeMeta(existingMeta, in.CoveredEpisodes, refs)
			_, err := ex.Exec(
				`UPDATE deletion_queue SET target_ref=?, expected_size=?,
					source_file_id=CASE WHEN source_file_id='' THEN ? ELSE source_file_id END,
					source_size=CASE WHEN source_size<0 THEN ? ELSE source_size END,
					source_mtime_ns=CASE WHEN source_mtime_ns=0 THEN ? ELSE source_mtime_ns END,
					source_hash=CASE WHEN source_hash='' THEN ? ELSE source_hash END,
					source_hash_alg=CASE WHEN source_hash_alg='' THEN ? ELSE source_hash_alg END,
					target_file_id=?,
					target_hash=?,
					target_hash_alg=?,
					meta_json=?, due_at=?, reason=?, updated_at=? WHERE id=? AND status='ready'`,
				targetRef, in.NewSize,
				in.OldFileID, in.OldSize, in.OldMtimeNs, in.OldHash, in.OldHashAlg,
				in.NewFileID, in.NewHash, in.NewHashAlg,
				merged, due, in.Reason, nowStr, existingID,
			)
			return err
		}
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		metaJSON := mergeUpgradeMeta("{}", in.CoveredEpisodes, refs)
		_, err = ex.Exec(
			`INSERT INTO deletion_queue(pipeline_id,pipeline_name,source_path,target_ref,expected_size,expected_hash,
				source_file_id,source_size,source_mtime_ns,source_hash,source_hash_alg,target_file_id,target_hash,target_hash_alg,meta_json,
				due_at,status,reason,origin,updated_at)
			 VALUES(?,?,?,?,?,'',?,?,?,?,?,?,?,?,?,?,'ready',?,'sub_upgrade',?)`,
			in.SubID, in.SubTitle, srcRef, targetRef, in.NewSize,
			in.OldFileID, in.OldSize, in.OldMtimeNs, in.OldHash, in.OldHashAlg,
			in.NewFileID, in.NewHash, in.NewHashAlg, metaJSON,
			due, in.Reason, nowStr,
		)
		return err
	})
}

// HasAnyVerifiedEpisodeAtPath checks across ALL subscriptions whether any verified episode
// still references the given storageID and normalized landed path.
func (d *DB) HasAnyVerifiedEpisodeAtPath(storageID, landedPath string) (bool, error) {
	sid := strings.TrimSpace(storageID)
	wantPath := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(landedPath), "\\", "/"), "/"))
	rows, err := d.sql.Query(`SELECT landed_path FROM subscription_episodes WHERE status='verified' AND target_storage_id=? AND landed_path<>''`, sid)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var lp string
		if err := rows.Scan(&lp); err != nil {
			return false, err
		}
		norm := path.Clean("/" + strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(lp), "\\", "/"), "/"))
		if norm == wantPath {
			return true, nil
		}
	}
	return false, rows.Err()
}

/* ---------------- Filter Rule Groups ---------------- */

func scanFilterRuleGroup(sc interface{ Scan(dest ...any) error }) (FilterRuleGroup, error) {
	var g FilterRuleGroup
	var defSub, defUpg int
	if err := sc.Scan(&g.ID, &g.Name, &g.MediaType, &g.Category, &g.RuleString, &defSub, &defUpg, &g.SortOrder, &g.CreatedAt, &g.UpdatedAt); err != nil {
		return FilterRuleGroup{}, err
	}
	g.IsDefaultSub = defSub != 0
	g.IsDefaultUpgrade = defUpg != 0
	return g, nil
}

const ruleGroupSelectCols = `id,name,media_type,category,rule_string,is_default_sub,is_default_upgrade,sort_order,created_at,updated_at`

func (d *DB) ListFilterRuleGroups() ([]FilterRuleGroup, error) {
	rows, err := d.sql.Query(`SELECT ` + ruleGroupSelectCols + ` FROM filter_rule_groups ORDER BY sort_order ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]FilterRuleGroup, 0)
	for rows.Next() {
		g, err := scanFilterRuleGroup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (d *DB) GetFilterRuleGroup(id string) (FilterRuleGroup, error) {
	return scanFilterRuleGroup(d.sql.QueryRow(`SELECT `+ruleGroupSelectCols+` FROM filter_rule_groups WHERE id=?`, id))
}

func (d *DB) SaveFilterRuleGroup(g FilterRuleGroup) (FilterRuleGroup, error) {
	g.Name = strings.TrimSpace(g.Name)
	if g.Name == "" {
		return FilterRuleGroup{}, fmt.Errorf("规则组名称不能为空")
	}
	now := nowISO()
	if g.ID == "" {
		g.ID = "rg_" + randomHex(5)
	}
	if g.CreatedAt == "" {
		g.CreatedAt = now
	}
	g.UpdatedAt = now
	if g.SortOrder <= 0 {
		g.SortOrder = 100
	}
	defSub, defUpg := 0, 0
	if g.IsDefaultSub {
		defSub = 1
	}
	if g.IsDefaultUpgrade {
		defUpg = 1
	}
	_, err := d.sql.Exec(`INSERT INTO filter_rule_groups(`+ruleGroupSelectCols+`) VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, media_type=excluded.media_type, category=excluded.category,
			rule_string=excluded.rule_string, is_default_sub=excluded.is_default_sub,
			is_default_upgrade=excluded.is_default_upgrade, sort_order=excluded.sort_order,
			updated_at=excluded.updated_at`,
		g.ID, g.Name, g.MediaType, g.Category, g.RuleString, defSub, defUpg, g.SortOrder, g.CreatedAt, g.UpdatedAt,
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return FilterRuleGroup{}, fmt.Errorf("已存在同名规则组「%s」", g.Name)
		}
		return FilterRuleGroup{}, err
	}
	return g, nil
}

func (d *DB) DeleteFilterRuleGroup(id string) error {
	return d.withTx(func(txd *DB) error {
		res, err := txd.conn().Exec(`DELETE FROM filter_rule_groups WHERE id=?`, id)
		if err != nil {
			return err
		}
		if n, rerr := res.RowsAffected(); rerr == nil && n == 0 {
			return sql.ErrNoRows
		}
		type subRuleRef struct {
			id  string
			raw string
		}
		rows, err := txd.conn().Query(`SELECT id, filter_group_ids_json FROM subscriptions WHERE filter_group_ids_json != '[]' AND filter_group_ids_json != ''`)
		if err != nil {
			return err
		}
		var refs []subRuleRef
		for rows.Next() {
			var r subRuleRef
			if serr := rows.Scan(&r.id, &r.raw); serr == nil {
				refs = append(refs, r)
			}
		}
		if rerr := rows.Err(); rerr != nil {
			_ = rows.Close()
			return rerr
		}
		_ = rows.Close()
		now := nowISO()
		for _, r := range refs {
			var ids []string
			if json.Unmarshal([]byte(r.raw), &ids) != nil || len(ids) == 0 {
				continue
			}
			kept := make([]string, 0, len(ids))
			changed := false
			for _, x := range ids {
				if x == id {
					changed = true
					continue
				}
				kept = append(kept, x)
			}
			if !changed {
				continue
			}
			b, _ := json.Marshal(kept)
			if _, err := txd.conn().Exec(`UPDATE subscriptions SET filter_group_ids_json=?, updated_at=? WHERE id=?`, string(b), now, r.id); err != nil {
				return err
			}
		}
		if sys, serr := txd.GetSystemSettings(); serr == nil && len(sys.DefaultSubscribeConfigs) > 0 {
			defChanged := false
			for mt, cfg := range sys.DefaultSubscribeConfigs {
				if len(cfg.FilterGroupIDs) == 0 {
					continue
				}
				kept := make([]string, 0, len(cfg.FilterGroupIDs))
				changed := false
				for _, x := range cfg.FilterGroupIDs {
					if x == id {
						changed = true
						continue
					}
					kept = append(kept, x)
				}
				if changed {
					cfg.FilterGroupIDs = kept
					sys.DefaultSubscribeConfigs[mt] = cfg
					defChanged = true
				}
			}
			if defChanged {
				if serr := txd.SaveSystemSettings(sys); serr != nil {
					return serr
				}
			}
		}
		return nil
	})
}

/* ---------------- Subscription History ---------------- */

func scanSubHistory(sc interface{ Scan(dest ...any) error }) (SubscriptionHistory, error) {
	var h SubscriptionHistory
	var aliasesRaw, snapRaw string
	var upgInt, fullInt int
	if err := sc.Scan(
		&h.ID, &h.OriginalSubID, &h.Title, &aliasesRaw, &h.MediaType, &h.Year, &h.SeasonNum,
		&h.TMDBID, &h.BangumiID, &h.DoubanID, &h.IMDBID, &h.PosterURL, &h.BackdropURL, &h.VoteAverage, &h.Overview,
		&h.EpisodeGroup, &h.StartEpisode, &h.TotalEpisode,
		&h.PrimaryStorageID, &h.PrimaryDstPath, &h.SecondaryStorageID, &h.SecondaryDstPath,
		&h.RoutingPolicy, &h.LinkedPipelineID, &upgInt, &fullInt, &h.FinalPriority,
		&snapRaw, &h.ArchiveReason, &h.CompletedAt,
	); err != nil {
		return SubscriptionHistory{}, err
	}
	_ = json.Unmarshal([]byte(aliasesRaw), &h.Aliases)
	if h.Aliases == nil {
		h.Aliases = []string{}
	}
	_ = json.Unmarshal([]byte(snapRaw), &h.FilterSnapshot)
	if h.FilterSnapshot == nil {
		h.FilterSnapshot = map[string]any{}
	}
	h.AllowUpgrade = upgInt != 0
	h.BestVersionFull = fullInt != 0
	return h, nil
}

const subHistSelectCols = `id,original_sub_id,title,aliases_json,media_type,year,season_num,
	tmdb_id,bgm_id,douban_id,imdb_id,poster_url,backdrop_url,vote_average,overview,
	episode_group,start_episode,total_episode,
	primary_storage_id,primary_dst_path,secondary_storage_id,secondary_dst_path,
	routing_policy,linked_pipeline_id,allow_upgrade,best_version_full,final_priority,
	filter_snapshot_json,archive_reason,completed_at`

func (d *DB) ListSubscriptionHistory(mediaType, q string, limit, offset int) ([]SubscriptionHistory, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	var conds []string
	var args []any
	if mt := strings.TrimSpace(mediaType); mt != "" && mt != "all" {
		conds = append(conds, `media_type=?`)
		args = append(args, mt)
	}
	if kw := strings.TrimSpace(q); kw != "" {
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(kw))
		conds = append(conds, `LOWER(title) LIKE ? ESCAPE '\'`)
		args = append(args, "%"+esc+"%")
	}
	query := `SELECT ` + subHistSelectCols + ` FROM subscription_history`
	if len(conds) > 0 {
		query += ` WHERE ` + strings.Join(conds, ` AND `)
	}
	query += ` ORDER BY completed_at DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := d.sql.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SubscriptionHistory, 0)
	for rows.Next() {
		h, err := scanSubHistory(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (d *DB) GetSubscriptionHistory(id string) (SubscriptionHistory, error) {
	return scanSubHistory(d.sql.QueryRow(`SELECT `+subHistSelectCols+` FROM subscription_history WHERE id=?`, id))
}

func (d *DB) GetLatestSubscriptionHistoryByOriginalID(origSubID string) (SubscriptionHistory, error) {
	return scanSubHistory(d.sql.QueryRow(`SELECT `+subHistSelectCols+` FROM subscription_history WHERE original_sub_id=? ORDER BY completed_at DESC LIMIT 1`, origSubID))
}

func (d *DB) SaveSubscriptionHistory(h SubscriptionHistory) (SubscriptionHistory, error) {
	if h.ID == "" {
		h.ID = "sh_" + randomHex(5)
	}
	if h.CompletedAt == "" {
		h.CompletedAt = nowISO()
	}
	if h.ArchiveReason == "" {
		h.ArchiveReason = "completed"
	}
	if h.Aliases == nil {
		h.Aliases = []string{}
	}
	if h.FilterSnapshot == nil {
		h.FilterSnapshot = map[string]any{}
	}
	aliasesRaw, _ := json.Marshal(h.Aliases)
	snapRaw, _ := json.Marshal(h.FilterSnapshot)
	upgInt, fullInt := 0, 0
	if h.AllowUpgrade {
		upgInt = 1
	}
	if h.BestVersionFull {
		fullInt = 1
	}
	_, err := d.sql.Exec(`INSERT INTO subscription_history(`+subHistSelectCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		h.ID, h.OriginalSubID, h.Title, string(aliasesRaw), h.MediaType, h.Year, h.SeasonNum,
		h.TMDBID, h.BangumiID, h.DoubanID, h.IMDBID, h.PosterURL, h.BackdropURL, h.VoteAverage, h.Overview,
		h.EpisodeGroup, h.StartEpisode, h.TotalEpisode,
		h.PrimaryStorageID, h.PrimaryDstPath, h.SecondaryStorageID, h.SecondaryDstPath,
		h.RoutingPolicy, h.LinkedPipelineID, upgInt, fullInt, h.FinalPriority,
		string(snapRaw), h.ArchiveReason, h.CompletedAt,
	)
	return h, err
}

func (d *DB) DeleteSubscriptionHistory(id string) error {
	res, err := d.sql.Exec(`DELETE FROM subscription_history WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, rerr := res.RowsAffected(); rerr == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// BuildHistoryFromSubscription snapshots a subscription's full state & filter contract.
func BuildHistoryFromSubscription(s Subscription, reason string) SubscriptionHistory {
	snap := map[string]any{
		"keyword":             s.Keyword,
		"quality":             s.Quality,
		"resolution":          s.Resolution,
		"effect":              s.Effect,
		"includeRegex":        s.IncludeRegex,
		"excludeRegex":        s.ExcludeRegex,
		"filterGroupIds":      s.FilterGroupIDs,
		"customWords":         s.CustomWords,
		"sourceSites":         s.SourceSites,
		"autoMode":            s.AutoMode,
		"zhOnly":              s.ZhOnly,
		"minQuality":          s.MinQuality,
		"minSeeds":            s.MinSeeds,
		"searchIntervalHours": s.SearchIntervalHours,
		"scheduleOverride":    s.ScheduleOverrideJSON,
	}
	return SubscriptionHistory{
		OriginalSubID:      s.ID,
		Title:              s.Title,
		Aliases:            s.Aliases,
		MediaType:          s.MediaType,
		Year:               s.Year,
		SeasonNum:          s.SeasonNum,
		TMDBID:             s.TMDBID,
		BangumiID:          s.BangumiID,
		DoubanID:           s.DoubanID,
		IMDBID:             s.IMDBID,
		PosterURL:          s.PosterURL,
		BackdropURL:        s.BackdropURL,
		VoteAverage:        s.VoteAverage,
		Overview:           s.Overview,
		EpisodeGroup:       s.EpisodeGroup,
		StartEpisode:       s.StartEpisode,
		TotalEpisode:       s.TotalEpisode,
		PrimaryStorageID:   s.PrimaryStorageID,
		PrimaryDstPath:     s.PrimaryDstPath,
		SecondaryStorageID: s.SecondaryStorageID,
		SecondaryDstPath:   s.SecondaryDstPath,
		RoutingPolicy:      s.RoutingPolicy,
		LinkedPipelineID:   s.LinkedPipelineID,
		AllowUpgrade:       s.AllowUpgrade,
		BestVersionFull:    s.BestVersionFull,
		FinalPriority:      s.CurrentPriority,
		FilterSnapshot:     snap,
		ArchiveReason:      reason,
		CompletedAt:        nowISO(),
	}
}

// ArchiveSubscription atomically records a history snapshot and either marks completed or removes the active row.
func (d *DB) ArchiveSubscription(id, reason string, removeActive bool) (SubscriptionHistory, error) {
	var saved SubscriptionHistory
	err := d.withTx(func(txd *DB) error {
		s, err := scanSubscription(txd.conn().QueryRow(`SELECT `+subSelectCols+` FROM subscriptions WHERE id=?`, id))
		if err != nil {
			return err
		}
		h := BuildHistoryFromSubscription(s, reason)
		h.ID = "sh_" + randomHex(5)
		aliasesRaw, _ := json.Marshal(h.Aliases)
		snapRaw, _ := json.Marshal(h.FilterSnapshot)
		upgInt, fullInt := 0, 0
		if h.AllowUpgrade {
			upgInt = 1
		}
		if h.BestVersionFull {
			fullInt = 1
		}
		if _, err := txd.conn().Exec(`INSERT INTO subscription_history(`+subHistSelectCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			h.ID, h.OriginalSubID, h.Title, string(aliasesRaw), h.MediaType, h.Year, h.SeasonNum,
			h.TMDBID, h.BangumiID, h.DoubanID, h.IMDBID, h.PosterURL, h.BackdropURL, h.VoteAverage, h.Overview,
			h.EpisodeGroup, h.StartEpisode, h.TotalEpisode,
			h.PrimaryStorageID, h.PrimaryDstPath, h.SecondaryStorageID, h.SecondaryDstPath,
			h.RoutingPolicy, h.LinkedPipelineID, upgInt, fullInt, h.FinalPriority,
			string(snapRaw), h.ArchiveReason, h.CompletedAt,
		); err != nil {
			return err
		}
		if removeActive {
			// Keep pending sub_upgrade cleanup items so 72h delayed verification can complete
			// using the subscription_history snapshot recorded above.
			if _, err := txd.conn().Exec(`DELETE FROM subscriptions WHERE id=?`, id); err != nil {
				return err
			}
		} else {
			if _, err := txd.conn().Exec(`UPDATE subscriptions SET status='completed', window_state='COMPLETED', next_check_at='', updated_at=? WHERE id=?`, nowISO(), id); err != nil {
				return err
			}
		}
		saved = h
		return nil
	})
	return saved, err
}

/* ---------------- Default Subscribe Configs ---------------- */

func (d *DB) GetDefaultSubscribeConfigs() (map[string]DefaultSubscribeConfig, error) {
	sys, err := d.GetSystemSettings()
	if err != nil {
		return map[string]DefaultSubscribeConfig{}, err
	}
	if sys.DefaultSubscribeConfigs == nil {
		return map[string]DefaultSubscribeConfig{}, nil
	}
	return sys.DefaultSubscribeConfigs, nil
}

func (d *DB) SaveDefaultSubscribeConfigs(cfgs map[string]DefaultSubscribeConfig) error {
	return d.withTx(func(txd *DB) error {
		sys, err := txd.GetSystemSettings()
		if err != nil {
			return err
		}
		if cfgs == nil {
			cfgs = map[string]DefaultSubscribeConfig{}
		}
		sys.DefaultSubscribeConfigs = cfgs
		return txd.SaveSystemSettings(sys)
	})
}

/* ---------------- Standalone Cloud Offline Post-Process Jobs ---------------- */

const cloudOfflinePostCols = `id,storage_id,remote_task_id,title,source_url,target_dir,pre_files_json,auto_organize,auto_scrape,status,progress,last_error,result_summary,created_at,updated_at`

func scanCloudOfflinePostJob(sc interface{ Scan(dest ...any) error }) (CloudOfflinePostJob, error) {
	var j CloudOfflinePostJob
	var preRaw string
	var autoOrg, autoScrape int
	if err := sc.Scan(
		&j.ID, &j.StorageID, &j.RemoteTaskID, &j.Title, &j.SourceURL, &j.TargetDir,
		&preRaw, &autoOrg, &autoScrape, &j.Status, &j.Progress, &j.LastError, &j.ResultSummary,
		&j.CreatedAt, &j.UpdatedAt,
	); err != nil {
		return CloudOfflinePostJob{}, err
	}
	_ = json.Unmarshal([]byte(preRaw), &j.PreFiles)
	j.AutoOrganize = autoOrg != 0
	j.AutoScrape = autoScrape != 0
	return j, nil
}

func (d *DB) CreateCloudOfflinePostJob(j CloudOfflinePostJob) (CloudOfflinePostJob, error) {
	if j.ID == "" {
		j.ID = "cop_" + randomHex(5)
	}
	now := nowISO()
	if j.CreatedAt == "" {
		j.CreatedAt = now
	}
	j.UpdatedAt = now
	if j.Status == "" {
		j.Status = "pending"
	}
	preRaw, _ := json.Marshal(j.PreFiles)
	if len(preRaw) == 0 || string(preRaw) == "null" {
		preRaw = []byte("[]")
	}
	_, err := d.sql.Exec(
		`INSERT INTO cloud_offline_post_jobs(`+cloudOfflinePostCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		j.ID, j.StorageID, j.RemoteTaskID, j.Title, j.SourceURL, j.TargetDir,
		string(preRaw), boolInt(j.AutoOrganize), boolInt(j.AutoScrape),
		j.Status, j.Progress, j.LastError, j.ResultSummary, j.CreatedAt, j.UpdatedAt,
	)
	return j, err
}

func (d *DB) ListActiveCloudOfflinePostJobs() ([]CloudOfflinePostJob, error) {
	rows, err := d.sql.Query(`SELECT ` + cloudOfflinePostCols + ` FROM cloud_offline_post_jobs WHERE status IN ('pending','running','organizing') AND remote_task_id != '' AND remote_task_id != 'share_save' ORDER BY updated_at ASC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CloudOfflinePostJob, 0)
	for rows.Next() {
		j, err := scanCloudOfflinePostJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (d *DB) ListCloudOfflinePostJobsByStorage(storageID string, limit int) ([]CloudOfflinePostJob, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := d.sql.Query(`SELECT `+cloudOfflinePostCols+` FROM cloud_offline_post_jobs WHERE storage_id=? ORDER BY updated_at DESC LIMIT ?`, storageID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CloudOfflinePostJob, 0)
	for rows.Next() {
		j, err := scanCloudOfflinePostJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (d *DB) GetCloudOfflinePostJob(id string) (CloudOfflinePostJob, error) {
	return scanCloudOfflinePostJob(d.sql.QueryRow(`SELECT `+cloudOfflinePostCols+` FROM cloud_offline_post_jobs WHERE id=?`, id))
}

func (d *DB) UpdateCloudOfflinePostJob(id, status string, progress int, lastErr, resultSummary string) error {
	_, err := d.sql.Exec(
		`UPDATE cloud_offline_post_jobs SET status=?, progress=?, last_error=?, result_summary=?, updated_at=? WHERE id=?`,
		status, progress, lastErr, resultSummary, nowISO(), id,
	)
	return err
}
