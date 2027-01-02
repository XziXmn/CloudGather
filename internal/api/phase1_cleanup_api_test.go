package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestPhase1CleanupDismissHTTPStatuses(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cl_api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// Missing ID -> 404
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v2/cleanup/dismiss", strings.NewReader(`{"id":99999}`))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing cleanup item, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Ready item -> 200; re-dismiss -> 200 idempotent
	id1, _ := db.EnqueueCleanup(store.CleanupItem{TaskID: "p1", File: filepath.Join(dir, "a.mkv"), TargetRef: "s:/a.mkv", ExpectedSize: 1, Due: time.Now().Format(time.RFC3339)})
	body1 := `{"id":` + strconv.FormatInt(id1, 10) + `}`
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v2/cleanup/dismiss", strings.NewReader(body1))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 dismissing ready item, got %d (%s)", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v2/cleanup/dismiss", strings.NewReader(body1))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 idempotent dismiss, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Deleting / deleted item -> 409 Conflict
	id2, _ := db.EnqueueCleanup(store.CleanupItem{TaskID: "p1", File: filepath.Join(dir, "b.mkv"), TargetRef: "s:/b.mkv", ExpectedSize: 1, Due: time.Now().Format(time.RFC3339)})
	_, _ = db.ClaimCleanupForVerify(id2)
	_, _ = db.CommitCleanupDelete(id2)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v2/cleanup/dismiss", strings.NewReader(`{"id":`+strconv.FormatInt(id2, 10)+`}`))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 dismissing deleting item, got %d (%s)", rec.Code, rec.Body.String())
	}
}
