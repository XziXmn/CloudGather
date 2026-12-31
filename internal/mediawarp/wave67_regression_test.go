package mediawarp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWave67SubtitleEmbeddedBOMAndShutdownAndStripTargetPath(t *testing.T) {
	// 1. UTF-16LE subtitle containing literal 0xEF 0xBB 0xBF sequence inside payload must stay intact.
	// Encode UTF-16LE BOM + 'A' (0x41 0x00) + raw bytes 0xEF 0xBB 0xBF 0x00.
	raw := []byte{0xFF, 0xFE, 'A', 0x00, 0xEF, 0xBB, 0xBF, 0x00}
	out := DecodeSubtitleUTF8(raw)
	if len(out) == 0 || out[0] != 'A' {
		t.Fatalf("unexpected decoded UTF-16LE output: %q (%x)", string(out), out)
	}
	// If embedded 0xEF 0xBB 0xBF were stripped before UTF-16LE decoding, byte alignment would break
	// and U+BBEF / U+00BF runes would vanish.
	if string(out) != "A\uBBEF\u00BF" {
		t.Fatalf("expected intact UTF-16LE codepoints after embedded UTF-8 BOM sequence, got %q (%x)", string(out), out)
	}

	// 2. Proxy handler with subpath target (/emby) must NOT duplicate /emby/emby/...
	var seenPath string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	defer up.Close()
	target, err := url.Parse(up.URL + "/emby")
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(nil)
	h := svc.NewProxyHandler(target, store.MediaWarpSettings{})
	req := httptest.NewRequest(http.MethodGet, "http://proxy.local/emby/System/Info", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if seenPath != "/emby/System/Info" {
		t.Fatalf("expected upstream path /emby/System/Info, got %q", seenPath)
	}

	// 3. StopProxy must NOT cancel baseCtx (hot reload safe); Shutdown must cancel baseCtx.
	svc.StopProxy()
	if svc.baseCtx.Err() != nil {
		t.Fatalf("StopProxy must not cancel baseCtx, got %v", svc.baseCtx.Err())
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	svc.Shutdown(ctx)
	if svc.baseCtx.Err() == nil {
		t.Fatal("Shutdown must cancel baseCtx")
	}
}
