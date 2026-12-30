package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestRound14BNFOCharsetAndSizeGuardAndCJKFallback(t *testing.T) {
	// 1. Oversized NFO (>2MB) must mark UnsafeXML=true (never silently bypass lockdata).
	big := make([]byte, (2<<20)+10)
	copy(big, []byte("<movie><lockdata>true</lockdata>"))
	if parsed := ParseNFOExtended(big); !parsed.UnsafeXML {
		t.Fatal("expected oversized NFO marked UnsafeXML=true")
	}

	// 2. Non-UTF8 GBK declaration must mark UnsafeXML=true.
	gbk := []byte(`<?xml version="1.0" encoding="GBK"?><movie><lockdata>true</lockdata></movie>`)
	if parsed := ParseNFOExtended(gbk); !parsed.UnsafeXML {
		t.Fatal("expected GBK NFO marked UnsafeXML=true")
	}

	// 3. UTF-16 BOM must mark UnsafeXML=true.
	utf16 := append([]byte{0xFF, 0xFE}, []byte("<movie/>")...)
	if parsed := ParseNFOExtended(utf16); !parsed.UnsafeXML {
		t.Fatal("expected UTF-16 BOM NFO marked UnsafeXML=true")
	}

	// 4. applyChineseTranslationFallback handles Japanese kana+kanji title, empty tagline & zh-SG order.
	m := RichMediaMeta{Title: "葬送のフリーレン", Plot: "フリーレンの物語", Tagline: ""}
	trs := []tmdbTranslation{
		{ISO6391: "zh", ISO31661: "SG", Data: struct {
			Title    string `json:"title"`
			Name     string `json:"name"`
			Overview string `json:"overview"`
			Tagline  string `json:"tagline"`
		}{Title: "葬送的芙莉莲", Overview: "魔法使芙莉莲在打倒魔王后的新旅程故事。", Tagline: "冒险结束之后的冒险"}},
		{ISO6391: "zh", ISO31661: "TW", Data: struct {
			Title    string `json:"title"`
			Name     string `json:"name"`
			Overview string `json:"overview"`
			Tagline  string `json:"tagline"`
		}{Title: "葬送的芙莉蓮"}},
	}
	applyChineseTranslationFallback(&m, trs, "zh-CN")
	if m.Title != "葬送的芙莉莲" || m.Tagline != "冒险结束之后的冒险" {
		t.Fatalf("expected zh-SG fallback title & tagline applied, got %+v", m)
	}
	if got := chineseRegionPriority("zh-TW"); got[0] != "TW" {
		t.Fatalf("expected zh-TW priority to start with TW, got %+v", got)
	}
}

func TestRound14BSearchMultiStepNoNegCachePoisonAndTranslateSSRF(t *testing.T) {
	// TranslateViaOpenAI blocks cloud metadata endpoints.
	if _, err := TranslateViaOpenAI(context.Background(), "http://169.254.169.254/latest/meta-data", "sk-test", "gpt-4o-mini", "", "Hello", "title"); err == nil {
		t.Fatal("expected TranslateViaOpenAI to reject cloud metadata SSRF URL")
	}

	// SearchTMDBMultiStepErr returns error if step 1 is empty 200 and step 2 is 502.
	step := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		step++
		if step == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	oldBase := tmdbAPIBase
	tmdbAPIBase = srv.URL
	defer func() { tmdbAPIBase = oldBase }()
	_, ok, err := SearchTMDBMultiStepErr(context.Background(), "key", "zh-CN", "", "movie", "无此片名", "FallbackEng", "2024")
	if ok || err == nil {
		t.Fatalf("expected SearchTMDBMultiStepErr to return error on partial 502, got ok=%v err=%v", ok, err)
	}
}

func TestRound14BFnosEmojiJSONAndPathMappingAndAudit(t *testing.T) {
	// 1. NotifyFnosRefresh sends valid JSON for emoji path and does NOT hijack server host.
	var receivedPath string
	var invalidJSON bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]string
		if json.Unmarshal(raw, &body) != nil {
			invalidJSON = true
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		receivedPath = body["path"]
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ResetFnosRefreshCache()
	err := NotifyFnosRefresh(
		context.Background(),
		ResolvedPlugin{ID: "ext_fnos", Enabled: true, Config: map[string]any{"host": "http://127.0.0.1:1", "debounce": 0}},
		store.MediaServer{ID: "fn1", Name: "FN", Type: "fnos", Host: srv.URL, APIKey: "tok"},
		"/strm/🎬 电影",
	)
	if err != nil || invalidJSON || receivedPath != "/strm/🎬 电影" {
		t.Fatalf("expected valid emoji JSON hitting srv.URL, got err=%v invalidJSON=%v path=%q", err, invalidJSON, receivedPath)
	}

	// 2. resolveMediaRefreshPath maps exact root "/" and Windows drive separators cleanly.
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "r14b.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, _ := db.SaveStorage(store.Storage{Name: "L", DriverType: "local", Config: store.StorageConfig{RootPath: dir}, Enabled: true})
	mw := store.DefaultMediaWarpSettings()
	mw.PathMappings = []store.PathMapping{
		{StorageID: st.ID, StoragePrefix: "/strm", ServerPrefix: "/"},
	}
	_ = db.SaveMediaWarpSettings(mw)
	runner := NewRunner(db, nil)
	if got := runner.resolveMediaRefreshPath(st.ID, "/strm"); got != "/" {
		t.Fatalf("expected exact /strm -> /, got %q", got)
	}
	if got := joinMappedServerPath(`Z:\Media\`, "/电影/A.mkv"); got != `Z:\Media\电影\A.mkv` {
		t.Fatalf("expected clean Windows path, got %q", got)
	}

	// 3. AuditLocalLibraryScoped flags empty-host http:// and dir target as DEAD_LINK without false MISSING.
	lib := filepath.Join(dir, "lib")
	showDir := filepath.Join(lib, "Demo (2024)", "Season 01")
	subDir := filepath.Join(lib, "sub_dir_target")
	if err := os.MkdirAll(showDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(showDir, "Demo.S01E01.strm"), []byte("https://example.com/e1.mkv"), 0o644)
	_ = os.WriteFile(filepath.Join(showDir, "Demo.S01E05.strm"), []byte("http://"), 0o644)
	_ = os.WriteFile(filepath.Join(lib, "dir_bad.2024.strm"), []byte(subDir), 0o644)

	assets, stats, err := AuditLocalLibrary(db, lib)
	if err != nil {
		t.Fatal(err)
	}
	if stats["deadLink"] != 2 {
		t.Fatalf("expected 2 deadLinks (http:// and dir target), got stats=%+v assets=%+v", stats, assets)
	}
	if stats["missing"] != 0 {
		t.Fatalf("expected DEAD_LINK S01E05 not to fabricate MISSING episodes, got stats=%+v", stats)
	}

	// 4. inferTitleFromRelPath skips generic outer category when season subdir exists and strips explicit ID tags.
	if got := inferTitleFromRelPath("Show [tmdbid=12345]/Season 01/01.mkv"); got != "Show" {
		t.Fatalf("expected stripped explicit ID tag 'Show', got %q", got)
	}
	if got := inferTitleFromRelPath("Movies/剧集/Season 01/01.mkv"); got != "Movies" {
		t.Fatalf("expected outer parent when generic dir wraps Season 01, got %q", got)
	}

	// 5. Invalid proxy URL fails closed instead of silently returning direct client.
	badClient := metadataHTTPClientWithTimeout("socks://127.0.0.1:7890", 0, map[string]*http.Client{}, &[]string{})
	badReq, _ := http.NewRequest(http.MethodGet, "https://example.com", bytes.NewReader(nil))
	if _, err := badClient.Do(badReq); err == nil || !strings.Contains(err.Error(), "代理") {
		t.Fatalf("expected fail-closed proxy error, got %v", err)
	}
}
