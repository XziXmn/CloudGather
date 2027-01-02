package api

import (
	"path/filepath"
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestPhase2ValidateMirrorBothSubscriptionInput(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "mirror.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, dir, nil)
	st1, _ := db.SaveStorage(store.Storage{Name: "123", DriverType: "pan123", Enabled: true})
	st2, _ := db.SaveStorage(store.Storage{Name: "gy", DriverType: "guangya", Enabled: true})

	// 1. mirror_both missing secondary storage/path -> error
	s1 := store.Subscription{Title: "A", PrimaryStorageID: st1.ID, PrimaryDstPath: "/a", RoutingPolicy: "mirror_both"}
	if err := srv.validateSubscriptionInput(&s1); err == nil {
		t.Fatalf("expected error when mirror_both lacks secondary storage/path")
	}

	// 2. secondaryStorageId == primaryStorageId -> error
	s2 := store.Subscription{Title: "A", PrimaryStorageID: st1.ID, PrimaryDstPath: "/a", SecondaryStorageID: st1.ID, SecondaryDstPath: "/b", RoutingPolicy: "mirror_both"}
	if err := srv.validateSubscriptionInput(&s2); err == nil {
		t.Fatalf("expected error when secondaryStorageId == primaryStorageId")
	}

	// 3. valid mirror_both passes
	s3 := store.Subscription{Title: "A", PrimaryStorageID: st1.ID, PrimaryDstPath: "/a", SecondaryStorageID: st2.ID, SecondaryDstPath: "/b", RoutingPolicy: "mirror_both"}
	if err := srv.validateSubscriptionInput(&s3); err != nil {
		t.Fatalf("expected valid mirror_both to pass, got %v", err)
	}
}
