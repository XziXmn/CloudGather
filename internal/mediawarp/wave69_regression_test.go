package mediawarp

import (
	"net/http"
	"testing"
	"time"
)

func TestWave69TieredCacheEvictDoesNotDoubleDeductExpiredAndStripExact(t *testing.T) {
	// 1. stripTargetPath handles exact match without trailing slash.
	if got := stripTargetPath("/emby", "/emby"); got != "/" {
		t.Fatalf("expected stripTargetPath('/emby', '/emby') == '/', got %q", got)
	}
	if got := stripTargetPath("/emby/System/Info", "/emby"); got != "/System/Info" {
		t.Fatalf("expected '/System/Info', got %q", got)
	}

	// 2. evictDiskIfNeeded must NOT double-deduct expired files from totalBytes/totalCount.
	dir := t.TempDir()
	tc := NewTieredCache("test", 1, true, dir, 10)
	tc.Set("live", &CachedResponse{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"image/jpeg"}},
		Body:       make([]byte, 1024),
	}, time.Hour)
	tc.Set("expired", &CachedResponse{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"image/jpeg"}},
		Body:       make([]byte, 2048),
	}, 15*time.Millisecond)
	time.Sleep(40 * time.Millisecond)

	tc.evictDiskIfNeeded()
	if tc.diskEntries.Load() != 1 || tc.diskBytes.Load() <= 0 {
		t.Fatalf("expected 1 live entry with positive diskBytes after expired sweep, got entries=%d bytes=%d", tc.diskEntries.Load(), tc.diskBytes.Load())
	}
}
