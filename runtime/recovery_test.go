package runtime

import (
	"context"
	"errors"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func check(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func TestReplacementHost(t *testing.T) {
	// The Git checkout and process-local files disappear between provisioning
	// and serving. The object directory belongs to the external CLI test double.
	dir := t.TempDir()
	check(t, os.WriteFile(filepath.Join(dir, "aws"), []byte(`#!/bin/sh
set -eu
test "$1" = s3
case "$3" in
 s3://*) cp "$OBJECTS/${3##*/}" "$4";;
 *) cp "$3" "$OBJECTS/${4##*/}";;
esac
`), 0700))
	t.Setenv("OBJECTS", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	var cfg Config
	cfg.Service.Deployment = "recover"
	cfg.Storage.State.Path = filepath.Join(dir, "retained.db")
	if os.Getenv("OFR_REPLACEMENT_TEST_URL") != "" {
		cfg.Service.Replaceable = true
		cfg.Storage.State.Type = "postgres"
		cfg.Storage.State.ConnectionString.Env = "OFR_REPLACEMENT_TEST_URL"
	}
	cfg.Storage.Artifacts = storage.Config{Type: "s3", Bucket: "test"}
	repo := filepath.Join(dir, "repo")
	check(t, os.Mkdir(repo, 0700))
	git := func(args ...string) { cmd := exec.Command("git", args...); cmd.Dir = repo; check(t, cmd.Run()) }
	git("init", "-q")
	for _, text := range []string{"first", "approved"} {
		check(t, os.WriteFile(filepath.Join(repo, "input"), []byte(text), 0600))
		git("add", "input")
		git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "input")
	}
	cfg.Repository = repo
	var err error
	cfg.Service.Revision, err = revision(repo)
	check(t, err)
	open := func() *Runtime {
		rt, e := New("../examples/hello-world", cfg)
		check(t, e)
		t.Cleanup(rt.Close)
		return rt
	}
	rt := open()
	check(t, rt.Provision(t.Context()))
	rt.Close()
	rt = open()
	check(t, rt.PrepareService(t.Context()))
	r, e := rt.Submit(Request{Prompt: "read the pinned source"})
	check(t, e)
	rt.Close()
	check(t, os.Rename(repo, filepath.Join(dir, "offline")))
	cfg.Repository = ""
	replacement := open()
	check(t, replacement.PrepareService(t.Context()))
	r, e = replacement.Store.Get(r.ID)
	check(t, e)
	w, e := replacement.restore(t.Context(), r, t.TempDir())
	check(t, e)
	b, e := os.ReadFile(filepath.Join(w.dir, "input"))
	check(t, e)
	if string(b) != "approved" {
		t.Fatal(string(b))
	}
	check(t, replacement.Execute(t.Context(), r))
	if r.Status != "completed" {
		t.Fatal(r.Status)
	}
}
func TestLostAgentCoreResponse(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CALLS", filepath.Join(dir, "invocations"))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	check(t, os.WriteFile(filepath.Join(dir, "aws"), []byte(`#!/bin/sh
test "$AWS_MAX_ATTEMPTS" = 1 || exit 2
echo "$@" >> "$CALLS"
exit 1
`), 0700))
	var cfg Config
	cfg.Storage.State.Path = filepath.Join(dir, "state")
	cfg.Storage.Artifacts.Path = dir
	cfg.AgentCore.ARN = "demo"
	cfg.AgentCore.Region = "us-east-1"
	cfg.AgentCore.Qualifier = "test"
	rt, e := New("../examples/hello-world", cfg)
	check(t, e)
	defer rt.Close()
	r, e := rt.Run(t.Context(), Request{Prompt: "lost"})
	if e == nil || r == nil || r.Status != "outcome_unknown" {
		t.Fatal(r, e)
	}
	if _, e = rt.Resume(t.Context(), r.ID, ""); e == nil {
		t.Fatal("uncertain run resumed")
	}
	b, e := os.ReadFile(os.Getenv("CALLS"))
	check(t, e)
	if strings.Count(string(b), "invoke-agent-runtime") != 1 || !strings.Contains(string(b), r.Session) {
		t.Fatal(string(b))
	}
}

type gateAgent struct{}

func (gateAgent) Run(_ context.Context, q plugin.Request) (string, error) {
	if strings.Contains(q.Prompt, "Evaluate this gate condition") {
		return "open", nil
	}
	if strings.Contains(q.Prompt, "Implement the task") {
		b, e := os.ReadFile(filepath.Join(q.Workspace, "plan"))
		return string(b), e
	}
	return "design", os.WriteFile(filepath.Join(q.Workspace, "plan"), []byte("approved bytes"), 0600)
}
func TestGateRestoreAndIntegrity(t *testing.T) {
	dir := t.TempDir()
	var cfg Config
	cfg.Storage.State.Path = filepath.Join(dir, "state")
	cfg.Storage.Artifacts.Path = dir
	open := func() *Runtime {
		rt, e := New("../examples/workflows/human-approval", cfg)
		check(t, e)
		rt.Agents["mock"] = gateAgent{}
		t.Cleanup(rt.Close)
		return rt
	}
	rt := open()
	r, e := rt.Run(t.Context(), Request{Prompt: "recover"})
	check(t, e)
	rt.Close()
	rt = open()
	r, e = rt.Resume(t.Context(), r.ID, "approve")
	check(t, e)
	if r.Output != "approved bytes" {
		t.Fatal(r.Output)
	}
	r, e = rt.Run(t.Context(), Request{Prompt: "corrupt"})
	check(t, e)
	check(t, os.WriteFile(r.PatchRef, []byte("changed"), 0600))
	if _, e = rt.Resume(t.Context(), r.ID, "approve"); e == nil || !strings.Contains(e.Error(), "digest") {
		t.Fatal(e)
	}
	status, e := rt.Store.Status(r.ID)
	check(t, e)
	if status != "waiting" {
		t.Fatal(status)
	}
}
func TestUnknownAttemptOnRestart(t *testing.T) {
	var cfg Config
	dir := t.TempDir()
	cfg.Service.Deployment = "controller"
	cfg.Storage.State.Path = filepath.Join(dir, "db")
	cfg.Storage.Artifacts.Path = dir
	open := func() *Runtime {
		rt, e := New("../examples/hello-world", cfg)
		check(t, e)
		t.Cleanup(rt.Close)
		return rt
	}
	rt := open()
	check(t, rt.Provision(t.Context()))
	r, e := rt.Submit(Request{})
	check(t, e)
	check(t, rt.Store.Save(r, "running", ""))
	old := *r
	check(t, rt.Cancel(r, nil))
	if !errors.Is(rt.Store.Save(&old, "completed", ""), storage.Conflict) {
		t.Fatal("cancel overwritten")
	}
	rt.Close()
	rt = open()
	check(t, rt.PrepareService(t.Context()))
	status, e := rt.Store.Status(r.ID)
	check(t, e)
	if status != "cancelled" {
		t.Fatal(status)
	}
}
