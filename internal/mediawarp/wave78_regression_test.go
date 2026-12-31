package mediawarp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWave78ResolveOwnPlayURLSubpath(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "mw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	svc := NewService(db)
	defer svc.Shutdown(t.Context())
	mw := store.DefaultMediaWarpSettings()
	mw.Enabled = true
	mw.SignEnabled = true
	mw.SignSecret = "test-secret"
	mw.BaseURL = "https://nas.example.com/cirro"
	exp := time.Now().Add(time.Hour).Unix()
	canonical := "/play/id/pan123/89421740"
	sig := SignPlayPath(mw.SignSecret, canonical, exp)
	raw := "https://nas.example.com/cirro" + canonical + "?exp=" + int64Str(exp) + "&sig=" + sig

	// Prime cache so resolveCachedURL returns immediately without network.
	svc.cacheMu.Lock()
	if svc.cache == nil {
		svc.cache = make(map[string]cacheItem)
	}
	svc.cache[directLinkCacheKey("pan123", "", "89421740")] = cacheItem{
		url:       "https://cdn.example.com/movie.mkv",
		expiresAt: time.Now().Add(time.Hour),
	}
	svc.cacheMu.Unlock()

	got, ok := svc.resolveOwnPlayURL(t.Context(), raw, mw)
	if !ok || got != "https://cdn.example.com/movie.mkv" {
		t.Fatalf("expected subpath BaseURL play link resolved, got ok=%v url=%q", ok, got)
	}
}

func int64Str(v int64) string {
	b := make([]byte, 0, 20)
	if v == 0 {
		return "0"
	}
	for v > 0 {
		b = append(b, byte('0'+v%10))
		v /= 10
	}
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}

func TestWave78ReadSafeStrmFirstLineBOMCommentsAndEllipsis(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "曾经...爱过 (2024).strm")
	content := "\xEF\xBB\xBF#EXTM3U\r\n# comment\r\n\r\nhttps://cdn.example.com/video.mkv\r\n"
	if err := os.WriteFile(fp, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	line, ok := readSafeStrmFirstLine(fp)
	if !ok || !strings.HasPrefix(line, "https://cdn.example.com/video.mkv") {
		t.Fatalf("expected BOM/comment-safe ellipsis .strm parsed, got ok=%v line=%q", ok, line)
	}
}
