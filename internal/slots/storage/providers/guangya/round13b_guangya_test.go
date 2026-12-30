//go:build !no_guangya

package guangya

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestRound13BResolveResNonIdempotentAndCache(t *testing.T) {
	if isIdempotentGuangyaEndpoint("/cloudcollection/v1/resolve_res") {
		t.Fatal("/resolve_res must NOT be treated as idempotent")
	}

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cloudcollection/v1/resolve_res" {
			hits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "success",
				"data": map[string]any{
					"resType": 1, "url": "magnet:?xt=urn:btih:2222222222222222222222222222222222222222",
					"btResInfo": map[string]any{"fileName": "Demo", "subfiles": []map[string]any{{"fileName": "a.mkv", "fileIndex": 0, "fileSize": 100}}},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	d := New(storage.DriverConfig{
		DriverType: "guangya", Token: "tok",
		Extra: map[string]any{"auth_mode": "api_full", "api_base": srv.URL},
	})
	u := "magnet:?xt=urn:btih:2222222222222222222222222222222222222222"
	if _, err := d.ResolveOffline(context.Background(), u); err != nil {
		t.Fatalf("first ResolveOffline failed: %v", err)
	}
	if _, err := d.ResolveOffline(context.Background(), u); err != nil {
		t.Fatalf("second ResolveOffline failed: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected resolve_res cached once, hits=%d", hits.Load())
	}
}
