package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWebhookEcosystemAndUserscript(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	_, _ = db.SavePipeline(store.Pipeline{
		Name:       "movie_task",
		Enabled:    true,
		SrcStorage: "local-default",
		SrcPath:    "/movie",
		DstStorage: "local-default",
		DstPath:    "/strm/movie",
	})
	sys, _ := db.GetSystemSettings()
	sys.MpMappings = []store.PathMapping{{ServerPrefix: "/media/movie", StoragePrefix: "/movie"}}
	sys.Cd2Mappings = []store.PathMapping{{ServerPrefix: "/115open/movie", StoragePrefix: "/movie"}}
	sys.EmbyDeleteSync = true
	sys.EmbyStrmPrefix = "/strm"
	_ = db.SaveSystemSettings(sys)

	// 1. Test endpoint (dry-run): a_task
	body := `{"event":"a_task","task":{"name":"movie_task","storage_path":"/movie/Dune (2024)"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v2/webhook/test", strings.NewReader(body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"accepted":true`) || !strings.Contains(w.Body.String(), `"Dune (2024)"`) {
		t.Fatalf("a_task test failed: code=%d body=%s", w.Code, w.Body.String())
	}

	// 2. Test QAS webhook with xlist_path_fix
	qas := `{"event":"qas_strm","strmtask":"movie_task","savepath":"/quark/movie/Avatar","xlist_path_fix":"/quark:/"}`
	req = httptest.NewRequest(http.MethodPost, "/api/v2/webhook/test", strings.NewReader(qas))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"/movie/Avatar"`) {
		t.Fatalf("qas test failed: code=%d body=%s", w.Code, w.Body.String())
	}

	// 3. Test MoviePilot transfer complete payload (defaults to 2s debounce)
	mp := map[string]any{"data": map[string]any{"transferinfo": map[string]any{"target_path": "/media/movie/Oppenheimer"}}}
	rawMP, _ := json.Marshal(mp)
	req = httptest.NewRequest(http.MethodPost, "/api/v2/webhook/test", bytes.NewReader(rawMP))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"adapter":"moviepilot"`) || !strings.Contains(w.Body.String(), `"debounce":2`) {
		t.Fatalf("moviepilot test failed: code=%d body=%s", w.Code, w.Body.String())
	}

	// 4. Userscript download includes real webhook URL
	req = httptest.NewRequest(http.MethodGet, "/api/v2/webhook/userscript.user.js", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), sys.WebhookToken) || !strings.Contains(w.Body.String(), "==UserScript==") {
		t.Fatalf("userscript download failed: code=%d", w.Code)
	}

	// 5. Module catalog endpoint exposes all 8 extensible modules
	req = httptest.NewRequest(http.MethodGet, "/api/v2/modules", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"strm_gen"`) || !strings.Contains(w.Body.String(), `"source_cleanup"`) {
		t.Fatalf("modules catalog failed: code=%d body=%s", w.Code, w.Body.String())
	}
}
