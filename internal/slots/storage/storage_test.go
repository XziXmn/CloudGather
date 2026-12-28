package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestLocalDriverTraversalAndMountGuard(t *testing.T) {
	root := t.TempDir()
	// Path traversal blocked
	if _, err := SafeJoin(root, "../../etc/passwd"); err == nil {
		t.Fatalf("expected traversal error")
	}
	// Anti-unmount guard blocks write/list when marker missing
	d := NewLocalDriver(root, true, ".mount_ok")
	if _, err := d.List(context.Background(), "/"); !errors.Is(err, ErrMountOffline) {
		t.Fatalf("expected ErrMountOffline, got %v", err)
	}
	if _, err := d.WriteStream(context.Background(), "/a.txt", 2, strings.NewReader("hi"), true); !errors.Is(err, ErrMountOffline) {
		t.Fatalf("write must fail when mount offline")
	}
	// Create marker -> succeeds
	if err := os.WriteFile(filepath.Join(root, ".mount_ok"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := d.WriteStream(context.Background(), "/movies/Dune.mkv", 5, strings.NewReader("video"), true); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	entries, err := d.List(context.Background(), "/movies")
	if err != nil || len(entries) != 1 || entries[0].Name != "Dune.mkv" {
		t.Fatalf("unexpected list: %+v err=%v", entries, err)
	}
	if err := d.Rename(context.Background(), "/movies/Dune.mkv", "Dune2.mkv"); err != nil {
		t.Fatalf("rename failed: %v", err)
	}
	if err := d.Rename(context.Background(), "/movies/Dune2.mkv", "../escape.mkv"); err == nil {
		t.Fatalf("rename traversal must fail")
	}
}

func TestOpenListMockDriver(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "raw-tok" {
			t.Errorf("expected raw token without Bearer, got %q", r.Header.Get("Authorization"))
		}
		if r.URL.Path == "/api/fs/list" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"data": map[string]any{"content": []map[string]any{{"id": "123", "name": "Film.mkv", "size": 1024, "is_dir": false}}},
			})
			return
		}
		if r.URL.Path == "/api/fs/get" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"data": map[string]any{"raw_url": "https://cdn.example/Film.mkv"},
			})
			return
		}
		w.WriteHeader(404)
	}))
	defer srv.Close()

	d := NewOpenListDriver(store.StorageConfig{Host: srv.URL, Token: "raw-tok", RootPath: "/"})
	items, err := d.List(context.Background(), "/")
	if err != nil || len(items) != 1 || items[0].FileID != "123" {
		t.Fatalf("openlist list failed: %+v err=%v", items, err)
	}
	u, _, err := d.ResolveDirectURL(context.Background(), "/Film.mkv", "123")
	if err != nil || u != "https://cdn.example/Film.mkv" {
		t.Fatalf("openlist direct url failed: %s err=%v", u, err)
	}
}

func TestCloudDriversAndDirectoryResolution(t *testing.T) {
	drivers := ListDrivers()
	if len(drivers) != 6 {
		t.Fatalf("expected 6 kept drivers (local/openlist/webdav/pan123_oauth/pan123/guangya), got %d", len(drivers))
	}
	if !IsReadOnlyDriver("guangya") {
		t.Fatalf("expected guangya to be marked read-only")
	}

	// OpenListDriver username/password auto-login + 401 refresh
	loginCalls := 0
	olAuthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/login" {
			loginCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"token": "tok_login"}})
			return
		}
		if r.URL.Path == "/api/fs/list" {
			if r.Header.Get("Authorization") != "tok_login" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 401, "message": "expired"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"content": []map[string]any{{"id": "f1", "name": "Dune.mkv", "size": 100, "is_dir": false}}}})
			return
		}
		w.WriteHeader(404)
	}))
	defer olAuthSrv.Close()
	olDrv := NewOpenListDriver(store.StorageConfig{Host: olAuthSrv.URL, Username: "admin", Password: "pw", RootPath: "/"})
	olItems, err := olDrv.List(context.Background(), "/")
	if err != nil || len(olItems) != 1 || loginCalls != 1 {
		t.Fatalf("openlist login list failed: items=%+v err=%v logins=%d", olItems, err, loginCalls)
	}

	// Pan123Driver clientID+clientSecret token exchange + recursive directory ID resolution: /Movies/2026
	p123Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/access_token" {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"accessToken": "p123_tok"}})
			return
		}
		pid := r.URL.Query().Get("parentFileId")
		switch pid {
		case "0":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"lastFileId": -1, "fileList": []map[string]any{{"fileId": 11, "filename": "Movies", "type": 1}}}})
		case "11":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"lastFileId": -1, "fileList": []map[string]any{{"fileId": 22, "filename": "2026", "type": 1}}}})
		case "22":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"lastFileId": -1, "fileList": []map[string]any{{"fileId": 33, "filename": "Dune.mkv", "type": 0, "size": 2048}}}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer p123Srv.Close()
	p123 := NewPan123Driver(store.StorageConfig{
		Host:     p123Srv.URL,
		RootPath: "/",
		Extra:    map[string]any{"client_id": "cid", "client_secret": "csec"},
	})
	items, err := p123.List(context.Background(), "/Movies/2026")
	if err != nil || len(items) != 1 || items[0].Name != "Dune.mkv" || items[0].FileID != "33" {
		t.Fatalf("pan123 recursive list failed: %+v err=%v", items, err)
	}

	// GuangyaDriver sends W3C traceparent header and falls back to vod download url.
	var sawTrace string
	gySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawTrace = r.Header.Get("traceparent")
		if r.URL.Path == "/openapi/v1/file/get_res_download_url" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"download_url": ""}})
			return
		}
		if r.URL.Path == "/openapi/v1/file/get_vod_download_url" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"download_url": "https://vod.guangya.example/play.m3u8"}})
			return
		}
		w.WriteHeader(404)
	}))
	defer gySrv.Close()
	gy := NewGuangyaDriver(store.StorageConfig{Host: gySrv.URL, Token: "gy_tok"})
	vodURL, _, err := gy.ResolveDirectURL(context.Background(), "/a.mkv", "fid_99")
	if err != nil || vodURL != "https://vod.guangya.example/play.m3u8" || !strings.HasPrefix(sawTrace, "00-") {
		t.Fatalf("guangya traceparent/vod failed: url=%s trace=%q err=%v", vodURL, sawTrace, err)
	}

	// WebDAV proxy mode resolves 302 CDN Location without following redirect.
	wdSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Location", "https://cdn.dav.example/real.mkv")
			w.WriteHeader(http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer wdSrv.Close()
	wd := NewWebDAVDriver(store.StorageConfig{Host: wdSrv.URL, RootPath: "/", Extra: map[string]any{"strm_mode": "proxy"}})
	cdnURL, _, err := wd.ResolveDirectURL(context.Background(), "/real.mkv", "")
	if err != nil || cdnURL != "https://cdn.dav.example/real.mkv" {
		t.Fatalf("webdav proxy resolve failed: %s err=%v", cdnURL, err)
	}

	// AuthSessionManager creates and polls session cleanly.
	mgr := NewAuthSessionManager()
	sess := mgr.Start("pan123_oauth", "我的123")
	if sess.ID == "" || sess.Status != "pending" {
		t.Fatalf("unexpected QR session: %+v", sess)
	}
	polled, ok := mgr.Poll(sess.ID)
	if !ok || polled.ID != sess.ID {
		t.Fatalf("poll QR session failed: ok=%v", ok)
	}
}

func TestRound8StorageHardening(t *testing.T) {
	// 1. ValidateSafeFilename & ValidateRemovePaths
	if err := ValidateSafeFilename("bad:name.mkv"); err == nil {
		t.Fatalf("expected illegal char rejected")
	}
	if err := ValidateSafeFilename("good.name.mkv"); err != nil {
		t.Fatalf("unexpected error for valid name: %v", err)
	}
	if err := ValidateRemovePaths([]string{"/"}); err == nil {
		t.Fatalf("expected root remove rejected")
	}

	// 2. OpenList HTTP 200 with business code != 200 must return error even when out == nil
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/fs/mkdir":
			_, _ = w.Write([]byte(`{"code":403,"message":"permission denied"}`))
		case "/api/fs/list":
			var req struct {
				Page int `json:"page"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Page == 1 {
				_, _ = w.Write([]byte(`{"code":200,"data":{"total":2,"content":[{"name":"a.mkv","is_dir":false,"size":10}]}}`))
			} else {
				_, _ = w.Write([]byte(`{"code":200,"data":{"total":2,"content":[{"name":"b.mkv","is_dir":false,"size":20}]}}`))
			}
		}
	}))
	defer srv.Close()
	ol := NewOpenListDriver(store.StorageConfig{Host: srv.URL, Token: "tok", RootPath: "/"})
	if err := ol.Mkdir(context.Background(), "/newdir"); err == nil {
		t.Fatalf("expected OpenList business error 403 to fail Mkdir")
	}
	// OpenList pagination must not break early when page size < perPage if len(out) < Total
	items, err := ol.List(context.Background(), "/")
	if err != nil || len(items) != 2 {
		t.Fatalf("expected 2 paginated items, got len=%d err=%v", len(items), err)
	}

	// 3. Equivalent root paths must be blocked by ValidateRemovePaths (V2R7-01)
	for _, rootLike := range []string{"/", "/.", "/./", "///", "  /./  "} {
		if err := ValidateRemovePaths([]string{rootLike}); err == nil {
			t.Fatalf("expected equivalent root path %q rejected by ValidateRemovePaths", rootLike)
		}
	}

	// 4. LocalDriver with mountGuard=true and empty mountFile must fail-closed (V2R7-08)
	tmpDir := t.TempDir()
	ld := NewLocalDriver(tmpDir, true, "")
	if _, err := ld.Ping(context.Background()); err == nil {
		t.Fatalf("expected Ping fail-closed when mountGuard=true and mountFile empty")
	}
	if _, _, err := ld.ResolveDirectURL(context.Background(), "/a.mkv", ""); err == nil {
		t.Fatalf("expected ResolveDirectURL fail-closed when mountGuard=true and mountFile empty")
	}

	// 5. LocalDriver mountFile="." must fail-closed; WriteStream "/" must be rejected
	ldDot := NewLocalDriver(tmpDir, true, ".")
	if _, err := ldDot.Ping(context.Background()); err == nil {
		t.Fatalf("expected Ping fail-closed when mountFile is '.'")
	}
	ldPlain := NewLocalDriver(tmpDir, false, "")
	if _, err := ldPlain.WriteStream(context.Background(), "/", 3, strings.NewReader("abc"), true); err == nil {
		t.Fatalf("expected WriteStream '/' rejected")
	}

	// 6. Pan123 trashed filtering & pagination must NOT stop early when page size < 100
	p123Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/file/list" {
			http.NotFound(w, r)
			return
		}
		lastID := r.URL.Query().Get("lastFileId")
		if lastID == "" {
			_, _ = w.Write([]byte(`{"code":0,"data":{"lastFileId":101,"fileList":[{"fileId":100,"filename":"keep1.mkv","type":0,"trashed":0,"size":10},{"fileId":101,"filename":"deleted.mkv","type":0,"trashed":1,"size":10}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"lastFileId":-1,"fileList":[{"fileId":102,"filename":"keep2.mkv","type":0,"trashed":0,"size":20}]}}`))
	}))
	defer p123Srv.Close()
	p123 := NewPan123Driver(store.StorageConfig{Host: p123Srv.URL, Token: "tok", RootPath: "/"})
	got, err := p123.List(context.Background(), "/")
	if err != nil || len(got) != 2 || got[0].Name != "keep1.mkv" || got[1].Name != "keep2.mkv" {
		t.Fatalf("unexpected Pan123 list result (trashed/pagination): %+v err=%v", got, err)
	}
}

func TestNight4WebDAVStreamingAndStat(t *testing.T) {
	// 1. Streaming >4.5 MiB multistatus XML response parses all entries beyond old 4 MiB truncation.
	const totalEntries = 3000
	pad := strings.Repeat("a", 1400) // ~1.5 KiB per response -> >4.5 MiB total
	var bigBody strings.Builder
	bigBody.Grow(totalEntries * 1650)
	bigBody.WriteString(`<?xml version="1.0" encoding="utf-8"?><D:multistatus xmlns:D="DAV:">`)
	bigBody.WriteString(`<D:response><D:href>/dav/movies/</D:href><D:propstat><D:prop><D:resourcetype><D:collection/></D:resourcetype></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>`)
	for i := 0; i < totalEntries; i++ {
		fmt.Fprintf(&bigBody,
			`<D:response><!-- %s --><D:href>/dav/movies/Movie_%04d.mkv</D:href><D:propstat><D:prop><D:displayname>Movie_%04d.mkv</D:displayname><D:getcontentlength>%d</D:getcontentlength><D:getlastmodified>Mon, 28 Dec 2026 00:00:00 GMT</D:getlastmodified><D:resourcetype/></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>`,
			pad, i, i, 1024+i,
		)
	}
	bigBody.WriteString(`</D:multistatus>`)
	if bigBody.Len() <= 4<<20 {
		t.Fatalf("expected payload >4 MiB, got %d bytes", bigBody.Len())
	}

	var sawDepth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "PROPFIND" && r.URL.Path == "/dav/movies":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = w.Write([]byte(bigBody.String()))
		case r.Method == "PROPFIND" && r.URL.Path == "/dav/html":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<html><body>login required</body></html>`))
		case r.Method == "PROPFIND" && r.URL.Path == "/dav/folder":
			sawDepth = r.Header.Get("Depth")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = w.Write([]byte(`<?xml version="1.0"?><D:multistatus xmlns:D="DAV:"><D:response><D:href>/dav/folder/</D:href><D:propstat><D:prop><D:resourcetype><D:collection/></D:resourcetype><D:getlastmodified>Mon, 28 Dec 2026 00:00:00 GMT</D:getlastmodified></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response></D:multistatus>`))
		case r.Method == "PROPFIND" && r.URL.Path == "/dav/file.mkv":
			sawDepth = r.Header.Get("Depth")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = w.Write([]byte(`<?xml version="1.0"?><D:multistatus xmlns:D="DAV:"><D:response><D:href>/dav/file.mkv</D:href><D:propstat><D:prop><D:getcontentlength>4096</D:getcontentlength><D:getlastmodified>Mon, 28 Dec 2026 00:00:00 GMT</D:getlastmodified><D:resourcetype/></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response></D:multistatus>`))
		case r.Method == "PROPFIND" && r.URL.Path == "/dav/no-propfind.mkv":
			w.WriteHeader(http.StatusMethodNotAllowed)
		case r.Method == http.MethodHead && r.URL.Path == "/dav/no-propfind.mkv":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	wd := NewWebDAVDriver(store.StorageConfig{Host: srv.URL + "/dav", RootPath: "/"})
	entries, err := wd.List(context.Background(), "/movies")
	if err != nil {
		t.Fatalf("streaming List failed: %v", err)
	}
	if len(entries) != totalEntries {
		t.Fatalf("expected %d entries from >4 MiB XML, got %d", totalEntries, len(entries))
	}
	if entries[totalEntries-1].Name != fmt.Sprintf("Movie_%04d.mkv", totalEntries-1) {
		t.Fatalf("unexpected last entry: %+v", entries[totalEntries-1])
	}

	// 2. HTTP 200 HTML page must error instead of returning an empty directory.
	if _, err := wd.List(context.Background(), "/html"); err == nil {
		t.Fatalf("expected error on non-multistatus HTTP 200 HTML response")
	}

	// 3. Stat uses PROPFIND Depth: 0 to distinguish dir vs file.
	dirStat, err := wd.Stat(context.Background(), "/folder")
	if err != nil || sawDepth != "0" || !dirStat.IsDir || dirStat.Kind != "folder" {
		t.Fatalf("expected directory stat with Depth:0, got %+v depth=%q err=%v", dirStat, sawDepth, err)
	}
	fileStat, err := wd.Stat(context.Background(), "/file.mkv")
	if err != nil || sawDepth != "0" || fileStat.IsDir || fileStat.SizeByte != 4096 || fileStat.MtimeNs == 0 {
		t.Fatalf("expected file stat 4096B with mtime, got %+v depth=%q err=%v", fileStat, sawDepth, err)
	}

	// 4. Stat falls back to HEAD on 405 and clamps negative ContentLength to 0.
	headStat, err := wd.Stat(context.Background(), "/no-propfind.mkv")
	if err != nil || headStat.IsDir || headStat.SizeByte < 0 {
		t.Fatalf("expected HEAD fallback stat with non-negative size, got %+v err=%v", headStat, err)
	}
}

func TestNASRound1OpenListFieldsStrictEscapeAndNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/fs/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"data": map[string]any{
					"total": 1,
					"content": []map[string]any{
						{"name": "A & B + [4K].mkv", "size": 2048, "is_dir": false, "modified": "12/12/2026 21:42:26", "thumb": "https://img.example/t.jpg"},
					},
				},
			})
		case "/api/fs/get":
			var req struct {
				Path string `json:"path"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if strings.Contains(req.Path, "missing") {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 500, "message": "object not found"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"data": map[string]any{"name": "A & B + [4K].mkv", "size": 2048, "modified": "12/12/2026 21:42:26", "thumb": "https://img.example/t.jpg", "raw_url": "https://cdn.example/video.mkv"},
			})
		}
	}))
	defer srv.Close()

	ol := NewOpenListDriver(store.StorageConfig{Host: srv.URL, Token: "tok", RootPath: "/"})
	items, err := ol.List(context.Background(), "/")
	if err != nil || len(items) != 1 || items[0].ThumbURL != "https://img.example/t.jpg" || items[0].MtimeNs == 0 {
		t.Fatalf("expected thumb & parsed non-ISO mtime from OpenList v4.2, got %+v err=%v", items, err)
	}
	st, err := ol.Stat(context.Background(), "/A & B + [4K].mkv")
	if err != nil || st.ThumbURL != "https://img.example/t.jpg" || st.MtimeNs == 0 {
		t.Fatalf("expected Stat thumb & mtime, got %+v err=%v", st, err)
	}
	if _, _, err := ol.ResolveDirectURL(context.Background(), "/missing.mkv", ""); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for OpenList object not found, got %v", err)
	}
	if _, err := ol.Stat(context.Background(), "/missing.mkv"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for OpenList Stat missing, got %v", err)
	}
	dl := ol.DirectLinkURL("/dir/A & B + [4K].mkv")
	if strings.Contains(dl, "&") || strings.Contains(dl, "+") || !strings.Contains(dl, "%26") || !strings.Contains(dl, "%2B") {
		t.Fatalf("expected strict escaping for & and + in DirectLinkURL, got %s", dl)
	}
}

func TestNASRound5OpenListTransientRetryAndNoRetryOn400(t *testing.T) {
	var hits429 atomic.Int32
	var hits400 atomic.Int32
	var hitsBiz429 atomic.Int32
	var hitsVault179 atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Path string `json:"path"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req.Path {
		case "/retry-http-429":
			if hits429.Add(1) == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"code":429,"message":"too many requests"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"data": map[string]any{"total": 1, "content": []map[string]any{{"name": "ok.mkv", "is_dir": false, "size": 10}}},
			})
		case "/retry-biz-429":
			if hitsBiz429.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 500, "message": "API rate limit exceeded"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"data": map[string]any{"total": 1, "content": []map[string]any{{"name": "ok2.mkv", "is_dir": false, "size": 10}}},
			})
		case "/no-retry-400":
			hits400.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 400, "message": "password is incorrect"})
		case "/no-retry-vault-179":
			hitsVault179.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 500, "message": "list files failed: code=179 msg=保险箱token无效"})
		}
	}))
	defer srv.Close()

	ol := NewOpenListDriver(store.StorageConfig{Host: srv.URL, Token: "tok", RootPath: "/"})
	items, err := ol.List(context.Background(), "/retry-http-429")
	if err != nil || len(items) != 1 || hits429.Load() != 2 {
		t.Fatalf("expected HTTP 429 retry to succeed on 2nd call, items=%d hits=%d err=%v", len(items), hits429.Load(), err)
	}
	items2, err := ol.List(context.Background(), "/retry-biz-429")
	if err != nil || len(items2) != 1 || hitsBiz429.Load() != 2 {
		t.Fatalf("expected business rate limit retry to succeed on 2nd call, items=%d hits=%d err=%v", len(items2), hitsBiz429.Load(), err)
	}
	if _, err := ol.List(context.Background(), "/no-retry-400"); err == nil || hits400.Load() != 1 {
		t.Fatalf("expected 400 password error NOT retried, hits=%d err=%v", hits400.Load(), err)
	}
	if _, err := ol.List(context.Background(), "/no-retry-vault-179"); err == nil || hitsVault179.Load() != 1 {
		t.Fatalf("expected vault code=179 error NOT retried, hits=%d err=%v", hitsVault179.Load(), err)
	}
}
