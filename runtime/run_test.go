package runtime_test

import (
	"context"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"github.com/Sparta-AI-Dev/open-factory-runtime/runtime"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func config(t *testing.T) runtime.Config {
	var cfg runtime.Config
	dir := t.TempDir()
	cfg.Storage.State.Path = filepath.Join(dir, "db")
	cfg.Storage.Artifacts.Path = dir
	return cfg
}
func TestResume(t *testing.T) {
	cfg := config(t)
	open := func() *runtime.Runtime {
		rt, e := runtime.New("../examples/workflows/human-approval", cfg)
		if e != nil {
			t.Fatal(e)
		}
		return rt
	}
	rt := open()
	r, e := rt.Run(t.Context(), runtime.Request{Prompt: "Design"})
	if e != nil || r.Status != "waiting" {
		t.Fatal(r, e)
	}
	rt.Close()
	rt = open()
	defer rt.Close()
	if _, e = rt.Resume(t.Context(), r.ID, "no"); e == nil {
		t.Fatal("invalid answer")
	}
	r, e = rt.Resume(t.Context(), r.ID, "revise")
	if e != nil || r.Status != "waiting" || r.Step != 2 {
		t.Fatal(r, e)
	}
	r, e = rt.Resume(t.Context(), r.ID, "approve")
	if e != nil || r.Status != "completed" || r.Step != 3 {
		t.Fatal(r, e)
	}
	if _, e = rt.Resume(t.Context(), r.ID, "approve"); e == nil {
		t.Fatal("double resume")
	}
}

type writer struct {
	t    *testing.T
	path string
}

func (w *writer) Run(_ context.Context, r plugin.Request) (string, error) {
	w.path = r.Workspace
	return "result", os.WriteFile(filepath.Join(r.Workspace, "example.txt"), []byte("change"), 0600)
}
func TestWorkspace(t *testing.T) {
	rt, e := runtime.New("../examples/hello-world", config(t))
	if e != nil {
		t.Fatal(e)
	}
	defer rt.Close()
	w := &writer{t: t}
	rt.Agents["mock"] = w
	if _, e = rt.Run(t.Context(), runtime.Request{PlanDigest: "wrong"}); e == nil {
		t.Fatal("plan accepted")
	}
	r, e := rt.Run(t.Context(), runtime.Request{})
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(r.Patch), "example.txt") || len(r.Artifacts) != 2 {
		t.Fatal(r)
	}
	if _, e = os.Stat(w.path); !os.IsNotExist(e) {
		t.Fatal("workspace leaked")
	}
}
func TestStore(t *testing.T) {
	for _, backend := range []string{"postgres", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			cfg := config(t)
			cfg.Storage.State.Type = backend
			if backend == "postgres" {
				if os.Getenv("OFR_TEST_URL") == "" {
					t.Skip("set OFR_TEST_URL")
				}
				cfg.Storage.State.ConnectionString.Env = "OFR_TEST_URL"
			}
			db, e := storage.Open(cfg.Storage.State, cfg.Storage.Artifacts, storage.ID(), true)
			if e != nil {
				t.Fatal(e)
			}
			defer db.DB.Close()
			r := &storage.Run{}
			ok, e := db.Create(r, "one")
			if !ok || e != nil {
				t.Fatal(e)
			}
			if ok, e = db.Create(&storage.Run{}, "one"); ok || e != nil {
				t.Fatal("duplicate", e)
			}
			stale := *r
			if e = db.Save(r, "running", "started"); e != nil {
				t.Fatal(e)
			}
			if e = db.Save(&stale, "running", ""); e != storage.Conflict {
				t.Fatal(e)
			}
			if e = db.Save(r, "completed", "finished"); e != nil {
				t.Fatal(e)
			}
			rows, e := db.IDs("completed", 2, 0)
			if e != nil || len(rows) != 1 {
				t.Fatal(rows, e)
			}
		})
	}
}
