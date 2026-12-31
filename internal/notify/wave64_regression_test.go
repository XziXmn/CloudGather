package notify

import (
	"net/netip"
	"testing"
)

func TestWave64NotifierBlocksAzureNAT64AndZoneID(t *testing.T) {
	blocked := []string{
		"https://metadata.azure.com/metadata/instance",
		"https://sub.metadata.azure.com/x",
		"http://[64:ff9b:1::1]/hook",
		"http://[fe80::1%25eth0]/hook",
		"http://[::1%25lo]/hook",
	}
	for _, raw := range blocked {
		if err := validateHTTPURL(raw, false); err == nil {
			t.Errorf("expected validateHTTPURL(%q, false) to fail", raw)
		}
	}
	if err := validateHTTPURL("http://[fe80::1%25eth0]/hook", true); err == nil {
		t.Error("expected zone ID rejected even when allowLoopback=true")
	}
	addr := netip.MustParseAddr("64:ff9b:1::1")
	if !isDisallowedNotifyIP(addr.AsSlice(), true) {
		t.Error("expected NAT64 local prefix 64:ff9b:1::1 disallowed")
	}
}
