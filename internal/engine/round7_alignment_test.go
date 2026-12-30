package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func openR7TestDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "cirro_r7.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestProtectionProcessScoped_SubpathIsolation(t *testing.T) {
	dir := t.TempDir()
	mgr := NewStrmProtectionManagerForPipeline(dir, "pl_scope", 1, 2, 0.2)

	// Record a sibling directory file under grace count=1.
	siblingFile := filepath.Join(dir, "Season 02", "Ep01.strm")
	subFile := filepath.Join(dir, "Season 01", "Ep01.strm")
	mgr.Protected["Season 02/Ep01.strm"] = 1
	if err := mgr.save(); err != nil {
		t.Fatalf("save: %v", err)
	}

	// Partial sync scoped to "Season 01" should NOT purge "Season 02/Ep01.strm".
	approved, kept, _ := mgr.ProcessScoped([]string{subFile}, nil, 1, true, "Season 01")
	if len(approved) != 0 {
		t.Fatalf("expected 0 approved on first grace run, got %v", approved)
	}
	if _, ok := mgr.Protected["Season 02/Ep01.strm"]; !ok {
		t.Fatalf("expected sibling grace counter to be preserved under scoped run, got map=%v", mgr.Protected)
	}
	if kept != 2 {
		t.Fatalf("expected 2 protected entries, got %d", kept)
	}

	// Even if sibling had already reached GraceScans, scoped run on Season 01 must NOT release sibling.
	mgr.Protected["Season 02/Ep01.strm"] = 2
	approved2, _, _ := mgr.ProcessScoped([]string{subFile}, nil, 1, true, "Season 01")
	if len(approved2) != 1 || filepath.ToSlash(approved2[0]) != filepath.ToSlash(subFile) {
		t.Fatalf("expected only subFile approved, got %v", approved2)
	}
	if mgr.Protected["Season 02/Ep01.strm"] != 2 {
		t.Fatalf("expected sibling entry untouched at 2, got %d", mgr.Protected["Season 02/Ep01.strm"])
	}

	// Full unscoped run can now release siblingFile.
	approved3, _, _ := mgr.ProcessScoped([]string{siblingFile}, nil, 1, true, "")
	if len(approved3) != 1 || filepath.ToSlash(approved3[0]) != filepath.ToSlash(siblingFile) {
		t.Fatalf("expected siblingFile approved in unscoped run, got %v", approved3)
	}
}

func TestStrmCompareContentAndPreserveMtime(t *testing.T) {
	db := openR7TestDB(t)
	srcDir := t.TempDir()
	dstDir := t.TempDir()

	videoPath := filepath.Join(srcDir, "Movie.2025.mkv")
	if err := os.WriteFile(videoPath, []byte("fake-video-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Date(2024, 5, 10, 12, 30, 0, 0, time.UTC)
	if err := os.Chtimes(videoPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	srcSt, err := db.SaveStorage(store.Storage{
		Name: "src", DriverType: "local", Enabled: true,
		Config: store.StorageConfig{RootPath: srcDir},
	})
	if err != nil {
		t.Fatal(err)
	}
	dstSt, err := db.SaveStorage(store.Storage{
		Name: "dst", DriverType: "local", Enabled: true,
		Config: store.StorageConfig{RootPath: dstDir},
	})
	if err != nil {
		t.Fatal(err)
	}

	strmFile := filepath.Join(dstDir, "Movie.2025.strm")
	if err := os.WriteFile(strmFile, []byte("http://old.example/stale.mkv"), 0o644); err != nil {
		t.Fatal(err)
	}

	p := store.Pipeline{
		ID: "pl_cmp", Name: "cmp", Enabled: true,
		SrcStorage: srcSt.ID, SrcPath: "/",
		DstStorage: dstSt.ID, DstPath: "/",
		Strm: store.StrmOptions{
			Format:         "path",
			Structure:      "tree",
			UpdateMode:     "incremental",
			CompareContent: true,
			PreserveMtime:  true,
		},
	}
	runner := NewRunner(db, nil)
	var rec store.RunRecord
	rec.ID = "run_cmp"
	st1 := runner.ExecuteStrmModule(context.Background(), p, &rec, srcSt.ID, storage.NewLocalDriver(srcDir, false, ""), dstSt, storage.NewLocalDriver(dstDir, false, ""), "/", "/", map[string]ResolvedPlugin{}, false, nil, false, nil, false)
	if st1.Created != 1 {
		t.Fatalf("expected stale .strm healed via CompareContent, stats=%+v", st1)
	}
	raw, _ := os.ReadFile(strmFile)
	if strings.Contains(string(raw), "stale") {
		t.Fatalf("expected healed content, got %q", string(raw))
	}
	info, err := os.Stat(strmFile)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModTime().UTC().Sub(oldTime).Abs() > 2*time.Second {
		t.Fatalf("expected PreserveMtime %v, got %v", oldTime, info.ModTime().UTC())
	}

	// Second run with identical content must skip.
	st2 := runner.ExecuteStrmModule(context.Background(), p, &rec, srcSt.ID, storage.NewLocalDriver(srcDir, false, ""), dstSt, storage.NewLocalDriver(dstDir, false, ""), "/", "/", map[string]ResolvedPlugin{}, false, nil, false, nil, false)
	if st2.Skipped != 1 || st2.Created != 0 {
		t.Fatalf("expected second run skipped when content matches, stats=%+v", st2)
	}
}

func TestMultiStrmGenCollectOutputsAndReconstruct(t *testing.T) {
	db := openR7TestDB(t)
	dirA := t.TempDir()
	dirB := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirA, "A.strm"), []byte("http://x/a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "B.strm"), []byte("http://x/b"), 0o644); err != nil {
		t.Fatal(err)
	}
	stA, _ := db.SaveStorage(store.Storage{Name: "A", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dirA}})
	stB, _ := db.SaveStorage(store.Storage{Name: "B", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: dirB}})
	p := store.Pipeline{
		ID: "pl_multi", Name: "multi", Enabled: true,
		SrcStorage: stA.ID, SrcPath: "/", DstStorage: stA.ID, DstPath: "/",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{ID: "n1", Type: "strm_gen", Enabled: true, Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: stA.ID, Path: "/"}},
				{ID: "n2", Type: "strm_gen", Enabled: true, Output: &store.WorkflowEndpoint{Mode: "explicit", StorageID: stB.ID, Path: "/"}},
			},
		},
	}
	outs := CollectPipelineStrmOutputs(p)
	if len(outs) != 2 {
		t.Fatalf("expected 2 outputs, got %+v", outs)
	}
	cnt, err := ReconstructStrmCache(db, p)
	if err != nil || cnt != 2 {
		t.Fatalf("expected 2 reconstructed strm files, got %d err=%v", cnt, err)
	}
}

func TestTemplateParsingR7(t *testing.T) {
	// 4-digit episode
	i1 := ParseMediaInfoFull("名侦探柯南 S01E1120 1080p.mkv")
	if i1.Season != 1 || i1.Episode != 1120 {
		t.Fatalf("expected S01E1120, got %+v", i1)
	}
	// Single-digit EP1
	i2 := ParseMediaInfoFull("葬送的芙莉莲 EP1 1080p.mkv")
	if i2.Episode != 1 {
		t.Fatalf("expected EP1 -> 1, got %+v", i2)
	}
	// OVA01 / SP02 -> S00
	i3 := ParseMediaInfoFull("某个番剧 OVA01 1080p.mkv")
	if i3.Season != 0 || i3.Episode != 1 || !i3.HasExplicitSeason {
		t.Fatalf("expected OVA01 -> S00E01, got %+v", i3)
	}
	i4 := ParseMediaInfoFull("某个番剧 SP02.mkv")
	if i4.Season != 0 || i4.Episode != 2 || !i4.HasExplicitSeason {
		t.Fatalf("expected SP02 -> S00E02, got %+v", i4)
	}
	// Chinese number episode with hundred
	i5 := ParseMediaInfoFull("修仙传 第一百零五集 2160p.mp4")
	if i5.Episode != 105 {
		t.Fatalf("expected 105, got %+v", i5)
	}
	// Leading [S02] season tag with dash episode
	i6 := ParseMediaInfoFull("[S02] 葬送的芙莉莲 - 05 [1080p].mkv")
	if i6.Season != 2 || i6.Episode != 5 || !i6.HasExplicitSeason {
		t.Fatalf("expected S02E05, got %+v", i6)
	}
	// ShortenMediaTitle preserves Roman numeral / OVA while stripping English alias & handling leading digit
	if got := ShortenMediaTitle("鬼灭之刃 II", true, 0); got != "鬼灭之刃 II" {
		t.Fatalf("roman numeral should be kept, got %q", got)
	}
	if got := ShortenMediaTitle("某个番剧 OVA", true, 0); got != "某个番剧 OVA" {
		t.Fatalf("OVA should be kept, got %q", got)
	}
	if got := ShortenMediaTitle("3体 Three-Body", true, 0); got != "3体" {
		t.Fatalf("leading digit mixed title should strip alias, got %q", got)
	}
	// normalizeMediaFilenameForParse protects (剧场版)
	if got := normalizeMediaFilenameForParse("柯南 (剧场版).strm"); !strings.Contains(got, "(剧场版)") {
		t.Fatalf("expected (剧场版) preserved, got %q", got)
	}
	if got := normalizeMediaFilenameForParse("柯南 (123pan).strm"); strings.Contains(got, "123pan") {
		t.Fatalf("expected cloud tag stripped, got %q", got)
	}
	// ComputeRenamePreview injects EpisodeTitles
	req := RenameRequest{
		Mode:          "template",
		Template:      "{title} - {se}{ - ,episode_name}",
		EpisodeTitles: map[string]string{"S01E01": "冒险的结束"},
	}
	req.Files = append(req.Files, struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Path string `json:"path"`
	}{ID: "1", Name: "芙莉莲 S01E01.mkv", Path: "/芙莉莲 S01E01.mkv"})
	rows := ComputeRenamePreview(req)
	if len(rows) != 1 || !strings.Contains(rows[0].NewName, "冒险的结束") {
		t.Fatalf("expected episode_name rendered, got %+v", rows)
	}
}

func TestMetadataR7Alignment(t *testing.T) {
	db := openR7TestDB(t)

	// 1. TVDB ID extraction + SelectBestCandidate similarity gate
	ids := ExtractExplicitIDs("/Shows/Frieren [tvdbid=424536]/S01E01.mkv")
	if ids.TVDBID != "424536" {
		t.Fatalf("expected tvdb 424536, got %+v", ids)
	}
	if _, ok := SelectBestCandidate([]MediaIdentifyResult{{Title: "Completely Unrelated Film", Year: "2024", Rating: "9.0"}}, "葬送的芙莉莲", "Frieren", "2024"); ok {
		t.Fatalf("expected low-similarity candidate rejected by 0.55 gate")
	}

	// 2. FindTMDBByExternalID("tvdb_id") + 7d negative cache
	var findHits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&findHits, 1)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "999999") {
			_ = json.NewEncoder(w).Encode(map[string]any{"movie_results": []any{}, "tv_results": []any{}})
			return
		}
		if r.URL.Query().Get("external_source") == "tvdb_id" {
			_ = json.NewEncoder(w).Encode(map[string]any{"tv_results": []map[string]any{{"id": 209867}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{})
	}))
	defer srv.Close()
	origTMDB := tmdbAPIBase
	tmdbAPIBase = srv.URL
	defer func() { tmdbAPIBase = origTMDB }()

	mt, tid, err := FindTMDBByExternalID(context.Background(), db, "test-key", "zh-CN", "", "tvdb_id", "424536")
	if err != nil || mt != "tv" || tid != 209867 {
		t.Fatalf("expected tv/209867, got %s/%d err=%v", mt, tid, err)
	}
	// Miss writes negative cache so second lookup hits cache without network call
	_, _, _ = FindTMDBByExternalID(context.Background(), db, "test-key", "zh-CN", "", "tvdb_id", "999999")
	hitsBefore := atomic.LoadInt32(&findHits)
	_, _, _ = FindTMDBByExternalID(context.Background(), db, "test-key", "zh-CN", "", "tvdb_id", "999999")
	if atomic.LoadInt32(&findHits) != hitsBefore {
		t.Fatalf("expected negative cache hit without extra HTTP request")
	}

	// 3. MarshalMultiEpisodeNFO single header with 2 blocks
	multiXML, err := MarshalMultiEpisodeNFO([]RichEpisodeMeta{
		{Season: 1, Episode: 1, Title: "Ep 1"},
		{Season: 1, Episode: 2, Title: "Ep 2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(multiXML), "<?xml") != 1 || strings.Count(string(multiXML), "<episodedetails>") != 2 {
		t.Fatalf("invalid multi-episode NFO: %s", string(multiXML))
	}

	// 4. placeSpecialEpisode precise placement
	seasonCache := map[int]RichSeasonMeta{
		1: {SeasonNumber: 1, Episodes: map[int]RichEpisodeMeta{
			1: {Season: 1, Episode: 1, Aired: "2023-01-01"},
			2: {Season: 1, Episode: 2, Aired: "2023-01-15"},
			3: {Season: 1, Episode: 3, Aired: "2023-02-01"},
		}},
		2: {SeasonNumber: 2, Episodes: map[int]RichEpisodeMeta{
			1: {Season: 2, Episode: 1, Aired: "2024-01-01"},
		}},
	}
	spMid := RichEpisodeMeta{Season: 0, Episode: 1, Aired: "2023-01-10"}
	placeSpecialEpisode(&spMid, []int{1, 2}, seasonCache, "2023-01-01")
	if spMid.AirsBeforeSeason != 1 || spMid.AirsBeforeEpisode != 2 {
		t.Fatalf("expected before S1E2, got %+v", spMid)
	}
	spGap := RichEpisodeMeta{Season: 0, Episode: 2, Aired: "2023-06-01"}
	placeSpecialEpisode(&spGap, []int{1, 2}, seasonCache, "2023-01-01")
	if spGap.AirsBeforeSeason != 2 {
		t.Fatalf("expected before S2, got %+v", spGap)
	}

	// 5. RunMetadataZhWithDB circuit-breaker after 3 consecutive AI failures + outline sync
	var aiCalls int32
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&aiCalls, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer aiSrv.Close()
	zhDir := t.TempDir()
	for _, fn := range []string{"a.nfo", "b.nfo", "c.nfo"} {
		content := `<?xml version="1.0" encoding="UTF-8"?><movie><title>Hello World</title><plot>A long English description here.</plot></movie>`
		if err := os.WriteFile(filepath.Join(zhDir, fn), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sys := store.SystemSettings{MetaAIBaseURL: aiSrv.URL, MetaAIAPIKey: "k", MetaAIModel: "m", TmdbLang: "zh-CN"}
	_, _, failCnt := RunMetadataZhWithDB(context.Background(), db, storage.NewLocalDriver(zhDir, false, ""), "/", sys, map[string]any{
		"aiFallback": true, "fallbackBangumi": false, "translateGenre": false,
	}, nil)
	if failCnt != 2 {
		t.Fatalf("expected 2 failed files after tripping circuit breaker on 3rd AI call, got failCnt=%d aiCalls=%d", failCnt, atomic.LoadInt32(&aiCalls))
	}
	if atomic.LoadInt32(&aiCalls) != 3 {
		t.Fatalf("expected 3 AI calls before tripping, got %d", atomic.LoadInt32(&aiCalls))
	}
}

func TestMediaRefreshOnlyOnChangeAndPlexSection(t *testing.T) {
	// 1. Plex targeted section refresh
	var gotRefreshPath string
	plexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/library/sections" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"MediaContainer": map[string]any{
					"Directory": []map[string]any{
						{"key": "7", "Location": []map[string]any{{"path": "/media/tv"}}},
					},
				},
			})
			return
		}
		if strings.HasPrefix(r.URL.Path, "/library/sections/7/refresh") {
			gotRefreshPath = r.URL.Query().Get("path")
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer plexSrv.Close()

	err := TriggerMediaServerRefresh(context.Background(), store.MediaServer{
		Name: "Plex", Type: "plex", Host: plexSrv.URL, APIKey: "tok",
	}, "/media/tv/Show")
	if err != nil {
		t.Fatalf("plex targeted refresh err: %v", err)
	}
	if gotRefreshPath != "/media/tv/Show" {
		t.Fatalf("expected /media/tv/Show, got %q", gotRefreshPath)
	}

	// 2. onlyOnChange skips refresh when upstream changed nothing
	db := openR7TestDB(t)
	var hits int32
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer embySrv.Close()
	_ = db.SaveMediaServers([]store.MediaServer{{Name: "Emby", Type: "emby", Host: embySrv.URL, AutoRefresh: true}})
	emptyDir := t.TempDir()
	st, _ := db.SaveStorage(store.Storage{Name: "L", DriverType: "local", Enabled: true, Config: store.StorageConfig{RootPath: emptyDir}})
	p, _ := db.SavePipeline(store.Pipeline{
		ID: "pl_noop", Name: "noop", Enabled: true,
		SrcStorage: st.ID, SrcPath: "/", DstStorage: st.ID, DstPath: "/",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{ID: "s1", Type: "strm_gen", Enabled: true},
				{ID: "r1", Type: "media_refresh", Enabled: true, Config: map[string]any{"onlyOnChange": true}},
			},
		},
	})
	runner := NewRunner(db, nil)
	rec, err := runner.Run(context.Background(), p.ID, "manual", "", false, true)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != "ok" {
		t.Fatalf("expected ok, got %+v", rec)
	}
	if atomic.LoadInt32(&hits) != 0 {
		t.Fatalf("expected refresh skipped on zero changes, got %d hits", atomic.LoadInt32(&hits))
	}

	// 3. Standalone media_refresh node (no upstream) still runs.
	p2, _ := db.SavePipeline(store.Pipeline{
		ID: "pl_only_ref", Name: "only-ref", Enabled: true,
		SrcStorage: st.ID, SrcPath: "/", DstStorage: st.ID, DstPath: "/",
		Workflow: &store.WorkflowSpec{
			Version: 2,
			Nodes: []store.WorkflowNode{
				{ID: "r1", Type: "media_refresh", Enabled: true, Config: map[string]any{"onlyOnChange": true}},
			},
		},
	})
	if _, err := runner.Run(context.Background(), p2.ID, "manual", "", false, true); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("expected standalone refresh to trigger once, got %d hits", atomic.LoadInt32(&hits))
	}
}
