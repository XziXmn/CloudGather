package engine

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/slots/storage"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveJ1PatchNFOHandlesUnclosedBRAndNamespaceSelfClosing(t *testing.T) {
	// 1. Unclosed <br> inside <plot> must NOT eat </plot> or misplace inserted <outline>.
	raw := []byte("<movie>\n  <title>Interstellar</title>\n  <plot>Line 1<br>Line 2</plot>\n</movie>\n")
	out, changed := PatchNFOFields(raw, map[string]string{
		"plot":    "星际穿越",
		"outline": "太空歌剧",
	}, false)
	if !changed {
		t.Fatal("expected PatchNFOFields to report changed=true")
	}
	s := string(out)
	if !strings.Contains(s, "<plot>星际穿越</plot>") {
		t.Fatalf("missing closing </plot>, got:\n%s", s)
	}
	outlineIdx := strings.Index(s, "<outline>太空歌剧</outline>")
	movieCloseIdx := strings.Index(s, "</movie>")
	if outlineIdx < 0 || movieCloseIdx < 0 || outlineIdx > movieCloseIdx {
		t.Fatalf("outline placed outside </movie>, got:\n%s", s)
	}
	dec := xml.NewDecoder(bytes.NewReader(out))
	dec.Strict = true
	for {
		_, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("patched NFO failed Strict XML parse: %v\n%s", err, s)
		}
	}

	// 2. Namespaced self-closing tag <n:plot/> must preserve prefix in </n:plot>.
	nsRaw := []byte(`<movie xmlns:n="urn:x"><n:plot/></movie>`)
	nsOut, nsChanged := replaceDirectXMLTag(nsRaw, "plot", "测试简介")
	if !nsChanged || !strings.Contains(string(nsOut), "<n:plot>测试简介</n:plot>") {
		t.Fatalf("expected <n:plot>测试简介</n:plot>, got changed=%v out=%s", nsChanged, string(nsOut))
	}
}

func TestWaveJ1LockdataRespectedOnOverwriteScrape(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	lib := filepath.Join(dir, "lib")
	mk := func(rel, body string) string {
		p := filepath.Join(lib, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	mk("Movies/Dune (2021)/Dune (2021).mkv", "m")
	lockedMovie := `<movie><title>手锁电影</title><lockdata>true</lockdata></movie>`
	mNFO := mk("Movies/Dune (2021)/Dune (2021).nfo", lockedMovie)

	mk("TV/Show (2023)/Season 01/Show.S01E01.mkv", "e")
	lockedShow := `<tvshow><title>手锁剧集</title><tmdbid>123</tmdbid><lockdata>true</lockdata></tvshow>`
	lockedSeason := `<season><title>手锁季</title><seasonnumber>1</seasonnumber><lockdata>true</lockdata></season>`
	lockedEp := `<episodedetails><title>手锁单集</title><season>1</season><episode>1</episode><lockdata>true</lockdata></episodedetails>`
	tvNFO := mk("TV/Show (2023)/tvshow.nfo", lockedShow)
	sNFO := mk("TV/Show (2023)/Season 01/season.nfo", lockedSeason)
	eNFO := mk("TV/Show (2023)/Season 01/Show.S01E01.nfo", lockedEp)

	drv := storage.NewLocalDriver(lib, false, "")
	sys := store.DefaultSystemSettings()
	cfg := map[string]any{
		"source":          "tmdb",
		"keepExisting":    false,
		"writeNfo":        true,
		"downloadPoster":  false,
		"downloadFanart":  false,
		"downloadLogo":    false,
		"downloadEpThumb": false,
	}
	_, _, _ = RunMetadataScrape(context.Background(), db, drv, "/", drv, "/", sys, cfg, store.FilterOptions{}, ResolvedPlugin{}, nil)

	for _, tc := range []struct{ path, want string }{
		{mNFO, lockedMovie},
		{tvNFO, lockedShow},
		{sNFO, lockedSeason},
		{eNFO, lockedEp},
	} {
		got, err := os.ReadFile(tc.path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.want {
			t.Fatalf("locked NFO %s was overwritten!\nwant: %s\ngot:  %s", tc.path, tc.want, string(got))
		}
	}
}

func TestWaveJ1NFOCompatMultiEpNoAIAndCDATA(t *testing.T) {
	// 1. FormatStandardNFO for TV episode must NOT pollute with ShowTMDBID.
	epNFO := FormatStandardNFO(MediaIdentifyResult{
		Provider:  "tmdb",
		MediaType: "tv",
		TMDBID:    209867,
		Title:     "葬送的芙莉莲",
	}, 1, 1)
	if strings.Contains(epNFO, "<tmdbid>209867</tmdbid>") {
		t.Fatalf("FormatStandardNFO polluted episode NFO with show TMDBID:\n%s", epNFO)
	}

	// 2. MarshalEpisodeNFO with only AirsAfterSeason must NOT emit <displayseason>.
	spRaw, err := MarshalEpisodeNFO(RichEpisodeMeta{
		Season:          0,
		Episode:         1,
		Title:           "OVA",
		AirsAfterSeason: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(spRaw), "<airsafter_season>1</airsafter_season>") || strings.Contains(string(spRaw), "<displayseason>") {
		t.Fatalf("expected airsafter_season without displayseason, got:\n%s", string(spRaw))
	}

	// 3. MarshalTVShowNFO includes <episodeguide>.
	tvRaw, err := MarshalTVShowNFO(RichMediaMeta{Title: "Frieren", TMDBID: 209867})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tvRaw), "<episodeguide>") {
		t.Fatalf("expected <episodeguide> in tvshow NFO, got:\n%s", string(tvRaw))
	}

	// 4. <genre><![CDATA[Action]]></genre> translates cleanly.
	gRaw := []byte(`<movie><title>T</title><genre><![CDATA[Action]]></genre></movie>`)
	gOut, gChanged := PatchNFOFields(gRaw, nil, true)
	if !gChanged || !strings.Contains(string(gOut), "<genre>动作</genre>") {
		t.Fatalf("expected CDATA genre translated to 动作, got changed=%v out=%s", gChanged, string(gOut))
	}

	// 5. Multi-episode NFO must trigger ZERO AI requests during RunMetadataZhWithDBFiltered.
	var aiHits atomic.Int32
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aiHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"不应该调用"}}]}`))
	}))
	defer aiSrv.Close()

	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib := filepath.Join(dir, "lib")
	_ = os.MkdirAll(lib, 0o755)
	multiXML := `<episodedetails><title>Ep 1</title><plot>Hello</plot></episodedetails><episodedetails><title>Ep 2</title><plot>World</plot></episodedetails>`
	_ = os.WriteFile(filepath.Join(lib, "multi.nfo"), []byte(multiXML), 0o644)
	_ = os.WriteFile(filepath.Join(lib, "locked.nfo"), []byte(`<movie><title>English Title</title><lockdata>true</lockdata></movie>`), 0o644)

	drv := storage.NewLocalDriver(lib, false, "")
	sys := store.DefaultSystemSettings()
	sys.MetaAIBaseURL = aiSrv.URL
	sys.MetaAIAPIKey = "test-key"
	sys.MetaAIModel = "gpt-test"
	RunMetadataZhWithDBFiltered(context.Background(), db, drv, "/", sys, map[string]any{
		"aiFallback":     true,
		"translateTitle": true,
		"translatePlot":  true,
		"translateGenre": false,
	}, store.FilterOptions{}, ResolvedPlugin{}, nil)
	if aiHits.Load() != 0 {
		t.Fatalf("multi-episode NFO wasted %d AI API calls", aiHits.Load())
	}

	// 6. RunMetadataZh respects lockdata and XXE.
	var lookupHits atomic.Int32
	_ = os.WriteFile(filepath.Join(lib, "xxe.nfo"), []byte(`<!DOCTYPE foo [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><movie><title>&xxe;</title></movie>`), 0o644)
	RunMetadataZh(context.Background(), drv, "/", sys, map[string]any{"translateTitle": true}, func(ctx context.Context, mediaType string, tmdbID int, query, year string) (MediaIdentifyResult, bool) {
		lookupHits.Add(1)
		return MediaIdentifyResult{Title: "中文覆盖", Overview: "中文简介"}, true
	})
	if lookupHits.Load() != 0 {
		t.Fatalf("expected locked/xxe/multi-ep NFOs skipped by RunMetadataZh, got %d lookups", lookupHits.Load())
	}
}
