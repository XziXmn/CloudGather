package sub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestSubscriptionGrayZoneAIReviewRejectAndUncertain(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "sub_ai_rev.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var mode atomic.Int32 // 0: reject high conf, 1: uncertain
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode.Load() == 0 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]string{"content": `{"decision":"reject","confidence":0.91,"reason":"明显为预告片或错误季数"}`}},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": `{"decision":"uncertain","confidence":0.5,"reason":"标题信息不足需人工复核"}`}},
			},
		})
	}))
	defer aiSrv.Close()

	sys := store.DefaultSystemSettings()
	sys.MetaAIBaseURL = aiSrv.URL + "/v1"
	sys.MetaAIAPIKey = "sk-test"
	sys.MetaAISubReviewEnabled = true
	sys.MetaAIUseProxy = false
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}

	st, err := db.SaveStorage(store.Storage{ID: "st_123", Name: "123云盘", DriverType: "pan123", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	subItem, err := db.SaveSubscription(store.Subscription{
		Title:            "测试剧集",
		MediaType:        "tv",
		SeasonNum:        1,
		TotalEpisode:     2,
		StartEpisode:     1,
		AutoMode:         "auto",
		PrimaryStorageID: st.ID,
		PrimaryDstPath:   "/剧集/测试剧集",
		Status:           "airing",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{SubscriptionID: subItem.ID, SeasonNum: 1, EpisodeNum: 1, AirDate: "2020-01-01", Status: "missing"})
	_ = db.UpsertSubscriptionEpisode(store.SubscriptionEpisode{SubscriptionID: subItem.ID, SeasonNum: 1, EpisodeNum: 2, AirDate: "2020-01-01", Status: "missing"})

	eng := NewEngine(db, nil, nil)
	eng.SetProviders()
	seed := Candidate{
		SubscriptionID: subItem.ID,
		Fingerprint:    "fp_gray_1",
		Origin:         "gying",
		Kind:           "share_123",
		Title:          "测试剧集 S01E01 1080p",
		URL:            "https://www.123pan.com/s/test-gray-1",
		Episodes:       []int{1},
		Confidence:     0.65,
		Score:          65,
	}

	// 1. High-confidence reject -> rejected
	mode.Store(0)
	if _, err := eng.checkOneWithSeeds(context.Background(), subItem.ID, "manual", []Candidate{seed}); err != nil {
		t.Fatal(err)
	}
	cands, err := db.ListSubscriptionCandidates(subItem.ID, "")
	if err != nil || len(cands) == 0 {
		t.Fatalf("expected persisted candidate, got %+v err=%v", cands, err)
	}
	if cands[0].Status != "rejected" {
		t.Fatalf("expected high-confidence AI review to reject candidate, got status=%s note=%s", cands[0].Status, cands[0].DecisionNote)
	}

	// 2. Uncertain decision -> stays needs_ai_review with AI note
	mode.Store(1)
	seed2 := seed
	seed2.Fingerprint = "fp_gray_2"
	seed2.URL = "https://www.123pan.com/s/test-gray-2"
	seed2.Title = "测试剧集 S01E02 1080p"
	seed2.Episodes = []int{2}
	if _, err := eng.checkOneWithSeeds(context.Background(), subItem.ID, "manual", []Candidate{seed2}); err != nil {
		t.Fatal(err)
	}
	cands2, _ := db.ListSubscriptionCandidates(subItem.ID, "needs_ai_review")
	if len(cands2) == 0 {
		all, _ := db.ListSubscriptionCandidates(subItem.ID, "")
		t.Fatalf("expected uncertain AI review candidate kept in needs_ai_review, got all=%+v", all)
	}
	if !strings.Contains(cands2[0].DecisionNote, "内置 AI 暂不确定") {
		t.Fatalf("expected AI uncertain note in DecisionNote, got %q", cands2[0].DecisionNote)
	}
}
