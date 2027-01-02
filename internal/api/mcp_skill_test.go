package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/mcp"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestMCPSkillHTTP_PublicReadOnlyDownloadAndGuards(t *testing.T) {
	srv, db, _ := newP5TestServer(t)
	sys, err := db.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	sys.AuthEnabled = true
	sys.AdminPassword = "strong-test-password"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	// 1. Default GET /api/v2/mcp/skill works unauthenticated and returns SKILL.md markdown.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/mcp/skill", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/markdown") {
		t.Fatalf("expected 200 text/markdown, got %d ct=%q body=%s", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	if rec.Header().Get("X-Cirro-Skill-Bundle") != "/api/v2/mcp/skill/bundle.zip" {
		t.Fatalf("expected X-Cirro-Skill-Bundle header, got %q", rec.Header().Get("X-Cirro-Skill-Bundle"))
	}
	if !strings.Contains(rec.Body.String(), "name: cirro-mcp") || !strings.Contains(rec.Body.String(), "1TB/月") {
		t.Fatalf("unexpected SKILL.md body: %s", rec.Body.String()[:min(160, rec.Body.Len())])
	}

	// 2. ?format=json returns manifest with all 4 files.
	jRec := httptest.NewRecorder()
	h.ServeHTTP(jRec, httptest.NewRequest(http.MethodGet, "/api/v2/mcp/skill?format=json", nil))
	if jRec.Code != http.StatusOK {
		t.Fatalf("expected 200 manifest, got %d %s", jRec.Code, jRec.Body.String())
	}
	var manifest struct {
		Name  string `json:"name"`
		Files []struct {
			RelPath string `json:"relPath"`
			HTTPURL string `json:"httpUrl"`
		} `json:"files"`
	}
	if err := json.Unmarshal(jRec.Body.Bytes(), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Name != mcp.SkillName || len(manifest.Files) != len(mcp.SkillFiles()) {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}

	// 3. /api/v2/mcp/skill/bundle.zip returns valid zip with all 4 markdown files.
	zRec := httptest.NewRecorder()
	h.ServeHTTP(zRec, httptest.NewRequest(http.MethodGet, "/api/v2/mcp/skill/bundle.zip", nil))
	if zRec.Code != http.StatusOK || !strings.Contains(zRec.Header().Get("Content-Type"), "application/zip") {
		t.Fatalf("expected 200 application/zip, got %d ct=%q", zRec.Code, zRec.Header().Get("Content-Type"))
	}
	zr, err := zip.NewReader(bytes.NewReader(zRec.Body.Bytes()), int64(zRec.Body.Len()))
	if err != nil || len(zr.File) != len(mcp.SkillFiles()) {
		t.Fatalf("invalid skill zip (files=%d err=%v)", len(zr.File), err)
	}

	// 4. Reference markdown download works.
	rRec := httptest.NewRecorder()
	h.ServeHTTP(rRec, httptest.NewRequest(http.MethodGet, "/api/v2/mcp/skill/references/media-and-strm.md", nil))
	if rRec.Code != http.StatusOK || !strings.Contains(rRec.Header().Get("Content-Type"), "text/markdown") {
		t.Fatalf("expected 200 reference markdown, got %d", rRec.Code)
	}

	// 5. Unauthenticated POST is rejected by auth middleware (401); authenticated POST returns 405; traversal returns 404.
	pRec := httptest.NewRecorder()
	h.ServeHTTP(pRec, httptest.NewRequest(http.MethodPost, "/api/v2/mcp/skill", nil))
	if pRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated POST, got %d", pRec.Code)
	}
	sid := srv.createSession()
	authPost := httptest.NewRequest(http.MethodPost, "/api/v2/mcp/skill", nil)
	authPost.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sid})
	apRec := httptest.NewRecorder()
	h.ServeHTTP(apRec, authPost)
	if apRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on authenticated POST, got %d", apRec.Code)
	}
	tRec := httptest.NewRecorder()
	h.ServeHTTP(tRec, httptest.NewRequest(http.MethodGet, "/api/v2/mcp/skill/references/../SKILL.md", nil))
	if tRec.Code != http.StatusNotFound && tRec.Code != http.StatusTemporaryRedirect {
		t.Fatalf("expected 404 or mux clean 307 on traversal, got %d", tRec.Code)
	}
	if tRec.Code == http.StatusTemporaryRedirect {
		loc := tRec.Header().Get("Location")
		fRec := httptest.NewRecorder()
		h.ServeHTTP(fRec, httptest.NewRequest(http.MethodGet, loc, nil))
		if fRec.Code != http.StatusNotFound {
			t.Fatalf("expected cleaned traversal target %q to return 404, got %d", loc, fRec.Code)
		}
	}
	nRec := httptest.NewRecorder()
	h.ServeHTTP(nRec, httptest.NewRequest(http.MethodGet, "/api/v2/mcp/skill/references/unknown.md", nil))
	if nRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on unknown reference, got %d", nRec.Code)
	}

	// 6. HEAD ?format=json must return headers with Content-Length > 0 and empty body.
	hRec := httptest.NewRecorder()
	h.ServeHTTP(hRec, httptest.NewRequest(http.MethodHead, "/api/v2/mcp/skill?format=json", nil))
	if hRec.Code != http.StatusOK || !strings.Contains(hRec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("expected HEAD 200 application/json, got %d ct=%q", hRec.Code, hRec.Header().Get("Content-Type"))
	}
	if hRec.Body.Len() != 0 {
		t.Fatalf("expected empty body on HEAD ?format=json, got %d bytes", hRec.Body.Len())
	}
	if hRec.Header().Get("Content-Length") == "" || hRec.Header().Get("Content-Length") == "0" {
		t.Fatalf("expected non-zero Content-Length on HEAD ?format=json, got %q", hRec.Header().Get("Content-Length"))
	}
}

func TestMCPSkillTool_CapabilitiesCheckinAndAIGuard(t *testing.T) {
	srv, db, _ := newP5TestServer(t)
	ai := bus.Principal{ID: "ai_test", Name: "bot", Kind: "ai", Perms: []string{bus.PermRead, bus.PermRun, bus.PermConfig}}

	// 1. mcp_skill_get tool supports default SKILL.md, references, manifest, and rejects traversal.
	raw, err := srv.Bus.Call(context.Background(), ai, "mcp.skill_get", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("mcp.skill_get default failed: %v", err)
	}
	m, ok := raw.(map[string]any)
	if !ok || !strings.Contains(m["content"].(string), "name: cirro-mcp") {
		t.Fatalf("unexpected mcp.skill_get output: %+v", raw)
	}
	rawRef, err := srv.Bus.Call(context.Background(), ai, "mcp.skill_get", json.RawMessage(`{"file":"references/cloud-and-workflows.md"}`))
	if err != nil || !strings.Contains(rawRef.(map[string]any)["content"].(string), "allowRealUpload = false") {
		t.Fatalf("expected updated cloud-and-workflows content via mcp.skill_get, got err=%v raw=%+v", err, rawRef)
	}
	rawMan, err := srv.Bus.Call(context.Background(), ai, "mcp.skill_get", json.RawMessage(`{"file":"manifest"}`))
	if err != nil || rawMan.(map[string]any)["name"] != mcp.SkillName {
		t.Fatalf("unexpected manifest output: err=%v raw=%+v", err, rawMan)
	}
	if _, err := srv.Bus.Call(context.Background(), ai, "mcp.skill_get", json.RawMessage(`{"file":"../secret"}`)); err == nil {
		t.Fatal("expected traversal rejected by mcp.skill_get")
	}

	// 2. storage.capabilities exposes live realUploadEnabled & uploadLimitNote for guangya and pan123.
	gySt := store.Storage{ID: "st_gy_cap", Name: "光鸭测试", DriverType: "guangya", Enabled: true, Config: store.StorageConfig{Extra: map[string]any{"auth_mode": "api_full"}}}
	if _, err := db.SaveStorage(gySt); err != nil {
		t.Fatal(err)
	}
	p123St := store.Storage{ID: "st_123_cap", Name: "123测试", DriverType: "pan123", Enabled: true, Config: store.StorageConfig{Extra: map[string]any{"auth_mode": "web"}}}
	if _, err := db.SaveStorage(p123St); err != nil {
		t.Fatal(err)
	}
	gyCapsRaw, err := srv.Bus.Call(context.Background(), ai, "storage.capabilities", json.RawMessage(`{"id":"st_gy_cap"}`))
	if err != nil {
		t.Fatal(err)
	}
	gyCapsBytes, _ := json.Marshal(gyCapsRaw)
	if !strings.Contains(string(gyCapsBytes), `"realUploadEnabled":true`) || !strings.Contains(string(gyCapsBytes), "1TB/月") {
		t.Fatalf("expected guangya realUploadEnabled=true + 1TB note, got %s", string(gyCapsBytes))
	}
	pCapsRaw, err := srv.Bus.Call(context.Background(), ai, "storage.capabilities", json.RawMessage(`{"id":"st_123_cap"}`))
	if err != nil {
		t.Fatal(err)
	}
	pCapsBytes, _ := json.Marshal(pCapsRaw)
	if !strings.Contains(string(pCapsBytes), `"realUploadEnabled":false`) {
		t.Fatalf("expected pan123 realUploadEnabled=false by default, got %s", string(pCapsBytes))
	}

	// 3. AI guard blocks enabling autoUnlock or raising maxUnlockPoints on zy4k.
	if err := validateSafePluginMapForAI(map[string]any{"autoUnlock": true}, map[string]any{"autoUnlock": false}); err == nil {
		t.Fatal("expected AI guard to block autoUnlock change")
	}
	if err := validateSafePluginMapForAI(map[string]any{"maxUnlockPoints": "99"}, map[string]any{"maxUnlockPoints": "5"}); err == nil {
		t.Fatal("expected AI guard to block maxUnlockPoints change")
	}

	// 4. sub.checkin_provider & HTTP /api/v2/subscriptions/providers/zy4k/checkin execute end-to-end against mock server.
	mockZy4k := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/zy-admin/admin-ajax.php" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			w.Header().Set("Content-Type", "application/json")
			if r.FormValue("action") == "zy_nonce" {
				_, _ = w.Write([]byte(`{"success":true,"data":{"nonce":"n1","auth_nonce":"a1"}}`))
				return
			}
			if r.FormValue("action") == "checkin" {
				_, _ = w.Write([]byte(`{"success":true,"data":{"points":12,"streak":3,"total_points":120,"message":"签到成功，获得 12 积分"}}`))
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer mockZy4k.Close()
	if err := db.SavePlugin("ext_src_zy4k", true, map[string]any{"baseUrl": mockZy4k.URL, "cookie": "sess=api_test"}); err != nil {
		t.Fatal(err)
	}
	ckRaw, err := srv.Bus.Call(context.Background(), ai, "sub.checkin_provider", json.RawMessage(`{"providerId":"zy4k"}`))
	if err != nil {
		t.Fatalf("sub.checkin_provider failed: %v", err)
	}
	ckBytes, _ := json.Marshal(ckRaw)
	if !strings.Contains(string(ckBytes), `"ok":true`) || !strings.Contains(string(ckBytes), `"totalPoints":120`) {
		t.Fatalf("unexpected sub.checkin_provider result: %s", string(ckBytes))
	}
	// HTTP endpoint also works.
	h := srv.Handler()
	req := httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/providers/zy4k/checkin", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("expected HTTP 200 checkin response, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestPluginSecretEndpointAndCookiePreview(t *testing.T) {
	srv, db, _ := newP5TestServer(t)
	sys, err := db.GetSystemSettings()
	if err != nil {
		t.Fatal(err)
	}
	sys.AuthEnabled = true
	sys.AdminPassword = "strong-test-password"
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}
	if err := db.SavePlugin("ext_src_zy4k", true, map[string]any{
		"baseUrl":  "https://www.zy4k.com",
		"username": "demo_user",
		"password": "SYNTHETIC_PASSWORD_VALUE",
		"cookie":   "SYNTHETIC_KEY=SYNTHETIC_COOKIE_VAL; second_k=second_val",
	}); err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	// 1. Unauthenticated access to /secret is blocked (401).
	uRec := httptest.NewRecorder()
	h.ServeHTTP(uRec, httptest.NewRequest(http.MethodGet, "/api/v2/plugins/ext_src_zy4k/secret?field=cookie", nil))
	if uRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated /secret, got %d", uRec.Code)
	}

	sid := srv.createSession()
	doAuth := func(method, target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sid})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 2. GET /api/v2/plugins hides raw secrets but exposes hasPassword, hasCookie, and redacted cookiePreview.
	lRec := doAuth(http.MethodGet, "/api/v2/plugins")
	if lRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v2/plugins failed: %d", lRec.Code)
	}
	body := lRec.Body.String()
	if strings.Contains(body, "SYNTHETIC_PASSWORD_VALUE") || strings.Contains(body, "SYNTHETIC_COOKIE_VAL") {
		t.Fatal("GET /api/v2/plugins leaked plaintext secret")
	}
	if !strings.Contains(body, `"cookiePreview":"SYNTHETIC_KEY=••••••（共 2 项）"`) {
		t.Fatalf("expected redacted cookiePreview in /api/v2/plugins, got: %s", body)
	}

	// 3. Authenticated human session can read password/cookie via /secret with no-store headers.
	pwRec := doAuth(http.MethodGet, "/api/v2/plugins/ext_src_zy4k/secret?field=password")
	if pwRec.Code != http.StatusOK || pwRec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(pwRec.Body.String(), "SYNTHETIC_PASSWORD_VALUE") {
		t.Fatalf("unexpected /secret password response: %d cc=%q body=%s", pwRec.Code, pwRec.Header().Get("Cache-Control"), pwRec.Body.String())
	}
	ckRec := doAuth(http.MethodGet, "/api/v2/plugins/ext_src_zy4k/secret?field=cookie")
	if ckRec.Code != http.StatusOK || !strings.Contains(ckRec.Body.String(), "SYNTHETIC_COOKIE_VAL") {
		t.Fatalf("unexpected /secret cookie response: %d body=%s", ckRec.Code, ckRec.Body.String())
	}

	// 4. Guards: disallowed plugin prefix, disallowed field, and non-GET methods.
	if c := doAuth(http.MethodGet, "/api/v2/plugins/ext_scrape/secret?field=password").Code; c != http.StatusBadRequest {
		t.Fatalf("expected 400 on non ext_src_ plugin, got %d", c)
	}
	if c := doAuth(http.MethodGet, "/api/v2/plugins/ext_src_zy4k/secret?field=username").Code; c != http.StatusBadRequest {
		t.Fatalf("expected 400 on disallowed field, got %d", c)
	}
	if c := doAuth(http.MethodPost, "/api/v2/plugins/ext_src_zy4k/secret?field=cookie").Code; c != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on POST /secret, got %d", c)
	}
}

func TestZy4kUnlockEndpointAndAIApprovalGuard(t *testing.T) {
	srv, db, _ := newP5TestServer(t)
	mockZy4k := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/zy-admin/admin-ajax.php" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			w.Header().Set("Content-Type", "application/json")
			if r.FormValue("action") == "zy_nonce" {
				_, _ = w.Write([]byte(`{"success":true,"data":{"nonce":"n1","auth_nonce":"a1"}}`))
				return
			}
			if r.FormValue("action") == "pan_unlock" && r.FormValue("post_id") == "999" {
				_, _ = w.Write([]byte(`{"success":true,"data":{"unlocked":true,"points":3,"balance":77,"url":"https://www.guangyapan.com/s/unlocked999","code":"ok99"}}`))
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer mockZy4k.Close()
	if err := db.SavePlugin("ext_src_zy4k", true, map[string]any{
		"baseUrl":    mockZy4k.URL,
		"cookie":     "sess=test_ck",
		"autoUnlock": false,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Human HTTP endpoint unlocks card 999 and returns revealed URL + balance.
	h := srv.Handler()
	req := httptest.NewRequest(http.MethodPost, "/api/v2/subscriptions/providers/zy4k/unlock", strings.NewReader(`{"panId":"999"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "unlocked999") || !strings.Contains(rec.Body.String(), `"balance":77`) {
		t.Fatalf("expected 200 unlock response, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 2. AI client cannot approve locked point candidate when autoUnlock=false.
	subRec, err := db.SaveSubscription(store.Subscription{
		Title:            "测试积分剧",
		MediaType:        "tv",
		PrimaryStorageID: "local-default",
		PrimaryDstPath:   "/tv",
		Status:           "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	cand, _, err := db.UpsertSubscriptionCandidate(store.SubscriptionCandidate{
		SubscriptionID: subRec.ID,
		Fingerprint:    "zy4k:locked:999",
		Origin:         "zy4k",
		OriginRef:      "zy4k:999",
		Kind:           "share_guangya",
		Title:          "测试积分剧 4K",
		URL:            "zy4k-locked://999?points=3",
		Status:         "pending_approval",
	})
	if err != nil {
		t.Fatal(err)
	}
	ai := bus.Principal{ID: "ai_guard_test", Name: "bot", Kind: "ai", Perms: []string{bus.PermRead, bus.PermRun}}
	if _, err := srv.Bus.Call(context.Background(), ai, "sub.approve_candidate", json.RawMessage(`{"candidateId":"`+cand.ID+`"}`)); err == nil {
		t.Fatal("expected AI approval of locked point candidate to be blocked when autoUnlock=false")
	}
}
