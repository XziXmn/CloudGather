package storage

import "testing"

func TestWaveO2ParseRapidFileManifestSchemeQueryStrip(t *testing.T) {
	manifest := "" +
		"pan123://Movie.A.mkv|1024|5d41402abc4b2a76b9719d911017c592?s3_key_flag=1\n" +
		"123fastlink://Movie.B.mkv|2048|7d793037a0760186574b0282f2f435e7?s3_key_flag=2\n"
	entries, err := ParseRapidManifest(manifest)
	if err != nil {
		t.Fatalf("ParseRapidManifest error: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d: %+v", len(entries), entries)
	}
	if entries[0].Name != "Movie.A.mkv" || entries[0].MD5 != "5d41402abc4b2a76b9719d911017c592" {
		t.Fatalf("unexpected entry 0: %+v", entries[0])
	}
	if entries[1].Name != "Movie.B.mkv" || entries[1].MD5 != "7d793037a0760186574b0282f2f435e7" {
		t.Fatalf("unexpected entry 1: %+v", entries[1])
	}
}
