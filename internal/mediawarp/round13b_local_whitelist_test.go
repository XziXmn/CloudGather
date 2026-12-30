package mediawarp

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRound13BLocalPlayStrictWhitelist(t *testing.T) {
	dir := t.TempDir()
	for _, fn := range []string{"movie.mp4", "sub.srt", "poster.jpg", "secret.txt", "cirro.db", "cfg.json"} {
		if err := os.WriteFile(filepath.Join(dir, fn), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "r13b_mw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, err := db.SaveStorage(store.Storage{
		Name: "L", DriverType: "local", Config: store.StorageConfig{RootPath: dir}, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	mwCfg := store.DefaultMediaWarpSettings()
	mwCfg.Enabled = true
	mwCfg.SignEnabled = true
	mwCfg.SignSecret = "test-secret-r13b"
	mwCfg.LanBypass = true
	if err := db.SaveMediaWarpSettings(mwCfg); err != nil {
		t.Fatal(err)
	}
	svc := NewService(db)
	exp := time.Now().Add(time.Hour).Unix()

	makeReq := func(name string) *http.Request {
		p := "/play/path/" + st.ID + "/" + name
		sig := SignPlayPath(mwCfg.SignSecret, p, exp)
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8086"+p+"?exp="+strconv.FormatInt(exp, 10)+"&sig="+sig, nil)
		req.RemoteAddr = "127.0.0.1:12345"
		return req
	}

	for _, okName := range []string{"movie.mp4", "sub.srt", "poster.jpg"} {
		rec := httptest.NewRecorder()
		svc.HandlePlay(rec, makeReq(okName))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for allowed local file %s, got %d body=%s", okName, rec.Code, rec.Body.String())
		}
	}
	for _, denyName := range []string{"secret.txt", "cirro.db", "cfg.json"} {
		rec := httptest.NewRecorder()
		svc.HandlePlay(rec, makeReq(denyName))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for disallowed local file %s, got %d body=%s", denyName, rec.Code, rec.Body.String())
		}
	}
}
