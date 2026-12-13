package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestObjectCommands(t *testing.T) {
	for _, tc := range []struct{ kind, exe, prefix string }{{"s3", "aws", "s3://test/ofr/run/"}, {"gcs", "gcloud", "gs://test/ofr/run/"}, {"azure-blob", "az", "https://test.blob.core.windows.net/artifacts/ofr/run/"}} {
		t.Run(tc.kind, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			t.Setenv("CAPTURE", filepath.Join(dir, "args"))
			path := filepath.Join(dir, tc.exe)
			if err := os.WriteFile(path, []byte("#!/bin/sh\necho \"$@\" > \"$CAPTURE\"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			s := Store{Artifacts: Config{Type: tc.kind, Bucket: "test", Account: "test", Container: "artifacts", Prefix: "ofr/"}}
			ref, e := s.Put(t.Context(), "run", "log", []byte("test"))
			if e != nil || !strings.HasPrefix(ref, tc.prefix) {
				t.Fatal(ref, e)
			}
			args, e := os.ReadFile(os.Getenv("CAPTURE"))
			if e != nil || !strings.Contains(string(args), "ofr/run/") {
				t.Fatal(string(args), e)
			}
			if e = os.Remove(path); e != nil {
				t.Fatal(e)
			}
			if ref, e = s.Put(t.Context(), "run", "log", nil); e == nil || ref != "" {
				t.Fatal("missing tool should fail")
			}
		})
	}
}

func TestCheckpointReadsAndExpiredDecision(t *testing.T) {
	db, err := Open(Config{Type: "memory"}, Config{Type: "memory"}, "test", true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	output := strings.Repeat("sample 🌱", 4096)
	r := &Run{Prompt: "private", Output: output, History: []string{"worker [design]: " + output}}
	if _, err := db.Create(r, ""); err != nil {
		t.Fatal(err)
	}
	r.Expires = 1
	if err := db.Save(r, "waiting", ""); err != nil {
		t.Fatal(err)
	}
	var body string
	if err := db.DB.QueryRow("SELECT body FROM ofr_segments WHERE run=$1", r.ID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if strings.Count(body, output) != 1 {
		t.Fatal("worker output should be stored once")
	}
	summary, err := db.Summary(r.ID)
	if err != nil || summary.Status != "waiting" || summary.History != nil || summary.Prompt != "" || summary.Output != "" {
		t.Fatal("summary loaded payload", err)
	}
	if db.Save(summary, "cancelled", "") == nil {
		t.Fatal("saved partial checkpoint")
	}
	full, err := db.Get(r.ID)
	if err != nil || full.Output != output || full.Prompt != r.Prompt {
		t.Fatal("checkpoint mismatch", err)
	}
	full.Expires = 0
	full.Write = &Write{Key: "late", Decision: "approve"}
	if err := db.Save(full, "queued", ""); err != Conflict {
		t.Fatal("accepted expired decision", err)
	}
	if _, err := db.Replay(full.Write); err == nil {
		t.Fatal("recorded expired decision")
	}
}

func queueFixture(t testing.TB) *Store {
	db, err := Open(Config{Type: "memory"}, Config{Type: "memory"}, "team", true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	// Invalid cursor JSON makes accidental deserialization fail.
	_, err = db.DB.Exec(`WITH RECURSIVE tasks(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM tasks WHERE i<10000)
 INSERT INTO ofr_runs SELECT printf('%05d',i),'team',NULL,'queued',0,'now','plan',0,'invalid' FROM tasks`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func BenchmarkQueueSelection(b *testing.B) {
	db := queueFixture(b)
	for b.Loop() {
		ids, err := db.IDs("queued", 4, 0)
		if err != nil || len(ids) != 4 {
			b.Fatal(ids, err)
		}
	}
}

func TestQueueSelection(t *testing.T) {
	db := queueFixture(t)
	ids, err := db.IDs("queued", 4, 0)
	if err != nil || strings.Join(ids, ",") != "00001,00002,00003,00004" {
		t.Fatal(ids, err)
	}
	var id, parent, unused int
	var detail string
	if err := db.DB.QueryRow("EXPLAIN QUERY PLAN "+readyQuery, "team", "queued", 4).Scan(&id, &parent, &unused, &detail); err != nil || !strings.Contains(detail, "COVERING INDEX ofr_ready") {
		t.Fatal(detail, err)
	}
}

func TestServiceStoreRejectsWrongFactory(t *testing.T) {
	dir := t.TempDir()
	state := Config{Path: filepath.Join(dir, "service.db")}
	files := Config{Path: filepath.Join(dir, "objects")}
	db, err := OpenMode(state, files, "factory-a", "demo", true, false)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	for _, create := range []bool{true, false} {
		if wrong, err := OpenMode(state, files, "factory-b", "demo", create, !create); err == nil {
			wrong.Close()
			t.Fatal("accepted another factory under an existing deployment")
		}
	}
	db, err = OpenMode(state, files, "factory-a", "demo", false, true)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
}
