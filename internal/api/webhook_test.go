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

	// 2. Test QAS webhook with xlist_path_fix (SmartStrm: openlistPrefix:cloudNativePrefix)
	qas := `{"event":"qas_strm","strmtask":"movie_task","savepath":"/Avatar","xlist_path_fix":"/movie:/"}`
	req = httptest.NewRequest(http.MethodPost, "/api/v2/webhook/test", strings.NewReader(qas))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"/movie/Avatar"`) {
		t.Fatalf("qas test failed: code=%d body=%s", w.Code, w.Body.String())
	}

	// 2b. Test official CloudSaver 189 xlist_path_fix: /alist_189:/全部文件
	if got := applyXListFix("/全部文件/电影/Dune", "/alist_189:/全部文件"); got != "/alist_189/电影/Dune" {
		t.Fatalf("expected /alist_189/电影/Dune, got %s", got)
	}

	// 3. Enable MoviePilot & test transfer complete payload (defaults to 2s debounce)
	sys.MpEnabled = true
	_ = db.SaveSystemSettings(sys)
	mp := map[string]any{"data": map[string]any{"transferinfo": map[string]any{"target_path": "/media/movie/Oppenheimer"}}}
	rawMP, _ := json.Marshal(mp)
	req = httptest.NewRequest(http.MethodPost, "/api/v2/webhook/test", bytes.NewReader(rawMP))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"adapter":"moviepilot"`) || !strings.Contains(w.Body.String(), `"debounce":2`) {
		t.Fatalf("moviepilot test failed: code=%d body=%s", w.Code, w.Body.String())
	}

	// 3b. When MpEnabled is false, MoviePilot must be rejected
	sys.MpEnabled = false
	_ = db.SaveSystemSettings(sys)
	req = httptest.NewRequest(http.MethodPost, "/api/v2/webhook/test", bytes.NewReader(rawMP))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"accepted":false`) {
		t.Fatalf("disabled moviepilot should be rejected, got: %s", w.Body.String())
	}

	// 3c. Emby delete rejects non-.strm path and prefix bypass (/strm_backup)
	embyBad := `{"event":"library.deleted","Item":{"Path":"/strm_backup/movie/Dune.mkv","Type":"Movie"}}`
	req = httptest.NewRequest(http.MethodPost, "/api/v2/webhook/test", strings.NewReader(embyBad))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"accepted":false`) {
		t.Fatalf("emby prefix bypass should be rejected, got: %s", w.Body.String())
	}

	// 3d. Auth middleware blocks unauthenticated access when authEnabled=true
	sys.AuthEnabled = true
	sys.AdminPassword = store.HashPassword("s3cr3t!")
	_ = db.SaveSystemSettings(sys)
	req = httptest.NewRequest(http.MethodGet, "/api/v2/pipelines", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when authEnabled=true, got %d", w.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", strings.NewReader(`{"password":"s3cr3t!"}`))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("expected login 200, got %d body=%s", w.Code, w.Body.String())
	}
	cookies := w.Result().Cookies()
	req = httptest.NewRequest(http.MethodGet, "/api/v2/pipelines", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("expected authenticated 200, got %d", w.Code)
	}
	// Restore auth off for remaining assertions
	sys.AuthEnabled = false
	_ = db.SaveSystemSettings(sys)

	// 3e. CORS must reject spoofed prefix origin localhost.evil.com
	req = httptest.NewRequest(http.MethodGet, "/api/v2/health", nil)
	req.Header.Set("Origin", "http://localhost.evil.com")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("CORS must reject localhost.evil.com")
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

	// 6. Round 7 regressions: mapWithMappings root "/" & miss behavior, Emby /.strm traversal, dryRun doesn't pollute logs
	if _, got, ok := mapWithMappings("/movies/a.mkv", []store.PathMapping{{ServerPrefix: "/", StoragePrefix: "/cloud"}}); !ok || got != "/cloud/movies/a.mkv" {
		t.Fatalf("root mapping failed: ok=%v got=%s", ok, got)
	}
	if _, _, ok := mapWithMappings("/other/a.mkv", []store.PathMapping{{ServerPrefix: "/media", StoragePrefix: "/cloud"}}); ok {
		t.Fatalf("unmatched non-empty mappings must return ok=false")
	}
	logsBefore, _ := db.ListLogs(50)
	embyRoot := `{"event":"library.deleted","Item":{"Path":"/strm/movie/.strm","Type":"Movie"}}`
	req = httptest.NewRequest(http.MethodPost, "/api/v2/webhook/test", strings.NewReader(embyRoot))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if !strings.Contains(w.Body.String(), `"accepted":false`) {
		t.Fatalf("emby /.strm must not resolve to SrcPath: %s", w.Body.String())
	}
	logsAfter, _ := db.ListLogs(50)
	if len(logsAfter) != len(logsBefore) {
		t.Fatalf("dryRun webhook test must not append formal logs: before=%d after=%d", len(logsBefore), len(logsAfter))
	}
}
