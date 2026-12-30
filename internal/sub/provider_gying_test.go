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
	// Small deterministic PoW parameters: N=97, x=5, t=3 -> y = ((5^2)^2)^2 mod 97
	mod := big.NewInt(97)
	expectedY := big.NewInt(5)
	for i := 0; i < 3; i++ {
		expectedY.Mul(expectedY, expectedY)
		expectedY.Mod(expectedY, mod)
	}
	wantYHex := expectedY.Text(16)

	var hits429 atomic.Bool
	var loginCalls atomic.Int32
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
			_, _ = w.Write([]byte(`<html>login ok</html>`))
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
		case strings.HasPrefix(r.URL.Path, "/s/1---1/"):
			if c, err := r.Cookie("PHPSESSID"); err != nil || c.Value != "sess_abc" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<script>_obj.search = {"q":"沙丘","l":{"title":["沙丘"],"year":[2024],"d":["mv"],"i":["abc1"]}};</script>`))
		case r.URL.Path == "/res/downurl/mv/abc1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"panlist": map[string]any{
					"name": []string{"沙丘 4K 123盘", "沙丘 光鸭", "沙丘 夸克"},
					"p":    []string{"1234", "gy88", ""},
					"url":  []string{"https://www.123pan.com/s/dune-123", "https://www.guangyapan.com/s/dune-gy", "https://pan.quark.cn/s/skip"},
					"type": []int{6, 9, 2},
				},
				"downlist": map[string]any{
					"list": map[string]any{
						"m": []string{"0123456789abcdef0123456789abcdef01234567"},
						"t": []string{"Dune.2024.2160p.REMUX"},
						"s": []string{"45.2 GB"},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	db := openTestSubDB(t)
	_ = db.SavePlugin("ext_src_gying", true, map[string]any{
		"baseUrl":        srv.URL,
		"username":       "tester",
		"password":       "pw123",
		"useProxy":       false,
		"minIntervalSec": "0",
		"maxResults":     "4",
	})

	gp := NewGyingProvider(db, nil, nil)
	cands, err := gp.Search(context.Background(), SearchQuery{Keyword: "沙丘", Limit: 5})
	if err != nil {
		t.Fatalf("gying Search failed: %v", err)
	}
	if len(cands) != 3 {
		t.Fatalf("expected 3 supported candidates (123, guangya, magnet), got %d: %+v", len(cands), cands)
	}
	if loginCalls.Load() != 1 {
		t.Fatalf("expected 1 login call, got %d", loginCalls.Load())
	}
	// Verify cookie persisted back to ext_src_gying plugin config.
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

	// Verify 429 trips circuit breaker.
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

func TestGyingRemotePowV2LoginAndDirectTestError(t *testing.T) {
	mod := big.NewInt(97)
	expectedY := big.NewInt(5)
	for i := 0; i < 3; i++ {
		expectedY.Mul(expectedY, expectedY)
		expectedY.Mod(expectedY, mod)
	}
	wantYHex := expectedY.Text(16)

	var sawXPowID, sawSubmitID atomic.Bool
	var sawSearchV2 atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/" && r.Method == http.MethodGet:
			if c, err := r.Cookie("browser_verified"); err != nil || c.Value != "1" {
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte(`<script src="/static/cache/js/pow.core-3b9f6d3f.js"></script><script>window.powChallengeId="cid_page_1";</script>`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<html>home ok</html>`))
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
		case r.URL.Path == "/user/login" && r.Method == http.MethodPost:
			http.SetCookie(w, &http.Cookie{Name: "PHPSESSID", Value: "sess_v2", Path: "/"})
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "msg": "ok"})
		case r.URL.Path == "/search" && r.Method == http.MethodGet:
			if r.URL.Query().Get("q") == "喜人奇妙夜" && r.URL.Query().Get("type") == "0" && r.URL.Query().Get("mode") == "2" {
				sawSearchV2.Store(true)
			}
			if c, err := r.Cookie("PHPSESSID"); err != nil || c.Value != "sess_v2" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<script>_obj.search = {"q":"喜人奇妙夜","l":{"title":["喜人奇妙夜"],"year":[2024],"d":["tv"],"i":["x1"]}};</script>`))
		case r.URL.Path == "/res/downurl/tv/x1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"panlist": map[string]any{
					"name": []string{"喜人奇妙夜 123盘"},
					"p":    []string{"ab12"},
					"url":  []string{"https://www.123pan.com/s/xiren-123"},
					"type": []int{6},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	db := openTestSubDB(t)
	// First verify missing credentials: DirectTest=true returns clear error, DirectTest=false returns nil,nil.
	gp := NewGyingProvider(db, nil, nil)
	gp.powMinWait = 0
	if cands, err := gp.Search(context.Background(), SearchQuery{Keyword: "喜人奇妙夜", DirectTest: false}); err != nil || len(cands) != 0 {
		t.Fatalf("expected silent nil,nil without creds in background search, got cands=%d err=%v", len(cands), err)
	}
	if _, err := gp.Search(context.Background(), SearchQuery{Keyword: "喜人奇妙夜", DirectTest: true}); err == nil || !strings.Contains(err.Error(), "需登录") {
		t.Fatalf("expected explicit login-required error on DirectTest, got %v", err)
	}

	// Now configure credentials and verify v2 remote PoW + /search endpoint.
	_ = db.SavePlugin("ext_src_gying", true, map[string]any{
		"baseUrl":        srv.URL,
		"username":       "u2",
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
	if !sawXPowID.Load() || !sawSubmitID.Load() || !sawSearchV2.Load() {
		t.Fatalf("missing v2 protocol assertions: xPowId=%v submitId=%v searchV2=%v", sawXPowID.Load(), sawSubmitID.Load(), sawSearchV2.Load())
	}
}
