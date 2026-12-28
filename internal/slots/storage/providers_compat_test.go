//go:build !no_guangya && !no_pan123

package storage_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	_ "github.com/XziXmn/CloudGather/v2/internal/slots/storage/providers/all"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRegisteredCloudProvidersCompatibility(t *testing.T) {
	drivers := storage.ListDrivers()
	if len(drivers) != 5 {
		t.Fatalf("expected 5 drivers with all providers enabled (local/openlist/webdav/pan123/guangya), got %d", len(drivers))
	}
	for _, d := range drivers {
		if d.ID == "pan123_oauth" {
			t.Fatalf("hidden alias pan123_oauth must not appear in ListDrivers()")
		}
	}
	if !storage.HasDriver("pan123_oauth") {
		t.Fatalf("expected pan123_oauth compatibility alias to remain resolvable via HasDriver")
	}
	// 1. Pan123 recursive list + token exchange via registry
	p123Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/access_token" {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"accessToken": "p123_tok"}})
			return
		}
		pid := r.URL.Query().Get("parentFileId")
		switch pid {
		case "0":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"lastFileId": -1, "fileList": []map[string]any{{"fileId": 11, "filename": "Movies", "type": 1}}}})
		case "11":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"lastFileId": -1, "fileList": []map[string]any{{"fileId": 22, "filename": "2026", "type": 1}}}})
		case "22":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"lastFileId": -1, "fileList": []map[string]any{{"fileId": 33, "filename": "Dune.mkv", "type": 0, "size": 2048}}}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer p123Srv.Close()

	p123St := store.Storage{
		DriverType: "pan123",
		Config:     store.StorageConfig{Host: p123Srv.URL, RootPath: "/", Extra: map[string]any{"client_id": "cid", "client_secret": "csec"}},
	}
	p123, err := storage.OpenDriver(p123St)
	if err != nil {
		t.Fatal(err)
	}
	items, err := p123.List(context.Background(), "/Movies/2026")
	if err != nil || len(items) != 1 || items[0].Name != "Dune.mkv" || items[0].FileID != "33" {
		t.Fatalf("pan123 recursive list failed: %+v err=%v", items, err)
	}

	// 2. Pan123 trashed filtering & pagination
	p123Page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/file/list" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("lastFileId") == "" {
			_, _ = w.Write([]byte(`{"code":0,"data":{"lastFileId":101,"fileList":[{"fileId":100,"filename":"keep1.mkv","type":0,"trashed":0,"size":10},{"fileId":101,"filename":"deleted.mkv","type":0,"trashed":1,"size":10}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"lastFileId":-1,"fileList":[{"fileId":102,"filename":"keep2.mkv","type":0,"trashed":0,"size":20}]}}`))
	}))
	defer p123Page.Close()
	d2, err := storage.OpenDriver(store.Storage{DriverType: "pan123", Config: store.StorageConfig{Host: p123Page.URL, Token: "tok", RootPath: "/"}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := d2.List(context.Background(), "/")
	if err != nil || len(got) != 2 || got[0].Name != "keep1.mkv" || got[1].Name != "keep2.mkv" {
		t.Fatalf("unexpected Pan123 list result: %+v err=%v", got, err)
	}

	// 3. Guangya openapi_readonly traceparent + vod fallback + dynamic capability matrix
	var sawTrace string
	gySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawTrace = r.Header.Get("traceparent")
		if r.URL.Path == "/openapi/v1/file/get_res_download_url" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"download_url": ""}})
			return
		}
		if r.URL.Path == "/openapi/v1/file/get_vod_download_url" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"download_url": "https://vod.guangya.example/play.m3u8"}})
			return
		}
		w.WriteHeader(404)
	}))
	defer gySrv.Close()
	gyRO := store.Storage{DriverType: "guangya", Config: store.StorageConfig{Host: gySrv.URL, Token: "gy_tok"}}
	if storage.DriverCapabilities(gyRO).CanWrite {
		t.Fatalf("guangya openapi_readonly must report CanWrite=false")
	}
	gy, err := storage.OpenDriver(gyRO)
	if err != nil {
		t.Fatal(err)
	}
	vodURL, _, err := gy.ResolveDirectURL(context.Background(), "/a.mkv", "fid_99")
	if err != nil || vodURL != "https://vod.guangya.example/play.m3u8" || !strings.HasPrefix(sawTrace, "00-") {
		t.Fatalf("guangya traceparent/vod failed: url=%s trace=%q err=%v", vodURL, sawTrace, err)
	}
	gyFull := store.Storage{DriverType: "guangya", Config: store.StorageConfig{Host: gySrv.URL, Token: "gy_tok", Extra: map[string]any{"auth_mode": "api_full"}}}
	caps := storage.DriverCapabilities(gyFull)
	if !caps.CanWrite || !caps.CanShare || !caps.CanOffline || !caps.CanQuota || !caps.CanRapidUpload {
		t.Fatalf("guangya api_full should report full capabilities, got %+v", caps)
	}
}
