package runtime

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
)

func TestSourceSelection(t *testing.T) {
	repo := t.TempDir()
	git := func(dir string, args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", b, err)
		}
	}
	initRepo := func(dir string) {
		git(dir, "init", "-q")
		check(t, os.WriteFile(filepath.Join(dir, "input"), []byte("committed"), 0600))
		git(dir, "add", "input")
		git(dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "input")
	}
	initRepo(repo)
	dir := filepath.Join(repo, "project", ".factory")
	check(t, os.MkdirAll(filepath.Join(dir, "workers", "lead"), 0700))
	check(t, os.WriteFile(filepath.Join(dir, "workers", "lead", "worker.md"), []byte("---\nworkerRole: foreman\n---\nReview"), 0600))
	check(t, os.WriteFile(filepath.Join(dir, "factory.yaml"), []byte("schemaVersion: '0.1'\nname: demo\nworkerDefaults: {harness: {type: mock, model: ''}}\ncodeForges: [github]\nrepositories: [{owner: team, name: app}]\n"), 0600))
	rt, err := New(dir, Config{Agent: "mock"})
	check(t, err)
	if rt.Ready() == nil {
		t.Fatal("accepted missing origin")
	}
	git(repo, "remote", "add", "origin", "git@github.com:team/app.git")
	p := rt.Check()
	check(t, rt.Ready())
	rev, err := revision(repo)
	check(t, err)
	if p.Source != "factory" || p.Repository != "github/team/app" || p.Revision != rev {
		t.Fatal(p)
	}
	check(t, os.WriteFile(filepath.Join(repo, "input"), []byte("dirty"), 0600))
	w, err := rt.restore(t.Context(), &storage.Run{Revision: p.Revision}, t.TempDir())
	check(t, err)
	data, err := os.ReadFile(filepath.Join(w.dir, "input"))
	check(t, err)
	if string(data) != "committed" {
		t.Fatal(string(data))
	}

	other := t.TempDir()
	initRepo(other)
	rt.Config.Repository = other
	git(other, "remote", "add", "origin", "https://token:secret@github.com/team/fork.git")
	blocked := rt.Check()
	b, err := json.Marshal(blocked)
	check(t, err)
	if rt.Ready() == nil || strings.Contains(string(b), "secret") || blocked.Checkout != "" {
		t.Fatal("mismatched explicit source accepted or credentials disclosed")
	}
	git(other, "remote", "set-url", "origin", "https://github.com/team/app")
	explicit := rt.Check()
	check(t, rt.Ready())
	if explicit.Source != "explicit" || explicit.Checkout == p.Checkout {
		t.Fatal(explicit)
	}
	git(other, "remote", "set-url", "--add", "origin", "https://github.com/team/fork")
	rt.Check()
	if rt.Ready() == nil {
		t.Fatal("accepted ambiguous origin")
	}
	rt.Config.Repository = ""
	git(repo, "remote", "set-url", "origin", "git@gitlab.com:team/app.git")
	rt.Check()
	if rt.Ready() == nil {
		t.Fatal("accepted wrong factory forge")
	}
	rt.Config.Service.Revision = rev
	snapshot := rt.Check()
	check(t, rt.Ready())
	if snapshot.Source != "snapshot" || snapshot.Checkout != "" || snapshot.Revision != rev {
		t.Fatal(snapshot)
	}
}

func TestMatchesOrigin(t *testing.T) {
	for _, tc := range []struct {
		origin, forge, owner string
		want                 bool
	}{
		{"ssh://git@github.com/Team/App.git", "github", "team", true},
		{"git@gitlab.com:org/team/app.git", "gitlab", "org/team", true},
		{"https://bitbucket.org/team/app/", "bitbucket", "team", true},
		{"https://dev.azure.com/org/team/_git/app", "azure-devops", "org/team", true},
		{"git@ssh.dev.azure.com:v3/org/team/app", "azure-devops", "org/team", true},
		{"https://github.com.evil.example/team/app", "github", "team", false},
		{"https://github.com/other/app", "github", "team", false},
		{"https://github.com/team/app.git/extra", "github", "team", false},
		{"file:///team/app", "github", "team", false},
		{"https://github.com/team/app", "unknown", "team", false},
	} {
		if matchesOrigin(tc.origin, tc.forge, tc.owner, "app") != tc.want {
			t.Error(tc.origin)
		}
	}
}
