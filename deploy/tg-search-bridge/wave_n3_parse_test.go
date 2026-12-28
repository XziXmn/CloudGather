package main

import (
	"testing"
)

func TestParseTGCLIListStrictLineStart(t *testing.T) {
	// Embedded JSON inside log line must NOT shadow real JSON array on following line.
	noisy := "INFO cfg={\"ok\":true,\"env\":\"prod\"}\n[{\"id\":42,\"text\":\"hello\"}]"
	rows, err := parseTGCLIList([]byte(noisy))
	if err != nil || len(rows) != 1 {
		t.Fatalf("expected real payload decoded ignoring embedded log JSON, got %+v err=%v", rows, err)
	}

	// Truncated JSON array must NOT silently decode first element object and return empty slice.
	truncated := "[\n  {\"id\":1,\"text\":\"a\"},\n  {\"id\":2,\"text\":\"b"
	if _, err := parseTGCLIList([]byte(truncated)); err == nil {
		t.Fatal("expected truncated JSON array to return an error, not silent empty slice")
	}

	// Standalone empty object "{}" still decodes cleanly as empty slice.
	if rows, err := parseTGCLIList([]byte("{}")); err != nil || len(rows) != 0 {
		t.Fatalf("expected empty object to return empty slice, got %+v err=%v", rows, err)
	}
}
