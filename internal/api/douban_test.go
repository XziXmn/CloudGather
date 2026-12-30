package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestDoubanPosterProxyAllowlist(t *testing.T) {
	allowed := []string{
		"https://img1.doubanio.com/view/photo/m_ratio_poster/public/p2907968100.jpg",
		"https://img3.doubanio.com/view/photo/m_ratio_poster/public/p2905327559.jpg",
		"https://img9.doubanio.com/view/photo/l_ratio_poster/public/p2687443734.jpg",
		"https://qnmob3.doubanio.com/view/photo/s_ratio_poster/public/p1234567890.jpg",
		"https://qnmob3-sign.doubanio.com/view/photo/s_ratio_poster/public/p1234567890.jpg",
	}
	for _, raw := range allowed {
		u, err := url.Parse(raw)
		if err != nil || !isAllowedPosterURL(u) {
			t.Fatalf("expected douban poster host to be allowed: %s", raw)
		}
	}

	denied := []string{
		"http://img3.doubanio.com/view/photo/m_ratio_poster/public/p2905327559.jpg",
		"https://img3.doubanio.com:8443/view/photo/m_ratio_poster/public/p2905327559.jpg",
		"https://evil.doubanio.com/a.jpg",
		"https://img3.doubanio.com.evil.com/a.jpg",
		"https://user:pass@img3.doubanio.com/a.jpg",
	}
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "poster.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	for _, raw := range denied {
		u, err := url.Parse(raw)
		if err == nil && isAllowedPosterURL(u) {
			t.Fatalf("expected host to be denied: %s", raw)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v2/subscriptions/poster-proxy?url="+url.QueryEscape(raw), nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for denied poster url %s, got %d", raw, rec.Code)
		}
	}
}

func TestSubscriptionDoubanIDPersistence(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "sub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.SaveStorage(store.Storage{
		ID: "st_pan123_test", Name: "测试123云盘", DriverType: "pan123", Enabled: true, Config: store.StorageConfig{},
	}); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// Create subscription with doubanId on cloud storage.
	body := `{
		"title": "沙丘2",
		"mediaType": "movie",
		"year": 2024,
		"doubanId": "35505100",
		"posterUrl": "https://img3.doubanio.com/view/photo/m_ratio_poster/public/p2905327559.jpg",
		"primaryStorageId": "st_pan123_test",
		"primaryDstPath": "/电影/"
	}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions", strings.NewReader(body)))
	if rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
		t.Fatalf("create subscription failed: %d %s", rec.Code, rec.Body.String())
	}
	var createResp struct {
		Subscription store.Subscription `json:"subscription"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createResp); err != nil {
		t.Fatal(err)
	}
	if createResp.Subscription.DoubanID != "35505100" {
		t.Fatalf("expected doubanId 35505100, got %+v", createResp.Subscription)
	}

	// Verify list returns persisted doubanId.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/subscriptions", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list subscriptions failed: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"doubanId":"35505100"`) {
		t.Fatalf("expected doubanId in list response, got %s", rec.Body.String())
	}

	// Update doubanId and verify persistence.
	updBody := `{"title":"沙丘2","doubanId":"35505999","primaryStorageId":"st_pan123_test","primaryDstPath":"/电影/"}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v2/subscriptions/"+createResp.Subscription.ID, strings.NewReader(updBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("update subscription failed: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"doubanId":"35505999"`) {
		t.Fatalf("expected updated doubanId in response, got %s", rec.Body.String())
	}

	// Reject local-default on create, update, and defaults.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions", strings.NewReader(`{"title":"bad","primaryStorageId":"local-default","primaryDstPath":"/电影/"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting local-default on create, got %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v2/subscriptions/"+createResp.Subscription.ID, strings.NewReader(`{"primaryStorageId":"local-default"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting local-default on update, got %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v2/subscriptions/defaults", strings.NewReader(`{"movie":{"primaryStorageId":"local-default","primaryDstPath":"/电影/"}}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting local-default on defaults, got %d %s", rec.Code, rec.Body.String())
	}

	// Archive to history and verify doubanId retained in history.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/"+createResp.Subscription.ID+"/complete", strings.NewReader(`{"archive":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("complete subscription failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/subscriptions/history", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list history failed: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"doubanId":"35505999"`) {
		t.Fatalf("expected doubanId in history response, got %s", rec.Body.String())
	}
	var hist []store.SubscriptionHistory
	if err := json.Unmarshal(rec.Body.Bytes(), &hist); err != nil {
		t.Fatal(err)
	}
	if len(hist) == 0 || hist[0].DoubanID != "35505999" {
		t.Fatalf("expected history entry with doubanId 35505999, got %+v", hist)
	}

	// Resubscribe from history and verify doubanId is preserved.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/history/"+hist[0].ID+"/resubscribe", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("resubscribe from history failed: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"doubanId":"35505999"`) {
		t.Fatalf("expected doubanId preserved after resubscribe, got %s", rec.Body.String())
	}
}

func TestSearchResourcesAndQuickSaveGuards(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "res_search.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// Disable all external providers so offline test completes immediately.
	if pls, err := db.ListPlugins(); err == nil {
		for _, pl := range pls {
			if strings.HasPrefix(pl.ID, "ext_source_") {
				_ = db.SavePlugin(pl.ID, false, pl.Config)
			}
		}
	}

	// Empty keyword -> 400
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/search-resources", strings.NewReader(`{"keyword":"  "}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty keyword, got %d", rec.Code)
	}

	// JSON endpoint
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/search-resources", strings.NewReader(`{"keyword":"沙丘"}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"totalProviders"`) {
		t.Fatalf("unexpected search-resources json response: %d %s", rec.Code, rec.Body.String())
	}

	// SSE stream endpoint emits start and done events.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/search-resources/stream", strings.NewReader(`{"keyword":"沙丘"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for SSE stream, got %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected text/event-stream content type, got %q", rec.Header().Get("Content-Type"))
	}
	sseBody := rec.Body.String()
	if !strings.Contains(sseBody, "event: start") || !strings.Contains(sseBody, "event: done") {
		t.Fatalf("expected start and done SSE events, got %s", sseBody)
	}

	// Quick-save rejects local-default and path traversal.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/storages/local-default/share/quick-save", strings.NewReader(`{"url":"https://www.123pan.cn/s/abc","dstDirRel":"/电影"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting local-default quick-save, got %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/storages/local-default/share/quick-save", strings.NewReader(`{"url":"https://www.123pan.cn/s/abc","dstDirRel":"/../escape"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting path traversal quick-save, got %d %s", rec.Code, rec.Body.String())
	}
}
