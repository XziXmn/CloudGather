package sub

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAipanProviderDirectPruningAndMagnets(t *testing.T) {
	var quarkDetailHits, gyDetailHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/movies/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"movies": []map[string]any{
					{"id": "ap_q1", "title": "仅夸克有磁力", "year": 2024, "panKinds": []string{"quark"}, "magnetCount": 1},
					{"id": "ap_gy2", "title": "含光鸭剧集", "year": 2025, "panKinds": []string{"quark", "guangya"}, "magnetCount": 0},
				},
				"total": 2,
			})
		case r.URL.Path == "/api/movies/ap_q1/magnet-links":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"url":       "magnet:?xt=urn:btih:38a17c400328ed84e090f5448e4c26d81fb4a33f",
						"name":      "庆余年 第一季 2160p",
						"sizeLabel": "43.61GB",
						"kind":      "magnet",
					},
				},
			})
		case r.URL.Path == "/movie/ap_q1":
			quarkDetailHits.Add(1)
			_, _ = w.Write([]byte(`<a href="https://pan.quark.cn/s/skipme">quark</a>`))
		case r.URL.Path == "/movie/ap_gy2":
			gyDetailHits.Add(1)
			_, _ = w.Write([]byte(`<html><body><a href="https://www.guangyapan.com/s/gy9988?code=ab12">光鸭分享</a></body></html>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	db := openTestSubDB(t)
	_ = db.SavePlugin("ext_src_aipan", true, map[string]any{"baseUrl": srv.URL, "useProxy": false})

	prov := NewAipanProvider(db)
	got, err := prov.Search(context.Background(), SearchQuery{Keyword: "庆余年"})
	if err != nil {
		t.Fatalf("aipan direct search failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 candidates (1 magnet + 1 guangya), got %d: %+v", len(got), got)
	}
	if quarkDetailHits.Load() != 0 {
		t.Fatalf("expected quark-only movie detail skipped, got %d hits", quarkDetailHits.Load())
	}
	if gyDetailHits.Load() != 1 {
		t.Fatalf("expected guangya movie detail fetched once, got %d hits", gyDetailHits.Load())
	}
	var hasMag, hasGY bool
	for _, c := range got {
		if c.Kind == "magnet" && c.SizeBytes > 40*1024*1024*1024 {
			hasMag = true
		}
		if c.Kind == "share_guangya" && c.PassCode == "ab12" {
			hasGY = true
		}
	}
	if !hasMag || !hasGY {
		t.Fatalf("unexpected candidates: mag=%v gy=%v got=%+v", hasMag, hasGY, got)
	}
}

func TestAipanProviderCFSolverPreJSONAndPersist(t *testing.T) {
	allowLoopbackCFTargetForTest.Store(true)
	t.Cleanup(func() { allowLoopbackCFTargetForTest.Store(false) })
	searchJSON := `{"movies":[{"id":"ap_cf1","title":"沙丘2","year":2024,"panKinds":["quark"],"magnetCount":1}],"total":1}`
	magJSON := `{"items":[{"url":"magnet:?xt=urn:btih:1e4bc96c0f586bd445f2eba2604ab20d557de79c","name":"Dune 2 2160p","sizeLabel":"28.5GB","kind":"magnet"}]}`

	var solverCalls atomic.Int32
	solver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		solverCalls.Add(1)
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		target, _ := req["url"].(string)
		body := `<html><body><pre>` + html.EscapeString(searchJSON) + `</pre></body></html>`
		if strings.Contains(target, "/magnet-links") {
			body = `<html><body><pre>` + html.EscapeString(magJSON) + `</pre></body></html>`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "ok",
			"solution": map[string]any{
				"url":       target,
				"status":    200,
				"response":  body,
				"userAgent": "ByparrTestUA/1.0",
				"cookies": []map[string]any{
					{"name": "cf_clearance", "value": "aipan_tok_123"},
				},
			},
		})
	}))
	defer solver.Close()

	cfSite := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`<html><head><title>Just a moment...</title></head><body><script src="/cdn-cgi/challenge-platform/h/b/orchestrate"></script></body></html>`))
	}))
	defer cfSite.Close()

	db := openTestSubDB(t)
	_ = db.SavePlugin("ext_src_aipan", true, map[string]any{
		"baseUrl":     cfSite.URL,
		"cfSolverUrl": solver.URL,
		"autoSolveCf": true,
		"useProxy":    false,
	})

	prov := NewAipanProvider(db)
	got, err := prov.Search(context.Background(), SearchQuery{Keyword: "沙丘2", DirectTest: true})
	if err != nil {
		t.Fatalf("aipan CF search failed: %v", err)
	}
	if len(got) != 1 || got[0].Kind != "magnet" || got[0].SizeBytes < 25*1024*1024*1024 {
		t.Fatalf("unexpected CF candidates: %+v", got)
	}
	if solverCalls.Load() < 2 {
		t.Fatalf("expected solver called for search & magnet-links, got %d", solverCalls.Load())
	}

	cnt, hasClr, err := prov.SolveCF(context.Background())
	if err != nil || cnt != 1 || !hasClr {
		t.Fatalf("SolveCF failed: cnt=%d hasClr=%v err=%v", cnt, hasClr, err)
	}
	plugs, _ := db.ListPlugins()
	var savedCk, savedUA string
	for _, pl := range plugs {
		if pl.ID == "ext_src_aipan" {
			savedCk = cfgString(pl.Config["cookie"])
			savedUA = cfgString(pl.Config["userAgent"])
		}
	}
	if !strings.Contains(savedCk, "cf_clearance=aipan_tok_123") || savedUA != "ByparrTestUA/1.0" {
		t.Fatalf("expected cookie & UA persisted, got ck=%q ua=%q", savedCk, savedUA)
	}

	// Disabled plugin returns empty & disabled health.
	_ = db.SavePlugin("ext_src_aipan", false, map[string]any{"baseUrl": cfSite.URL, "useProxy": false})
	if res, err := prov.Search(context.Background(), SearchQuery{Keyword: "沙丘2"}); err != nil || len(res) != 0 {
		t.Fatalf("disabled aipan must return empty, got %+v err=%v", res, err)
	}
	if h := prov.Health(context.Background()); h.Healthy || !strings.Contains(h.Detail, "停用") {
		t.Fatalf("disabled aipan health mismatch: %+v", h)
	}
}
