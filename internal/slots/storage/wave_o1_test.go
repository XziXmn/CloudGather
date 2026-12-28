package storage

import "testing"

func TestWaveO1ParseLocalFileURLRejectsRemoteAndSpecial(t *testing.T) {
	reject := []string{
		"file://attacker.example/share/a.mp4",
		"file://user@localhost/tmp/a.mp4",
		"file:///tmp/a.mp4?x=1",
		"file:///tmp/a.mp4#frag",
		"file:///tmp/a%00.mp4",
		"file://1:/etc/passwd",
	}
	for _, raw := range reject {
		if p, ok := ParseLocalFileURL(raw); ok {
			t.Errorf("expected %q to be rejected, got %q", raw, p)
		}
	}
	if _, ok := ParseLocalFileURL("file://localhost/tmp/a.mp4"); !ok {
		t.Error("expected file://localhost/tmp/a.mp4 to be accepted")
	}
}
