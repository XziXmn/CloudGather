package sub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

// CmdRunnerFunc abstracts subprocess execution so HgemeProvider is deterministically testable offline.
type CmdRunnerFunc func(ctx context.Context, name string, args ...string) (stdout, stderr []byte, exitCode int, err error)

const (
	hgemeMaxStdoutBytes = 8 << 20
	hgemeMaxStderrBytes = 256 << 10
)

type cappedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if rem := c.max - c.buf.Len(); rem > 0 {
		if len(p) > rem {
			_, _ = c.buf.Write(p[:rem])
		} else {
			_, _ = c.buf.Write(p)
		}
	}
	// Report full consumption so the subprocess never blocks on a full pipe.
	return len(p), nil
}

func (c *cappedBuffer) Bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.buf.Bytes()...)
}

func defaultCmdRunner(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	outBuf := &cappedBuffer{max: hgemeMaxStdoutBytes}
	errBuf := &cappedBuffer{max: hgemeMaxStderrBytes}
	cmd.Stdout = outBuf
	cmd.Stderr = errBuf
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = -1
		}
	}
	return outBuf.Bytes(), errBuf.Bytes(), exitCode, err
}

// HgemeProvider executes the local hgeme_search.py script serially with an anti-bot circuit breaker.
type HgemeProvider struct {
	db        *store.DB
	cmdRunner CmdRunnerFunc
	onTrip    func(reason string, cooldown time.Duration)
	minGap    time.Duration
	nowFn     func() time.Time

	execMu      sync.Mutex
	stateMu     sync.Mutex
	lastRunAt   time.Time
	tripCount   int
	openUntil   time.Time
	lastTripMsg string
}

func NewHgemeProvider(db *store.DB, onTrip func(reason string, cooldown time.Duration)) *HgemeProvider {
	return &HgemeProvider{
		db:        db,
		cmdRunner: defaultCmdRunner,
		onTrip:    onTrip,
		minGap:    3 * time.Second,
		nowFn:     time.Now,
	}
}

func (h *HgemeProvider) Name() string { return "hgeme" }

// ResetCircuit clears anti-bot breaker state (used after backup restore).
func (h *HgemeProvider) ResetCircuit() {
	h.stateMu.Lock()
	h.tripCount = 0
	h.openUntil = time.Time{}
	h.lastTripMsg = ""
	h.lastRunAt = time.Time{}
	h.stateMu.Unlock()
}

func (h *HgemeProvider) Health(_ context.Context) ProviderHealth {
	sys, _ := h.db.GetSystemSettings()
	script := strings.TrimSpace(sys.HgemeScriptPath)
	if script == "" {
		return ProviderHealth{Name: h.Name(), Healthy: false, Detail: "未配置 hgeme_search.py 路径"}
	}
	if _, err := os.Stat(script); err != nil {
		return ProviderHealth{Name: h.Name(), Healthy: false, Detail: "脚本文件不存在"}
	}
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	if h.nowFn().Before(h.openUntil) {
		return ProviderHealth{Name: h.Name(), Healthy: false, Detail: "反爬熔断冷却中：" + h.lastTripMsg}
	}
	return ProviderHealth{Name: h.Name(), Healthy: true, Detail: "就绪"}
}

func (h *HgemeProvider) tripCircuit(reason string) {
	h.stateMu.Lock()
	h.tripCount++
	cool := 30 * time.Minute
	if h.tripCount >= 2 {
		cool = 60 * time.Minute
	}
	h.openUntil = h.nowFn().Add(cool)
	h.lastTripMsg = reason
	cb := h.onTrip
	h.stateMu.Unlock()
	if cb != nil {
		cb(reason, cool)
	}
}

func hgemeKindArg(mediaType string) string {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "movie":
		return "mv"
	case "anime":
		return "ac"
	case "tv", "variety":
		return "tv"
	default:
		return "all"
	}
}

func parseSeedsAny(v any) int {
	parseStr := func(raw string) int {
		t := strings.TrimSpace(raw)
		if t == "" || t == "未知" || t == "-" || t == "--" {
			return -1
		}
		if n, ok := ExtractSeedsFromContext(t); ok {
			return n
		}
		// Handle "45/12" (seeders/leechers) format
		if idx := strings.IndexAny(t, "/|"); idx > 0 {
			t = strings.TrimSpace(t[:idx])
		}
		t = strings.TrimRight(t, "+")
		t = strings.ReplaceAll(t, ",", "")
		t = strings.TrimSpace(t)
		unit := ""
		if len(t) > 0 {
			lower := strings.ToLower(t)
			for _, u := range []string{"万", "k", "w"} {
				if strings.HasSuffix(lower, u) {
					unit = u
					t = strings.TrimSpace(t[:len(t)-len(u)])
					break
				}
			}
		}
		if n, ok := parseScaledCount(t, unit); ok {
			return n
		}
		return -1
	}
	switch tv := v.(type) {
	case json.Number:
		return parseStr(tv.String())
	case float64:
		if tv < 0 {
			return -1
		}
		return int(tv)
	case int:
		if tv < 0 {
			return -1
		}
		return tv
	case string:
		return parseStr(tv)
	}
	return -1
}

type hgemeJSONResult struct {
	Title    string `json:"title"`
	URL      string `json:"url"`
	State    string `json:"state"`
	PanItems []struct {
		Provider string `json:"provider"`
		Name     string `json:"name"`
		URL      string `json:"url"`
		Code     string `json:"code"`
		Pwd      string `json:"pwd"`
	} `json:"pan_items"`
	MagnetItems []struct {
		Name   string `json:"name"`
		Magnet string `json:"magnet"`
		Size   string `json:"size"`
		Seeds  any    `json:"seeds"`
	} `json:"magnet_items"`
}

func (h *HgemeProvider) Search(ctx context.Context, q SearchQuery) ([]Candidate, error) {
	sys, _ := h.db.GetSystemSettings()
	script := strings.TrimSpace(sys.HgemeScriptPath)
	if script == "" {
		return nil, nil
	}
	if strings.HasPrefix(script, "-") || strings.ContainsRune(script, 0) ||
		(!filepath.IsAbs(script) && !strings.HasPrefix(script, "/")) ||
		!strings.HasSuffix(strings.ToLower(script), ".py") {
		return nil, fmt.Errorf("hgeme 脚本路径不合法（须为 .py 绝对路径）")
	}
	if strings.HasPrefix(strings.TrimSpace(q.Keyword), "-") || strings.ContainsRune(q.Keyword, 0) {
		return nil, fmt.Errorf("hgeme 搜索关键词不能以 - 开头或包含非法空字符")
	}

	// Strictly serialize all hgeme calls via execMu while keeping stateMu short-lived so Health() never blocks.
	h.execMu.Lock()
	defer h.execMu.Unlock()
	h.stateMu.Lock()
	now := h.nowFn()
	openUntil := h.openUntil
	lastTripMsg := h.lastTripMsg
	lastRun := h.lastRunAt
	h.stateMu.Unlock()
	if now.Before(openUntil) {
		return nil, fmt.Errorf("hgeme 熔断冷却中（剩余 %s）：%s", openUntil.Sub(now).Round(time.Second), lastTripMsg)
	}
	if !lastRun.IsZero() && h.minGap > 0 {
		wait := h.minGap - now.Sub(lastRun)
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
	}
	limit := q.Limit
	if limit <= 0 || limit > 10 {
		limit = 5
	}
	args := []string{script, q.Keyword, "--json", "--pan", "guangya,123,magnet", "--kind", hgemeKindArg(q.MediaType), "--limit", strconv.Itoa(limit)}
	runCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	stdout, stderr, exitCode, err := h.cmdRunner(runCtx, "python3", args...)
	h.stateMu.Lock()
	h.lastRunAt = h.nowFn()
	h.stateMu.Unlock()
	errText := strings.ToLower(string(stderr))
	if exitCode == 2 || strings.Contains(errText, "anti_bot") || strings.Contains(errText, "rate_limited") {
		h.tripCircuit("检测到 anti_bot / rate_limited（exit=" + strconv.Itoa(exitCode) + "）")
		return nil, fmt.Errorf("hgeme 触发反爬保护，已进入熔断冷却")
	}
	if err != nil {
		return nil, fmt.Errorf("hgeme 执行失败（exit=%d）", exitCode)
	}
	var singleObj hgemeJSONResult
	var results []hgemeJSONResult
	rawTrim := bytes.TrimSpace(stdout)
	if len(rawTrim) > 0 && rawTrim[0] == '{' {
		if uerr := json.Unmarshal(rawTrim, &singleObj); uerr != nil {
			return nil, fmt.Errorf("hgeme 输出 JSON 解析失败")
		}
		st := strings.ToLower(strings.TrimSpace(singleObj.State))
		if st == "anti_bot" || st == "rate_limited" {
			h.tripCircuit("JSON state=" + st)
			return nil, fmt.Errorf("hgeme 触发反爬保护，已进入熔断冷却")
		}
		results = []hgemeJSONResult{singleObj}
	} else if uerr := json.Unmarshal(rawTrim, &results); uerr != nil {
		return nil, fmt.Errorf("hgeme 输出 JSON 解析失败")
	}

	var out []Candidate
	for _, r := range results {
		st := strings.ToLower(strings.TrimSpace(r.State))
		if st == "anti_bot" || st == "rate_limited" {
			h.tripCircuit("JSON state=" + st)
			return out, fmt.Errorf("hgeme 触发反爬保护，已进入熔断冷却")
		}
		originRef := "hgeme:" + r.URL
		for _, pi := range r.PanItems {
			u := strings.TrimSpace(pi.URL)
			if u == "" {
				continue
			}
			kind := ""
			lowP := strings.ToLower(pi.Provider)
			lowU := strings.ToLower(u)
			if lowP == "guangya" || strings.Contains(lowU, "guangyapan.com") {
				kind = "share_guangya"
			} else if lowP == "123" || classifySupportedLink(u) == "share_123" || strings.Contains(lowU, "123pan") || strings.Contains(lowU, "123684") || strings.Contains(lowU, "123685") || strings.Contains(lowU, "123865") || strings.Contains(lowU, "123912") || strings.Contains(lowU, "123592") || strings.Contains(lowU, "123panfx") {
				kind = "share_123"
			} else {
				continue
			}
			title := strings.TrimSpace(pi.Name)
			if title == "" {
				title = r.Title
			}
			pass := strings.TrimSpace(pi.Code)
			if pass == "" {
				pass = strings.TrimSpace(pi.Pwd)
			}
			sh, hasSH := ExtractSeasonHintExplicit(title + " " + r.Title)
			out = append(out, Candidate{
				SubscriptionID: q.SubscriptionID,
				Fingerprint:    "hgeme:" + ShortHash8(r.URL+"|"+u),
				Origin:         "hgeme",
				OriginRef:      originRef,
				Kind:           kind,
				Title:          title,
				URL:            u,
				PassCode:       pass,
				Episodes:       ExtractEpisodes(title + " " + r.Title),
				SeasonHint:     sh,
				HasSeasonHint:  hasSH,
				HasChineseSub:  DetectChineseSub(title + " " + r.Title),
				QualityRank:    DetectQualityRank(title),
				Seeds:          -1,
				ActivityLabel:  ActivityLabel(-1),
			})
		}
		for _, mi := range r.MagnetItems {
			mag := strings.TrimSpace(mi.Magnet)
			if mag == "" {
				continue
			}
			ih := ExtractInfoHash(mag)
			title := strings.TrimSpace(mi.Name)
			if title == "" {
				title = r.Title
			}
			seeds := parseSeedsAny(mi.Seeds)
			fpKey := ih
			if fpKey == "" {
				fpKey = ShortHash8(mag)
			}
			sh, hasSH := ExtractSeasonHintExplicit(title + " " + r.Title)
			out = append(out, Candidate{
				SubscriptionID: q.SubscriptionID,
				Fingerprint:    "mag:" + fpKey,
				Origin:         "hgeme",
				OriginRef:      originRef,
				Kind:           "magnet",
				Title:          title,
				URL:            mag,
				InfoHash:       ih,
				Episodes:       ExtractEpisodes(title + " " + r.Title),
				SeasonHint:     sh,
				HasSeasonHint:  hasSH,
				HasChineseSub:  DetectChineseSub(title + " " + r.Title),
				QualityRank:    DetectQualityRank(title),
				Seeds:          seeds,
				ActivityLabel:  ActivityLabel(seeds),
			})
		}
	}
	h.stateMu.Lock()
	h.tripCount = 0
	h.stateMu.Unlock()
	return out, nil
}
