package sub

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// ScheduleOverride allows manual release-time rules for shows whose TMDB calendar lags.
type ScheduleOverride struct {
	Days       []int  `json:"days"` // 1=Mon .. 7=Sun (or 0=Sun)
	Time       string `json:"time"` // "12:00"
	TZ         string `json:"tz"`   // "Asia/Shanghai"
	DelayMin   int    `json:"delay_min"`
	MaxEpisode int    `json:"max_episode"`
	ShowEnded  bool   `json:"show_ended,omitempty"`
}

func ParseScheduleOverride(raw string) (ScheduleOverride, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "{}" {
		return ScheduleOverride{}, false
	}
	var ov ScheduleOverride
	if err := json.Unmarshal([]byte(s), &ov); err != nil {
		return ScheduleOverride{}, false
	}
	if len(ov.Days) == 0 && ov.Time == "" && ov.DelayMin == 0 && ov.MaxEpisode == 0 && !ov.ShowEnded {
		return ScheduleOverride{}, false
	}
	return ov, true
}

func loadOverrideLoc(ov ScheduleOverride) *time.Location {
	if tz := strings.TrimSpace(ov.TZ); tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	return time.FixedZone("CST", 8*3600)
}

func parseHHMM(raw string) (hour, min int) {
	hour, min = 12, 0
	p := strings.SplitN(strings.TrimSpace(raw), ":", 2)
	if len(p) != 2 {
		return
	}
	_, _ = fmt.Sscanf(p[0], "%d", &hour)
	_, _ = fmt.Sscanf(p[1], "%d", &min)
	if hour < 0 || hour > 23 {
		hour = 12
	}
	if min < 0 || min > 59 {
		min = 0
	}
	return
}

// nextOverrideAirTime returns the next scheduled release timestamp strictly after after.
func nextOverrideAirTime(ov ScheduleOverride, after time.Time) time.Time {
	loc := loadOverrideLoc(ov)
	h, m := parseHHMM(ov.Time)
	base := after.In(loc)
	if len(ov.Days) == 0 {
		cand := time.Date(base.Year(), base.Month(), base.Day(), h, m, 0, 0, loc)
		if !cand.After(base) {
			cand = cand.AddDate(0, 0, 1)
		}
		return cand
	}
	want := make(map[time.Weekday]bool)
	for _, d := range ov.Days {
		if d == 7 || d == 0 {
			want[time.Sunday] = true
		} else if d >= 1 && d <= 6 {
			want[time.Weekday(d)] = true
		}
	}
	for offset := 0; offset <= 14; offset++ {
		day := base.AddDate(0, 0, offset)
		if !want[day.Weekday()] {
			continue
		}
		cand := time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, loc)
		if cand.After(base) {
			return cand
		}
	}
	return base.Add(24 * time.Hour)
}

func parseEpisodeAirTime(raw string, ov ScheduleOverride) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	if d, err := time.Parse("2006-01-02", s); err == nil {
		loc := loadOverrideLoc(ov)
		h, m := parseHHMM(ov.Time)
		return time.Date(d.Year(), d.Month(), d.Day(), h, m, 0, 0, loc), true
	}
	return time.Time{}, false
}

// IsShowEndedStatus reports whether an upstream metadata status indicates a show has finished airing.
func IsShowEndedStatus(status string) bool {
	st := strings.ToLower(strings.TrimSpace(status))
	return st == "ended" || st == "canceled" || st == "cancelled" || st == "completed"
}

// effectiveSeasonNum normalizes SeasonNum <= 0 to 1 so schedule, disk scan, and DB rows never split.
func effectiveSeasonNum(s store.Subscription) int {
	if s.SeasonNum <= 0 {
		return 1
	}
	return s.SeasonNum
}

// SyncSubscriptionSchedule pulls episode release dates from TMDB/Bangumi (or applies manual override).
func SyncSubscriptionSchedule(ctx context.Context, db *store.DB, s store.Subscription) (engine.ShowScheduleInfo, error) {
	sys, _ := db.GetSystemSettings()
	seasonNum := effectiveSeasonNum(s)
	var info engine.ShowScheduleInfo
	var err error
	if isSingleVideoMediaType(s.MediaType) {
		st := "upcoming"
		airDate := ""
		title := s.Title
		if s.TMDBID > 0 && strings.TrimSpace(sys.TmdbAPIKey) != "" {
			if mMeta, merr := engine.FetchTMDBMovieFull(ctx, db, sys.TmdbAPIKey, sys.TmdbLang, sys.ProxyURL, "w500", s.TMDBID, 0); merr == nil {
				if strings.TrimSpace(mMeta.Title) != "" {
					title = strings.TrimSpace(mMeta.Title)
				}
				if strings.TrimSpace(mMeta.Premiered) != "" {
					airDate = strings.TrimSpace(mMeta.Premiered)
				}
				info.PosterURL = mMeta.PosterURL
				info.BackdropURL = mMeta.FanartURL
				info.Overview = mMeta.Plot
				info.OriginalLang = mMeta.OriginalLang
				if v, perr := strconv.ParseFloat(strings.TrimSpace(mMeta.Rating), 64); perr == nil {
					info.VoteAverage = v
				}
			} else {
				err = merr
			}
		} else if strings.TrimSpace(s.DoubanID) != "" {
			if dMeta, derr := engine.FetchDoubanDetail(ctx, db, sys.ProxyURL, s.DoubanID, "movie"); derr == nil {
				if strings.TrimSpace(dMeta.Title) != "" {
					title = strings.TrimSpace(dMeta.Title)
				}
				info.PosterURL = dMeta.PosterURL
				info.Overview = dMeta.Overview
				if v, perr := strconv.ParseFloat(strings.TrimSpace(dMeta.Rating), 64); perr == nil {
					info.VoteAverage = v
				}
			} else {
				err = derr
			}
		}
		ov, _ := ParseScheduleOverride(s.ScheduleOverrideJSON)
		delay := time.Duration(ov.DelayMin) * time.Minute
		if delay < 0 {
			delay = 0
		}
		now := time.Now().UTC()
		if airDate == "" {
			if s.Year > 0 && s.Year <= now.Year() {
				st = "missing"
			}
		} else if t, ok := parseEpisodeAirTime(airDate, ov); ok && !now.Before(t.Add(delay)) {
			st = "missing"
		}
		_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{
			SubscriptionID: s.ID,
			SeasonNum:      1,
			EpisodeNum:     1,
			Title:          title,
			AirDate:        airDate,
			Status:         st,
		})
		if info.PosterURL != "" || info.BackdropURL != "" || info.Overview != "" || info.VoteAverage > 0 {
			_ = db.UpdateSubscriptionMetadata(s.ID, info.PosterURL, info.BackdropURL, info.VoteAverage, info.Overview, 1, false)
		}
		if strings.TrimSpace(info.OriginalLang) != "" {
			_ = db.UpdateSubscriptionOriginalLang(s.ID, info.OriginalLang)
		}
		if st == "missing" {
			info.Status = "ended"
			ov.ShowEnded = true
			if raw, merr := json.Marshal(ov); merr == nil {
				_ = db.UpdateSubscriptionScheduleOverride(s.ID, string(raw))
			}
			if s.LackEpisode == 0 {
				_ = db.UpdateSubscriptionProgress(s.ID, 1, s.CurrentPriority, 1, false)
			}
		}
		return info, err
	}
	if s.TMDBID > 0 && strings.TrimSpace(sys.TmdbAPIKey) != "" {
		if strings.TrimSpace(s.EpisodeGroup) != "" {
			info, err = engine.FetchTMDBEpisodeGroupSchedule(ctx, db, sys.TmdbAPIKey, sys.TmdbLang, sys.ProxyURL, s.TMDBID, strings.TrimSpace(s.EpisodeGroup), seasonNum)
		} else {
			info, err = engine.FetchTMDBShowSchedule(ctx, db, sys.TmdbAPIKey, sys.TmdbLang, sys.ProxyURL, s.TMDBID, seasonNum)
		}
	} else if s.BangumiID > 0 {
		info, err = engine.FetchBangumiShowSchedule(ctx, db, sys.BangumiToken, sys.ProxyURL, s.BangumiID)
	} else if strings.TrimSpace(s.DoubanID) != "" {
		if dMeta, derr := engine.FetchDoubanDetail(ctx, db, sys.ProxyURL, s.DoubanID, "tv"); derr == nil {
			info.PosterURL = dMeta.PosterURL
			info.Overview = dMeta.Overview
			if v, perr := strconv.ParseFloat(strings.TrimSpace(dMeta.Rating), 64); perr == nil {
				info.VoteAverage = v
			}
			total := s.TotalEpisode
			if total <= 0 {
				total = dMeta.EpisodesCount
			}
			if total > 0 && total <= 500 {
				info.TotalEpisodes = total
				for ep := 1; ep <= total; ep++ {
					info.Episodes = append(info.Episodes, engine.ScheduleEpisodeItem{
						Season:  seasonNum,
						Episode: ep,
						Title:   fmt.Sprintf("第 %d 集", ep),
					})
				}
			}
		} else {
			err = derr
		}
	}
	ov, hasOv := ParseScheduleOverride(s.ScheduleOverrideJSON)
	delay := time.Duration(ov.DelayMin) * time.Minute
	if delay < 0 {
		delay = 0
	}
	now := time.Now().UTC()
	if len(info.Episodes) > 0 {
		seenEp := make(map[string]bool)
		for _, ep := range info.Episodes {
			epSeason := ep.Season
			if epSeason <= 0 || (s.BangumiID > 0 && s.TMDBID == 0) {
				epSeason = seasonNum
			}
			dk := fmt.Sprintf("%d:%d", epSeason, ep.Episode)
			if seenEp[dk] {
				continue
			}
			seenEp[dk] = true
			st := "upcoming"
			if t, ok := parseEpisodeAirTime(ep.AirDate, ov); ok && !now.Before(t.Add(delay)) {
				st = "missing"
			} else if strings.TrimSpace(ep.AirDate) == "" && s.Year > 0 && s.Year <= now.Year() {
				st = "missing"
			}
			_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{
				SubscriptionID: s.ID,
				SeasonNum:      epSeason,
				EpisodeNum:     ep.Episode,
				Title:          ep.Title,
				AirDate:        ep.AirDate,
				Status:         st,
			})
		}
	} else if hasOv && ov.MaxEpisode > 0 {
		// Seed episodes purely from manual schedule override when TMDB/Bangumi unavailable.
		existing, _ := db.ListSubscriptionEpisodes(s.ID)
		have := make(map[int]store.SubscriptionEpisode, len(existing))
		for _, e := range existing {
			have[e.EpisodeNum] = e
		}
		for ep := 1; ep <= ov.MaxEpisode; ep++ {
			if _, ok := have[ep]; ok {
				continue
			}
			_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{
				SubscriptionID: s.ID,
				SeasonNum:      seasonNum,
				EpisodeNum:     ep,
				Status:         "upcoming",
			})
		}
		// Mark at least the next episode missing once an override air slot has passed since creation/last check.
		if len(ov.Days) > 0 || ov.Time != "" {
			baseT := now.Add(-24 * time.Hour)
			if t, err := time.Parse(time.RFC3339, s.LastCheckAt); err == nil {
				baseT = t
			} else if t, err := time.Parse(time.RFC3339, s.CreatedAt); err == nil {
				baseT = t
			}
			if !now.Before(nextOverrideAirTime(ov, baseT).Add(delay)) {
				for ep := 1; ep <= ov.MaxEpisode; ep++ {
					cur, ok := have[ep]
					if !ok || cur.Status == "upcoming" {
						_ = db.SetEpisodeStatus(s.ID, seasonNum, ep, "missing")
						break
					}
				}
			}
		}
	}
	if info.PosterURL != "" || info.BackdropURL != "" || info.VoteAverage > 0 || info.Overview != "" || info.TotalEpisodes > 0 {
		updateTotal := !s.ManualTotalEpisode && info.TotalEpisodes > s.TotalEpisode
		_ = db.UpdateSubscriptionMetadata(s.ID, info.PosterURL, info.BackdropURL, info.VoteAverage, info.Overview, info.TotalEpisodes, updateTotal)
		if updateTotal {
			s.TotalEpisode = info.TotalEpisodes
		}
	}
	if info.OriginalLang != "" {
		_ = db.UpdateSubscriptionOriginalLang(s.ID, info.OriginalLang)
		s.OriginalLang = info.OriginalLang
	}
	if IsShowEndedStatus(info.Status) && !ov.ShowEnded {
		ov.ShowEnded = true
		if raw, merr := json.Marshal(ov); merr == nil {
			s.ScheduleOverrideJSON = string(raw)
			_ = db.UpdateSubscriptionScheduleOverride(s.ID, string(raw))
		}
	}
	// Seed initial lack_episode on newly synced shows so cards never falsely render 100% (e.g. 46/46).
	if s.LackEpisode == 0 {
		startEp := s.StartEpisode
		if startEp <= 0 {
			startEp = 1
		}
		lack := 0
		eps, _ := db.ListSubscriptionEpisodes(s.ID)
		if len(eps) > 0 {
			for _, e := range eps {
				if inSubTargetRange(s, e.EpisodeNum) && e.Status == "missing" {
					lack++
				}
			}
		} else if s.TotalEpisode >= startEp && s.Year > 0 && s.Year <= now.Year() {
			lack = s.TotalEpisode - startEp + 1
		}
		if lack > 0 {
			_ = db.UpdateSubscriptionProgress(s.ID, lack, s.CurrentPriority, s.TotalEpisode, false)
		}
	}
	return info, err
}

// Backoff durations for active release window retries (+30m -> +2h -> +6h -> +12h -> +24h -> +48h).
var windowBackoffs = []time.Duration{
	30 * time.Minute,
	2 * time.Hour,
	6 * time.Hour,
	12 * time.Hour,
	24 * time.Hour,
	48 * time.Hour,
}

// allTargetEpisodesVerified reports whether every episode in the subscription's target range is verified
// and no in-flight (saved / offline_pending) or uncreated row remains.
func allTargetEpisodesVerified(s store.Subscription, eps []store.SubscriptionEpisode) bool {
	startEp := s.StartEpisode
	if startEp <= 0 {
		startEp = 1
	}
	season := effectiveSeasonNum(s)
	byNum := make(map[int]store.SubscriptionEpisode, len(eps))
	targetCount := 0
	for _, e := range eps {
		if e.SeasonNum > 0 && e.SeasonNum != season {
			continue
		}
		if !inSubTargetRange(s, e.EpisodeNum) {
			continue
		}
		targetCount++
		if e.Status != "verified" || e.MissingStrikes > 0 {
			return false
		}
		byNum[e.EpisodeNum] = e
	}
	if s.TotalEpisode >= startEp {
		for ep := startEp; ep <= s.TotalEpisode; ep++ {
			row, ok := byNum[ep]
			if !ok || row.Status != "verified" || row.MissingStrikes > 0 {
				return false
			}
		}
		return true
	}
	return targetCount > 0
}

// ComputeNextCheck advances the subscription window state machine based on current episode ledger
// or fixed searchIntervalHours when explicitly configured (1..8760).
func ComputeNextCheck(s store.Subscription, eps []store.SubscriptionEpisode, now time.Time, showEnded bool) (windowState string, nextRetry int, nextCheck time.Time, shouldAlertMissing bool) {
	if s.SearchIntervalHours > 0 {
		hrs := s.SearchIntervalHours
		if hrs > 8760 {
			hrs = 8760
		}
		startEp := s.StartEpisode
		if startEp <= 0 {
			startEp = 1
		}
		canFinishUpgrade := isSingleVideoMediaType(s.MediaType) || showEnded
		if s.AllowUpgrade && s.CurrentPriority >= 100 && canFinishUpgrade && allTargetEpisodesVerified(s, eps) {
			return "COMPLETED", 0, time.Time{}, false
		}
		if !s.AllowUpgrade && showEnded && allTargetEpisodesVerified(s, eps) {
			return "COMPLETED", 0, time.Time{}, false
		}
		return "WINDOW_ACTIVE", 0, now.Add(time.Duration(hrs) * time.Hour), false
	}
	ov, hasOv := ParseScheduleOverride(s.ScheduleOverrideJSON)
	delay := time.Duration(ov.DelayMin) * time.Minute
	if delay < 0 {
		delay = 0
	}

	hasMissing := false
	hasUpcoming := false
	hasInFlight := false
	targetCount := 0
	allVerified := true
	var earliestUpcoming time.Time

	season := effectiveSeasonNum(s)
	for _, e := range eps {
		if e.SeasonNum > 0 && e.SeasonNum != season {
			continue
		}
		if !inSubTargetRange(s, e.EpisodeNum) {
			continue
		}
		targetCount++
		if e.Status == "verified" {
			continue
		}
		allVerified = false
		if e.Status == "offline_pending" || e.Status == "saved" {
			// Actively tracked by offline poller or async share copy; check gently every 30m.
			hasInFlight = true
			continue
		}
		airT, hasAir := parseEpisodeAirTime(e.AirDate, ov)
		if hasAir {
			triggerT := airT.Add(delay)
			if !now.Before(triggerT) {
				hasMissing = true
			} else {
				hasUpcoming = true
				if earliestUpcoming.IsZero() || triggerT.Before(earliestUpcoming) {
					earliestUpcoming = triggerT
				}
			}
		} else if e.Status == "missing" {
			hasMissing = true
		} else {
			hasUpcoming = true
		}
	}
	if targetCount == 0 {
		allVerified = false
	}
	// Any verified episode awaiting second-round missing confirmation MUST NOT report CAUGHT_UP/COMPLETED.
	for _, e := range eps {
		if e.SeasonNum > 0 && e.SeasonNum != season {
			continue
		}
		if !inSubTargetRange(s, e.EpisodeNum) {
			continue
		}
		if e.Status == "verified" && e.MissingStrikes > 0 {
			hasMissing = true
			allVerified = false
			break
		}
	}

	if hasMissing {
		idx := s.WindowRetryCount
		if idx < 0 {
			idx = 0
		}
		if idx >= len(windowBackoffs) {
			// Over 48h missed -> switch to MISSING_ALERT daily retry.
			shouldAlertMissing = s.WindowState != "MISSING_ALERT"
			return "MISSING_ALERT", idx + 1, now.Add(24 * time.Hour), shouldAlertMissing
		}
		return "WINDOW_ACTIVE", idx + 1, now.Add(windowBackoffs[idx]), false
	}

	if hasInFlight {
		return "WINDOW_ACTIVE", 0, now.Add(30 * time.Minute), false
	}

	if allVerified && allTargetEpisodesVerified(s, eps) && (showEnded || (hasOv && ov.MaxEpisode > 0 && targetCount >= ov.MaxEpisode)) {
		if s.AllowUpgrade && s.CurrentPriority < 100 {
			return "CAUGHT_UP", 0, now.Add(6 * time.Hour), false
		}
		return "COMPLETED", 0, time.Time{}, false
	}
	if !earliestUpcoming.IsZero() {
		state := "UPCOMING"
		if len(eps) > 0 && !allVerified {
			for _, e := range eps {
				if e.Status == "verified" {
					state = "CAUGHT_UP"
					break
				}
			}
		}
		return state, 0, earliestUpcoming, false
	}
	if hasOv {
		return "CAUGHT_UP", 0, nextOverrideAirTime(ov, now).Add(delay), false
	}
	if hasUpcoming {
		return "UPCOMING", 0, now.Add(6 * time.Hour), false
	}
	return "CAUGHT_UP", 0, now.Add(12 * time.Hour), false
}
