//go:build !no_pan123

package pan123

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestWave69Pan123WebPersistDirtyAndExternalAdapterRedirectBlock(t *testing.T) {
	var failPersist atomic.Bool
	failPersist.Store(true)
	var persistCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/api/user/sign_in"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"data": map[string]any{"token": "web_tok_new"},
			})
		case strings.Contains(r.URL.Path, "/redir-to-meta"):
			w.Header().Set("Location", "http://169.254.169.254/latest/meta-data")
			w.WriteHeader(http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// 1. Web mode persistDirty flushes automatically in activeWebToken.
	dWeb := New(storage.DriverConfig{
		DriverType: "pan123",
		Username:   "user@example.com",
		Password:   "pw",
		Extra: map[string]any{
			"auth_mode":      "web",
			"web_api_base":   srv.URL,
			"login_api_base": srv.URL,
		},
		OnTokenPersist: func(accessToken, refreshToken string, extraPatch map[string]any) error {
			persistCalls.Add(1)
			if failPersist.Load() {
				return errors.New("db locked")
			}
			return nil
		},
	})
	tok, err := dWeb.webLoginPassword(context.Background(), "")
	if err != nil || tok != "web_tok_new" {
		t.Fatalf("webLoginPassword failed: tok=%q err=%v", tok, err)
	}
	failPersist.Store(false)
	tok2, err := dWeb.activeWebToken(context.Background())
	if err != nil || tok2 != "web_tok_new" || persistCalls.Load() < 2 {
		t.Fatalf("expected activeWebToken to flush dirty persist, tok=%q calls=%d err=%v", tok2, persistCalls.Load(), err)
	}

	// 2. external_adapter 302 redirect to cloud metadata must be rejected.
	dExt := New(storage.DriverConfig{
		DriverType: "pan123",
		Token:      "tok",
		Extra: map[string]any{
			"share_mode":         "external_adapter",
			"external_share_url": srv.URL + "/redir-to-meta",
		},
	})
	if _, err := dExt.SaveShare(context.Background(), storage.ShareRef{ShareID: "s1"}, []string{"1"}, "/"); err == nil {
		t.Fatal("expected external_adapter redirect to cloud metadata to be rejected")
	}
}
