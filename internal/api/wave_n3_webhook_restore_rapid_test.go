package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestEmbyDeleteIgnoresNonStrmBackupAndFailsClosedWithoutFileState(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "emby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	localRoot := filepath.Join(dir, "strm")
	_ = os.MkdirAll(localRoot, 0o755)
	stLocal, _ := db.SaveStorage(store.Storage{Name: "Local", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: localRoot}})
	stCloud, _ := db.SaveStorage(store.Storage{Name: "Cloud", DriverType: "webdav", Enabled: true, Config: store.StorageConfig{Host: "https://dav.example", RootPath: "/"}})

	sys, _ := db.GetSystemSettings()
	sys.EmbyDeleteSync = true
	sys.EmbyStrmPrefix = "/emby-strm"
	sys.StrmRootDir = localRoot
	_ = db.SaveSystemSettings(sys)

	// Longer DstPath NON-STRM backup pipeline must NOT hijack emby_delete.
	_, _ = db.SavePipeline(store.Pipeline{
		ID: "pl_backup_only", Name: "BackupOnly", Enabled: true,
		SrcStorage: stCloud.ID, SrcPath: "/Movies", DstStorage: stCloud.ID, DstPath: "/Movies",
		Modules: []store.TaskModule{{ID: "fs1", Type: "file_sync", Enabled: true}},
	})
	// Shorter DstPath local STRM pipeline with NO file_states record for DeletedMovie.strm.
	_, _ = db.SavePipeline(store.Pipeline{
		ID: "pl_strm_local", Name: "LocalStrm", Enabled: true,
		SrcStorage: stCloud.ID, SrcPath: "/Movies", DstStorage: stLocal.ID, DstPath: "/",
		Modules: []store.TaskModule{{ID: "sg1", Type: "strm_gen", Enabled: true}},
	})

	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()
	body := `{"Event":"library.deleted","Item":{"Path":"/emby-strm/Movies/DeletedMovie.strm","Type":"Movie"}}`
	req := httptest.NewRequest(http.MethodPost, "/webhook/"+sys.WebhookToken+"/emby?dry_run=1", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	srv.handleWebhook(rec, req)
	if strings.Contains(rec.Body.String(), `"accepted":true`) {
		t.Fatalf("expected fail-closed rejection without local .strm or file_states, got: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "归属记录") {
		t.Fatalf("expected missing ownership reason (not BackupOnly hijack), got: %s", rec.Body.String())
	}
}

func TestWebSaveUserscriptDriveTypesAndCD2NumericIsDir(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "wh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	stOL, _ := db.SaveStorage(store.Storage{Name: "OL", DriverType: "openlist", Enabled: true, Config: store.StorageConfig{Host: "https://ol.example", RootPath: "/"}})
	_, _ = db.SavePipeline(store.Pipeline{
		ID: "pl_ol", Name: "OLTask", Enabled: true,
		SrcStorage: stOL.ID, SrcPath: "/夸克", DstStorage: stOL.ID, DstPath: "/strm",
		Steps: []string{"strm"},
	})
	sys, _ := db.GetSystemSettings()
	sys.Cd2Enabled = true
	sys.Cd2Mappings = []store.PathMapping{{ServerPrefix: "/cd2", StoragePrefix: "/夸克", StorageID: stOL.ID}}
	_ = db.SaveSystemSettings(sys)

	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()

	// 1. Official userscript sends event="web_save", drive_type="quark" -> maps to openlist pipeline.
	w1 := httptest.NewRecorder()
	srv.handleWebhook(w1, httptest.NewRequest(http.MethodPost, "/webhook/"+sys.WebhookToken+"/web_save", bytes.NewBufferString(`{"event":"web_save","drive_type":"quark","savepath":"/夸克/Movies/A"}`)))
	if !strings.Contains(w1.Body.String(), `"accepted":true`) || !strings.Contains(w1.Body.String(), "OLTask") {
		t.Fatalf("expected quark userscript webhook to match openlist task, got %s", w1.Body.String())
	}

	// 2. Empty savepath rejected.
	w2 := httptest.NewRecorder()
	srv.handleWebhook(w2, httptest.NewRequest(http.MethodPost, "/webhook/"+sys.WebhookToken+"/web_save", bytes.NewBufferString(`{"event":"web_save","drive_type":"quark","savepath":""}`)))
	if strings.Contains(w2.Body.String(), `"accepted":true`) {
		t.Fatalf("expected empty savepath rejected, got %s", w2.Body.String())
	}

	// 3. CD2 numeric is_dir: 0 strips filename to parent directory.
	w3 := httptest.NewRecorder()
	srv.handleWebhook(w3, httptest.NewRequest(http.MethodPost, "/webhook/"+sys.WebhookToken+"/file_notify", bytes.NewBufferString(`{"event_category":"file_notify","data":[{"action":"create","is_dir":0,"destination_file":"/cd2/Movies/Dune.mkv"}]}`)))
	if !strings.Contains(w3.Body.String(), `"accepted":true`) {
		t.Fatalf("expected CD2 numeric is_dir=0 accepted, got %s", w3.Body.String())
	}
}

func TestRapidUploadLocalBackslashPath(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "rap.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mediaDir := filepath.Join(dir, "media")
	_ = os.MkdirAll(filepath.Join(mediaDir, "Movies"), 0o755)
	_ = os.WriteFile(filepath.Join(mediaDir, "Movies", "Dune.mkv"), []byte("movie-data"), 0o644)
	st, _ := db.SaveStorage(store.Storage{Name: "L", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: mediaDir}})
	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()

	res, err := srv.execStorageRapidUploadLocal(context.Background(), rapidUploadLocalReq{
		StorageID:       st.ID,
		SrcStorageID:    st.ID,
		SrcPath:         `Movies\Dune.mkv`,
		DstDirRel:       "/",
		AllowRealUpload: false,
	})
	if err != nil {
		t.Fatalf("expected backslash path normalized cleanly, got err=%v", err)
	}
	if rapidHit, _ := res["rapidHit"].(bool); rapidHit {
		t.Fatalf("unexpected rapidHit on local storage")
	}
}

func TestRestoreBackupSafelyHandlesNilMediaWarpAndDrainsPending(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "rest.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dir, nil)
	defer srv.SubEngine.Stop()
	srv.MediaWarp = nil

	var fired atomic.Bool
	srv.WebhookDisp.Schedule("p1", "test", "", 60, 0, nil)
	srv.WebhookDisp.SubmitRefresh(func(ctx context.Context) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
			fired.Store(true)
		}
	})
	srv.WebhookDisp.ResetPending()
	if fired.Load() {
		t.Fatal("expected pending webhook refresh cancelled by ResetPending")
	}
	// Must not panic when MediaWarp is nil.
	srv.rebuildRuntimeAfterRestore()
}
