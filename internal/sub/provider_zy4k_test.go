package sub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/notify"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func openZy4kTestDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "zy4k_test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestZy4kProvider_LoginAndStaleNonceRetry(t *testing.T) {
	var nonceCalls atomic.Int32
	var loginCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/zy-admin/admin-ajax.php" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			switch r.FormValue("action") {
			case "zy_nonce":
				n := nonceCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if n == 1 {
					_, _ = w.Write([]byte(`{"success":true,"data":{"nonce":"old_n","auth_nonce":"old_auth"}}`))
				} else {
					_, _ = w.Write([]byte(`{"success":true,"data":{"nonce":"new_n","auth_nonce":"new_auth"}}`))
				}
				return
			case "zy_auth_login":
				loginCalls.Add(1)
				if r.FormValue("nonce") == "old_auth" {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"success":false,"data":{"code":"stale_nonce","message":"nonce expired"}}`))
					return
				}
				if r.FormValue("user_login") == "demo_user" && r.FormValue("user_password") == "demo_pass" {
					http.SetCookie(w, &http.Cookie{Name: "wordpress_logged_in_test", Value: "tok_synthetic_123", Path: "/"})
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"success":true,"data":{"user":"demo_user"}}`))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"success":false,"data":{"message":"账号或密码错误"}}`))
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	db := openZy4kTestDB(t)
	if err := db.SavePlugin("ext_src_zy4k", true, map[string]any{
		"baseUrl":  srv.URL,
		"username": "demo_user",
		"password": "demo_pass",
	}); err != nil {
		t.Fatal(err)
	}
	z := NewZy4kProvider(db)
	cnt, err := z.Login(context.Background())
	if err != nil {
		t.Fatalf("expected login success after stale_nonce retry, got %v", err)
	}
	if cnt != 1 {
		t.Fatalf("expected 1 cookie persisted, got %d", cnt)
	}
	if nonceCalls.Load() != 2 || loginCalls.Load() != 2 {
		t.Fatalf("expected 2 nonce calls and 2 login calls, got nonce=%d login=%d", nonceCalls.Load(), loginCalls.Load())
	}
	cfg := z.resolveConfig()
	if !strings.Contains(cfgString(cfg.Raw["cookie"]), "wordpress_logged_in_test=tok_synthetic_123") {
		t.Fatalf("expected cookie persisted in plugin config, got %q", cfgString(cfg.Raw["cookie"]))
	}
}

func TestZy4kProvider_SearchFreeAndUnlockGuard(t *testing.T) {
	var unlockCalls atomic.Int32
	var filePreviewCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/" && r.URL.Query().Get("s") != "":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><body>
				<a href="/tv/demo-show/">测试剧</a>
			</body></html>`))
		case r.URL.Path == "/tv/demo-show/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><body>
				<h1>测试剧 (2026)</h1>
				<article class="zy-pan-card" data-pan-id="101" data-pan-type="guangya" data-pan-title="测试剧 S01" data-pan-subtitle="4K · WEB-DL" data-pan-url="https://www.guangyapan.com/s/free101" data-pan-code="">
					<div class="zy-pan-card-head"><a class="zy-pan-owner" href="/sharer/Qige/"><span class="zy-pan-user" title="Qige">Qige</span><span class="zy-pan-date">发布于 2026/12/27</span></a></div>
					<span class="zy-pan-points">免费</span>
				</article>
				<article class="zy-pan-card" data-pan-id="102" data-pan-type="123" data-pan-title="测试剧 S01" data-pan-subtitle="1080P" data-pan-url="" data-pan-code="">
					<div class="zy-pan-card-head"><a class="zy-pan-owner" href="/sharer/MovieKing/"></a><span class="zy-pan-date">发布于 2026/12/28</span></div>
					<span class="zy-pan-points">3 积分</span>
				</article>
				<article class="zy-pan-card" data-pan-id="103" data-pan-type="guangya" data-pan-title="测试剧 原盘" data-pan-subtitle="4K" data-pan-url="" data-pan-code="">
					<span class="zy-pan-points">20 积分</span>
				</article>
				<article class="zy-pan-card" data-pan-id="104" data-pan-type="zyjson" data-pan-title="测试剧 JSON" data-pan-subtitle="" data-pan-url="https://example.com/104.json" data-pan-code="">
				</article>
			</body></html>`))
		case r.URL.Path == "/zy-admin/admin-ajax.php" && r.Method == http.MethodPost:
			_ = r.ParseForm()
			w.Header().Set("Content-Type", "application/json")
			switch r.FormValue("action") {
			case "zy_nonce":
				_, _ = w.Write([]byte(`{"success":true,"data":{"nonce":"n1","auth_nonce":"a1"}}`))
			case "pan_unlock":
				unlockCalls.Add(1)
				if r.FormValue("post_id") == "102" {
					_, _ = w.Write([]byte(`{"success":true,"data":{"unlocked":true,"points":3,"balance":82,"url":"https://www.123pan.com/s/unlock102","code":"ab12"}}`))
				} else {
					_, _ = w.Write([]byte(`{"success":false,"data":{"message":"unexpected unlock"}}`))
				}
			case "pan_files":
				filePreviewCalls.Add(1)
				_, _ = w.Write([]byte(`{"success":true,"data":{"files":[{"name":"测试剧.S01E01.2160p.中字.mkv","size":1073741824,"is_dir":false}]}}`))
			default:
				http.NotFound(w, r)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	db := openZy4kTestDB(t)
	if err := db.SavePlugin("ext_src_zy4k", true, map[string]any{
		"baseUrl":         srv.URL,
		"cookie":          "sess=demo",
		"autoUnlock":      false,
		"maxUnlockPoints": "5",
		"minIntervalSec":  "0",
	}); err != nil {
		t.Fatal(err)
	}
	z := NewZy4kProvider(db)

	// 1. Search returns free + locked point-gated cards without ever calling pan_unlock during search.
	cands, err := z.Search(context.Background(), SearchQuery{Keyword: "测试剧", MediaType: "tv", DirectTest: true})
	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if unlockCalls.Load() != 0 {
		t.Fatalf("expected 0 pan_unlock calls during search, got %d", unlockCalls.Load())
	}
	if len(cands) != 3 {
		t.Fatalf("expected 3 candidates (1 free + 2 locked point cards, skipping zyjson), got %d: %+v", len(cands), cands)
	}
	if filePreviewCalls.Load() == 0 {
		t.Fatal("expected pan_files free enrichment to run")
	}

	// 2. Search ranking strictly puts free candidate before locked point cards, and 3pt before 20pt.
	rankedSearch, _ := FilterAndScoreSearchCandidates(SearchQuery{Keyword: "测试剧", MediaType: "tv"}, cands)
	if len(rankedSearch) != 3 {
		t.Fatalf("expected all 3 relevant candidates kept after ranking, got %+v", rankedSearch)
	}
	l0, _ := CandidateLockedPoints(rankedSearch[0])
	l1, p1 := CandidateLockedPoints(rankedSearch[1])
	l2, p2 := CandidateLockedPoints(rankedSearch[2])
	if l0 || !l1 || !l2 || p1 != 3 || p2 != 20 {
		t.Fatalf("expected order [free, 3pt, 20pt], got [(%v), (%v,%d), (%v,%d)]", l0, l1, p1, l2, p2)
	}
	if rankedSearch[0].SizeBytes != 1073741824 || !rankedSearch[0].HasChineseSub {
		t.Fatalf("expected free pan_files metadata on free candidate, got %+v", rankedSearch[0])
	}
	if rankedSearch[0].Sharer != "Qige" || rankedSearch[0].RawMeta["sharedAt"] != "2026/12/27" {
		t.Fatalf("expected free card sharer Qige and sharedAt 2026/12/27, got sharer=%q meta=%+v", rankedSearch[0].Sharer, rankedSearch[0].RawMeta)
	}
	if rankedSearch[1].Sharer != "MovieKing" || rankedSearch[1].RawMeta["sharedAt"] != "2026/12/28" {
		t.Fatalf("expected locked card sharer fallback from owner href MovieKing, got sharer=%q meta=%+v", rankedSearch[1].Sharer, rankedSearch[1].RawMeta)
	}
	// dedupeCandidates must backfill missing sharer & sharedAt from duplicate entries.
	deduped := dedupeCandidates([]Candidate{
		{Origin: "gying", Kind: "share_guangya", URL: "https://www.guangyapan.com/s/dup1", Title: "Demo"},
		{Origin: "zy4k", Kind: "share_guangya", URL: "https://www.guangyapan.com/s/dup1", Title: "Demo", Sharer: "Qige", RawMeta: map[string]any{"sharer": "Qige", "sharedAt": "2026/12/27", "sharerId": "u9"}},
	})
	if len(deduped) != 1 || deduped[0].Sharer != "Qige" || deduped[0].RawMeta["sharedAt"] != "2026/12/27" || deduped[0].RawMeta["sharerId"] != "u9" {
		t.Fatalf("expected dedupeCandidates to backfill sharer metadata, got %+v", deduped)
	}

	// 3. Subscription ranking also strictly puts free before locked points, and 3pt before 20pt.
	subObj := store.Subscription{Title: "测试剧", MediaType: "tv", MinQuality: "1080p", ZhOnly: false}
	rankedSub := ScoreAndRankCandidatesWithRules(subObj, nil, cands, nil, "zh")
	if len(rankedSub) != 3 {
		t.Fatalf("expected 3 ranked sub candidates, got %+v", rankedSub)
	}
	sl0, _ := CandidateLockedPoints(rankedSub[0])
	sl1, sp1 := CandidateLockedPoints(rankedSub[1])
	sl2, sp2 := CandidateLockedPoints(rankedSub[2])
	if sl0 || !sl1 || !sl2 || sp1 != 3 || sp2 != 20 {
		t.Fatalf("expected sub order [free, 3pt, 20pt], got [(%v), (%v,%d), (%v,%d)]", sl0, sl1, sp1, sl2, sp2)
	}

	// 4. Explicit deferred UnlockPan unlocks only the requested card (102) and enforces CanAutoUnlock budget.
	if z.CanAutoUnlock(3) {
		t.Fatal("expected CanAutoUnlock(3)=false when autoUnlock=false")
	}
	if err := db.SavePlugin("ext_src_zy4k", true, map[string]any{
		"baseUrl":         srv.URL,
		"autoUnlock":      true,
		"maxUnlockPoints": "5",
		"minIntervalSec":  "0",
	}); err != nil {
		t.Fatal(err)
	}
	if !z.CanAutoUnlock(3) || z.CanAutoUnlock(20) {
		t.Fatal("expected CanAutoUnlock(3)=true and CanAutoUnlock(20)=false with maxUnlockPoints=5")
	}
	ures, err := z.UnlockPan(context.Background(), "102")
	if err != nil || ures.URL != "https://www.123pan.com/s/unlock102" || ures.PassCode != "ab12" || ures.Balance != 82 {
		t.Fatalf("unexpected UnlockPan result: %+v err=%v", ures, err)
	}
	if unlockCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 pan_unlock call after explicit UnlockPan, got %d", unlockCalls.Load())
	}
	// Locked URL helper roundtrip sanity.
	if pid, pts, ok := ParseZy4kLockedURL(FormatZy4kLockedURL("102", 3)); !ok || pid != "102" || pts != 3 {
		t.Fatalf("locked URL roundtrip failed: pid=%q pts=%d ok=%v", pid, pts, ok)
	}
	// Literal placeholder passcodes must be stripped cleanly.
	for _, bad := range []string{"无提取码", "无", "无需提取码", "none", "-", "—"} {
		if got := cleanPassCode(bad); got != "" {
			t.Fatalf("expected cleanPassCode(%q) empty, got %q", bad, got)
		}
	}
}

func TestZy4kProvider_CheckinIdempotentAndSchedule(t *testing.T) {
	var checkinCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/zy-admin/admin-ajax.php" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			w.Header().Set("Content-Type", "application/json")
			switch r.FormValue("action") {
			case "zy_nonce":
				_, _ = w.Write([]byte(`{"success":true,"data":{"nonce":"ck_n","auth_nonce":"ck_an"}}`))
			case "checkin":
				n := checkinCalls.Add(1)
				if n == 1 {
					_, _ = w.Write([]byte(`{"success":true,"data":{"points":17,"streak":1,"total_points":85,"message":"签到成功，获得 17 积分。已连续签到 1 天。"}}`))
				} else {
					_, _ = w.Write([]byte(`{"success":false,"data":{"message":"今日已签到，请明天再来"}}`))
				}
			default:
				http.NotFound(w, r)
			}
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	db := openZy4kTestDB(t)
	if err := db.SavePlugin("ext_src_zy4k", true, map[string]any{
		"baseUrl":     srv.URL,
		"cookie":      "sess=demo_ck",
		"autoCheckin": true,
		"checkinTime": "08:30",
	}); err != nil {
		t.Fatal(err)
	}
	z := NewZy4kProvider(db)
	day1Early := time.Date(2027, 1, 2, 8, 15, 0, 0, time.Local)
	day1Due := time.Date(2027, 1, 2, 9, 0, 0, 0, time.Local)
	day2Due := time.Date(2027, 1, 3, 9, 0, 0, 0, time.Local)

	z.nowFn = func() time.Time { return day1Early }
	if z.AutoCheckinDue(day1Early) {
		t.Fatal("expected AutoCheckinDue=false before checkinTime")
	}
	if !z.AutoCheckinDue(day1Due) {
		t.Fatal("expected AutoCheckinDue=true at 09:00 before first checkin")
	}

	z.nowFn = func() time.Time { return day1Due }
	res1, err := z.Checkin(context.Background())
	if err != nil || !res1.OK || res1.Already || res1.Points != 17 || res1.TotalPoints != 85 {
		t.Fatalf("unexpected first checkin result: %+v err=%v", res1, err)
	}
	if z.AutoCheckinDue(day1Due) {
		t.Fatal("expected AutoCheckinDue=false after today's checkin")
	}
	if !z.AutoCheckinDue(day2Due) {
		t.Fatal("expected AutoCheckinDue=true on next day")
	}

	// Second call on same day returns Already=true with nil error.
	res2, err := z.Checkin(context.Background())
	if err != nil || !res2.OK || !res2.Already {
		t.Fatalf("expected idempotent already checked-in result, got %+v err=%v", res2, err)
	}

	// SavePlugin on same origin preserves lastCheckin* fields.
	if err := db.SavePlugin("ext_src_zy4k", true, map[string]any{
		"baseUrl":    srv.URL,
		"maxResults": "8",
	}); err != nil {
		t.Fatal(err)
	}
	cfg := z.resolveConfig()
	if cfgString(cfg.Raw["lastCheckinDate"]) != "2027-01-02" {
		t.Fatalf("expected SavePlugin to preserve lastCheckinDate, got %q", cfgString(cfg.Raw["lastCheckinDate"]))
	}
}

func TestEngine_RunScheduledCheckins(t *testing.T) {
	var checkinCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/zy-admin/admin-ajax.php" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			w.Header().Set("Content-Type", "application/json")
			if r.FormValue("action") == "zy_nonce" {
				_, _ = w.Write([]byte(`{"success":true,"data":{"nonce":"n","auth_nonce":"a"}}`))
				return
			}
			if r.FormValue("action") == "checkin" {
				checkinCalls.Add(1)
				_, _ = w.Write([]byte(`{"success":true,"data":{"points":10,"streak":2,"total_points":100,"message":"签到成功"}}`))
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	db := openZy4kTestDB(t)
	if err := db.SavePlugin("ext_src_zy4k", true, map[string]any{
		"baseUrl":     srv.URL,
		"cookie":      "sess=sched_ck",
		"autoCheckin": true,
		"checkinTime": "00:00",
	}); err != nil {
		t.Fatal(err)
	}
	eng := NewEngine(db, nil, nil)
	eng.SetNotifier(func(context.Context, notify.Event) {})
	eng.RunScheduledCheckins(context.Background())
	eng.RunScheduledCheckins(context.Background())
	if checkinCalls.Load() != 1 {
		t.Fatalf("expected scheduled checkin to run once per day, got %d", checkinCalls.Load())
	}
	// Verify JSON encoding of CheckinResult works cleanly.
	b, _ := json.Marshal(CheckinResult{ProviderID: "zy4k", OK: true, Already: true})
	if !strings.Contains(string(b), `"already":true`) {
		t.Fatalf("unexpected CheckinResult json: %s", string(b))
	}
}
