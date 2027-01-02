package guangya

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
)

func TestGuangya_RejectsMsgDeniedAndMessageBlocked(t *testing.T) {
	cases := []struct {
		name     string
		body     map[string]any
		wantSub  string
	}{
		{name: "no_code_msg_denied", body: map[string]any{"msg": "access denied"}, wantSub: "access denied"},
		{name: "no_code_message_blocked", body: map[string]any{"message": "blocked"}, wantSub: "blocked"},
		{name: "code_zero_msg_denied", body: map[string]any{"code": 0, "msg": "access denied"}, wantSub: "access denied"},
		{name: "code_zero_message_blocked", body: map[string]any{"code": 0, "message": "blocked"}, wantSub: "blocked"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var listHits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/userres/v1/file/get_file_list" {
					listHits.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(tc.body)
					return
				}
				http.NotFound(w, r)
			}))
			defer srv.Close()

			d := New(storage.DriverConfig{
				DriverType: "guangya",
				Host:       srv.URL,
				Token:      "tok",
				Extra:      map[string]any{"auth_mode": "api_full", "api_base": srv.URL},
			})
			_, err := d.List(context.Background(), "/")
			if listHits.Load() == 0 {
				t.Fatalf("expected /userres/v1/file/get_file_list to be hit at least once")
			}
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), tc.wantSub) {
				t.Fatalf("expected error containing %q, got %v", tc.wantSub, err)
			}
		})
	}
}
