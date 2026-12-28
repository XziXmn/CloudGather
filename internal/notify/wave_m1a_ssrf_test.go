package notify

import "testing"

func TestWaveM1ANotifyFQDNTrailingDotAndMetadataProxyBlocked(t *testing.T) {
	blocked := []string{
		"http://localhost.:8080/hook",
		"http://metadata.google.internal./computeMetadata",
		"http://metadata.goog/computeMetadata",
		"http://instance-data/latest/meta-data",
		"http://2130706433/hook",
		"http://0x7f000001/hook",
		"http://127.1/hook",
	}
	for _, raw := range blocked {
		if err := validateHTTPURL(raw, false); err == nil {
			t.Fatalf("expected validateHTTPURL(%q, false) to fail", raw)
		}
	}

	if _, err := getNotifyClient("http://169.254.169.254:80", false); err == nil {
		t.Fatal("expected metadata IPv4 proxy rejected")
	}
	if _, err := getNotifyClient("http://[fd00:ec2::254]:80", false); err == nil {
		t.Fatal("expected AWS metadata IPv6 proxy rejected")
	}
	if _, err := getNotifyClient("http://metadata.google.internal.:80", false); err == nil {
		t.Fatal("expected metadata hostname proxy rejected")
	}
	if _, err := getNotifyClient("http://127.0.0.1:7890", false); err != nil {
		t.Fatalf("expected explicit local proxy allowed, got err=%v", err)
	}
}
