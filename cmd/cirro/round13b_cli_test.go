package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRound13BCLIHelpers(t *testing.T) {
	u1, err := parseHealthcheckURL("http://127.0.0.1:8086/api/v2/health")
	if err != nil || u1 != "http://127.0.0.1:8086/api/v2/health" {
		t.Fatalf("expected no double suffix, got %q err=%v", u1, err)
	}
	u2, err := parseHealthcheckURL("http://127.0.0.1:8086/api/v2/health/")
	if err != nil || u2 != "http://127.0.0.1:8086/api/v2/health" {
		t.Fatalf("expected normalized health url, got %q err=%v", u2, err)
	}
	u3, err := parseHealthcheckURL("http://127.0.0.1:8086")
	if err != nil || u3 != "http://127.0.0.1:8086/api/v2/health" {
		t.Fatalf("expected appended health path, got %q err=%v", u3, err)
	}

	if !hasTrailingCLIFlag([]string{"pipeline.run", "--sync"}) {
		t.Fatal("expected trailing --sync flag detected")
	}
	if hasTrailingCLIFlag([]string{"pipeline.run", `{"id":"p1"}`}) {
		t.Fatal("JSON payload must not trigger trailing flag error")
	}

	got := string(applyCLIPipelineSyncDefault("pipeline.run", json.RawMessage(`{"id":"p1"}`), false))
	if !strings.Contains(got, `"sync":true`) {
		t.Fatalf("expected default sync:true for pipeline.run, got %s", got)
	}
	gotFalse := string(applyCLIPipelineSyncDefault("pipeline.run", json.RawMessage(`{"id":"p1","sync":false}`), false))
	if !strings.Contains(gotFalse, `"sync":false`) {
		t.Fatalf("expected explicit sync:false respected when --sync not passed, got %s", gotFalse)
	}
	gotForce := string(applyCLIPipelineSyncDefault("pipeline.run", json.RawMessage(`{"id":"p1","sync":false}`), true))
	if !strings.Contains(gotForce, `"sync":true`) {
		t.Fatalf("expected --sync flag to override sync:false, got %s", gotForce)
	}
}
