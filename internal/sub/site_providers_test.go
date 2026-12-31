package sub

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestActiveSiteProvidersOffline(t *testing.T) {
	// 1. btbtlb
	btSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/search/"):
			_, _ = w.Write([]byte(`<a href="/detail/1" title="测试片">测试片</a>`))
		case r.URL.Path == "/detail/1":
			_, _ = w.Write([]byte(`<a href="/pdown/11" title="测试片 123">123</a><a href="/tdown/12" title="测试片 磁力">BT</a>`))
		case r.URL.Path == "/pdown/11":
			_, _ = w.Write([]byte(`<a href="https://www.123pan.com/s/bt11">123分享</a> 提取码: 7788`))
		case r.URL.Path == "/tdown/12":
			_, _ = w.Write([]byte(`<a href="magnet:?xt=urn:btih:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb">磁力</a>`))
		}
	}))
	defer btSrv.Close()

	// 2. nyaa
	nyaaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<table class="torrent-list"><tbody><tr>
			<td class="text-center"><a href="/?c=1_2">Anime</a></td>
			<td colspan="2"><a href="/view/12345" title="Frieren S01E05 1080p">Frieren S01E05 1080p</a></td>
			<td class="text-center"><a href="magnet:?xt=urn:btih:cccccccccccccccccccccccccccccccccccccccc">M</a></td>
			<td class="text-center">1.5 GiB</td>
			<td class="text-center" data-timestamp="1700000000">2024-01-01</td>
			<td class="text-center">128</td>
			<td class="text-center">12</td>
			<td class="text-center">900</td>
		</tr></tbody></table>`))
	}))
	defer nyaaSrv.Close()

	db := openTestSubDB(t)
	_ = db.SavePlugin("ext_src_btbtlb", true, map[string]any{"baseUrl": btSrv.URL, "useProxy": false})
	_ = db.SavePlugin("ext_src_nyaa", true, map[string]any{"baseUrl": nyaaSrv.URL, "useProxy": false})

	ctx := context.Background()
	if got, err := NewBtbtlbProvider(db).Search(ctx, SearchQuery{Keyword: "测试"}); err != nil || len(got) != 2 {
		t.Fatalf("btbtlb expected 2 candidates, got %d err=%v", len(got), err)
	}
	if got, err := NewNyaaProvider(db).Search(ctx, SearchQuery{Keyword: "Frieren"}); err != nil || len(got) != 1 || got[0].Seeds != 128 || got[0].SizeBytes <= 0 {
		t.Fatalf("nyaa expected 1 magnet with seeds=128 and size>0, got %+v err=%v", got, err)
	}

	// Disabled plugin must skip search and report disabled health.
	_ = db.SavePlugin("ext_src_nyaa", false, map[string]any{"baseUrl": nyaaSrv.URL, "useProxy": false})
	np := NewNyaaProvider(db)
	if got, err := np.Search(ctx, SearchQuery{Keyword: "Frieren"}); err != nil || len(got) != 0 {
		t.Fatalf("disabled nyaa must return empty, got %+v err=%v", got, err)
	}
	if h := np.Health(ctx); h.Healthy || !strings.Contains(h.Detail, "停用") {
		t.Fatalf("disabled nyaa health mismatch: %+v", h)
	}
}

func TestSeedHubProviderOffline(t *testing.T) {
	var extCookie atomic.Value
	extCookie.Store("")
	extSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		extCookie.Store(r.Header.Get("Cookie"))
		_, _ = w.Write([]byte(`<a href="https://www.123pan.com/s/sh123">123分享</a> 提取码: 8899`))
	}))
	defer extSrv.Close()

	var quarkHits atomic.Int32
	var seenMainCookie atomic.Value
	var seenMainUA atomic.Value
	seenMainCookie.Store("")
	seenMainUA.Store("")

	encodedSeedMag := base64.StdEncoding.EncodeToString([]byte("magnet:?xt=urn:btih:b880d130bea1c9c59f77b2554bec569f45a7745b"))
	shSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenMainCookie.Store(r.Header.Get("Cookie"))
		seenMainUA.Store(r.Header.Get("User-Agent"))
		switch {
		case strings.HasPrefix(r.URL.Path, "/s/"):
			_, _ = w.Write([]byte(`<a title="测试片" class="image" href="/movies/1001/">测试片</a>`))
		case r.URL.Path == "/movies/1001/":
			_, _ = w.Write([]byte(`
				<h1><a href="#">#</a> 测试片 (2025)</h1>
				<ul class="seeds">
					<li>
						<a title="测试片 2025 4K" href="magnet:?xt=urn:btih:dddddddddddddddddddddddddddddddddddddddd">测试片 2025 4K</a>
						<span class="size">4.2 GB</span>
					</li>
					<li>
						<a title="测试片 S01 2160p" href="/link_start/?seed_id=395623&movie_title=测试片 第一季的磁力">测试片 S01 2160p</a>
						<code class="size">12.5 GB</code>
					</li>
				</ul>
				<a data-link="quark" title="夸克网盘" href="/link_start/?redirect_to=pan_id_1">夸克</a>
				<a data-link="123pan" title="测试片 123盘" href="/link_start/?redirect_to=pan_id_2">123盘</a>
				<a data-link="guangya" title="测试片 光鸭" href="/link_start/?redirect_to=pan_id_3">光鸭</a>
			`))
		case r.URL.Path == "/link_start/" && r.URL.Query().Get("seed_id") == "395623":
			_, _ = w.Write([]byte(`<html><body><script>const data = "` + encodedSeedMag + `";</script></body></html>`))
		case r.URL.Path == "/link_start/" && r.URL.Query().Get("redirect_to") == "pan_id_1":
			quarkHits.Add(1)
			_, _ = w.Write([]byte(`<a href="https://pan.quark.cn/s/ignore">quark</a>`))
		case r.URL.Path == "/link_start/" && r.URL.Query().Get("redirect_to") == "pan_id_2":
			http.Redirect(w, r, extSrv.URL+"/landing", http.StatusFound)
		case r.URL.Path == "/link_start/" && r.URL.Query().Get("redirect_to") == "pan_id_3":
			_, _ = w.Write([]byte(`<a href="https://www.guangyapan.com/s/shgy1?code=aabb">光鸭链接</a>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer shSrv.Close()

	db := openTestSubDB(t)
	_ = db.SavePlugin("ext_src_seedhub", true, map[string]any{
		"baseUrl":   shSrv.URL,
		"cookie":    "cf_clearance=test_token_123",
		"userAgent": "CustomSeedHubUA/1.0",
		"useProxy":  false,
	})

	ctx := context.Background()
	prov := NewSeedHubProvider(db)
	got, err := prov.Search(ctx, SearchQuery{Keyword: "测试片"})
	if err != nil {
		t.Fatalf("seedhub search failed: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("seedhub expected 4 candidates (2 magnets + 123 + guangya), got %d: %+v", len(got), got)
	}

	var hasMag, hasJSMag, has123, hasGY bool
	for _, c := range got {
		switch c.Kind {
		case "magnet":
			if strings.EqualFold(c.InfoHash, "dddddddddddddddddddddddddddddddddddddddd") {
				hasMag = c.SizeBytes > 4*1024*1024*1024
			}
			if strings.EqualFold(c.InfoHash, "b880d130bea1c9c59f77b2554bec569f45a7745b") {
				hasJSMag = c.SizeBytes > 12*1024*1024*1024
			}
		case "share_123":
			has123 = c.PassCode == "8899"
		case "share_guangya":
			hasGY = c.PassCode == "aabb"
		}
	}
	if !hasMag || !hasJSMag || !has123 || !hasGY {
		t.Fatalf("seedhub candidates mismatch: mag=%v jsMag=%v 123=%v gy=%v got=%+v", hasMag, hasJSMag, has123, hasGY, got)
	}
	if quarkHits.Load() != 0 {
		t.Fatalf("expected quark /link_start/ to be skipped, got %d hits", quarkHits.Load())
	}
	if c := extCookie.Load().(string); c != "" {
		t.Fatalf("expected Cookie stripped on cross-origin redirect, got %q", c)
	}
	if c := seenMainCookie.Load().(string); c != "cf_clearance=test_token_123" {
		t.Fatalf("expected main origin request to carry Cookie, got %q", c)
	}
	if ua := seenMainUA.Load().(string); ua != "CustomSeedHubUA/1.0" {
		t.Fatalf("expected main origin request to carry User-Agent, got %q", ua)
	}

	// Cloudflare challenge page must return actionable error mentioning Cloudflare.
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`<html><head><title>Just a moment...</title></head><body><script src="/cdn-cgi/challenge-platform/h/b/orchestrate"></script></body></html>`))
	}))
	defer cfSrv.Close()
	_ = db.SavePlugin("ext_src_seedhub", true, map[string]any{"baseUrl": cfSrv.URL, "useProxy": false})
	prov.ResetCache()
	if _, err := prov.Search(ctx, SearchQuery{Keyword: "测试片", DirectTest: true}); err == nil || !strings.Contains(err.Error(), "Cloudflare") {
		t.Fatalf("expected Cloudflare challenge error, got %v", err)
	}

	// Disabled state must return empty and report disabled health.
	_ = db.SavePlugin("ext_src_seedhub", false, map[string]any{"baseUrl": shSrv.URL, "useProxy": false})
	if got, err := prov.Search(ctx, SearchQuery{Keyword: "测试片"}); err != nil || len(got) != 0 {
		t.Fatalf("disabled seedhub must return empty, got %+v err=%v", got, err)
	}
	if h := prov.Health(ctx); h.Healthy || !strings.Contains(h.Detail, "停用") {
		t.Fatalf("disabled seedhub health mismatch: %+v", h)
	}
}
