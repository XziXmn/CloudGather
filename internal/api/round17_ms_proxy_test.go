package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestMediaServerAtomicUpsertDeleteAndProxyPersistence(t *testing.T) {
	srv, _ := newBaseURLTestServer(t)
	h := srv.Handler()

	// 1. Atomic upsert 2 media servers
	req1 := httptest.NewRequest(http.MethodPost, "http://192.168.31.160:3603/api/v2/media-servers/upsert", strings.NewReader(`{"id":"ms_a","name":"EmbyA","type":"emby","host":"http://192.168.31.160:8096","apiKey":"secretA","autoRefresh":true}`))
	req1.Host = "192.168.31.160:3603"
	req1.Header.Set("Origin", "http://192.168.31.160:3603")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("upsert ms_a failed: %d %s", rec1.Code, rec1.Body.String())
	}

	req2 := httptest.NewRequest(http.MethodPost, "http://192.168.31.160:3603/api/v2/media-servers/upsert", strings.NewReader(`{"id":"ms_b","name":"FnTV","type":"fnos","host":"http://192.168.31.160:8005","autoRefresh":false}`))
	req2.Host = "192.168.31.160:3603"
	req2.Header.Set("Origin", "http://192.168.31.160:3603")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("upsert ms_b failed: %d %s", rec2.Code, rec2.Body.String())
	}

	// Verify both exist in bootstrap
	bootReq := httptest.NewRequest(http.MethodGet, "http://192.168.31.160:3603/api/v2/bootstrap", nil)
	bootReq.Host = "192.168.31.160:3603"
	bootRec := httptest.NewRecorder()
	h.ServeHTTP(bootRec, bootReq)
	var boot struct {
		MediaServers []store.MediaServer     `json:"mediaServers"`
		MediaWarp    store.MediaWarpSettings `json:"mediawarp"`
	}
	if err := json.Unmarshal(bootRec.Body.Bytes(), &boot); err != nil {
		t.Fatalf("decode bootstrap: %v", err)
	}
	if len(boot.MediaServers) != 2 {
		t.Fatalf("expected 2 media servers, got %d", len(boot.MediaServers))
	}

	// 2. Save proxyInstances bound to ms_a and verify persistence
	putMW := httptest.NewRequest(http.MethodPut, "http://192.168.31.160:3603/api/v2/mediawarp", strings.NewReader(`{
		"proxyEnabled": true,
		"proxyBind": "0.0.0.0",
		"proxyPort": 18097,
		"proxyUpstream": "http://192.168.31.160:8096",
		"proxyInstances": [
			{"id":"pi_1","name":"Emby反代","enabled":true,"bind":"0.0.0.0","port":18097,"mediaServerId":"ms_a","upstream":"http://192.168.31.160:8096","serverType":"emby"}
		]
	}`))
	putMW.Host = "192.168.31.160:3603"
	putMW.Header.Set("Origin", "http://192.168.31.160:3603")
	recMW := httptest.NewRecorder()
	h.ServeHTTP(recMW, putMW)
	if recMW.Code != http.StatusOK {
		t.Fatalf("put mediawarp failed: %d %s", recMW.Code, recMW.Body.String())
	}

	// 3. Updating ms_a host syncs bound proxyInstance upstream
	updA := httptest.NewRequest(http.MethodPost, "http://192.168.31.160:3603/api/v2/media-servers/upsert", strings.NewReader(`{"id":"ms_a","name":"EmbyA","type":"emby","host":"http://192.168.31.160:8086","autoRefresh":true}`))
	updA.Host = "192.168.31.160:3603"
	updA.Header.Set("Origin", "http://192.168.31.160:3603")
	recUpd := httptest.NewRecorder()
	h.ServeHTTP(recUpd, updA)
	if recUpd.Code != http.StatusOK {
		t.Fatalf("update ms_a failed: %d %s", recUpd.Code, recUpd.Body.String())
	}

	bootRec2 := httptest.NewRecorder()
	h.ServeHTTP(bootRec2, httptest.NewRequest(http.MethodGet, "http://192.168.31.160:3603/api/v2/bootstrap", nil))
	if err := json.Unmarshal(bootRec2.Body.Bytes(), &boot); err != nil {
		t.Fatalf("decode bootstrap 2: %v", err)
	}
	if len(boot.MediaWarp.ProxyInstances) != 1 || boot.MediaWarp.ProxyInstances[0].Upstream != "http://192.168.31.160:8086" {
		t.Fatalf("expected synced proxyInstance upstream, got %+v", boot.MediaWarp.ProxyInstances)
	}

	// 4. Atomic delete ms_b leaves ms_a intact
	delReq := httptest.NewRequest(http.MethodDelete, "http://192.168.31.160:3603/api/v2/media-servers/ms_b", nil)
	delReq.Host = "192.168.31.160:3603"
	delReq.Header.Set("Origin", "http://192.168.31.160:3603")
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete ms_b failed: %d %s", delRec.Code, delRec.Body.String())
	}
	var after []store.MediaServer
	if err := json.Unmarshal(delRec.Body.Bytes(), &after); err != nil {
		t.Fatalf("decode after delete: %v", err)
	}
	if len(after) != 1 || after[0].ID != "ms_a" {
		t.Fatalf("expected only ms_a left, got %+v", after)
	}
}
