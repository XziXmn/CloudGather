package sub

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestCloudCorpusRealWorldSamples(t *testing.T) {
	// 1. Chinese subtitle detection + explicit no-sub guard
	zhYes := []string{
		"看不见的客人 (2016) 内封多大小简西ASS字幕 1080p H265 蓝光 无黑边 - 8.69GB",
		"洛基 Loki 全两季 内封简英特效ASS字幕(画面外+画面内) 4K 2160p 蓝光 DV.HDR - 137.24GB",
		"名称：《葬送的芙莉莲》1080p REMUX蓝光原盘 内封简日字幕",
		"[Nekomoe kissaten][Love Live! Superstar!! S3][04][1080p][JPSC]",
		"灾难艺术家[繁英字幕].The.Disaster.Artist.2017.BluRay.1080p.DTS-HD.MA5.1.x265.10bit-ALT",
		"繁花[全30集][沪语+普通话+中文字幕].Blossoms.Shanghai.S01.2023.2160p",
	}
	for _, s := range zhYes {
		if !DetectChineseSub(s) {
			t.Errorf("expected DetectChineseSub=true for %q", s)
		}
	}
	zhNo := []string{
		"犯罪都市2[无字片源].The.Roundup.2022.1080p.SEEZN.WEB-DL.x264.AAC-QuickIO",
		"局中劫[无字片源].Ju.Zhong.Jie.2022.2160p.WEB-DL.H265.AAC-SONYHD",
		"Movie.2025.TC.1080p.mkv",
		"Dune.2024.1080p.2.4GB.mkv",
	}
	for _, s := range zhNo {
		if DetectChineseSub(s) {
			t.Errorf("expected DetectChineseSub=false for %q", s)
		}
	}
	// Explicit no-sub must override OriginalLang=zh for CNSUB and ZhOnly!
	if matchBuiltin(builtinRuleMap["CNSUB"], "某国产剧[无字片源].2160p.mkv", "zh") {
		t.Fatal("expected CNSUB=false when explicit 无字片源 even with origLang=zh")
	}

	// 2. Episode extraction (including >200 eps, 24集全, 首更5集, [01_08], 更新至S01E206, date guard)
	epCases := []struct {
		title   string
		wantLen int
		wantMax int
	}{
		{"雪中悍刀行 (2026) 首更5集 4K H265 | 2G/集", 5, 5},
		{"🔥🔥🔥喜剧之王(2026)【24集全】【4K.SDR】【内嵌简中】", 24, 24},
		{"冒险王卫斯理之支离人 fragmented people.12集全-完结.2018.1080P.WEB-DL", 12, 12},
		{"凡人修仙传：慕兰之战 更至第206集 4K AV1 | 1G/集", 206, 206},
		{"吞噬星空 更至第254集 4K H265 | 1G/集", 254, 254},
		{"凡人修仙传 更新至S01E206 2160p WEB-DL HDR10", 206, 206},
		{"[东京不够热]传说中的母亲[01_08][1280x720][简中日双语字幕]", 8, 8},
		{"《喜人奇妙夜3》(2026)【更至12-28期】【4K 超高清】", 0, 0},
		{"【更新至 12.26 集】【喜人奇妙夜 第三季】", 0, 0},
		{"The 05-12 4K.mkv", 0, 0},
		{"某剧 全2季 4K", 0, 0},
	}
	for _, tc := range epCases {
		got := ExtractEpisodes(tc.title)
		if len(got) != tc.wantLen {
			t.Errorf("ExtractEpisodes(%q) len=%d (%v), want len=%d", tc.title, len(got), got[:minInt(len(got), 5)], tc.wantLen)
		} else if tc.wantLen > 0 && got[len(got)-1] != tc.wantMax {
			t.Errorf("ExtractEpisodes(%q) max=%d, want %d", tc.title, got[len(got)-1], tc.wantMax)
		}
	}

	// 3. Relaxed single-file episode parsing
	fileCases := []struct {
		name string
		want int
	}{
		{"194 4K.mp4", 194},
		{"198 4K HDR.mp4", 198},
		{"01.mkv", 1},
		{"01 - 第1期上：五哈囧途开启.mp4", 1},
		{"11- 第6期上：五哈玩密室？.mp4", 11},
		{"[05].mkv", 5},
		{"庆余年09.mp4", 9},
	}
	for _, tc := range fileCases {
		got := ExtractFileEpisodes(tc.name)
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("ExtractFileEpisodes(%q) = %v, want [%d]", tc.name, got, tc.want)
		}
	}

	// 4. Multi-season collection ranges
	for _, tc := range []struct {
		title string
		wantS int
		ok    bool
	}{
		{"庆余年 (2019).S01-S02.2160p.HEVC.WEB.AAC.2.0.中字", 2, true},
		{"权力的游戏 (2011).S01-S08.2160p.HEVC.HDR.BluRay", 5, true},
		{"洛基 Loki 全两季 内封简英特效ASS字幕 4K", 2, true},
		{"🚩🚩🚩【庆余年 (1-2)】【4K】【国语中字】", 2, true},
		{"爱情公寓(2009-2018) 全1-5季+番外篇【4K】", 4, true},
		{"庆余年 (2019).S01-S02.2160p", 3, false},
	} {
		got, hasExp := SeasonCovers(tc.title, tc.wantS)
		if !hasExp || got != tc.ok {
			t.Errorf("SeasonCovers(%q, %d) = (%v,%v), want (%v,true)", tc.title, tc.wantS, got, hasExp, tc.ok)
		}
	}

	// 5. New rule tokens: AV1, BLU (CN disc & ISO), BLURAY (CN), WEBDL (bare WEB), CNVOI (国英/国韩/普通话), 4K (HD4K)
	ruleChecks := []struct {
		rule  string
		title string
		want  bool
	}{
		{"AV1", "三体短篇集 (2026) 更至第3集 4K AV1编码", true},
		{"BLU", "[剧集][刑侦12 (2025)][2160P UHD 蓝光原盘] [粤语+国语]", true},
		{"BLU", "【DVD1080PAI修复】鬼打鬼【比官方1080p蓝光原盘还要清晰2到4倍】", false},
		{"BLU", "Oppenheimer 2023 2160p TW UHD Blu-ray HEVC.iso", true},
		{"BLURAY", "看不见的客人 (2016) 1080p H265 蓝光 无黑边", true},
		{"BLURAY", "【比官方1080p蓝光原盘还要清晰】", false},
		{"WEBDL", "[大明王朝1566 2007][4K WEB][DIY 中字]", true},
		{"WEBDL", "喜剧之王 (2026) [WEB-4K] [国语中字] [全24集]", true},
		{"CNVOI", "犯罪都市2[国韩多音轨+简繁英字幕].2022.1080p", true},
		{"CNVOI", "国产凌凌漆 (1994) 普通话粤语双无损音轨 1080p", true},
		{"CNVOI", "繁花[全30集][沪语+普通话+中文字幕]", true},
		{"4K", "犯罪现场.2019.HD4K.X265.AAC", true},
		{"60FPS", "奥本海默[120帧率版本].2023.2160p", true},
		{"DOLBY", "生化危机 (2026) 4K H265 均DV.HDR", true},
		{"HDR", "凡人修仙传 4K臻彩杜比音效", true},
	}
	for _, tc := range ruleChecks {
		spec, ok := builtinRuleMap[tc.rule]
		if !ok {
			t.Fatalf("missing builtin rule %q", tc.rule)
		}
		if got := matchBuiltin(spec, tc.title, ""); got != tc.want {
			t.Errorf("rule %s on %q = %v, want %v", tc.rule, tc.title, got, tc.want)
		}
	}

	// 6. Junk audio novel & emoji/middle-dot relevance
	if !IsJunkMediaName("名称：庆余年 有声小说 320k音质 更至第766集 8082Audio制作") {
		t.Fatal("expected 有声小说 flagged as junk")
	}
	if rel, ok := ComputeTitleRelevance(SearchQuery{Keyword: "庆余年", SeasonNum: 2}, "🚩🚩🚩【庆余年 (1-2)】【4K】【国语中字】"); !ok || rel < 0.8 {
		t.Fatalf("expected emoji-prefixed multi-season collection match, got rel=%.2f ok=%v", rel, ok)
	}
	if rel, ok := ComputeTitleRelevance(SearchQuery{Keyword: "Successor"}, "Su·ccessor.2024.2160p.HQ.WEB-DL"); !ok || rel < 0.8 {
		t.Fatalf("expected middle-dot obfuscated title match, got rel=%.2f ok=%v", rel, ok)
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

type mockMultiVerShareDriver struct {
	storage.Driver
	entries  []storage.ShareEntry
	savedIDs []string
}

func (m *mockMultiVerShareDriver) Capabilities() storage.Capabilities {
	return storage.Capabilities{CanWrite: true, CanShare: true}
}
func (m *mockMultiVerShareDriver) ParseShareURL(rawURL, passCode string) (storage.ShareRef, error) {
	return storage.ShareRef{RawURL: rawURL, PassCode: passCode}, nil
}
func (m *mockMultiVerShareDriver) ListShare(_ context.Context, _ storage.ShareRef, _ storage.ShareListOptions) (storage.ShareListResult, error) {
	return storage.ShareListResult{Entries: m.entries}, nil
}
func (m *mockMultiVerShareDriver) SearchShare(_ context.Context, _ storage.ShareRef, _ string, _, _ int) ([]storage.ShareEntry, bool, error) {
	return m.entries, false, nil
}
func (m *mockMultiVerShareDriver) SaveShare(_ context.Context, _ storage.ShareRef, fileIDs []string, _ string) (storage.ShareSaveResult, error) {
	m.savedIDs = append([]string(nil), fileIDs...)
	return storage.ShareSaveResult{SavedCount: len(fileIDs)}, nil
}
func (m *mockMultiVerShareDriver) List(_ context.Context, _ string) ([]storage.Entry, error) {
	return nil, nil
}

func TestExecuteCandidatePicksBestVersionInMultiPack(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, err := db.SaveStorage(store.Storage{Name: "p123", DriverType: "pan123", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	mockDrv := &mockMultiVerShareDriver{
		entries: []storage.ShareEntry{
			{FileID: "f_1080", Name: "01.mkv", RelPath: "/庆余年/普通版 1080P/01.mkv", SizeByte: 500 << 20},
			{FileID: "f_4k", Name: "01.mkv", RelPath: "/庆余年/【4K高码率 杜比视界】/01.mkv", SizeByte: 2500 << 20},
		},
	}
	eng := NewEngine(db, nil, func(store.Storage) (storage.Driver, error) { return mockDrv, nil })
	defer eng.Stop()

	// 1. Bound to rg_4k_zh (4K 中字优先): should pick only f_4k.
	sub4K, err := db.SaveSubscription(store.Subscription{
		Title:            "庆余年",
		MediaType:        "tv",
		SeasonNum:        2,
		OriginalLang:     "zh",
		PrimaryStorageID: st.ID,
		PrimaryDstPath:   "/tv",
		FilterGroupIDs:   []string{"rg_4k_zh"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cand := Candidate{
		ID:       "c1",
		Origin:   "tg",
		Kind:     "share_123",
		Title:    "庆余年 第二季",
		URL:      "https://www.123pan.com/s/test-multi",
		Episodes: []int{1},
	}
	if err := eng.executeCandidate(context.Background(), sub4K, cand, map[int]store.SubscriptionEpisode{}); err != nil {
		t.Fatal(err)
	}
	if len(mockDrv.savedIDs) != 1 || mockDrv.savedIDs[0] != "f_4k" {
		t.Fatalf("expected only best 4K version f_4k saved under rg_4k_zh, got %v", mockDrv.savedIDs)
	}

	// 2. Unbound (default rg_1080p_balanced, 1080P 中字均衡): should pick only f_1080.
	mockDrv.savedIDs = nil
	subDef, err := db.SaveSubscription(store.Subscription{
		Title:            "庆余年",
		MediaType:        "tv",
		SeasonNum:        2,
		OriginalLang:     "zh",
		PrimaryStorageID: st.ID,
		PrimaryDstPath:   "/tv",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.executeCandidate(context.Background(), subDef, cand, map[int]store.SubscriptionEpisode{}); err != nil {
		t.Fatal(err)
	}
	if len(mockDrv.savedIDs) != 1 || mockDrv.savedIDs[0] != "f_1080" {
		t.Fatalf("expected only f_1080 saved under default rg_1080p_balanced, got %v", mockDrv.savedIDs)
	}
}

func TestCorpusBenchmarkComparisonOptional(t *testing.T) {
	type item struct {
		Title string `json:"title"`
	}
	// Built-in anonymous deterministic corpus fixture (runs everywhere without personal paths).
	sampleMovies := []item{
		{Title: "Sample Movie A (2024) 2160p WEB-DL 中字"},
		{Title: "Sample Movie B (2025) 1080p BluRay 国英双语"},
		{Title: "Sample Movie C (2023) 4K UHD 蓝光原盘"},
	}
	sampleTV := []item{
		{Title: "Sample Show A S01E01 1080p 中字"},
		{Title: "Sample Show B (2024) 全12集 4K AV1"},
		{Title: "Sample Show C S02E05-E06 2160p HDR"},
	}
	eval := func(label string, items []item, isTV bool) (zh, ep int) {
		q0, q1, q3, blu, br, web, cnvoi, av1 := 0, 0, 0, 0, 0, 0, 0, 0
		for _, it := range items {
			if DetectChineseSub(it.Title) {
				zh++
			}
			if isTV && len(ExtractEpisodes(it.Title)) > 0 {
				ep++
			}
			switch DetectQualityRank(it.Title) {
			case 0:
				q0++
			case 1:
				q1++
			case 3:
				q3++
			}
			if matchBuiltin(builtinRuleMap["BLU"], it.Title, "") {
				blu++
			}
			if matchBuiltin(builtinRuleMap["BLURAY"], it.Title, "") {
				br++
			}
			if matchBuiltin(builtinRuleMap["WEBDL"], it.Title, "") {
				web++
			}
			if matchBuiltin(builtinRuleMap["CNVOI"], it.Title, "") {
				cnvoi++
			}
			if matchBuiltin(builtinRuleMap["AV1"], it.Title, "") {
				av1++
			}
		}
		n := len(items)
		if n == 0 {
			t.Logf("[AFTER] %-14s n=  0 (empty)", label)
			return zh, ep
		}
		t.Logf("[AFTER] %-14s n=%3d | zh=%3d(%.1f%%) ep=%3d(%.1f%%) q0=%3d q1=%3d q3=%2d | BLU=%2d BLURAY=%3d WEBDL=%3d CNVOI=%3d AV1=%d",
			label, n, zh, float64(zh)*100/float64(n), ep, float64(ep)*100/float64(n), q0, q1, q3, blu, br, web, cnvoi, av1)
		return zh, ep
	}

	mvZh, _ := eval("builtin:mv", sampleMovies, false)
	tvZh, tvEp := eval("builtin:tv", sampleTV, true)
	if mvZh < 2 || tvZh < 1 || tvEp < 3 {
		t.Fatalf("builtin corpus regression: mvZh=%d tvZh=%d tvEp=%d", mvZh, tvZh, tvEp)
	}

	corpusDir := strings.TrimSpace(os.Getenv("CIRRO_TEST_CORPUS_DIR"))
	if corpusDir == "" {
		return
	}
	duckPath := filepath.Join(corpusDir, "duck_pan_corpus.json")
	if _, err := os.Stat(duckPath); err == nil {
		rawDuck, rerr := os.ReadFile(duckPath)
		if rerr != nil {
			t.Fatalf("read duck_pan_corpus.json: %v", rerr)
		}
		var dk struct {
			Movies []item `json:"movies"`
			TVs    []item `json:"tvs"`
		}
		if jerr := json.Unmarshal(rawDuck, &dk); jerr != nil {
			t.Fatalf("unmarshal duck_pan_corpus.json: %v", jerr)
		}
		eval("duck_pan:mv", dk.Movies, false)
		eval("duck_pan:tv", dk.TVs, true)
	}
	gyingPath := filepath.Join(corpusDir, "gying_corpus.json")
	if _, err := os.Stat(gyingPath); err == nil {
		rawGying, rerr := os.ReadFile(gyingPath)
		if rerr != nil {
			t.Fatalf("read gying_corpus.json: %v", rerr)
		}
		readFirstN := func(field string, limit int) []item {
			dec := json.NewDecoder(bytes.NewReader(rawGying))
			tok, err := dec.Token()
			if err != nil || tok != json.Delim('{') {
				return nil
			}
			for dec.More() {
				k, err := dec.Token()
				if err != nil {
					return nil
				}
				ks, _ := k.(string)
				if ks != field {
					var skip json.RawMessage
					_ = dec.Decode(&skip)
					continue
				}
				if t2, err := dec.Token(); err != nil || t2 != json.Delim('{') {
					return nil
				}
				var out []item
				count := 0
				for dec.More() {
					if _, err := dec.Token(); err != nil {
						break
					}
					var w struct {
						Items []item `json:"items"`
					}
					if err := dec.Decode(&w); err != nil {
						break
					}
					if count < limit {
						out = append(out, w.Items...)
						count++
					}
				}
				return out
			}
			return nil
		}
		eval("gying:mv_all", readFirstN("movies", 100), false)
		eval("gying:tv_all", readFirstN("tvs", 100), true)
	}
}
