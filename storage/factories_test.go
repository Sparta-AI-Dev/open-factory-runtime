package storage

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestFactoryRegistryPersistence(t *testing.T) {
	dir := t.TempDir()
	state := Config{Path: filepath.Join(dir, "multi.db")}
	files := Config{Path: filepath.Join(dir, "files")}

	s, err := OpenMode(state, files, MultiScope, "cloud", true, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Acquire(t.Context(), state); err != nil {
		t.Fatal(err)
	}

	// Single-factory store must reject opening a multi-factory deployment and vice versa.
	if wrong, err := OpenMode(state, files, "single-factory", "cloud", false, true); err == nil {
		wrong.Close()
		t.Fatal("accepted single-factory scope on multi-factory deployment")
	}

	rec, err := s.SaveFactory(FactoryRecord{
		Repository: "github/org/billing",
		Factory:    "billing",
		Ref:        "main",
		Revision:   strings.Repeat("a", 40),
		Digest:     "dig-1",
		Subdir:     ".factory",
		Enabled:    true,
	}, []byte(`{"Name":"billing"}`), &Write{Key: "k1", Hash: "h1", Actor: "admin"})
	if err != nil || !rec.Enabled || rec.Repository != "github/org/billing" {
		t.Fatalf("save failed: %+v err=%v", rec, err)
	}

	// Slug collision across different repositories must conflict.
	if _, err := s.SaveFactory(FactoryRecord{
		Repository: "github/org/other",
		Factory:    "billing",
		Digest:     "dig-2",
		Subdir:     ".factory",
		Enabled:    true,
	}, []byte(`{"Name":"billing"}`), nil); err != Conflict {
		t.Fatalf("expected conflict on duplicate factory slug, got %v", err)
	}

	// Idempotency receipt must replay cleanly in MultiScope.
	raw, err := s.ReplayRaw(&Write{Key: "k1", Hash: "h1"})
	if err != nil || !strings.Contains(string(raw), "github/org/billing") {
		t.Fatalf("replay failed: %s err=%v", raw, err)
	}

	// Reopen store to verify SQL persistence across restarts.
	s.Close()
	s, err = OpenMode(state, files, MultiScope, "cloud", false, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Acquire(t.Context(), state); err != nil {
		t.Fatal(err)
	}

	recs, defs, err := s.LoadEnabledFactories()
	if err != nil || len(recs) != 1 || string(defs[0]) != `{"Name":"billing"}` {
		t.Fatalf("reload failed: %+v err=%v", recs, err)
	}

	// MultiScope queue selection hits covering index and scopes runs per repository.
	r1 := &Run{Factory: "github/org/billing", Prompt: "p1"}
	r2 := &Run{Factory: "github/org/orders", Prompt: "p2"}
	if ok, err := s.Create(r1, "d1"); !ok || err != nil {
		t.Fatalf("create r1: %v", err)
	}
	if ok, err := s.Create(r2, "d1"); !ok || err != nil {
		t.Fatalf("same delivery in different factory scope should succeed: %v", err)
	}
	if ok, err := s.Create(&Run{Factory: "github/org/billing", Prompt: "dup"}, "d1"); ok || err != nil {
		t.Fatalf("duplicate delivery in same factory scope should be deduplicated: ok=%v err=%v", ok, err)
	}
	ids, err := s.IDs("queued", 4, 0)
	if err != nil || len(ids) != 2 {
		t.Fatalf("multi-scope IDs: %v err=%v", ids, err)
	}
	var id, parent, unused int
	var detail string
	if err := s.DB.QueryRow("EXPLAIN QUERY PLAN "+serviceReadyQuery, "queued", 4).Scan(&id, &parent, &unused, &detail); err != nil || !strings.Contains(detail, "COVERING INDEX ofr_service_ready") {
		t.Fatalf("expected covering index ofr_service_ready, got %q err=%v", detail, err)
	}

	// Soft disable preserves history and removes from enabled list.
	if _, err := s.DisableFactory("billing", &Write{Actor: "ops"}); err != nil {
		t.Fatal(err)
	}
	recs, _, err = s.LoadEnabledFactories()
	if err != nil || len(recs) != 0 {
		t.Fatalf("expected 0 enabled factories after disable, got %d err=%v", len(recs), err)
	}
	// Verify factory audit events captured both sync and disable with actors.
	events, err := s.FactoryEvents("github/org/billing")
	if err != nil || len(events) != 2 || events[0].Action != "sync" || events[0].Actor != "admin" || events[1].Action != "disable" || events[1].Actor != "ops" {
		t.Fatalf("unexpected factory audit events: %+v err=%v", events, err)
	}
	// Single-factory PageScope must never leak runs from another scope.
	singleDB, err := Open(Config{Type: "memory"}, Config{Type: "memory"}, "factory-a", true)
	if err != nil {
		t.Fatal(err)
	}
	defer singleDB.Close()
	if _, err := singleDB.Create(&Run{Prompt: "a"}, ""); err != nil {
		t.Fatal(err)
	}
	otherRows, err := singleDB.PageScope("factory-b", "", 10)
	if err != nil || len(otherRows) != 0 {
		t.Fatalf("single-factory PageScope leaked rows: %+v err=%v", otherRows, err)
	}
}
