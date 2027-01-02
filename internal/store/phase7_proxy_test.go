package store

import (
	"net/http"
	"strings"
	"testing"
)

func TestProxyFuncBypassLoopback_BlocksMetadata(t *testing.T) {
	pf := ProxyFuncBypassLoopback("http://proxy.example.com:8080")
	if pf == nil {
		t.Fatal("expected non-nil ProxyFunc")
	}
	for _, target := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://169.254.170.2/v2/credentials",
		"http://metadata.google.internal/computeMetadata/v1/",
	} {
		req, _ := http.NewRequest(http.MethodGet, target, nil)
		pu, err := pf(req)
		if err == nil || pu != nil {
			t.Fatalf("expected metadata target %s blocked, got pu=%v err=%v", target, pu, err)
		}
		if !strings.Contains(err.Error(), "安全") {
			t.Fatalf("expected security block error for %s, got %v", target, err)
		}
	}
	localReq, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:8080/health", nil)
	if pu, err := pf(localReq); err != nil || pu != nil {
		t.Fatalf("expected loopback to bypass proxy cleanly, got pu=%v err=%v", pu, err)
	}
}
