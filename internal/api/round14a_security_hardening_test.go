package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRound14AAIGuardsAndMediaServerNormAndLimits(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "r14a_api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, t.TempDir(), nil)
	aiCfg := bus.Principal{ID: "ai_1", Name: "AI", Kind: "ai", Perms: []string{bus.PermConfig, bus.PermClean, bus.PermRun}}

	// 1. AI cannot create ANY new storage (local or remote).
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "storage.save", json.RawMessage(`{"type":"webdav","name":"New","config":{"host":"https://example.com"}}`)); err == nil {
		t.Fatal("expected AI creating new remote storage rejected")
	}

	// 2. AI cannot modify existing remote storage root_path, token, or extra.allow_upload/refresh_token.
	st, err := db.SaveStorage(store.Storage{
		Name: "P123", DriverType: "pan123", Enabled: true, MountGuard: false,
		Config: store.StorageConfig{Host: "https://www.123pan.com", RootPath: "/media", Token: "secret-tok", Extra: map[string]any{"allow_upload": false}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"id":"` + st.ID + `","type":"pan123","name":"P123","config":{"host":"https://www.123pan.com","root_path":"/"}}`,
		`{"id":"` + st.ID + `","type":"pan123","name":"P123","config":{"host":"https://www.123pan.com","root_path":"/media","token":"evil-tok"}}`,
		`{"id":"` + st.ID + `","type":"pan123","name":"P123","config":{"host":"https://www.123pan.com","root_path":"/media","extra":{"allow_upload":true}}}`,
		`{"id":"` + st.ID + `","type":"pan123","name":"P123","config":{"host":"https://www.123pan.com","root_path":"/media","extra":{"refresh_token":"evil"}}}`,
	} {
		if _, err := srv.Bus.Call(context.Background(), aiCfg, "storage.save", json.RawMessage(body)); err == nil {
			t.Fatalf("expected AI storage.save rejected for payload %s", body)
		}
	}

	// 3. AI cannot pass clearCookie:true in plugins.update.
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "plugins.update", json.RawMessage(`{"id":"ext_src_gying","enabled":true,"config":{"clearCookie":true}}`)); err == nil {
		t.Fatal("expected AI plugins.update clearCookie:true rejected")
	}

	// 4. SaveMediaServers normalizes default ports :80 / :443 without wiping APIKey.
	if err := db.SaveMediaServers([]store.MediaServer{{ID: "ms1", Name: "Emby", Type: "emby", Host: "http://emby.lan:80", APIKey: "KEY_80"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveMediaServers([]store.MediaServer{{ID: "ms1", Name: "Emby", Type: "emby", Host: "http://emby.lan", APIKey: ""}}); err != nil {
		t.Fatal(err)
	}
	servers, _ := db.ListMediaServers()
	if len(servers) != 1 || servers[0].APIKey != "KEY_80" {
		t.Fatalf("expected KEY_80 preserved across :80 normalization, got %+v", servers)
	}
	if err := db.SaveMediaServers([]store.MediaServer{{ID: "ms2", Name: "JF", Type: "jellyfin", Host: "https://jf.lan:443", APIKey: "KEY_443"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveMediaServers([]store.MediaServer{{ID: "ms2", Name: "JF", Type: "jellyfin", Host: "https://jf.lan", APIKey: ""}}); err != nil {
		t.Fatal(err)
	}
	servers, _ = db.ListMediaServers()
	if len(servers) != 1 || servers[0].APIKey != "KEY_443" {
		t.Fatalf("expected KEY_443 preserved across :443 normalization, got %+v", servers)
	}

	// 5. Offline resolve rejects bad URL schemes.
	if _, err := srv.execStorageOfflineResolve(context.Background(), st.ID, "file:///etc/passwd"); err == nil {
		t.Fatal("expected illegal offline scheme rejected")
	}

	// 6. applyBatchRename rejects >500 items & cleanup.execute rejects >200 IDs.
	bigFiles := make([]struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Path string `json:"path"`
	}, 501)
	if _, err := srv.applyBatchRename(context.Background(), "me", "human", engine.RenameRequest{StorageID: st.ID, DirPath: "/", Files: bigFiles}); err == nil {
		t.Fatal("expected applyBatchRename >500 rejected")
	}
	ids := make([]int64, 201)
	rawIDs, _ := json.Marshal(map[string]any{"ids": ids})
	if _, err := srv.Bus.Call(context.Background(), aiCfg, "cleanup.execute", rawIDs); err == nil {
		t.Fatal("expected cleanup.execute >200 rejected")
	}

	// 7. mapWithMappings rejects .. traversal.
	if _, _, ok := mapWithMappings("/media/../etc/passwd", []store.PathMapping{{ServerPrefix: "/media", StoragePrefix: "/s"}}); ok {
		t.Fatal("expected mapWithMappings to reject ..")
	}

	// 8. handleSSE re-checks auth after registering and exits immediately for unauthenticated request.
	sys, _ := db.GetSystemSettings()
	sys.AuthEnabled = true
	sys.AdminPassword = store.HashPassword("Strong!Pass123")
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v2/events", nil)
	srv.handleSSE(rec, req)
	if strings.Contains(rec.Body.String(), "event: ready") {
		t.Fatalf("expected unauthenticated handleSSE to exit before sending ready frame, got %q", rec.Body.String())
	}
}
