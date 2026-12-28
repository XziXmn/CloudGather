package bus

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestBusPermissionsAndUndo(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "bus.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	reg := NewRegistry(db)
	state := "before"

	reg.Register(Operation{
		ID:      "demo.mutate",
		Domain:  "demo",
		Summary: "修改演示状态",
		Perm:    PermConfig,
		Handler: func(ctx context.Context, p Principal, raw json.RawMessage) (any, error) {
			prev := state
			state = "after"
			aid, err := db.RecordAuditAndUndo(p.Name, p.Kind, "演示", "修改了状态", "demo.mutate", map[string]string{"prev": prev})
			return map[string]string{"auditId": aid, "state": state}, err
		},
	})
	reg.RegisterRollback("demo.mutate", func(ctx context.Context, p Principal, entry store.UndoEntry) error {
		var m map[string]string
		if err := json.Unmarshal([]byte(entry.PayloadJSON), &m); err != nil {
			return err
		}
		state = m["prev"]
		return nil
	})

	// Read-only AI principal must be rejected
	ro := Principal{ID: "ai1", Name: "ReadBot", Kind: "ai", Perms: []string{PermRead}}
	if _, err := reg.Call(context.Background(), ro, "demo.mutate", nil); err == nil || !strings.Contains(err.Error(), "权限不足") {
		t.Fatalf("expected 权限不足, got %v", err)
	}

	// Config-permitted AI principal succeeds & undo restores state
	cfgAI := Principal{ID: "ai2", Name: "CfgBot", Kind: "ai", Perms: []string{PermRead, PermConfig}}
	res, err := reg.Call(context.Background(), cfgAI, "demo.mutate", nil)
	if err != nil {
		t.Fatalf("expected mutate ok, got %v", err)
	}
	if state != "after" {
		t.Fatalf("expected state=after, got %s", state)
	}
	aid := res.(map[string]string)["auditId"]
	if err := reg.Undo(context.Background(), AdminPrincipal(), aid); err != nil {
		t.Fatalf("undo failed: %v", err)
	}
	if state != "before" {
		t.Fatalf("expected state restored to before, got %s", state)
	}
	// Second undo rejected
	if err := reg.Undo(context.Background(), AdminPrincipal(), aid); err == nil {
		t.Fatalf("expected double undo to fail")
	}

	// Registry.List returns registered operations cleanly
	ops := reg.List()
	if len(ops) != 1 || ops[0].ID != "demo.mutate" {
		t.Fatalf("unexpected Registry.List(): %+v", ops)
	}
}
