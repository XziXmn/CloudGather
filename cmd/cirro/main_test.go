package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/api"
)

func TestEnvOrDefaultAndHealthcheckURL(t *testing.T) {
	t.Setenv("CIRRO_TEST_KEY", "")
	if got := envOrDefault("CIRRO_TEST_KEY", "fallback"); got != "fallback" {
		t.Fatalf("expected fallback, got %q", got)
	}
	t.Setenv("CIRRO_TEST_KEY", "custom")
	if got := envOrDefault("CIRRO_TEST_KEY", "fallback"); got != "custom" {
		t.Fatalf("expected custom, got %q", got)
	}

	cases := map[string]string{
		"0.0.0.0:8086":   "http://127.0.0.1:8086/api/v2/health",
		"[::]:9090":      "http://127.0.0.1:9090/api/v2/health",
		":8086":          "http://127.0.0.1:8086/api/v2/health",
		"127.0.0.1:8086": "http://127.0.0.1:8086/api/v2/health",
	}
	for in, want := range cases {
		if got := healthcheckURL(in); got != want {
			t.Fatalf("healthcheckURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRunHealthcheck(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/health" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer okSrv.Close()
	if err := runHealthcheck(okSrv.URL); err != nil {
		t.Fatalf("expected healthy server to pass, got %v", err)
	}

	badStatus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer badStatus.Close()
	if err := runHealthcheck(badStatus.URL); err == nil {
		t.Fatalf("expected 500 server to fail healthcheck")
	}

	badOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":false}`))
	}))
	defer badOK.Close()
	if err := runHealthcheck(badOK.URL); err == nil {
		t.Fatalf("expected ok=false server to fail healthcheck")
	}
}

func TestBuildDoctorReportAndUsage(t *testing.T) {
	rep, err := buildDoctorReport(t.TempDir())
	if err != nil {
		t.Fatalf("buildDoctorReport failed: %v", err)
	}
	if ok, _ := rep["ok"].(bool); !ok {
		t.Fatalf("expected doctor ok=true, got %+v", rep)
	}
	if writable, _ := rep["dataWritable"].(bool); !writable {
		t.Fatalf("expected dataWritable=true, got %+v", rep)
	}
	if qc, _ := rep["sqliteQuickCheck"].(string); qc != "ok" {
		t.Fatalf("expected sqliteQuickCheck=ok, got %q", qc)
	}
	if ver, _ := rep["version"].(string); ver != api.AppVersion {
		t.Fatalf("expected version %q, got %q", api.AppVersion, ver)
	}

	var buf bytes.Buffer
	printUsage(&buf)
	out := buf.String()
	for _, cmd := range []string{"serve", "mcp", "cli", "migrate", "doctor", "healthcheck", "version"} {
		if !strings.Contains(out, cmd) {
			t.Fatalf("expected usage to mention %q, got:\n%s", cmd, out)
		}
	}
}
