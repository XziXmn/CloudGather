package sub

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWave76ValidateOutboundTargetURL(t *testing.T) {
	if err := validateOutboundTargetURL("http://169.254.169.254/latest/meta-data/"); err == nil {
		t.Fatal("expected cloud metadata URL to be blocked")
	}
	if err := validateOutboundTargetURL("http://192.168.31.160:8096/System/Info"); err != nil {
		t.Fatalf("expected LAN URL to be allowed for home NAS, got %v", err)
	}
	if err := validateOutboundTargetURL("file:///etc/passwd"); err == nil {
		t.Fatal("expected non-http(s) scheme to be blocked")
	}
}

func TestWave76ClassifyPan123ShareDomains(t *testing.T) {
	for _, raw := range []string{
		"https://www.123592.com/s/abc123",
		"https://www.123panfx.com/s/xyz789",
		"https://my.share.123pan.cn/123pan/code1",
		"https://www.123pan.com/s/qwe456",
	} {
		if got := classifySupportedLink(raw); got != "share_123" {
			t.Fatalf("classifySupportedLink(%q) = %q, want share_123", raw, got)
		}
	}
}

func TestWave76IngestTGMessageDoesNotPrematurelyPersist(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "sub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	e := NewEngine(db, nil, nil)
	t.Cleanup(func() { e.StopWithContext(context.Background()) })

	subRow, err := db.SaveSubscription(store.Subscription{
		ID:               "sub_tg_1",
		Title:            "测试剧集",
		MediaType:        "tv",
		Status:           "airing",
		AutoMode:         "manual",
		SeasonNum:        1,
		StartEpisode:     1,
		TotalEpisode:     1,
		SourceSites:      []string{"tg"},
		PrimaryStorageID: "local-default",
		PrimaryDstPath:   "/tv",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Mark S01E01 already verified so no episode is missing; IngestTGMessage must NOT prematurely persist dirty candidates.
	if err := db.SetEpisodeStatus(subRow.ID, 1, 1, "verified"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.IngestTGMessage(t.Context(), "@ch", "1", "测试剧集 明天更新"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.IngestTGMessage(t.Context(), "@ch", "2", "测试剧集 S01E01 4K https://www.123pan.com/s/abc12345"); err != nil {
		t.Fatal(err)
	}
	e.StopWithContext(context.Background())
	cands, err := db.ListSubscriptionCandidates(subRow.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 0 {
		t.Fatalf("expected IngestTGMessage not to prematurely persist candidates, got %d", len(cands))
	}
}
