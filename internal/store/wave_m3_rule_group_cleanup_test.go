package store

import (
	"path/filepath"
	"testing"
)

func TestWaveM3_DeleteFilterRuleGroupCleansDefaultSubscribeConfigs(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "cirro.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	g1, err := db.SaveFilterRuleGroup(FilterRuleGroup{Name: "G1", RuleString: "4K"})
	if err != nil {
		t.Fatal(err)
	}
	g2, err := db.SaveFilterRuleGroup(FilterRuleGroup{Name: "G2", RuleString: "HDR"})
	if err != nil {
		t.Fatal(err)
	}
	st, err := db.SaveStorage(Storage{Name: "S", DriverType: "local", Enabled: true, Config: StorageConfig{RootPath: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	subItem, err := db.SaveSubscription(Subscription{
		Title:            "Show",
		MediaType:        "tv",
		PrimaryStorageID: st.ID,
		PrimaryDstPath:   "/",
		FilterGroupIDs:   []string{g1.ID, g2.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveDefaultSubscribeConfigs(map[string]DefaultSubscribeConfig{
		"tv": {PrimaryStorageID: st.ID, PrimaryDstPath: "/", FilterGroupIDs: []string{g1.ID, g2.ID}},
	}); err != nil {
		t.Fatal(err)
	}

	if err := db.DeleteFilterRuleGroup(g1.ID); err != nil {
		t.Fatal(err)
	}
	gotSub, err := db.GetSubscription(subItem.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotSub.FilterGroupIDs) != 1 || gotSub.FilterGroupIDs[0] != g2.ID {
		t.Fatalf("expected subscription filter groups [%s], got %+v", g2.ID, gotSub.FilterGroupIDs)
	}
	defs, err := db.GetDefaultSubscribeConfigs()
	if err != nil {
		t.Fatal(err)
	}
	if got := defs["tv"].FilterGroupIDs; len(got) != 1 || got[0] != g2.ID {
		t.Fatalf("expected default template filter groups [%s], got %+v", g2.ID, got)
	}
}
