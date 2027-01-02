package sub

import (
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGyingPowLoginCookiePersistSearchAndBreaker(t *testing.T) {
	mod := big.NewInt(97)
	expectedY := big.NewInt(5)
	for i := 0; i < 3; i++ {
		expectedY.Mul(expectedY, expectedY)
		expectedY.Mod(expectedY, mod)
	}
	wantYHex := expectedY.Text(16)

	var hits429 atomic.Bool
	var loginCalls atomic.Int32
	var sawTabPan, sawTabBT atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits429.Load() {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		switch {
		case r.URL.Path == "/user/login" && r.Method == http.MethodGet:
			if c, err := r.Cookie("browser_verified"); err != nil || c.Value != "1" {
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte(`<script>const json = {"id":"c1","N":"61","x":"5","t":3}; const jss = 1;</script>`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<html>login form</html>`))
		case r.URL.Path == "/user/login" && r.Method == http.MethodPost:
			if r.FormValue("action") == "verify" {
				if r.FormValue("y") != wantYHex {
					_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "msg": "bad y"})
					return
				}
				http.SetCookie(w, &http.Cookie{Name: "browser_verified", Value: "1", Path: "/"})
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
				return
			}
			loginCalls.Add(1)
			http.SetCookie(w, &http.Cookie{Name: "PHPSESSID", Value: "sess_abc", Path: "/"})
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "msg": "ok"})
		case r.URL.Path == "/" && r.Method == http.MethodGet:
			if c, err := r.Cookie("PHPSESSID"); err != nil || c.Value != "sess_abc" {
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte(`<script>_obj.header = {"u": null};</script>`))
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<script>_obj.header = {"u": {"uid": 1, "name": "tester"}};</script>`))
		case r.URL.Path == "/search" && r.Method == http.MethodGet:
			if c, err := r.Cookie("PHPSESSID"); err != nil || c.Value != "sess_abc" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if r.URL.Query().Get("mode") != "1" {
				t.Errorf("expected mode=1 search path first, got %s", r.URL.RawQuery)
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<script>_obj.header = {"u": {"uid": 1}};_obj.search = {"q":"沙丘","l":{"title":["沙丘"],"year":[2024],"d":["mv"],"i":["abc1"]}};</script>`))
		case r.URL.Path == "/mv/abc1" && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><script>_obj.header = {"u": {"uid": 1}};</script></html>`))
		case r.URL.Path == "/res/downurl/mv/abc1":
			switch r.URL.Query().Get("tab") {
			case "pan":
				sawTabPan.Store(true)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 200,
					"panlist": map[string]any{
						"name":  []string{"沙丘 4K 123盘", "沙丘 光鸭", "沙丘 夸克"},
						"p":     []string{"1234", "gy88", ""},
						"url":   []string{"https://www.123pan.com/s/dune-123", "https://www.guangyapan.com/s/dune-gy", "https://pan.quark.cn/s/skip"},
						"type":  []int{6, 9, 2},
						"user":  []string{"BOSS追剧", "绘影如风", "忽略人"},
						"uid":   []string{"u_1001", "u_1002", "u_1003"},
						"time":  []string{"今天", "昨天", "前天"},
						"heart": []any{5, 0, 1},
					},
				})
			case "bt":
				sawTabBT.Store(true)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 200,
					"downlist": map[string]any{
						"list": map[string]any{
							"m": []string{"0123456789abcdef0123456789abcdef01234567", "abcdefabcdefabcdefabcdefabcdefabcdefabcd"},
							"t": []string{"Dune.2024.2160p.REMUX", "skip-non-magnet"},
							"s": []string{"45.2 GB", "1.0 GB"},
							"e": []any{42, 1},
							"k": []any{0, 1},
						},
					},
				})
			default:
				_, _ = w.Write([]byte("0"))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	db := openTestSubDB(t)
	_ = db.SavePlugin("ext_src_gying", true, map[string]any{
		"baseUrl":        srv.URL,
		"username":       "tester@qq.com",
		"password":       "pw123",
		"useProxy":       false,
		"minIntervalSec": "0",
		"maxResults":     "4",
	})

	gp := NewGyingProvider(db, nil, nil)
	gp.powMinWait = 0
	gp.reqDelayLo = 0
	gp.reqDelayHi = 0
	cands, err := gp.Search(context.Background(), SearchQuery{Keyword: "沙丘", Limit: 5})
	if err != nil {
		t.Fatalf("gying Search failed: %v", err)
	}
	if len(cands) != 3 {
		t.Fatalf("expected 3 supported candidates (123, guangya, magnet k=0), got %d: %+v", len(cands), cands)
	}
	if loginCalls.Load() != 1 {
		t.Fatalf("expected 1 login call, got %d", loginCalls.Load())
	}
	if !sawTabPan.Load() || !sawTabBT.Load() {
		t.Fatalf("expected both tab=pan and tab=bt requested, got pan=%v bt=%v", sawTabPan.Load(), sawTabBT.Load())
	}
	var gotSeeds int
	sharers := map[string]string{}
	for _, c := range cands {
		if c.Kind == "magnet" {
			gotSeeds = c.Seeds
		} else {
			sharers[c.Kind] = c.Sharer
		}
	}
	if gotSeeds != 42 {
		t.Fatalf("expected magnet seeds=42 from downlist.list.e, got %d", gotSeeds)
	}
	if sharers["share_123"] != "BOSS追剧" || sharers["share_guangya"] != "绘影如风" {
		t.Fatalf("expected gying sharers extracted from panlist.user, got %+v", sharers)
	}
	for _, c := range cands {
		if c.Kind == "share_123" {
			if c.RawMeta["sharerId"] != "u_1001" || c.RawMeta["sharedAt"] != "今天" || c.RawMeta["heart"] != 5 {
				t.Fatalf("expected share_123 RawMeta sharer metadata, got %+v", c.RawMeta)
			}
		}
	}
	plugs, _ := db.ListPlugins()
	var savedCookie string
	for _, pl := range plugs {
		if pl.ID == "ext_src_gying" {
			savedCookie = cfgString(pl.Config["cookie"])
		}
	}
	if !strings.Contains(savedCookie, "PHPSESSID=sess_abc") {
		t.Fatalf("expected PHPSESSID persisted to plugin config, got %q", savedCookie)
	}

	gp.ResetSession()
	hits429.Store(true)
	_, err = gp.Search(context.Background(), SearchQuery{Keyword: "另一部", Limit: 5})
	if err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("expected 429 error, got %v", err)
	}
	h := gp.Health(context.Background())
	if h.Healthy || !strings.Contains(h.Detail, "熔断") {
		t.Fatalf("expected breaker open health detail, got %+v", h)
	}
}

func TestGyingRemotePowJSONRefreshAndMode1Search(t *testing.T) {
	mod := big.NewInt(97)
	expectedY := big.NewInt(5)
	for i := 0; i < 3; i++ {
		expectedY.Mul(expectedY, expectedY)
		expectedY.Mod(expectedY, mod)
	}
	wantYHex := expectedY.Text(16)

	var sawXPowID, sawSubmitID, sawSearchMode1, sawDetailPage atomic.Bool
	var apiHitCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/" && r.Method == http.MethodGet:
			if c, err := r.Cookie("browser_verified"); err != nil || c.Value != "1" {
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte(`<script src="/static/cache/js/pow.core-3b9f6d3f.js"></script><script>window.powChallengeId="cid_page_1";</script>`))
				return
			}
			w.Header().Set("Content-Type", "text/html")
			if c, err := r.Cookie("PHPSESSID"); err == nil && c.Value == "sess_v2" {
				_, _ = w.Write([]byte(`<script>_obj.header = {"u": {"uid": 2}};</script>`))
				return
			}
			_, _ = w.Write([]byte(`<script>_obj.header = {"u": null};</script>`))
		case r.URL.Path == "/user/login" && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html>login page</html>`))
		case r.URL.Path == "/user/login" && r.Method == http.MethodPost:
			http.SetCookie(w, &http.Cookie{Name: "PHPSESSID", Value: "sess_v2", Path: "/"})
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "msg": "ok"})
		case r.URL.Path == "/res/pow" && r.Method == http.MethodGet:
			if r.Header.Get("X-Pow-Id") == "cid_page_1" {
				sawXPowID.Store(true)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"N":            "61",
				"x":            "5",
				"t":            3,
				"challenge_id": "cid_api_2",
			})
		case r.URL.Path == "/res/pow" && r.Method == http.MethodPost:
			if r.FormValue("y") != wantYHex {
				_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "msg": "bad y"})
				return
			}
			if r.FormValue("id") == "cid_api_2" {
				sawSubmitID.Store(true)
			}
			http.SetCookie(w, &http.Cookie{Name: "browser_verified", Value: "1", Path: "/"})
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "challenge_id": "cid_api_2"})
		case r.URL.Path == "/search" && r.Method == http.MethodGet:
			if r.URL.Query().Get("q") == "喜人奇妙夜" && r.URL.Query().Get("mode") == "1" {
				sawSearchMode1.Store(true)
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<script>_obj.header = {"u": {"uid": 2}};_obj.search = {"q":"喜人奇妙夜","l":{"title":["喜人奇妙夜"],"year":[2024],"d":["tv"],"i":["x1a"]}};</script>`))
		case r.URL.Path == "/tv/x1a" && r.Method == http.MethodGet:
			sawDetailPage.Store(true)
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<script>_obj.header = {"u": {"uid": 2}};</script>`))
		case r.URL.Path == "/res/downurl/tv/x1a":
			if apiHitCount.Add(1) == 1 {
				// Simulate XHR {"refresh":1} PoW trigger aligned with hgeme_search.py
				_ = json.NewEncoder(w).Encode(map[string]any{"refresh": 1})
				return
			}
			switch r.URL.Query().Get("tab") {
			case "pan":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 200,
					"panlist": map[string]any{
						"name": []string{"喜人奇妙夜 123盘"},
						"p":    []string{"ab12"},
						"url":  []string{"https://www.123pan.com/s/xiren-123"},
						"type": []int{6},
					},
				})
			case "bt":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code":     200,
					"downlist": map[string]any{"list": map[string]any{}},
				})
			default:
				_, _ = w.Write([]byte("0"))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	db := openTestSubDB(t)
	gp := NewGyingProvider(db, nil, nil)
	gp.powMinWait = 0
	gp.reqDelayLo = 0
	gp.reqDelayHi = 0

	if cands, err := gp.Search(context.Background(), SearchQuery{Keyword: "喜人奇妙夜", DirectTest: false}); err != nil || len(cands) != 0 {
		t.Fatalf("expected silent nil,nil without creds in background search, got cands=%d err=%v", len(cands), err)
	}
	if _, err := gp.Search(context.Background(), SearchQuery{Keyword: "喜人奇妙夜", DirectTest: true}); err == nil || !strings.Contains(err.Error(), "需登录") {
		t.Fatalf("expected explicit login-required error on DirectTest, got %v", err)
	}

	_ = db.SavePlugin("ext_src_gying", true, map[string]any{
		"baseUrl":        srv.URL,
		"username":       "u2@qq.com",
		"password":       "p2",
		"useProxy":       false,
		"minIntervalSec": "0",
		"maxResults":     "4",
	})
	cands, err := gp.Search(context.Background(), SearchQuery{Keyword: "喜人奇妙夜", Limit: 5, DirectTest: true})
	if err != nil {
		t.Fatalf("gying v2 Search failed: %v", err)
	}
	if len(cands) != 1 || cands[0].Kind != "share_123" {
		t.Fatalf("unexpected v2 candidates: %+v", cands)
	}
	if !sawXPowID.Load() || !sawSubmitID.Load() || !sawSearchMode1.Load() || !sawDetailPage.Load() || apiHitCount.Load() < 2 {
		t.Fatalf("missing protocol assertions: xPowId=%v submitId=%v mode1=%v detailPage=%v apiHits=%d",
			sawXPowID.Load(), sawSubmitID.Load(), sawSearchMode1.Load(), sawDetailPage.Load(), apiHitCount.Load())
	}
}

func TestGyingLoginEmailSuffixFallback(t *testing.T) {
	cands := gyingLoginUsernameCandidates("123456")
	if len(cands) < 2 || cands[0] != "123456" || cands[1] != "123456@qq.com" {
		t.Fatalf("unexpected username candidates: %v", cands)
	}
	decoded := gyingLoginUsernameCandidates("123456%40qq.com")
	if len(decoded) != 1 || decoded[0] != "123456@qq.com" {
		t.Fatalf("unexpected decoded email candidates: %v", decoded)
	}
}
