package api

import (
	"net/netip"
	"testing"
)

func TestWave64PosterIPAndInvalidProxyFailClosed(t *testing.T) {
	blocked := []string{"0.0.0.1", "64:ff9b::1", "64:ff9b:1::1", "10.0.0.1", "127.0.0.1", "198.18.0.1"}
	for _, s := range blocked {
		if isPublicPosterIP(netip.MustParseAddr(s)) {
			t.Errorf("expected isPublicPosterIP(%s) to be false", s)
		}
	}
	if !isPublicPosterIP(netip.MustParseAddr("1.1.1.1")) {
		t.Error("expected isPublicPosterIP(1.1.1.1) to be true")
	}

	srv := &Server{}
	if c, err := srv.getPosterHTTPClient("://bad-proxy"); err == nil || c != nil {
		t.Fatalf("expected invalid proxy to fail closed, got client=%v err=%v", c, err)
	}
}
