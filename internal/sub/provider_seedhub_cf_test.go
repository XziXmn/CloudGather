package sub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSeedHubAutoSolveCFAndReuseCookie(t *testing.T) {
	allowLoopbackCFTargetForTest.Store(true)
	t.Cleanup(func() { allowLoopbackCFTargetForTest.Store(false) })
	var solverCalls atomic.Int32
	var directHits atomic.Int32

	var siteSrv *httptest.Server
	siteSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits.Add(1)
		if !strings.Contains(r.Header.Get("Cookie"), "cf_clearance=ok_tok_1") || !strings.Contains(r.Header.Get("User-Agent"), "CamoufoxTest") {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<html><head><title>Just a moment...</title></head><body>_cf_chl_opt</body></html>`))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/s/") {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body><a href="/movies/12345/" title="庆余年">庆余年</a></body></html>`))
			return
		}
		if r.URL.Path == "/movies/12345/" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body><h1>庆余年</h1><ul class="seeds"><li><a href="magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567" title="庆余年 4K 中字">庆余年 4K 中字</a><span class="size">12.5 GB</span></li></ul></body></html>`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer siteSrv.Close()

	solverSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		solverCalls.Add(1)
		var req struct {
			Cmd string `json:"cmd"`
			URL string `json:"url"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		respHTML := `<html><body><a href="/movies/12345/" title="庆余年">庆余年</a></body></html>`
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"message": "Challenge solved!",
			"solution": map[string]any{
				"url":       req.URL,
				"status":    200,
				"response":  respHTML,
				"userAgent": "Mozilla/5.0 CamoufoxTest",
				"cookies": []map[string]any{
					{"name": "cf_clearance", "value": "ok_tok_1"},
					{"name": "session", "value": "s_99"},
				},
			},
		})
	}))
	defer solverSrv.Close()

	db := openTestSubDB(t)
	_ = db.SavePlugin("ext_src_seedhub", true, map[string]any{
		"baseUrl":     siteSrv.URL,
		"cfSolverUrl": solverSrv.URL,
		"autoSolveCf": true,
		"useProxy":    false,
		"maxResults":  "4",
	})

	sp := NewSeedHubProvider(db)
	// First search hits CF -> calls solver once -> persists cf_clearance + UA -> fetches detail using cookie!
	cands, err := sp.Search(context.Background(), SearchQuery{Keyword: "庆余年", DirectTest: true})
	if err != nil {
		t.Fatalf("first SeedHub Search failed: %v", err)
	}
	if len(cands) != 1 || cands[0].Kind != "magnet" {
		t.Fatalf("expected 1 magnet candidate, got %+v", cands)
	}
	if solverCalls.Load() != 1 {
		t.Fatalf("expected 1 solver call on first search, got %d", solverCalls.Load())
	}

	// Second search (even DirectTest skipping cache) must reuse persisted Cookie/UA with 0 extra solver calls!
	cands2, err := sp.Search(context.Background(), SearchQuery{Keyword: "庆余年", DirectTest: true})
	if err != nil {
		t.Fatalf("second SeedHub Search failed: %v", err)
	}
	if len(cands2) != 1 {
		t.Fatalf("expected 1 candidate on reused cookie search, got %d", len(cands2))
	}
	if solverCalls.Load() != 1 {
		t.Fatalf("expected cookie reuse without calling solver again, got solverCalls=%d", solverCalls.Load())
	}

	// Verify persisted to SQLite plugin config.
	plugs, _ := db.ListPlugins()
	var savedCk, savedUA string
	for _, pl := range plugs {
		if pl.ID == "ext_src_seedhub" {
			savedCk = cfgString(pl.Config["cookie"])
			savedUA = cfgString(pl.Config["userAgent"])
		}
	}
	if !strings.Contains(savedCk, "cf_clearance=ok_tok_1") || !strings.Contains(savedUA, "CamoufoxTest") {
		t.Fatalf("expected cookie & UA persisted, got ck=%q ua=%q", savedCk, savedUA)
	}
}
