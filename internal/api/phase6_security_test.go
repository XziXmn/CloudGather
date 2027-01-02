package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/engine"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestHandleSettings_CorruptExtZhStillClearsSessionsAndSetsCookie(t *testing.T) {
	srv, db, _ := newP5TestServer(t)
	h := srv.Handler()
	oldSid := srv.createSession()
	_ = db.SavePlugin("ext_zh", true, map[string]any{"x": 1})
	_, _ = db.SQL().Exec(`UPDATE plugins SET config_json='{corrupt' WHERE id='ext_zh'`)

	body, _ := json.Marshal(map[string]any{
		"authEnabled":            true,
		"adminPassword":          "new-secure-password",
		"metaAiTranslateEnabled": true,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v2/settings", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: oldSid})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 when SyncExtZhAIFallback hits corrupt ext_zh JSON, got %d body=%s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("corrupt ext_zh must NOT skip issuing new session cookie on auth enable (code=%d body=%s)", rec.Code, rec.Body.String())
	}
	var newCookie *http.Cookie
	for _, c := range cookies {
		if c.Name == sessionCookieName {
			newCookie = c
			break
		}
	}
	if newCookie == nil || newCookie.Value == "" || newCookie.Value == oldSid {
		t.Fatalf("expected distinct new %s cookie, got %+v", sessionCookieName, cookies)
	}

	// Old session MUST be invalidated (401).
	oldReq := httptest.NewRequest(http.MethodGet, "/api/v2/settings", nil)
	oldReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: oldSid})
	oldRec := httptest.NewRecorder()
	h.ServeHTTP(oldRec, oldReq)
	if oldRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected old session revoked (401), got %d %s", oldRec.Code, oldRec.Body.String())
	}

	// New session issued alongside the 500 MUST grant access (200).
	newReq := httptest.NewRequest(http.MethodGet, "/api/v2/settings", nil)
	newReq.AddCookie(newCookie)
	newRec := httptest.NewRecorder()
	h.ServeHTTP(newRec, newReq)
	if newRec.Code != http.StatusOK {
		t.Fatalf("expected new session cookie to succeed (200), got %d %s", newRec.Code, newRec.Body.String())
	}
}

func TestLibraryAssets_SQLFilterAndLinuxColonPath(t *testing.T) {
	srv, db, _ := newP5TestServer(t)
	h := srv.Handler()
	assets := make([]store.MediaAsset, 0, 210)
	for i := 0; i < 205; i++ {
		assets = append(assets, store.MediaAsset{
			MediaType: "tv", Title: fmt.Sprintf("Show%03d", i), LocalPath: fmt.Sprintf("/media/Show%03d/S01E01.mkv", i), State: "OK",
		})
	}
	assets = append(assets, store.MediaAsset{
		MediaType: "tv", Title: "ReZero", LocalPath: "/media/Re:Zero/S01E01.mkv", State: "OK",
	})
	if err := db.ReplaceMediaAssets(assets); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v2/library/assets?storageId=local-default", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("expected 200, got %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Stats     map[string]int `json:"stats"`
		Truncated bool           `json:"truncated"`
		Assets    []store.MediaAsset
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Truncated || out.Stats["total"] != 206 || len(out.Assets) != 200 {
		t.Fatalf("expected SQL total=206 truncated=true returned=200, got stats=%v trunc=%v len=%d", out.Stats, out.Truncated, len(out.Assets))
	}
	qReq := httptest.NewRequest(http.MethodGet, "/api/v2/library/assets?storageId=local-default&q=Re:Zero", nil)
	qRec := httptest.NewRecorder()
	h.ServeHTTP(qRec, qReq)
	if !strings.Contains(qRec.Body.String(), "Re:Zero") {
		t.Fatalf("local path containing colon (Re:Zero) must not be dropped: %s", qRec.Body.String())
	}
}

func TestBackupCreate_AIQuotaPrunedImmediately(t *testing.T) {
	_, db, dir := newP5TestServer(t)
	bkDir := filepath.Join(dir, "backups")
	for i := 0; i < 5; i++ {
		if _, err := engine.CreateBackupWithPrefix(db, bkDir, "v0.1.0", "ai", "ai-"); err != nil {
			t.Fatal(err)
		}
		db.PruneAIBackups()
	}
	list, err := db.ListBackups()
	if err != nil {
		t.Fatal(err)
	}
	aiCnt := 0
	for _, b := range list {
		if strings.HasPrefix(b.ID, "ai-") {
			aiCnt++
		}
	}
	if aiCnt != 3 {
		t.Fatalf("expected immediate AI backup quota cap of 3, got %d", aiCnt)
	}
}
