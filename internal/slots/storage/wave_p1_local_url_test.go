package storage

import "testing"

func TestWaveP1ParseLocalFileURLBlocksDoubleSlashUNC(t *testing.T) {
	bad := []string{
		"file:////server/share/a.mkv",
		"file://localhost//server/share/a.mkv",
		"file:///\\server\\share\\a.mkv",
	}
	for _, u := range bad {
		if got, ok := ParseLocalFileURL(u); ok {
			t.Fatalf("expected ParseLocalFileURL to reject %q, got %q", u, got)
		}
	}
}
