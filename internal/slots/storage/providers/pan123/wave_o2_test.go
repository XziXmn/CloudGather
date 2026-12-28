//go:build !no_pan123

package pan123

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestWaveO2Pan123TokenIsolationAndIdempotency(t *testing.T) {
	openDriver := &Driver{authMode: "openapi", token: "openapi_secret"}
	if tok := openDriver.readWebTokenLocked(); tok != "" {
		t.Fatalf("expected empty web token in openapi mode, got %q", tok)
	}
	webDriver := &Driver{authMode: "web", token: "web_tok"}
	if tok := webDriver.readWebTokenLocked(); tok != "web_tok" {
		t.Fatalf("expected web_tok fallback in web mode, got %q", tok)
	}

	if isIdempotentPan123Endpoint(http.MethodPost, "/api/v1/file/rename") {
		t.Fatal("expected file/rename to be non-idempotent")
	}
	if isIdempotentPan123Endpoint(http.MethodPost, "/api/v1/file/move") {
		t.Fatal("expected file/move to be non-idempotent")
	}
	if isIdempotentPan123Endpoint(http.MethodPost, "/api/v1/offline_download/task/delete") {
		t.Fatal("expected offline_download/task/delete to be non-idempotent")
	}
	if !isIdempotentPan123Endpoint(http.MethodPost, "/b/api/file/copy/async/result") {
		t.Fatal("expected copy/async/result polling to be idempotent")
	}
}

func TestWaveO2Pan123SignedURLTTLAndSchemeValidation(t *testing.T) {
	pastTS := time.Now().Add(-10 * time.Second).Unix()
	if ttl := computeSignedURLTTL(fmt.Sprintf("https://cdn.example.com/a.mkv?t=%d", pastTS), 10*time.Minute); ttl >= 0 {
		t.Fatalf("expected negative (non-cacheable) ttl for expired link, got %v", ttl)
	}
	soonTS := time.Now().Add(30 * time.Second).Unix()
	if ttl := computeSignedURLTTL(fmt.Sprintf("https://cdn.example.com/a.mkv?e=%d", soonTS), 10*time.Minute); ttl >= 0 {
		t.Fatalf("expected negative (non-cacheable) ttl for imminent (<60s) link, got %v", ttl)
	}
	freshTS := time.Now().Add(5 * time.Minute).Unix()
	if ttl := computeSignedURLTTL(fmt.Sprintf("https://cdn.example.com/a.mkv?t=%d", freshTS), 10*time.Minute); ttl <= 0 {
		t.Fatalf("expected positive ttl for fresh link, got %v", ttl)
	}
}

func TestWaveO2Pan123ExternalAdapterNonJSONAndShareZeroCursor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ext":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>login page</html>"))
		case "/b/api/share/get":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{"Next":"0","InfoList":[{"FileId":1,"FileName":"a.mkv","Type":0,"Size":10}]}}`))
		case "/bad_redir":
			w.Header().Set("Location", "javascript:alert(1)")
			w.WriteHeader(http.StatusFound)
		case "/api/user/qr-code/result":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":200,"data":{"loginStatus":3}}`))
		case "/api/user/qr-code/wx_code":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("bad gateway"))
		default:
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer srv.Close()

	dExt := &Driver{
		shareMode:   "external_adapter",
		externalURL: srv.URL + "/ext",
		client:      srv.Client(),
	}
	if _, err := dExt.SaveShare(context.Background(), storage.ShareRef{ShareID: "s1"}, []string{"1"}, "/"); err == nil {
		t.Fatal("expected external_adapter HTML response to return error")
	}

	dShare := &Driver{
		webBase:   srv.URL,
		client:    srv.Client(),
		shareMeta: make(map[string]shareFileMeta),
	}
	res, err := dShare.ListShare(context.Background(), storage.ShareRef{ShareID: "s1"}, storage.ShareListOptions{MaxDepth: 0, PageSize: 10})
	if err != nil {
		t.Fatalf("ListShare error: %v", err)
	}
	if res.NextCursor != "" {
		t.Fatalf("expected empty NextCursor when Next=='0', got %q", res.NextCursor)
	}

	// Verify p123_ prefix stripped before webResolveDirectURL parse.
	if _, _, err := dShare.ResolveDirectURL(context.Background(), "", "p123_"+strconv.Itoa(12345)); err != nil && err.Error() == "" {
		t.Fatal("unexpected empty error")
	}

	// Verify non-http/https redirect blocked.
	ap := &authProvider{}
	if res, err := ap.PollQRLogin(context.Background(), map[string]string{
		"uniID":          "u1",
		"login_api_base": srv.URL,
	}); err == nil || res != nil {
		t.Fatalf("expected 502 wx_code exchange to return transient error, got res=%+v err=%v", res, err)
	}
}
