package runtime_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"github.com/Sparta-AI-Dev/open-factory-runtime/runtime"
)

type repoAgent struct{ calls int }

func (a *repoAgent) Run(_ context.Context, req plugin.Request) (string, error) {
	a.calls++
	path := func(repo string) string { return filepath.Join(req.Workspace, "github", "team", repo, "file") }
	for _, name := range []string{"app", "docs", "api"} {
		b, err := os.ReadFile(path(name))
		if err != nil {
			return "", err
		}
		want := name
		if a.calls == 2 && name == "app" {
			want = "changed"
		}
		if string(b) != want {
			return "", errors.New("wrong source for " + name)
		}
	}
	if a.calls == 1 {
		if _, err := os.Stat(path("lib")); !os.IsNotExist(err) {
			return "", errors.New("fetched lib too early")
		}
		return "plan", os.WriteFile(path("app"), []byte("changed"), 0600)
	}
	if b, err := os.ReadFile(path("lib")); err != nil || string(b) != "lib" {
		return "", errors.New("missing deferred lib")
	}
	return "done", os.WriteFile(path("lib"), []byte("built"), 0600)
}

func TestRepositoryWorkspace(t *testing.T) {
	root := t.TempDir()
	put := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"app", "api", "docs", "lib"} {
		dir := filepath.Join(root, "team", name+".git")
		put(filepath.Join(dir, "file"), name)
		gitCmd(t, dir, "init", "-q", "--initial-branch=main")
		gitCmd(t, dir, "add", "file")
		gitCmd(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", name)
	}
	dir := makeForgeFactory(t, true)
	file := filepath.Join(dir, "factory.yaml")
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	put(file, strings.Replace(string(body), "workerDefaults:", `  - {owner: team, name: api, deferred: true}
  - {owner: team, name: docs, deferred: true}
  - {owner: team, name: lib, deferred: true}
  - {owner: team, name: unused, deferred: true}
workerDefaults:`, 1))
	put(filepath.Join(dir, "workers/foreman/worker.md"), `---
workerRole: foreman
requiredRepos: [{owner: team, name: api, codeForge: github}]
---
Plan`)
	put(filepath.Join(dir, "workers/engineer/worker.md"), `---
requiredRepos: [{owner: team, name: lib}]
---
Build`)
	put(filepath.Join(dir, "automations/check/automation.md"), `---
worker: foreman
requiredRepos: [{owner: team, name: docs}, {owner: team, name: api}]
triggers: [{provider: webhook, event: task}]
---
Review`)
	cfg := config(t)
	cfg.Forges = map[string]runtime.ForgeConfig{"github": {Allow: []string{"team/*"}, GitURL: "file://" + filepath.ToSlash(root)}}
	agent := &repoAgent{}
	open := func() *runtime.Runtime {
		rt, err := runtime.New(dir, cfg)
		if err != nil {
			t.Fatal(err)
		}
		rt.Agents["mock"] = agent
		t.Cleanup(rt.Close)
		return rt
	}
	rt := open()
	if err := rt.Ready(); err != nil {
		t.Fatal(err)
	}
	if len(rt.Plan.Repositories) != 5 {
		t.Fatal(rt.Plan)
	}
	if _, err = rt.Submit(runtime.Request{Ref: "main"}); !errors.Is(err, runtime.ErrInvalidRef) {
		t.Fatal(err)
	}
	r, err := rt.Run(t.Context(), runtime.Request{Automation: "check"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "waiting" || len(r.Sources) != 3 {
		t.Fatal(r.Status, r.Sources)
	}
	rt.Close()
	// Previously pinned sources must survive restart without their remotes.
	if err = os.Rename(filepath.Join(root, "team", "app.git"), filepath.Join(root, "gone")); err != nil {
		t.Fatal(err)
	}
	rt = open()
	r, err = rt.Resume(t.Context(), r.ID, "approve")
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "completed" || len(r.Sources) != 4 || agent.calls != 2 {
		t.Fatal(r.Status, r.Sources)
	}
	patch, err := rt.Store.Read(t.Context(), r.ID, r.PatchRef)
	if err != nil || !strings.Contains(string(patch), "github/team/app/file") || !strings.Contains(string(patch), "github/team/lib/file") {
		t.Fatalf("patch %s: %v", patch, err)
	}
	cfg.Forges["github"] = runtime.ForgeConfig{Allow: []string{"team/app"}}
	if err = open().Ready(); err == nil {
		t.Fatal("accepted unauthorized repositories")
	}
}
