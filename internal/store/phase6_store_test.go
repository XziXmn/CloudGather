package store

import (
	"context"
	"net/http"
	"testing"
)

func TestApplyProxyToTransport_ClearsEnvProxyAndBlocksMetadata(t *testing.T) {
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if err := ApplyProxyToTransport(tr, ""); err != nil {
		t.Fatalf("empty proxy should succeed: %v", err)
	}
	if tr.Proxy != nil {
		t.Fatal("empty proxyURL must explicitly clear tr.Proxy to nil to block env proxy hijack")
	}

	if err := ApplyProxyToTransport(tr, "http://127.0.0.1:7890"); err != nil {
		t.Fatalf("valid proxy failed: %v", err)
	}
	metaReq, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://169.254.169.254/latest/meta-data/", nil)
	if _, err := tr.Proxy(metaReq); err == nil {
		t.Fatal("HTTP proxy ProxyFunc must reject cloud metadata host 169.254.169.254")
	}
}
