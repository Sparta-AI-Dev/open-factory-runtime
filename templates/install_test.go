package templates_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sparta-AI-Dev/open-factory-runtime/factory"
	"github.com/Sparta-AI-Dev/open-factory-runtime/runtime"
	"github.com/Sparta-AI-Dev/open-factory-runtime/templates"
)

func write(t *testing.T, name, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultWorkflow(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new-project", ".factory")
	if err := templates.Install(t.Context(), dir, "default", ""); err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(dir, runtime.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	run, err := rt.Run(t.Context(), runtime.Request{Prompt: "Export orders"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"foreman [brief]", "architect [design]", "engineer [implement]", "reviewer [review]"}
	if run.Status != "completed" || len(run.History) != len(want) {
		t.Fatalf("unexpected result: %s %v", run.Status, run.History)
	}
	for i, prefix := range want {
		if !strings.HasPrefix(run.History[i], prefix+": Mock result:") {
			t.Errorf("step %d: got %s", i, run.History[i])
		}
	}
}

func TestLocalTemplate(t *testing.T) {
	src, dest := t.TempDir(), t.TempDir()
	if err := templates.Install(t.Context(), src, "../examples/triggers/webhook", ""); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(src, "workers/foreman/worker.md"), "---\nworkerRole: foreman\n---\nCustom instructions.")
	write(t, filepath.Join(src, "skills/checks/SKILL.md"), "Review changes")
	for _, name := range []string{".runtime/runtime.db", ".github/workflows/release.yml", ".git/config", "workers/foreman/.env", "ofr.yaml", "README.md"} {
		write(t, filepath.Join(src, name), "private")
	}
	write(t, filepath.Join(dest, "README.md"), "existing project")
	if err := templates.Install(t.Context(), dest, src, ""); err != nil {
		t.Fatal(err)
	}
	got, err := factory.Load(dest)
	if err != nil {
		t.Fatal(err)
	}
	if got.Workers["foreman"].Body != "Custom instructions." || len(got.Workers) != 1 || len(got.Automations) != 1 || len(got.Webhooks) != 1 || len(got.Skills) != 1 {
		t.Fatalf("incomplete copy: %+v", got)
	}
	for _, name := range []string{".runtime", ".github", ".git", "workers/foreman/.env", "ofr.yaml"} {
		if _, err := os.Lstat(filepath.Join(dest, name)); !os.IsNotExist(err) {
			t.Errorf("unexpected file %s", name)
		}
	}
	if data, err := os.ReadFile(filepath.Join(dest, "README.md")); err != nil || string(data) != "existing project" {
		t.Fatal("project file changed")
	}
}

func TestRejectInvalidAndConflictingTemplates(t *testing.T) {
	src, dest := t.TempDir(), t.TempDir()
	write(t, filepath.Join(src, "factory.yaml"), "invalid: true")
	if err := templates.Install(t.Context(), dest, src, ""); err == nil {
		t.Fatal("accepted invalid OFS")
	}
	if err := templates.Install(t.Context(), dest, "default", "v1"); err == nil {
		t.Fatal("accepted local --ref")
	}
	if entries, err := os.ReadDir(dest); err != nil || len(entries) != 0 {
		t.Fatal("invalid source changed project")
	}
	conflict := filepath.Join(dest, "workers/reviewer/worker.md")
	write(t, conflict, "original")
	if err := templates.Install(t.Context(), dest, "default", ""); err == nil {
		t.Fatal("accepted conflicting destination")
	}
	if data, err := os.ReadFile(conflict); err != nil || string(data) != "original" {
		t.Fatal("overwrote existing worker")
	}
	for _, name := range []string{"factory.yaml", "workers/foreman", "workers/architect", "workers/engineer"} {
		if _, err := os.Stat(filepath.Join(dest, name)); !os.IsNotExist(err) {
			t.Errorf("partial installation: %s", name)
		}
	}
}

func TestRejectLinks(t *testing.T) {
	src, dest, outside := t.TempDir(), t.TempDir(), t.TempDir()
	if err := templates.Install(t.Context(), src, "default", ""); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(src, "skills")); err != nil {
		t.Fatal(err)
	}
	if err := templates.Install(t.Context(), dest, src, ""); err == nil {
		t.Fatal("copied symlink")
	}
	if err := os.Symlink(outside, filepath.Join(dest, "workers")); err != nil {
		t.Fatal(err)
	}
	if err := templates.Install(t.Context(), dest, "default", ""); err == nil {
		t.Fatal("wrote through symlink")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) > 0 {
		t.Fatal("escaped target")
	}
}
