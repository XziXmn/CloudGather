package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestAIMCPToolsPermissionsResourcesAndNFOPatchUndo(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "ai_mcp_ops.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mediaDir := filepath.Join(dir, "media")
	if err := os.MkdirAll(mediaDir, 0755); err != nil {
		t.Fatal(err)
	}
	nfoPath := filepath.Join(mediaDir, "movie.nfo")
	origNFO := `<?xml version="1.0" encoding="utf-8"?><movie><title>Old Title</title><plot>Old plot.</plot></movie>`
	if err := os.WriteFile(nfoPath, []byte(origNFO), 0644); err != nil {
		t.Fatal(err)
	}
	lockedNFOPath := filepath.Join(mediaDir, "locked.nfo")
	if err := os.WriteFile(lockedNFOPath, []byte(`<?xml version="1.0" encoding="utf-8"?><movie><title>Keep</title><lockdata>true</lockdata></movie>`), 0644); err != nil {
		t.Fatal(err)
	}

	st, err := db.SaveStorage(store.Storage{ID: "local-test", Name: "本地测试", DriverType: "local", RootPath: mediaDir, Config: store.StorageConfig{RootPath: mediaDir}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, _ := json.Marshal(body)
		content := "测试中文剧情简介"
		if strings.Contains(string(raw), "title") && strings.Contains(string(raw), "originalTitle") {
			content = `{"title":"星际穿越","originalTitle":"Interstellar","year":"2014","mediaType":"movie"}`
		} else if strings.Contains(string(raw), "decision") {
			content = `{"decision":"reject","confidence":0.9,"reason":"不符合偏好"}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": content}},
			},
		})
	}))
	defer aiSrv.Close()

	sys := store.DefaultSystemSettings()
	sys.MetaAIBaseURL = aiSrv.URL + "/v1"
	sys.MetaAIAPIKey = "sk-mcp-secret"
	sys.MetaAIModel = "gpt-4o-mini"
	sys.MetaAIUseProxy = false
	sys.MetaAITranslateEnabled = true
	if err := db.SaveSystemSettings(sys); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(db, dir, nil)
	ctx := context.Background()

	readAI := bus.Principal{ID: "ai_r", Name: "ReadAI", Kind: "ai", Perms: []string{bus.PermRead}}
	fullAI := bus.Principal{ID: "ai_f", Name: "FullAI", Kind: "ai", Perms: []string{bus.PermRead, bus.PermRun, bus.PermConfig, bus.PermClean}}

	// 1. ai.status masks key
	rawStatus, err := srv.Bus.Call(ctx, readAI, "ai.status", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("ai.status failed: %v", err)
	}
	statusBytes, _ := json.Marshal(rawStatus)
	if strings.Contains(string(statusBytes), "sk-mcp-secret") || !strings.Contains(string(statusBytes), `"configured":true`) {
		t.Fatalf("unexpected ai.status payload: %s", string(statusBytes))
	}

	// 2. Permission check: readAI cannot call ai.translate or metadata.nfo_patch
	if _, err := srv.Bus.Call(ctx, readAI, "ai.translate", json.RawMessage(`{"text":"hello","kind":"plot"}`)); err == nil {
		t.Fatal("expected readAI denied for ai.translate")
	}
	if _, err := srv.Bus.Call(ctx, readAI, "metadata.nfo_patch", json.RawMessage(`{"storageId":"`+st.ID+`","path":"/movie.nfo","fields":{"title":"x"}}`)); err == nil {
		t.Fatal("expected readAI denied for metadata.nfo_patch")
	}

	// 3. fullAI can call ai.identify_media and ai.translate
	if _, err := srv.Bus.Call(ctx, fullAI, "ai.identify_media", json.RawMessage(`{"rawPath":"IS_4K.mkv","title":"IS","mediaType":"movie"}`)); err != nil {
		t.Fatalf("ai.identify_media failed: %v", err)
	}
	trRes, err := srv.Bus.Call(ctx, fullAI, "ai.translate", json.RawMessage(`{"text":"A great journey.","kind":"plot"}`))
	if err != nil || !strings.Contains(mustJSON(trRes), "测试中文剧情简介") {
		t.Fatalf("ai.translate failed: res=%v err=%v", trRes, err)
	}

	// 4. metadata.nfo_read blocks non-.nfo & traversal
	if _, err := srv.Bus.Call(ctx, readAI, "metadata.nfo_read", json.RawMessage(`{"storageId":"`+st.ID+`","path":"/secret.txt"}`)); err == nil {
		t.Fatal("expected non-.nfo rejected")
	}
	if _, err := srv.Bus.Call(ctx, readAI, "metadata.nfo_read", json.RawMessage(`{"storageId":"`+st.ID+`","path":"/../movie.nfo"}`)); err == nil {
		t.Fatal("expected traversal rejected")
	}
	rdRes, err := srv.Bus.Call(ctx, readAI, "metadata.nfo_read", json.RawMessage(`{"storageId":"`+st.ID+`","path":"/movie.nfo"}`))
	if err != nil || !strings.Contains(mustJSON(rdRes), "Old Title") {
		t.Fatalf("metadata.nfo_read failed: res=%v err=%v", rdRes, err)
	}

	// 5. metadata.nfo_patch respects lockdata and supports Undo
	if _, err := srv.Bus.Call(ctx, fullAI, "metadata.nfo_patch", json.RawMessage(`{"storageId":"`+st.ID+`","path":"/locked.nfo","fields":{"title":"Hacked"}}`)); err == nil {
		t.Fatal("expected locked.nfo rejected when respectLocks=true")
	}
	patchRes, err := srv.Bus.Call(ctx, fullAI, "metadata.nfo_patch", json.RawMessage(`{"storageId":"`+st.ID+`","path":"/movie.nfo","fields":{"title":"新标题"}}`))
	if err != nil {
		t.Fatalf("metadata.nfo_patch failed: %v", err)
	}
	afterPatch, _ := os.ReadFile(nfoPath)
	if !strings.Contains(string(afterPatch), "新标题") {
		t.Fatalf("expected patched title in movie.nfo, got %s", string(afterPatch))
	}
	pm, _ := patchRes.(map[string]any)
	auditID, _ := pm["auditId"].(string)
	if auditID == "" {
		t.Fatalf("expected auditId returned from metadata.nfo_patch, got %+v", pm)
	}
	if err := srv.Bus.Undo(ctx, fullAI, auditID); err != nil {
		t.Fatalf("undo metadata.nfo_patch failed: %v", err)
	}
	afterUndo, _ := os.ReadFile(nfoPath)
	if string(afterUndo) != origNFO {
		t.Fatalf("expected original NFO restored after undo, got %q", string(afterUndo))
	}

	// 6. MCP resource cirro://ai/status & prompt scrape_and_localize_directory
	resResp := srv.MCP.HandleRPC(ctx, readAI, []byte(`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"cirro://ai/status"}}`))
	if !strings.Contains(string(resResp), "gpt-4o-mini") || strings.Contains(string(resResp), "sk-mcp-secret") {
		t.Fatalf("unexpected cirro://ai/status response: %s", string(resResp))
	}
	promptResp := srv.MCP.HandleRPC(ctx, readAI, []byte(`{"jsonrpc":"2.0","id":2,"method":"prompts/get","params":{"name":"scrape_and_localize_directory"}}`))
	if !strings.Contains(string(promptResp), "metadata_nfo_patch") {
		t.Fatalf("unexpected scrape_and_localize_directory prompt: %s", string(promptResp))
	}

	// 7. metadata.zh runs directly via MCP tool using built-in AI
	zhRes, err := srv.Bus.Call(ctx, fullAI, "metadata.zh", json.RawMessage(`{"storageId":"`+st.ID+`","path":"/","translateTitle":false,"translatePlot":true,"translateGenre":false,"fallbackBangumi":false,"useAi":true}`))
	if err != nil || !strings.Contains(mustJSON(zhRes), `"updated":1`) {
		t.Fatalf("metadata.zh failed: res=%v err=%v", zhRes, err)
	}

	// 8. ai.review_candidate evaluates and rejects candidate when apply=true
	subItem, err := db.SaveSubscription(store.Subscription{Title: "测试剧", MediaType: "tv", SeasonNum: 1, PrimaryStorageID: st.ID, PrimaryDstPath: "/t", Status: "airing"})
	if err != nil {
		t.Fatal(err)
	}
	cand, _, err := db.UpsertSubscriptionCandidate(store.SubscriptionCandidate{SubscriptionID: subItem.ID, Origin: "gying", Kind: "share", Title: "预告片", URL: "https://www.123pan.com/s/test", Status: "needs_ai_review"})
	if err != nil {
		t.Fatal(err)
	}
	revRes, err := srv.Bus.Call(ctx, fullAI, "ai.review_candidate", json.RawMessage(`{"candidateId":"`+cand.ID+`","apply":true}`))
	if err != nil || !strings.Contains(mustJSON(revRes), `"applied":true`) {
		t.Fatalf("ai.review_candidate failed: res=%v err=%v", revRes, err)
	}
	updatedCand, _ := db.GetSubscriptionCandidate(cand.ID)
	if updatedCand.Status != "rejected" {
		t.Fatalf("expected candidate rejected, got %s", updatedCand.Status)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
