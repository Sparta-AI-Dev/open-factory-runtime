package runtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"github.com/Sparta-AI-Dev/open-factory-runtime/runtime"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
)

func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, b, err)
	}
	return strings.TrimSpace(string(b))
}

func makeForgeFactory(t *testing.T, withGate bool) string {
	t.Helper()
	dir := t.TempDir()
	for _, w := range []string{"foreman", "engineer"} {
		if err := os.MkdirAll(filepath.Join(dir, "workers", w), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "workers", "foreman", "worker.md"), []byte("---\nworkerRole: foreman\n---\nCoordinate."), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "workers", "engineer", "worker.md"), []byte("---\n---\nImplement."), 0600); err != nil {
		t.Fatal(err)
	}
	fac := "schemaVersion: '0.1'\nname: forge-demo\ncodeForges: [github]\nrepositories:\n  - {owner: team, name: app}\nworkerDefaults:\n  harness: {type: mock, model: ''}\n"
	if withGate {
		fac += `blueprint:
  worker: foreman
  start: {to: plan}
  stages:
    plan:
      worker: foreman
      prompt: Draft plan
      gates:
        review:
          prompt: Approve plan?
          outputs: approve|reject
      to:
        - {stage: build, when: "review: approve"}
        - {stage: end, when: "review: reject"}
    build:
      worker: engineer
      prompt: Apply change
      to: end
`
	}
	if err := os.WriteFile(filepath.Join(dir, "factory.yaml"), []byte(fac), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

type editAgent struct {
	seenSecrets map[string]string
	seenContent string
	edit        string
}

func (a *editAgent) Run(_ context.Context, r plugin.Request) (string, error) {
	a.seenSecrets = r.Secrets
	if b, err := os.ReadFile(filepath.Join(r.Workspace, "app.txt")); err == nil {
		a.seenContent = strings.TrimSpace(string(b))
	}
	if a.edit != "" {
		if err := os.WriteFile(filepath.Join(r.Workspace, "app.txt"), []byte(a.edit+"\n"), 0600); err != nil {
			return "", err
		}
	}
	return "ok", nil
}

func TestForgeFetchAndPublishLifecycle(t *testing.T) {
	root := t.TempDir()
	bare := filepath.Join(root, "team", "app.git")
	if err := os.MkdirAll(bare, 0700); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, bare, "init", "--bare", "--initial-branch=main", "-q")

	work := t.TempDir()
	gitCmd(t, work, "init", "--initial-branch=main", "-q")
	if err := os.WriteFile(filepath.Join(work, "app.txt"), []byte("version-A\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, work, "add", "app.txt")
	gitCmd(t, work, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "commit A")
	gitCmd(t, work, "remote", "add", "origin", bare)
	gitCmd(t, work, "push", "-q", "origin", "main")
	revA := gitCmd(t, work, "rev-parse", "HEAD")

	prCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prCount++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"html_url": "https://github.com/team/app/pull/7",
			"number":   7,
			"draft":    body["draft"],
		})
	}))
	defer srv.Close()

	t.Setenv("TEST_GH_TOKEN", "ghp_controller_only_secret_12345")
	facDir := makeForgeFactory(t, true)
	gitBase := "file://" + filepath.ToSlash(root)

	// 1. Unauthorized repository must block plan before dispatch.
	denied := config(t)
	denied.Forges = map[string]runtime.ForgeConfig{
		"github": {Token: "TEST_GH_TOKEN", Allow: []string{"other/*"}, BaseURL: srv.URL, GitURL: gitBase},
	}
	rtDenied, err := runtime.New(facDir, denied)
	if err != nil {
		t.Fatal(err)
	}
	if rtDenied.Ready() == nil {
		t.Fatal("accepted unauthorized repository")
	}

	// 2. Ephemeral memory artifacts must block forge source.
	memCfg := config(t)
	memCfg.Storage.State.Type = "memory"
	memCfg.Storage.Artifacts.Type = "memory"
	memCfg.Forges = map[string]runtime.ForgeConfig{
		"github": {Token: "TEST_GH_TOKEN", Allow: []string{"team/*"}, BaseURL: srv.URL, GitURL: gitBase},
	}
	rtMem, err := runtime.New(facDir, memCfg)
	if err != nil {
		t.Fatal(err)
	}
	if rtMem.Ready() == nil {
		t.Fatal("accepted forge source with memory artifacts")
	}

	// 3. Valid forge config with publish enabled and requireApproval enforced.
	cfg := config(t)
	cfg.Forges = map[string]runtime.ForgeConfig{
		"github": {
			Token:   "TEST_GH_TOKEN",
			Allow:   []string{"team/*"},
			BaseURL: srv.URL,
			GitURL:  gitBase,
			Publish: runtime.PublishPolicy{Enabled: true, RequireApproval: true},
		},
	}
	rt, err := runtime.New(facDir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err = rt.Ready(); err != nil {
		t.Fatalf("expected ready plan, got: %v", err)
	}
	if rt.Plan.Source != "forge" || rt.Plan.Repository != "github/team/app" || !rt.Plan.Publish {
		t.Fatalf("unexpected plan: %+v", rt.Plan)
	}

	agent := &editAgent{}
	rt.Agents["mock"] = agent

	// Run 1 starts at Commit A and pauses at the human gate.
	r1, err := rt.Run(t.Context(), runtime.Request{Prompt: "Add feature A"})
	if err != nil || r1.Status != "waiting" || r1.Revision != revA || r1.SourceRef == "" || r1.BaseRef != "main" {
		t.Fatalf("run 1 failed: %+v err=%v", r1, err)
	}
	// Worker must never receive the controller's forge token.
	for k, v := range agent.seenSecrets {
		if strings.Contains(v, "ghp_controller_only_secret") || k == "TEST_GH_TOKEN" {
			t.Fatalf("forge token leaked to worker: %s", k)
		}
	}
	// Publishing a waiting run must fail.
	if _, err := rt.Publish(t.Context(), r1.ID, runtime.PublishOptions{}, nil); !errors.Is(err, storage.Conflict) {
		t.Fatalf("expected conflict publishing waiting run, got %v", err)
	}

	// Advance remote main to Commit B while Run 1 is waiting!
	if err := os.WriteFile(filepath.Join(work, "app.txt"), []byte("version-B\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, work, "add", "app.txt")
	gitCmd(t, work, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "commit B")
	gitCmd(t, work, "push", "-q", "origin", "main")
	revB := gitCmd(t, work, "rev-parse", "HEAD")

	// Run 2 submitted after Commit B resolves Commit B independently.
	r2, err := rt.Run(t.Context(), runtime.Request{Prompt: "Add feature B"})
	if err != nil || r2.Revision != revB || agent.seenContent != "version-B" {
		t.Fatalf("run 2 did not get commit B: rev=%s content=%q err=%v", r2.Revision, agent.seenContent, err)
	}

	// A rejection can complete a run with a patch, but cannot authorize publication.
	agent.edit = "rejected edit"
	rejected, err := rt.Run(t.Context(), runtime.Request{Prompt: "Reject this change"})
	if err != nil {
		t.Fatal(err)
	}
	rejected, err = rt.Resume(t.Context(), rejected.ID, "reject")
	if err != nil || rejected.Status != "completed" || rejected.PatchRef == "" {
		t.Fatalf("expected completed rejected patch: %v", err)
	}
	if _, err := rt.Publish(t.Context(), rejected.ID, runtime.PublishOptions{}, nil); !errors.Is(err, runtime.ErrPublishUnavailable) || prCount != 0 {
		t.Fatalf("rejection allowed publication: %v", err)
	}

	// Resume Run 1: must still restore Commit A (version-A) and apply edit on Commit A.
	agent.edit = "version-A-edited"
	r1, err = rt.Resume(t.Context(), r1.ID, "approve")
	if err != nil || r1.Status != "completed" || agent.seenContent != "version-A" {
		t.Fatalf("run 1 resume failed: status=%s content=%q err=%v", r1.Status, agent.seenContent, err)
	}

	// Policy requires draft=true; trying to downgrade to draft=false must fail.
	notDraft := false
	if _, err := rt.Publish(t.Context(), r1.ID, runtime.PublishOptions{Draft: &notDraft}, nil); !errors.Is(err, runtime.ErrPublishUnavailable) {
		t.Fatalf("expected ErrPublishUnavailable for draft=false override, got %v", err)
	}

	// Publish Run 1 safely as a draft PR.
	pub, err := rt.Publish(t.Context(), r1.ID, runtime.PublishOptions{}, nil)
	if err != nil {
		t.Fatalf("publish failed: %v", err)
	}
	if pub.URL != "https://github.com/team/app/pull/7" || !pub.Draft || pub.Base != "main" || prCount != 1 {
		t.Fatalf("unexpected publication: %+v count=%d", pub, prCount)
	}

	// Duplicate publish must be rejected without calling forge again.
	if _, err := rt.Publish(t.Context(), r1.ID, runtime.PublishOptions{}, nil); !errors.Is(err, storage.Conflict) || prCount != 1 {
		t.Fatalf("expected conflict on duplicate publish: err=%v count=%d", err, prCount)
	}

	// Verify requireApproval blocks a non-gated factory run without human approval.
	noGateDir := makeForgeFactory(t, false)
	rtNoGate, err := runtime.New(noGateDir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer rtNoGate.Close()
	rtNoGate.Agents["mock"] = &editAgent{edit: "unapproved-change"}
	r3, err := rtNoGate.Run(t.Context(), runtime.Request{Prompt: "Direct edit"})
	if err != nil || r3.Status != "completed" {
		t.Fatalf("no-gate run failed: %+v err=%v", r3, err)
	}
	if _, err := rtNoGate.Publish(t.Context(), r3.ID, runtime.PublishOptions{}, nil); !errors.Is(err, runtime.ErrPublishUnavailable) {
		t.Fatalf("expected requireApproval rejection, got %v", err)
	}
}
