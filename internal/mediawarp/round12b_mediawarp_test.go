package mediawarp

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRound12BCachedResponseRangeAndNoCORS(t *testing.T) {
	hdr := make(http.Header)
	hdr.Set("Content-Type", "image/jpeg")
	hdr.Set("Access-Control-Allow-Origin", "https://evil.example")
	hdr.Set("Access-Control-Allow-Credentials", "true")
	cleaned := cloneCleanHeader(hdr)
	if cleaned.Get("Access-Control-Allow-Origin") != "" || cleaned.Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("expected CORS headers stripped in cloneCleanHeader, got %+v", cleaned)
	}

	resp := &CachedResponse{
		StatusCode: http.StatusOK,
		Header:     hdr,
		ETag:       `"mw-test"`,
		Body:       []byte("0123456789abcdef"),
	}
	req := httptest.NewRequest(http.MethodGet, "/Items/1/Images/Primary", nil)
	req.Header.Set("Range", "bytes=0-3")
	rec := httptest.NewRecorder()
	writeCachedHTTPResponse(rec, req, resp, "HIT")
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content for cached Range request, got %d", rec.Code)
	}
	if rec.Body.String() != "0123" {
		t.Fatalf("expected range body '0123', got %q", rec.Body.String())
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("expected CORS header stripped on cached write")
	}
}

func TestRound12BSubtitleBOMAndHTMLTags(t *testing.T) {
	raw := append([]byte("1\n00:00:01,000 --> 00:00:03,000\n"), []byte{0xEF, 0xBB, 0xBF}...)
	raw = append(raw, []byte(`<span class="c"><p>你好</p></span> <i class="italic">世界</i>`)...)
	decoded := DecodeSubtitleUTF8(raw)
	if bytes.Contains(decoded, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("expected mid-stream UTF-8 BOM removed, got %q", string(decoded))
	}
	out := convertSubtitleTextToASS(`<span class="c"><p>你好</p></span> <i class="italic">世界</i>`)
	if strings.Contains(out, "<span") || strings.Contains(out, "<p>") || strings.Contains(out, "<i ") {
		t.Fatalf("expected span/p/attributed i tags stripped or converted, got %q", out)
	}
}
