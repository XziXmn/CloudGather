package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestIdentifyDoubanRexxarAndNormalization(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rexxar/api/v2/search/subjects" {
			t.Errorf("unexpected path: %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if r.Header.Get("Referer") != "https://m.douban.com/" {
			t.Errorf("missing mobile referer: %q", r.Header.Get("Referer"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"subjects": {
				"items": [
					{
						"layout": "subject",
						"target_id": "34937650",
						"target_type": "tv",
						"target": {
							"id": "34937650",
							"title": "庆余年 第二季",
							"year": "2024",
							"card_subtitle": "2024 / 中国大陆 / 剧情 古装",
							"cover_url": "https://img1.doubanio.com/view/photo/s_ratio_poster/public/p2907968100.jpg",
							"rating": {"value": 7.3}
						}
					},
					{
						"layout": "subject",
						"target_id": "3001114",
						"target_type": "movie",
						"target": {
							"id": "3001114",
							"title": "沙丘",
							"year": "2021",
							"card_subtitle": "2021 / 美国 / 剧情 科幻 冒险",
							"cover_url": "https://img9.doubanio.com/view/photo/s_ratio_poster/public/p2687443734.jpg",
							"rating": {"value": 7.7}
						}
					},
					{
						"layout": "subject",
						"target_id": "35000001",
						"target_type": "tv",
						"target": {
							"id": "35000001",
							"title": "葬送的芙莉莲 Season 2",
							"year": "2026",
							"card_subtitle": "2026 / 日本 / 动画 奇幻",
							"cover_url": "https://img3.doubanio.com/view/photo/s_ratio_poster/public/p2899999999.jpg",
							"rating": {"value": 9.3}
						}
					},
					{
						"layout": "subject",
						"target_id": "36000002",
						"target_type": "tv",
						"target": {
							"id": "36000002",
							"title": "喜人奇妙夜",
							"year": "2024",
							"card_subtitle": "2024 / 中国大陆 / 真人秀",
							"cover_url": "https://img3.doubanio.com/view/photo/s_ratio_poster/public/p2888888888.jpg",
							"rating": {"value": 8.0}
						}
					}
				]
			}
		}`))
	}))
	defer srv.Close()

	oldRexxar := doubanRexxarBase
	doubanRexxarBase = srv.URL
	defer func() { doubanRexxarBase = oldRexxar }()

	all, err := IdentifyDouban(context.Background(), "", "", "测试", "")
	if err != nil {
		t.Fatalf("IdentifyDouban failed: %v", err)
	}
	if len(all) != 4 {
		t.Fatalf("expected 4 items, got %d: %+v", len(all), all)
	}
	if all[0].DoubanID != "34937650" || all[0].SeasonNum != 2 || all[0].SubType != "tv" {
		t.Fatalf("unexpected tv item: %+v", all[0])
	}
	wantPoster := "https://img3.doubanio.com/view/photo/m_ratio_poster/public/p2907968100.jpg"
	if all[0].PosterURL != wantPoster {
		t.Fatalf("expected normalized poster %q, got %q", wantPoster, all[0].PosterURL)
	}
	if all[1].MediaType != "movie" || all[1].SubType != "movie" {
		t.Fatalf("unexpected movie item: %+v", all[1])
	}
	if all[2].SubType != "anime" || all[2].SeasonNum != 2 {
		t.Fatalf("unexpected anime item: %+v", all[2])
	}
	if all[3].SubType != "variety" {
		t.Fatalf("unexpected variety item: %+v", all[3])
	}

	movies, err := IdentifyDouban(context.Background(), "", "movie", "沙丘", "2021")
	if err != nil {
		t.Fatalf("IdentifyDouban movie filter failed: %v", err)
	}
	if len(movies) != 1 || movies[0].DoubanID != "3001114" {
		t.Fatalf("expected single movie result, got %+v", movies)
	}
}

func TestIdentifyDoubanSuggestFallback(t *testing.T) {
	badRexxar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer badRexxar.Close()

	suggest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/j/subject_suggest" {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{
				"id": "25853071",
				"title": "庆余年 第一季",
				"sub_title": "Joy of Life",
				"year": "2019",
				"episode": "46",
				"type": "tv",
				"img": "https://img2.doubanio.com/view/photo/s_ratio_poster/public/p2575362797.jpg"
			},
			{
				"id": "35505100",
				"title": "沙丘2",
				"sub_title": "Dune: Part Two",
				"year": "2024",
				"episode": "",
				"type": "movie",
				"img": "https://img3.doubanio.com/view/photo/s_ratio_poster/public/p2905327559.jpg"
			}
		]`))
	}))
	defer suggest.Close()

	oldRexxar, oldSug := doubanRexxarBase, doubanSuggestBase
	doubanRexxarBase = badRexxar.URL
	doubanSuggestBase = suggest.URL
	defer func() {
		doubanRexxarBase = oldRexxar
		doubanSuggestBase = oldSug
	}()

	res, err := IdentifyDouban(context.Background(), "", "", "庆余年", "")
	if err != nil {
		t.Fatalf("expected fallback success, got %v", err)
	}
	if len(res) != 2 {
		t.Fatalf("expected 2 results, got %d", len(res))
	}
	if res[0].EpisodesCount != 46 || res[0].MediaType != "tv" || res[0].SeasonNum != 1 {
		t.Fatalf("unexpected tv fallback item: %+v", res[0])
	}
	if len(res[0].Aliases) != 1 || res[0].Aliases[0] != "Joy of Life" {
		t.Fatalf("expected alias Joy of Life, got %+v", res[0].Aliases)
	}
	if res[1].MediaType != "movie" || res[1].DoubanID != "35505100" {
		t.Fatalf("unexpected movie fallback item: %+v", res[1])
	}
}

func TestFetchDoubanDetailAndCache(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if r.URL.Path != "/rexxar/api/v2/tv/34937650" {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "34937650",
			"title": "庆余年 第二季",
			"original_title": "庆余年 第二季",
			"aka": ["Joy of Life 2", "庆余年2"],
			"year": "2024",
			"type": "tv",
			"is_tv": true,
			"episodes_count": 36,
			"genres": ["剧情", "古装"],
			"card_subtitle": "2024 / 中国大陆 / 剧情 古装",
			"intro": "范闲假死归来。",
			"pic": {
				"large": "https://img1.doubanio.com/view/photo/l_ratio_poster/public/p2907968100.jpg"
			},
			"rating": {"value": 7.3}
		}`))
	}))
	defer srv.Close()

	oldRexxar := doubanRexxarBase
	doubanRexxarBase = srv.URL
	defer func() { doubanRexxarBase = oldRexxar }()

	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "douban.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	first, err := FetchDoubanDetail(context.Background(), db, "", "34937650", "tv")
	if err != nil {
		t.Fatalf("first FetchDoubanDetail failed: %v", err)
	}
	if first.EpisodesCount != 36 || first.Overview != "范闲假死归来。" || len(first.Aliases) != 2 {
		t.Fatalf("unexpected detail: %+v", first)
	}
	second, err := FetchDoubanDetail(context.Background(), db, "", "34937650", "tv")
	if err != nil {
		t.Fatalf("second FetchDoubanDetail failed: %v", err)
	}
	if second.DoubanID != "34937650" || atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("expected SQLite cache hit (hits=1), got hits=%d res=%+v", hits, second)
	}
}

func TestIdentifyAllSourcesWithoutTMDBKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"subjects": {
				"items": [
					{
						"layout": "subject",
						"target_id": "35505100",
						"target_type": "movie",
						"target": {
							"id": "35505100",
							"title": "沙丘2",
							"year": "2024",
							"card_subtitle": "2024 / 美国 / 科幻",
							"cover_url": "https://img3.doubanio.com/view/photo/s_ratio_poster/public/p2905327559.jpg",
							"rating": {"value": 8.2}
						}
					},
					{
						"layout": "subject",
						"target_id": "35505100",
						"target_type": "movie",
						"target": {
							"id": "35505100",
							"title": "沙丘 2",
							"year": "2024",
							"card_subtitle": "2024 / 美国 / 科幻",
							"cover_url": "https://img3.doubanio.com/view/photo/s_ratio_poster/public/p2905327559.jpg",
							"rating": {"value": 8.2}
						}
					}
				]
			}
		}`))
	}))
	defer srv.Close()

	oldRexxar := doubanRexxarBase
	doubanRexxarBase = srv.URL
	defer func() { doubanRexxarBase = oldRexxar }()

	sys := store.SystemSettings{TmdbAPIKey: "", TmdbLang: "zh-CN"}
	res, err := IdentifyAllSources(context.Background(), nil, sys, "movie", "沙丘2", "", "zh-CN")
	if err != nil {
		t.Fatalf("IdentifyAllSources failed without TMDB key: %v", err)
	}
	if len(res) != 1 || res[0].DoubanID != "35505100" {
		t.Fatalf("expected deduplicated single douban movie, got %+v", res)
	}
}

func TestIdentifyAllSourcesFastReturnDropsSlowSource(t *testing.T) {
	fastDouban := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"subjects": {
				"items": [
					{
						"layout": "subject",
						"target_id": "25853071",
						"target_type": "tv",
						"target": {
							"id": "25853071",
							"title": "庆余年 第一季",
							"year": "2019",
							"card_subtitle": "2019 / 中国大陆 / 剧情 古装",
							"cover_url": "https://img3.doubanio.com/view/photo/s_ratio_poster/public/p2575362797.jpg",
							"rating": {"value": 7.9}
						}
					}
				]
			}
		}`))
	}))
	defer fastDouban.Close()

	slowBGM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(5 * time.Second):
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusGatewayTimeout)
	}))
	defer slowBGM.Close()

	oldRexxar, oldBGM := doubanRexxarBase, bgmAPIBase
	doubanRexxarBase = fastDouban.URL
	bgmAPIBase = slowBGM.URL
	defer func() {
		doubanRexxarBase = oldRexxar
		bgmAPIBase = oldBGM
	}()

	start := time.Now()
	sys := store.SystemSettings{TmdbAPIKey: "", TmdbLang: "zh-CN"}
	res, err := IdentifyAllSources(context.Background(), nil, sys, "tv", "庆余年", "", "zh-CN")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("IdentifyAllSources failed: %v", err)
	}
	if len(res) != 1 || res[0].DoubanID != "25853071" {
		t.Fatalf("expected fast douban result, got %+v", res)
	}
	if elapsed > 2200*time.Millisecond {
		t.Fatalf("expected fast grace-window return (<2.2s), took %v", elapsed)
	}
}

func TestDoubanDetailRejectsTraversalID(t *testing.T) {
	if _, err := FetchDoubanDetail(context.Background(), nil, "", "..", "tv"); err == nil {
		t.Fatal("expected FetchDoubanDetail to reject '..'")
	}
	if _, err := FetchDoubanDetail(context.Background(), nil, "", "123/456", "movie"); err == nil {
		t.Fatal("expected FetchDoubanDetail to reject non-numeric id")
	}
}
