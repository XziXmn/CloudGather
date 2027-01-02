//go:build !no_pan123

package pan123

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestT15Pan123StatRootPropagatesResolveError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "pan123",
		Host:       srv.URL,
		RootPath:   "/missing",
		Extra: map[string]any{
			"web_api_base":   srv.URL,
			"web_auth_token": "tok_demo",
		},
	})
	if _, err := d.Stat(context.Background(), "/"); err == nil {
		t.Fatalf("expected pan123 Stat('/') on non-empty root to propagate resolveDirID error")
	}
}
