package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sparta-AI-Dev/open-factory-runtime/factory"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
)

func TestNestedSkills(t *testing.T) {
	root := t.TempDir()
	put := func(path, text string) {
		file := filepath.Join(root, path)
		check(t, os.MkdirAll(filepath.Dir(file), 0700))
		check(t, os.WriteFile(file, []byte(text), 0600))
	}
	put("factory.yaml", "schemaVersion: '0.1'\nname: demo\nrepositories: []\nworkerDefaults: {harness: {type: mock, model: ''}}\n")
	put("workers/foreman/worker.md", "---\nworkerRole: foreman\n---\nReview")
	put("skills/team/review/SKILL.md", "shared review")
	put("skills/docs/style/SKILL.md", "shared style")
	put("workers/foreman/skills/local/design/review/SKILL.md", "local review")
	f, err := factory.Load(root)
	check(t, err)
	prompt := instructions(f, &storage.Run{}, step{worker: "foreman"})
	if !strings.Contains(prompt, "local review") || strings.Contains(prompt, "shared review") || !strings.Contains(prompt, "shared style") {
		t.Fatal(prompt)
	}
	put("skills/docs/style/SKILL.md", "new style")
	changed, err := factory.Load(root)
	check(t, err)
	if changed.Digest == f.Digest {
		t.Fatal("skill change missing from digest")
	}
	put("skills/other/style/SKILL.md", "conflicting style")
	if _, err := factory.Load(root); err == nil || !strings.Contains(err.Error(), "duplicate skill") {
		t.Fatal(err)
	}
}

func TestDockerServicePlanReportsOfflineNetwork(t *testing.T) {
	var cfg Config
	cfg.Service.Deployment = "example"
	cfg.Image = "test-worker"
	rt, err := New("../examples/hello-world", cfg)
	check(t, err)
	defer rt.Close()
	if len(rt.Plan.Warnings) != 1 || !strings.Contains(rt.Plan.Warnings[0], "no network access") {
		t.Fatal(rt.Plan.Warnings)
	}
}
