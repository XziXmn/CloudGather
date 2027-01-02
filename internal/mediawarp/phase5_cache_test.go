package mediawarp

import (
	"sync"
	"testing"
)

func TestPhase5MediaWarpRefCountAndClearCacheForget(t *testing.T) {
	s := NewService(nil)

	// Two concurrent requests share the same singleflight key; first exit must NOT remove key.
	done1 := s.trackSFKey("st1\x00/a.mkv")
	done2 := s.trackSFKey("st1\x00/a.mkv")
	done1()
	s.sfKeysMu.Lock()
	if s.activeSFKeys["st1\x00/a.mkv"] != 1 {
		s.sfKeysMu.Unlock()
		t.Fatalf("expected refcount=1 after first exit, got %d", s.activeSFKeys["st1\x00/a.mkv"])
	}
	s.sfKeysMu.Unlock()
	done2()
	s.sfKeysMu.Lock()
	if _, exists := s.activeSFKeys["st1\x00/a.mkv"]; exists {
		s.sfKeysMu.Unlock()
		t.Fatal("expected key deleted when refcount hits 0")
	}
	s.sfKeysMu.Unlock()

	// Redir key refcount
	r1 := s.trackRedirKey("rk")
	r2 := s.trackRedirKey("rk")
	r1()
	s.sfKeysMu.Lock()
	if s.activeRedir["rk"] != 1 {
		s.sfKeysMu.Unlock()
		t.Fatalf("expected redir refcount=1, got %d", s.activeRedir["rk"])
	}
	s.sfKeysMu.Unlock()
	r2()

	// Cache SF Forget under ClearCache
	doneC := s.trackCacheSFKey("img|cred|/poster.jpg")
	defer doneC()
	if err := s.ClearCache("image"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d := s.trackCacheSFKey("sub|k")
			s.forgetActiveCacheSF("sub|")
			d()
		}()
	}
	wg.Wait()
}
