package sub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func openTestSubDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "tg_pub.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestParsePublicTGHTMLAndDriveTagFilter(t *testing.T) {
	sample := `
	<html><body>
	  <div class="tgme_widget_message" data-post="yp123pan/1001">
	    <div class="tgme_widget_message_text">葬送的芙莉莲 S01E05 4K 中字<br/>
	      <a href="https://www.123pan.com/s/abcd-1234?%E6%8F%90%E5%8F%96%E7%A0%81:88ab">点此获取123</a><br/>
	      <a href="https://www.guangyapan.com/s/gy999?code=4321">光鸭链接</a><br/>
	      <a href="https://pan.quark.cn/s/ignored">夸克应忽略</a><br/>
	      <a href="https://t.me/yp123pan/1001">内链忽略</a>
	    </div>
	    <time datetime="2026-06-01T10:00:00+00:00"></time>
	  </div>
	  <div class="tgme_widget_message" data-post="yp123pan/1002">
	    <div class="tgme_widget_message_text">测试剧 S01E06 magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567</div>
	    <time datetime="2026-06-01T11:00:00+00:00"></time>
	  </div>
	  <a class="tme_messages_more" data-before="1001" href="/s/yp123pan?before=1001">more</a>
	</body></html>`

	msgs, nextBefore, err := ParsePublicTGHTML([]byte(sample), "@yp123pan")
	if err != nil {
		t.Fatalf("ParsePublicTGHTML error: %v", err)
	}
	if len(msgs) != 2 || nextBefore != "1001" {
		t.Fatalf("unexpected parse result: len=%d before=%q", len(msgs), nextBefore)
	}
	if !strings.Contains(msgs[0].Text, "https://www.123pan.com/s/abcd-1234") || !strings.Contains(msgs[0].Text, "guangyapan.com/s/gy999") {
		t.Fatalf("hidden href links missing in text: %q", msgs[0].Text)
	}

	cands := ParseTGMessage(msgs[0].ChatRef, msgs[0].MsgID, msgs[0].Text)
	var got123, gotGY bool
	for _, c := range cands {
		if c.Kind == "share_123" && c.PassCode == "88ab" {
			got123 = true
		}
		if c.Kind == "share_guangya" && c.PassCode == "4321" {
			gotGY = true
		}
		if strings.Contains(c.URL, "quark") {
			t.Fatalf("quark link must not be parsed: %+v", c)
		}
	}
	if !got123 || !gotGY {
		t.Fatalf("expected both 123(88ab) and guangya(4321), got %+v", cands)
	}

	// DriveTag filter must only keep matching channel kinds.
	if !matchDriveTags("share_123", []string{"123"}) || matchDriveTags("share_guangya", []string{"123"}) {
		t.Fatalf("matchDriveTags 123 failed")
	}
	if !matchDriveTags("rapid", []string{"123"}) {
		t.Fatalf("rapid must match 123 drive tag")
	}
	if !matchDriveTags("magnet", []string{"magnet"}) || matchDriveTags("share_123", []string{"magnet"}) {
		t.Fatalf("matchDriveTags magnet failed")
	}
}

func TestTGPublicSearchAndPollWatermark(t *testing.T) {
	var round atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Query().Get("q") != "" {
			_, _ = w.Write([]byte(`<div class="tgme_widget_message" data-post="demo_ch/50">
				<div class="tgme_widget_message_text">庆余年 S02E01 4K 中字 https://www.123685.com/s/test-123 提取码: ab12</div>
				<time datetime="2026-06-02T00:00:00Z"></time>
			</div>
			<div class="tgme_widget_message" data-post="demo_ch/51">
				<div class="tgme_widget_message_text">庆余年 S02E02 https://www.guangyapan.com/s/skip-gy</div>
				<time datetime="2026-06-02T00:05:00Z"></time>
			</div>`))
			return
		}
		if round.Load() == 0 {
			_, _ = w.Write([]byte(`<div class="tgme_widget_message" data-post="demo_ch/10">
				<div class="tgme_widget_message_text">旧帖 https://www.123pan.com/s/old10</div>
			</div>`))
			return
		}
		_, _ = w.Write([]byte(`<div class="tgme_widget_message" data-post="demo_ch/10">
			<div class="tgme_widget_message_text">旧帖 https://www.123pan.com/s/old10</div>
		</div>
		<div class="tgme_widget_message" data-post="demo_ch/11">
			<div class="tgme_widget_message_text">新帖 S01E02 https://www.123pan.com/s/new11</div>
		</div>`))
	}))
	defer srv.Close()

	db := openTestSubDB(t)
	_ = db.SavePlugin("ext_src_tg", true, map[string]any{
		"mode":              "public_web",
		"baseUrl":           srv.URL,
		"useProxy":          false,
		"monitorEnabled":    true,
		"requestTimeoutSec": "5",
	})
	_, _ = db.UpsertTGSourceChannel(store.TGSourceChannel{
		ChatRef:   "@demo_ch",
		Title:     "演示频道",
		DriveTags: []string{"123"},
		Priority:  10,
		Enabled:   true,
	})

	// Search must obey driveTags=["123"] and exclude guangya.
	prov := NewTGSearchProvider(db)
	cands, err := prov.Search(context.Background(), SearchQuery{Keyword: "庆余年", Limit: 10})
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if len(cands) != 1 || cands[0].Kind != "share_123" || cands[0].PassCode != "ab12" {
		t.Fatalf("expected 1 filtered 123 candidate with code ab12, got %+v", cands)
	}
	if cands[0].Sharer != "演示频道" || cands[0].RawMeta["sharer"] != "演示频道" {
		t.Fatalf("expected TG channel title persisted as Sharer, got sharer=%q meta=%+v", cands[0].Sharer, cands[0].RawMeta)
	}

	// First poll establishes watermark without emitting old posts.
	var received []string
	_, newCnt, err := PollPublicChannels(context.Background(), db, func(_ context.Context, _, msgID, _ string) error {
		received = append(received, msgID)
		return nil
	})
	if err != nil || newCnt != 0 || len(received) != 0 {
		t.Fatalf("first poll must only set watermark: new=%d received=%v err=%v", newCnt, received, err)
	}

	// Second poll detects msg 11 strictly newer than watermark 10.
	round.Store(1)
	_, newCnt, err = PollPublicChannels(context.Background(), db, func(_ context.Context, _, msgID, _ string) error {
		received = append(received, msgID)
		return nil
	})
	if err != nil || newCnt != 1 || len(received) != 1 || received[0] != "11" {
		t.Fatalf("second poll expected msg 11: new=%d received=%v err=%v", newCnt, received, err)
	}
}
