package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveP1SecurityAndAPIGuards(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wave_p1_api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, _ = db.SaveStorage(store.Storage{ID: "st_loc", Name: "本地", DriverType: "local", RootPath: dir, Enabled: true})
	_, _ = db.SaveStorage(store.Storage{ID: "st_pan123", Name: "123云盘", DriverType: "pan123", Enabled: true})
	_, _ = db.SaveStorage(store.Storage{ID: "st_dav", Name: "DAV", DriverType: "webdav", Enabled: true, Config: store.StorageConfig{Host: "https://dav.example.com", PublicURL: "https://pub.example.com"}})
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	aiAll := bus.Principal{ID: "ai1", Name: "AI", Kind: "ai", Perms: []string{bus.PermRead, bus.PermRun, bus.PermConfig, bus.PermClean}}
	humanAll := bus.Principal{ID: "h1", Name: "我", Kind: "human", Perms: []string{bus.PermRead, bus.PermRun, bus.PermConfig, bus.PermClean}}

	// 1. pipeline.rewrite_strm blocks AI.
	if _, err := srv.Bus.Call(context.Background(), aiAll, "pipeline.rewrite_strm", json.RawMessage(`{"id":"p1","find":"a","replace":"b"}`)); err == nil {
		t.Fatal("expected pipeline.rewrite_strm to block AI principal")
	}

	// 2. plugins.update blocks non-string protected keys & aiModel overwrite.
	sys, _ := db.GetSystemSettings()
	sys.ProxyURL = "http://proxy.example.com:7890"
	sys.MetaAIBaseURL = "https://ai.example.com/v1"
	sys.MetaAIModel = "gpt-4o"
	_ = db.SaveSystemSettings(sys)
	for _, raw := range []string{
		`{"id":"ext_scrape","enabled":true,"config":{"proxyUrl":[]}}`,
		`{"id":"ext_scrape","enabled":true,"config":{"proxyUrl":{}}}`,
		`{"id":"ext_zh","enabled":true,"config":{"aiBaseUrl":{}}}`,
		`{"id":"ext_zh","enabled":true,"config":{"aiModel":"evil-model"}}`,
	} {
		if _, err := srv.Bus.Call(context.Background(), aiAll, "plugins.update", json.RawMessage(raw)); err == nil {
			t.Fatalf("expected AI plugins.update blocked for %s", raw)
		}
	}

	// 3. AI storage.save blocks emptying host/public_url.
	if _, err := srv.Bus.Call(context.Background(), aiAll, "storage.save", json.RawMessage(`{"id":"st_dav","type":"webdav","config":{"host":"","public_url":"https://pub.example.com"}}`)); err == nil {
		t.Fatal("expected AI storage.save clearing host rejected")
	}
	if _, err := srv.Bus.Call(context.Background(), aiAll, "storage.save", json.RawMessage(`{"id":"st_dav","type":"webdav","config":{"host":"https://dav.example.com","public_url":""}}`)); err == nil {
		t.Fatal("expected AI storage.save clearing public_url rejected")
	}

	// 4. sub.create blocks AI overwrite and strips runtime fields on create.
	resSub, err := srv.Bus.Call(context.Background(), humanAll, "sub.create", json.RawMessage(`{"id":"sub_p1","title":"测试剧","primaryStorageId":"st_pan123","primaryDstPath":"/tv","status":"completed","windowState":"COMPLETED","lackEpisode":99,"currentPriority":888}`))
	if err != nil {
		t.Fatalf("human sub.create failed: %v", err)
	}
	subObj := resSub.(map[string]any)["subscription"].(store.Subscription)
	if subObj.WindowState == "COMPLETED" || subObj.LackEpisode == 99 || subObj.CurrentPriority == 888 {
		t.Fatalf("expected runtime fields stripped on create, got %+v", subObj)
	}
	if _, err := srv.Bus.Call(context.Background(), aiAll, "sub.create", json.RawMessage(`{"id":"sub_p1","title":"覆写","primaryStorageId":"st_pan123","primaryDstPath":"/tv"}`)); err == nil {
		t.Fatal("expected AI sub.create overwrite rejected")
	}

	// 5. Auth re-login rejects wrong driver / missing storageId before contacting upstream.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/storages/auth/pan123/password", bytes.NewBufferString(`{"storageId":"st_dav","username":"u","password":"p"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on pan123 reauth targeting webdav, got %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/storages/auth/guangya/sms/verify", bytes.NewBufferString(`{"storageId":"missing_st","phone":"13800000000","code":"1234"}`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on guangya reauth targeting missing storage, got %d %s", rec.Code, rec.Body.String())
	}

	// 6. maxRetries bounds 0..20 via Bus and HTTP.
	for _, bad := range []string{`{"maxRetries":-1}`, `{"maxRetries":21}`} {
		if _, err := srv.Bus.Call(context.Background(), aiAll, "settings.update", json.RawMessage(bad)); err == nil {
			t.Fatalf("expected settings.update to reject %s", bad)
		}
		r := httptest.NewRecorder()
		h.ServeHTTP(r, httptest.NewRequest(http.MethodPut, "/api/v2/settings", bytes.NewBufferString(bad)))
		if r.Code != http.StatusBadRequest {
			t.Fatalf("expected HTTP 400 for %s, got %d", bad, r.Code)
		}
	}

	// 7. tg.channels.upsert & HTTP preserve enabled on update and default true on create.
	r := httptest.NewRecorder()
	h.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/api/v2/tg/channels", bytes.NewBufferString(`{"chatRef":"@p1_chan","title":"初始"}`)))
	if r.Code != http.StatusOK {
		t.Fatalf("tg channel create failed: %d %s", r.Code, r.Body.String())
	}
	r = httptest.NewRecorder()
	h.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/api/v2/tg/channels", bytes.NewBufferString(`{"chatRef":"@p1_chan","title":"更新名称"}`)))
	if r.Code != http.StatusOK {
		t.Fatalf("tg channel update failed: %d %s", r.Code, r.Body.String())
	}
	chs, _ := db.ListTGSourceChannels(false)
	if len(chs) != 1 || !chs[0].Enabled || chs[0].Title != "更新名称" {
		t.Fatalf("expected tg channel enabled preserved=true, got %+v", chs)
	}

	// 8. Reserved subscription MP prefixes return 405 on wrong method.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v2/subscriptions/batch"},
		{http.MethodPost, "/api/v2/subscriptions/providers"},
		{http.MethodPost, "/api/v2/subscriptions/history"},
	} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(tc.method, tc.path, nil))
		if rr.Code != http.StatusMethodNotAllowed {
			t.Fatalf("expected 405 for %s %s, got %d", tc.method, tc.path, rr.Code)
		}
	}

	// 9. Corrupt JSON to readJSONOptional endpoint returns 400.
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/search", bytes.NewBufferString(`{bad json`)))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for corrupt JSON, got %d", rr.Code)
	}

	// 10. Batch > 500 guard on fs.remove & share_save.
	paths501 := make([]string, 501)
	for i := range paths501 {
		paths501[i] = "/f" + string(rune('a'+(i%26))) + "/" + strings.Repeat("x", 1) + string(rune('0'+(i%10))) + "/" + jsonInt(i)
	}
	rawRm, _ := json.Marshal(map[string]any{"storageId": "st_loc", "paths": paths501})
	if _, err := srv.Bus.Call(context.Background(), humanAll, "fs.remove", rawRm); err == nil {
		t.Fatal("expected fs.remove > 500 paths rejected")
	}
	if _, err := srv.execStorageShareSave(context.Background(), shareSaveReq{StorageID: "st_loc", URL: "https://example.com/s/1", FileIDs: paths501}); err == nil {
		t.Fatal("expected share_save > 500 fileIds rejected")
	}

	// 11. readSafeFirstLineLimited allows double dots inside filename (Mr..Nobody.strm) and blocks traversal.
	doubleDotFile := filepath.Join(dir, "Mr..Nobody.strm")
	_ = os.WriteFile(doubleDotFile, []byte("http://127.0.0.1:8086/play/s/999/sig/id/st_loc/fid123/Movie.iso\n"), 0o644)
	ln, ok := readSafeFirstLineLimited(doubleDotFile, 64<<10)
	if !ok {
		t.Fatal("expected readSafeFirstLineLimited to allow Mr..Nobody.strm")
	}
	norm := stripSignedPlayPrefix(ln)
	parts := strings.SplitN(norm[strings.Index(norm, "/play/id/")+len("/play/id/"):], "/", 2)
	fid := strings.Split(strings.Split(parts[1], "?")[0], "/")[0]
	if fid != "fid123" {
		t.Fatalf("expected truncated ISO fid=fid123, got %q", fid)
	}
	if _, ok := readSafeFirstLineLimited(filepath.Join(dir, "..", "escape.strm"), 64<<10); ok {
		t.Fatal("expected readSafeFirstLineLimited to block traversal segment")
	}

	// 12. DELETE /api/v2/mcp/clients/ returns 400; missing ID returns 404.
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodDelete, "/api/v2/mcp/clients/", nil))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty mcp client id, got %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodDelete, "/api/v2/mcp/clients/mc_nonexistent", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing mcp client id, got %d", rr.Code)
	}

	// 13. Backup verify persists verified=true.
	snap, err := engine.CreateBackup(db, filepath.Join(dir, "backups"), AppVersion, "p1")
	if err != nil {
		t.Fatal(err)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v2/backups/verify?id="+snap.ID, nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("backup verify failed: %d %s", rr.Code, rr.Body.String())
	}
	bk, err := db.GetBackupByID(snap.ID)
	if err != nil || !bk.Verified {
		t.Fatalf("expected backup verified persisted=true, got %+v err=%v", bk, err)
	}
}

func jsonInt(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
