package store

import "testing"

func TestWave67IsBlockedProxyHostBoundaries(t *testing.T) {
	blocked := []string{
		"",
		"metadata.google.internal",
		"sub.metadata.google.internal",
		"metadata.goog",
		"api.metadata.goog",
		"metadata.azure.com",
		"x.metadata.azure.com.",
		"instance-data",
		"foo.instance-data",
		"fe80::1%eth0",
		"[fe80::1%eth0]",
		"0177.0.0.1",
		"0x7f000001",
		"0x7f.0.0.1",
		"127.1",
		"2130706433",
		"169.254.169.254",
		"0.0.0.0",
		"64:ff9b::1",
		"64:ff9b:1::1",
		"224.0.0.1",
		"fd00:ec2::254",
	}
	for _, h := range blocked {
		if !IsBlockedProxyHost(h) {
			t.Errorf("expected IsBlockedProxyHost(%q) to be true", h)
		}
	}

	allowed := []string{
		"192.168.31.233",
		"10.0.0.1",
		"127.0.0.1",
		"123pan.com",
		"proxy.example.com",
	}
	for _, h := range allowed {
		if IsBlockedProxyHost(h) {
			t.Errorf("expected IsBlockedProxyHost(%q) to be false", h)
		}
	}
}
