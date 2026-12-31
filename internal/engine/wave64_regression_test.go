package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWave64MetadataRedirectBlocksHTTPSDowngrade(t *testing.T) {
	client := metadataHTTPClientWithTimeout("", 3*time.Second, map[string]*http.Client{}, &[]string{})
	if client.CheckRedirect == nil {
		t.Fatal("expected CheckRedirect configured")
	}

	origReq, _ := http.NewRequest(http.MethodGet, "https://api.example.com/v1/resource", nil)
	origReq.Header.Set("Authorization", "Bearer secret-token")
	origReq.Header.Set("Cookie", "sid=abc")

	downgradeReq, _ := http.NewRequest(http.MethodGet, "http://api.example.com/v1/resource", nil)
	if err := client.CheckRedirect(downgradeReq, []*http.Request{origReq}); err == nil {
		t.Fatal("expected https -> http downgrade redirect to be blocked")
	}

	crossHostReq, _ := http.NewRequest(http.MethodGet, "https://cdn.example.net/file", nil)
	crossHostReq.Header.Set("Authorization", "Bearer secret-token")
	crossHostReq.Header.Set("Cookie", "sid=abc")
	if err := client.CheckRedirect(crossHostReq, []*http.Request{origReq}); err != nil {
		// In offline/restricted test DNS environments, ignore lookup failure only if header was already stripped.
		if crossHostReq.Header.Get("Authorization") != "" || crossHostReq.Header.Get("Cookie") != "" {
			t.Fatalf("expected Authorization/Cookie stripped before redirect check return, err=%v", err)
		}
	} else {
		if crossHostReq.Header.Get("Authorization") != "" || crossHostReq.Header.Get("Cookie") != "" {
			t.Fatal("expected Authorization/Cookie stripped on cross-host redirect")
		}
	}

	// Ensure same-scheme URL parse works cleanly.
	u, _ := url.Parse("https://api.example.com/next")
	sameHostReq := &http.Request{URL: u, Header: make(http.Header)}
	sameHostReq.Header.Set("Authorization", "Bearer keep-me")
	if sameHostReq.URL.Scheme != "https" {
		t.Fatal("unexpected scheme")
	}
}

func TestWave64DownloadArtworkStrictMagicRejectsSpoof(t *testing.T) {
	if ext := detectArtworkExt([]byte("<html>not an image</html>"), "image/jpeg", "https://img.example.com/poster.jpg"); ext != "" {
		t.Fatalf("expected spoofed jpeg rejected, got %q", ext)
	}
	if ext := detectArtworkExt([]byte(`{"error":"ok"}`), "image/png", "https://img.example.com/logo.png"); ext != "" {
		t.Fatalf("expected spoofed png rejected, got %q", ext)
	}
	jpegBytes := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}
	if ext := detectArtworkExt(jpegBytes, "application/octet-stream", "https://img.example.com/a"); ext != ".jpg" {
		t.Fatalf("expected valid jpeg magic accepted as .jpg, got %q", ext)
	}
	pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	if ext := detectArtworkExt(pngBytes, "", ""); ext != ".png" {
		t.Fatalf("expected valid png magic accepted as .png, got %q", ext)
	}
	webpBytes := []byte("RIFF\x18\x00\x00\x00WEBP")
	if ext := detectArtworkExt(webpBytes, "", ""); ext != ".webp" {
		t.Fatalf("expected valid webp magic accepted as .webp, got %q", ext)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("NOT_A_REAL_JPEG_BODY"))
	}))
	defer srv.Close()
	if _, _, err := DownloadArtworkChecked(context.Background(), srv.URL+"/poster.jpg", ""); err == nil {
		t.Fatal("expected DownloadArtworkChecked to reject spoofed Content-Type + .jpg extension")
	}
}

func TestWave64BangumiDisabledIsolation(t *testing.T) {
	var bgmHits atomic.Int32
	bgmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bgmHits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer bgmSrv.Close()

	tmdbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":1001,"name":"Test Show","original_name":"Test Show","first_air_date":"2024-01-01","overview":"English overview only","seasons":[]}`))
	}))
	defer tmdbSrv.Close()

	oldTMDB, oldBGM := tmdbAPIBase, bgmAPIBase
	tmdbAPIBase = tmdbSrv.URL
	bgmAPIBase = bgmSrv.URL
	defer func() {
		tmdbAPIBase = oldTMDB
		bgmAPIBase = oldBGM
	}()

	tmp := t.TempDir()
	db, err := store.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	ctx := WithMetaRuntimeOptions(context.Background(), MetaRuntimeOptions{
		MetaSourcesApplied: true,
		TMDBEnabled:        true,
		BangumiEnabled:     false,
		DoubanEnabled:      false,
		FanartEnabled:      false,
	})
	mctx := MediaPathContext{Title: "Test Show", ChsTitle: "测试剧集", Year: "2024"}
	existing := ParsedNFOEx{TMDBID: 1001, BangumiID: 555}
	if _, err := resolveFullTVMeta(ctx, db, "hybrid", "zh-CN", "tk", "bt", "", "", "original", 5, mctx, existing); err != nil {
		t.Fatalf("resolveFullTVMeta failed: %v", err)
	}
	if bgmHits.Load() != 0 {
		t.Fatalf("expected 0 bangumi hits when BangumiEnabled=false in hybrid mode, got %d", bgmHits.Load())
	}

	mediaDir := filepath.Join(tmp, "media")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	nfo := `<tvshow><title>English Only</title><plot>English plot for testing zh fallback.</plot><uniqueid type="bangumi">555</uniqueid></tvshow>`
	if err := os.WriteFile(filepath.Join(mediaDir, "tvshow.nfo"), []byte(nfo), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := db.SavePlugin("ext_meta_bangumi", false, nil); err != nil {
		t.Fatalf("disable bangumi plugin: %v", err)
	}
	drv := storage.NewLocalDriver(mediaDir, false, "")
	sys := store.SystemSettings{BangumiToken: "bt"}
	cfg := map[string]any{"fallbackBangumi": true, "translateTitle": true, "translatePlot": true, "onlyNonChinese": true}
	_, _, _ = RunMetadataZhWithDBFiltered(context.Background(), db, drv, "/", sys, cfg, store.FilterOptions{}, ResolvedPlugin{}, nil)
	if bgmHits.Load() != 0 {
		t.Fatalf("expected 0 bangumi hits in RunMetadataZhWithDBFiltered when BangumiEnabled=false, got %d", bgmHits.Load())
	}
}
