//go:build !no_guangya

package guangya

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestT15GuangyaPaginationAndStatRootError(t *testing.T) {
	t.Run("openapiPurePage150Items", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p := calls.Add(1)
			var items []map[string]any
			if p == 1 {
				for i := 0; i < 100; i++ {
					items = append(items, map[string]any{"file_id": fmt.Sprintf("f%d", i), "name": fmt.Sprintf("v%d.mkv", i), "size": 10})
				}
			} else if p == 2 {
				for i := 100; i < 150; i++ {
					items = append(items, map[string]any{"file_id": fmt.Sprintf("f%d", i), "name": fmt.Sprintf("v%d.mkv", i), "size": 10})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"items": items, "has_more": false, "total": 0},
			})
		}))
		defer srv.Close()

		d := New(storage.DriverConfig{Host: srv.URL, Token: "t"})
		rows, err := d.List(context.Background(), "/")
		if err != nil {
			t.Fatalf("unexpected error listing 150 items: %v", err)
		}
		if len(rows) != 150 {
			t.Fatalf("expected 150 items across 2 pages, got %d (calls=%d)", len(rows), calls.Load())
		}
	})

	t.Run("openapiEarlyEmptyWithTotalMustError", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"items": []any{}, "total": 5},
			})
		}))
		defer srv.Close()
		d := New(storage.DriverConfig{Host: srv.URL, Token: "t"})
		if _, err := d.List(context.Background(), "/"); err == nil {
			t.Fatalf("expected error on early empty OpenAPI page with total=5")
		}
	})

	t.Run("fullapiEarlyEmptyWithTotalMustError", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "success",
				"data": map[string]any{"list": []any{}, "total": 5},
			})
		}))
		defer srv.Close()
		d := New(storage.DriverConfig{DriverType: "guangya", Host: srv.URL, Token: "t", Extra: map[string]any{"auth_mode": "api_full", "api_base": srv.URL}})
		if _, err := d.List(context.Background(), "/"); err == nil {
			t.Fatalf("expected error on early empty FullAPI page with total=5")
		}
	})

	t.Run("statRootPropagatesResolveError", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		d := New(storage.DriverConfig{DriverType: "guangya", Host: srv.URL, Token: "t", RootPath: "/nonexistent", Extra: map[string]any{"auth_mode": "api_full", "api_base": srv.URL}})
		if _, err := d.Stat(context.Background(), "/"); err == nil {
			t.Fatalf("expected Stat('/') on non-empty root to propagate resolveDirID error")
		}
	})
}
