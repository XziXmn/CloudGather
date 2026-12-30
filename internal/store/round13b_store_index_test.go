package store

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRound13BIndexesAndAuditQueryPlanAndBatchedPrune(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "r13b_store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. Hot indexes exist.
	for _, idx := range []string{"idx_file_states_fid", "idx_file_states_rel", "idx_audit_created_asc"} {
		var name string
		if err := db.sql.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&name); err != nil {
			t.Fatalf("missing index %s: %v", idx, err)
		}
	}

	// 2. ListAuditLogs query plan should NOT use Temp B-Tree for ORDER BY.
	rows, err := db.sql.Query(`EXPLAIN QUERY PLAN SELECT a.id,a.actor,a.actor_kind,a.scope,a.action,a.undo_id,a.undone,a.created_at,COALESCE(u.payload_json,'')
		FROM audit_logs a LEFT JOIN undo_journal u ON a.undo_id = u.id
		ORDER BY a.created_at DESC, a.rowid DESC LIMIT 50`)
	if err != nil {
		t.Fatal(err)
	}
	var plans []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if serr := rows.Scan(&id, &parent, &notused, &detail); serr != nil {
			_ = rows.Close()
			t.Fatal(serr)
		}
		plans = append(plans, detail)
	}
	_ = rows.Close()
	joined := strings.Join(plans, " | ")
	if strings.Contains(strings.ToUpper(joined), "TEMP B-TREE FOR ORDER BY") {
		t.Fatalf("unexpected TEMP B-TREE FOR ORDER BY in plan: %s", joined)
	}

	// 3. Same-second audit rows preserve reverse insertion order.
	sameTS := time.Now().UTC().Format(time.RFC3339)
	for i := 1; i <= 3; i++ {
		if _, err := db.sql.Exec(
			`INSERT INTO audit_logs(id,actor,actor_kind,scope,action,undo_id,undone,created_at) VALUES(?,?,?,?,?,?,0,?)`,
			fmt.Sprintf("au_r13b_%d", i), "me", "human", "test", fmt.Sprintf("act_%d", i), "", sameTS,
		); err != nil {
			t.Fatal(err)
		}
	}
	items, err := db.ListAuditLogs(3)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || items[0].Action != "act_3" || items[2].Action != "act_1" {
		t.Fatalf("expected reverse order act_3..act_1, got %+v", items)
	}

	// 4. Batched PruneOldRecords trims old undo payload and excess subscription_history.
	oldTS := time.Now().UTC().AddDate(0, 0, -10).Format(time.RFC3339)
	if _, err := db.sql.Exec(`INSERT INTO undo_journal(id,operation_id,actor,payload_json,undone_at,created_at) VALUES('u_old','op','me','{"a":1}','',?)`, oldTS); err != nil {
		t.Fatal(err)
	}
	db.PruneOldRecords()
	var payload string
	if err := db.sql.QueryRow(`SELECT payload_json FROM undo_journal WHERE id='u_old'`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if payload != "{}" {
		t.Fatalf("expected old undo payload cleared to '{}', got %q", payload)
	}
}
