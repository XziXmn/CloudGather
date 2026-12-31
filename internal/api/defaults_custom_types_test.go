package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestDefaultsExtendedAndCustomMediaTypes(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "defaults_custom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(db, dir, nil)
	h := srv.Handler()

	// 1. Save built-in adult, other, tv and custom_doc.
	body := `{
		"tv": {"primaryDstPath": "/nas/电视剧", "searchIntervalHours": 6},
		"adult": {"primaryDstPath": "/nas/成人影片", "searchIntervalHours": 24, "label": "应被忽略"},
		"other": {"primaryDstPath": "/nas/其他", "searchIntervalHours": 12},
		"custom_doc": {"label": "纪录片", "primaryDstPath": "/nas/纪录片", "searchIntervalHours": 48}
	}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v2/subscriptions/defaults", bytes.NewBufferString(body)))
	if rec.Code != 200 {
		t.Fatalf("PUT defaults failed: %d %s", rec.Code, rec.Body.String())
	}
	var got map[string]store.DefaultSubscribeConfig
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["adult"].PrimaryDstPath != "/nas/成人影片" || got["adult"].Label != "" {
		t.Fatalf("unexpected adult config: %+v", got["adult"])
	}
	if got["other"].PrimaryDstPath != "/nas/其他" {
		t.Fatalf("unexpected other config: %+v", got["other"])
	}
	if got["custom_doc"].Label != "纪录片" || got["custom_doc"].SearchIntervalHours != 48 {
		t.Fatalf("unexpected custom_doc config: %+v", got["custom_doc"])
	}

	// 2. Reject missing label for custom type and invalid keys.
	for _, bad := range []string{
		`{"custom_nolabel": {"primaryDstPath": "/nas/test"}}`,
		`{"bad_key": {"primaryDstPath": "/nas/test"}}`,
		`{"../evil": {"primaryDstPath": "/nas/test"}}`,
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v2/subscriptions/defaults", bytes.NewBufferString(bad)))
		if rec.Code < 400 {
			t.Fatalf("expected 4xx for %s, got %d %s", bad, rec.Code, rec.Body.String())
		}
	}

	// 3. Without replace=1, saving another custom type merges instead of deleting custom_doc.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v2/subscriptions/defaults", bytes.NewBufferString(`{"custom_short": {"label": "短剧", "primaryDstPath": "/nas/短剧"}}`)))
	if rec.Code != 200 {
		t.Fatalf("merge PUT failed: %d %s", rec.Code, rec.Body.String())
	}
	got = map[string]store.DefaultSubscribeConfig{}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if _, ok := got["custom_doc"]; !ok {
		t.Fatalf("expected custom_doc kept without replace=1, got %+v", got)
	}
	if _, ok := got["custom_short"]; !ok {
		t.Fatalf("expected custom_short added, got %+v", got)
	}

	// 4. With replace=1, omitted custom_* keys are removed while omitted built-ins remain.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v2/subscriptions/defaults?replace=1", bytes.NewBufferString(`{"custom_short": {"label": "短剧", "primaryDstPath": "/nas/短剧"}}`)))
	if rec.Code != 200 {
		t.Fatalf("replace=1 PUT failed: %d %s", rec.Code, rec.Body.String())
	}
	got = map[string]store.DefaultSubscribeConfig{}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if _, ok := got["custom_doc"]; ok {
		t.Fatalf("expected custom_doc removed with replace=1, got %+v", got)
	}
	if _, ok := got["custom_short"]; !ok {
		t.Fatalf("expected custom_short retained, got %+v", got)
	}
	if got["adult"].PrimaryDstPath != "/nas/成人影片" || got["tv"].PrimaryDstPath != "/nas/电视剧" {
		t.Fatalf("expected omitted built-in types preserved with replace=1, got %+v", got)
	}
}
