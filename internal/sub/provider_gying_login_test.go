package sub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestGyingProviderExplicitLogin(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "gy_login.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	gp := NewGyingProvider(db, nil, nil)
	gp.powMinWait = 0
	gp.reqDelayLo = 0
	gp.reqDelayHi = 0
	if _, err := gp.Login(context.Background()); err == nil {
		t.Fatal("expected Login without credentials to fail")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/user/login" && r.Method == http.MethodGet:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>login ok</html>"))
		case r.URL.Path == "/user/login" && r.Method == http.MethodPost:
			http.SetCookie(w, &http.Cookie{Name: "gy_sess", Value: "tok_abc", Path: "/"})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":200,"msg":"ok"}`))
		case r.URL.Path == "/" && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<script>_obj.header = {"u": {"uid": 1}};</script>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	if err := db.SavePlugin("ext_src_gying", true, map[string]any{
		"baseUrl":  srv.URL,
		"username": "u@example.com",
		"password": "secret",
		"useProxy": false,
	}); err != nil {
		t.Fatal(err)
	}

	cnt, err := gp.Login(context.Background())
	if err != nil {
		t.Fatalf("expected Login success, got %v", err)
	}
	if cnt < 1 {
		t.Fatalf("expected >=1 cookie saved, got %d", cnt)
	}
	plugs, err := db.ListPlugins()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range plugs {
		if p.ID == "ext_src_gying" {
			found = true
			if p.Config["cookie"] == "" {
				t.Fatalf("expected cookie persisted in plugin config")
			}
		}
	}
	if !found {
		t.Fatal("ext_src_gying not found")
	}
}
