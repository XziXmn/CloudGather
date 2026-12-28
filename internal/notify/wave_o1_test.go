package notify

import (
	"net"
	"testing"
)

func TestWaveO1IsBlockedProxyIP(t *testing.T) {
	blocked := []string{
		"100.100.100.200", // Aliyun metadata in CGNAT 100.64.0.0/10
		"100.64.0.1",
		"169.254.169.254",
		"64:ff9b:1::1",
		"64:ff9b::169.254.169.254",
		"fd00:ec2::254",
	}
	for _, s := range blocked {
		ip := net.ParseIP(s)
		if !isBlockedProxyIP(ip) {
			t.Errorf("expected %s to be blocked by isBlockedProxyIP", s)
		}
	}
	if isBlockedProxyIP(net.ParseIP("192.168.1.10")) {
		t.Error("expected LAN proxy IP 192.168.1.10 to be allowed")
	}
}
