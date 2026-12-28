package mediawarp

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestWaveJ1SubtitleASSTagsColorsAndVTTSettings(t *testing.T) {
	mw := store.DefaultMediaWarpSettings()
	mw.SubtitleTranscodeEnabled = true
	mw.SubtitleSRT2ASS = true
	mw.SubtitleVTT2ASS = true

	srt := []byte("1\n00:00:01,000 --> 00:00:03,000\n{\\an8}顶部注释\n普通{笑声}\n<font color=\"#FF0000FF\">红字</font> <font color=\"yellow\">黄字</font>\n")
	out, kind, changed := TranscodeSubtitleToASS(srt, mw)
	if !changed || kind != "srt2ass" {
		t.Fatalf("expected srt2ass transcode, got kind=%q changed=%v", kind, changed)
	}
	s := string(out)
	if !strings.Contains(s, `{\an8}顶部注释`) {
		t.Fatalf("expected native {\\an8} preserved, got:\n%s", s)
	}
	if !strings.Contains(s, `｛笑声｝`) {
		t.Fatalf("expected literal braces escaped to fullwidth, got:\n%s", s)
	}
	if !strings.Contains(s, `{\c&H0000FF&}红字`) {
		t.Fatalf("expected #FF0000FF parsed as RRGGBBAA -> BGR 0000FF, got:\n%s", s)
	}
	if !strings.Contains(s, `{\c&H00FFFF&}黄字`) {
		t.Fatalf("expected named color yellow -> BGR 00FFFF, got:\n%s", s)
	}

	vtt := []byte("WEBVTT\n\n00:00:01.000 --> 00:00:03.000 line:10%\n<ruby>漢字<rt>かんじ</rt></ruby> <v.loud 张三>台词</v>\n")
	vout, vkind, vchanged := TranscodeSubtitleToASS(vtt, mw)
	if !vchanged || vkind != "vtt2ass" {
		t.Fatalf("expected vtt2ass transcode, got kind=%q changed=%v", vkind, vchanged)
	}
	vs := string(vout)
	if strings.Contains(vs, "<ruby>") || strings.Contains(vs, "<rt>") || strings.Contains(vs, "<v.loud") {
		t.Fatalf("VTT tags leaked into ASS output:\n%s", vs)
	}
	if !strings.Contains(vs, `{\an8}漢字かんじ 台词`) {
		t.Fatalf("expected line:10%% mapped to {\\an8} with clean text, got:\n%s", vs)
	}
}

func TestWaveJ1SubtitleEncodings(t *testing.T) {
	// 1. Windows-1252 “Hello” and Café (must NOT swallow 'H' via GB18030).
	win1252 := []byte("1\n00:00:01,000 --> 00:00:02,000\n\x93Hello\x94 Caf\xE9\n")
	if got := string(DecodeSubtitleUTF8(win1252)); !strings.Contains(got, "“Hello” Café") {
		t.Fatalf("Windows-1252 misdecoded as %q", got)
	}

	// 2. Big5 traditional Chinese.
	big5Bytes, _, err := transform.Bytes(traditionalchinese.Big5.NewEncoder(), []byte("繁體字幕測試，這是正確的繁體中文內容。"))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(DecodeSubtitleUTF8(big5Bytes)); !strings.Contains(got, "繁體字幕測試") {
		t.Fatalf("Big5 misdecoded as %q", got)
	}

	// 3. GBK simplified Chinese.
	gbkBytes, _, err := transform.Bytes(simplifiedchinese.GBK.NewEncoder(), []byte("简体中文字幕测试，这是正确的简体中文内容。"))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(DecodeSubtitleUTF8(gbkBytes)); !strings.Contains(got, "简体中文字幕测试") {
		t.Fatalf("GBK misdecoded as %q", got)
	}

	// 4. BOM-less UTF-16LE VTT with >1 KiB CJK header before first timestamp.
	longNote := "WEBVTT\n\nNOTE " + strings.Repeat("中文头部注释", 200) + "\n\n00:00:01.000 --> 00:00:02.000\n你好世界\n"
	utf16Bytes := make([]byte, 0, len(longNote)*2)
	for _, r := range longNote {
		utf16Bytes = append(utf16Bytes, byte(r), byte(r>>8))
	}
	if got := string(DecodeSubtitleUTF8(utf16Bytes)); !strings.Contains(got, "你好世界") {
		t.Fatalf("BOM-less UTF-16LE long header misdecoded as %q", got)
	}

	// 5. UTF-32LE BOM.
	utf32 := []byte{0xFF, 0xFE, 0x00, 0x00, 'H', 0, 0, 0, 'i', 0, 0, 0}
	if got := string(DecodeSubtitleUTF8(utf32)); got != "Hi" {
		t.Fatalf("UTF-32LE BOM misdecoded as %q", got)
	}
}

func TestWaveJ1SubtitleDotSRTWebVTTQuirksAndOversize415(t *testing.T) {
	mw := store.DefaultMediaWarpSettings()
	mw.SubtitleTranscodeEnabled = true
	mw.SubtitleSRT2ASS = true
	mw.SubtitleVTT2ASS = false

	// Dot-millisecond SRT routed to SRT2ASS when SubtitleVTT2ASS=false.
	dotSRT := []byte("1\n00:00:01.000 --> 00:00:02.500\nDot SRT cue\n")
	out, kind, changed := TranscodeSubtitleToASSWithHint(dotSRT, mw, "srt")
	if !changed || kind != "srt2ass" || !strings.Contains(string(out), "Dot SRT cue") {
		t.Fatalf("expected dot-ms SRT transcoded via srt2ass, got kind=%q changed=%v", kind, changed)
	}

	// WebVTT quirks: no blank line after WEBVTT & Cue ID starting with NOTE.
	mw.SubtitleVTT2ASS = true
	vttNoBlank := []byte("WEBVTT\n00:00:01.000 --> 00:00:02.000\nFirst cue\n")
	vout1, _, ch1 := TranscodeSubtitleToASS(vttNoBlank, mw)
	if !ch1 || !strings.Contains(string(vout1), "First cue") {
		t.Fatalf("WEBVTT without blank line dropped first cue:\n%s", string(vout1))
	}
	vttNoteID := []byte("WEBVTT\n\nNOTE 1\n00:00:01.000 --> 00:00:02.000\nKeep me\n\nNOTE comment only\nignore this\n\n00:00:03.000 --> 00:00:04.000\nNext cue\n")
	vout2, _, ch2 := TranscodeSubtitleToASS(vttNoteID, mw)
	if !ch2 || !strings.Contains(string(vout2), "Keep me") || strings.Contains(string(vout2), "ignore this") || !strings.Contains(string(vout2), "Next cue") {
		t.Fatalf("WEBVTT NOTE cue-id vs comment mishandled:\n%s", string(vout2))
	}

	// Oversized subtitle (>8 MiB) requested as Stream.ass?_mw_src_ext=srt must return 415 and NOT cache raw SRT.
	huge := append([]byte("1\n00:00:01,000 --> 00:00:02,000\n"), bytes.Repeat([]byte("A"), maxSubtitleTranscodeBytes+128)...)
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write(huge)
	}))
	defer up.Close()
	target, _ := url.Parse(up.URL)
	svc := NewService(db)
	mw.LanBypass = true
	mw.SubtitleCacheEnabled = true
	mw.SubtitleMemMaxMB = 16
	h := svc.NewProxyHandler(target, mw)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8097/emby/Videos/1/ms1/Subtitles/0/Stream.ass?_mw_src_ext=srt", nil)
	req.RemoteAddr = "127.0.0.1:50000"
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 when oversized SRT cannot be transcoded to .ass, got %d", rec.Code)
	}
	if svc.Stats().SubtitleEntries != 0 {
		t.Fatalf("expected failed .ass transcode not cached, got %+v", svc.Stats())
	}
}
