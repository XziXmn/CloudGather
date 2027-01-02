package mcp

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestMCPSkill_InitializeResourcesAndZipBundle(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "mcp_skill.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := NewServer(bus.NewRegistry(db), db)
	p := bus.Principal{ID: "ai1", Name: "bot", Kind: "ai", Perms: []string{bus.PermRead}}

	// 1. initialize returns instructions mentioning cirro://skills/cirro-mcp.
	initRaw := srv.HandleRPC(context.Background(), p, []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	if !strings.Contains(string(initRaw), "cirro://skills/cirro-mcp") || !strings.Contains(string(initRaw), "/api/v2/mcp/skill") {
		t.Fatalf("expected initialize instructions to reference skill resource & HTTP URL, got %s", string(initRaw))
	}

	// 2. resources/list contains all 4 skill URIs.
	listRaw := srv.HandleRPC(context.Background(), p, []byte(`{"jsonrpc":"2.0","id":2,"method":"resources/list"}`))
	for _, spec := range SkillFiles() {
		if !strings.Contains(string(listRaw), spec.ResourceURI) {
			t.Fatalf("resources/list missing %s: %s", spec.ResourceURI, string(listRaw))
		}
	}

	// 3. resources/read returns raw text/markdown (not JSON-escaped string).
	readReq, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "resources/read",
		"params": map[string]string{"uri": SkillRootURI},
	})
	var readResp struct {
		Result struct {
			Contents []struct {
				URI      string `json:"uri"`
				MimeType string `json:"mimeType"`
				Text     string `json:"text"`
			} `json:"contents"`
		} `json:"result"`
	}
	if err := json.Unmarshal(srv.HandleRPC(context.Background(), p, readReq), &readResp); err != nil {
		t.Fatal(err)
	}
	if len(readResp.Result.Contents) != 1 || readResp.Result.Contents[0].MimeType != "text/markdown" {
		t.Fatalf("expected text/markdown skill content, got %+v", readResp.Result.Contents)
	}
	if !strings.HasPrefix(readResp.Result.Contents[0].Text, "---\nname: cirro-mcp") && !strings.HasPrefix(readResp.Result.Contents[0].Text, "---\r\nname: cirro-mcp") {
		t.Fatalf("expected raw markdown frontmatter, got prefix %q", readResp.Result.Contents[0].Text[:min(40, len(readResp.Result.Contents[0].Text))])
	}

	// 4. SkillFile blocks path traversal.
	if _, err := SkillFile("../server.go"); err == nil {
		t.Fatal("expected path traversal rejected by SkillFile")
	}

	// 5. SkillBundleZip contains all 4 files under cirro-mcp/.
	zb, err := SkillBundleZip()
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(zb), int64(len(zb)))
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, f := range zr.File {
		found[f.Name] = true
	}
	for _, spec := range SkillFiles() {
		want := SkillName + "/" + spec.RelPath
		if !found[want] {
			t.Fatalf("zip bundle missing %s (got=%v)", want, found)
		}
	}
}

func TestMCPSkill_EmbeddedMatchesAgentsDir(t *testing.T) {
	agentsRoot := filepath.Join("..", "..", ".agents", "skills", "cirro-mcp")
	for _, spec := range SkillFiles() {
		want, err := os.ReadFile(filepath.Join(agentsRoot, filepath.FromSlash(spec.RelPath)))
		if err != nil {
			t.Fatalf("read agents skill file %s: %v", spec.RelPath, err)
		}
		got, err := SkillFile(spec.RelPath)
		if err != nil {
			t.Fatalf("read embedded skill file %s: %v", spec.RelPath, err)
		}
		if !bytes.Equal(want, got) {
			t.Fatalf("embedded skill %s drifted from .agents/skills/cirro-mcp/%s", spec.RelPath, spec.RelPath)
		}
	}
}

func TestDockerignoreAllowsEmbeddedSkill(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", ".dockerignore"))
	if err != nil {
		t.Fatalf("read .dockerignore: %v", err)
	}
	lines := strings.Split(string(raw), "\n")
	mdIgnoreIdx := -1
	allowSkillIdx := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "*.md" {
			mdIgnoreIdx = i
		}
		if strings.HasPrefix(trimmed, "!internal/mcp/skilldata/") && strings.HasSuffix(trimmed, ".md") {
			allowSkillIdx = i
		}
	}
	if mdIgnoreIdx >= 0 && allowSkillIdx <= mdIgnoreIdx {
		t.Fatalf(".dockerignore ignores *.md at line %d without re-allowing internal/mcp/skilldata/**/*.md afterwards", mdIgnoreIdx+1)
	}
}

func TestMCPSkill_PromptsReferenceSkill(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "mcp_prompts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(bus.NewRegistry(db), db)
	p := bus.Principal{ID: "ai1", Name: "bot", Kind: "ai", Perms: []string{bus.PermRead}}
	for _, name := range []string{"diagnose_failed_runs", "organize_messy_directory", "audit_media_library", "review_subscription_candidates", "scrape_and_localize_directory"} {
		req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "prompts/get", "params": map[string]string{"name": name}})
		resp := string(srv.HandleRPC(context.Background(), p, req))
		if !strings.Contains(resp, "cirro://skills/cirro-mcp") || !strings.Contains(resp, "mcp_skill_get") {
			t.Fatalf("prompt %s missing skill reference: %s", name, resp)
		}
	}
}
