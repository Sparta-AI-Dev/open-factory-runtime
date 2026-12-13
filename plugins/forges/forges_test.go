package forges

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
)

func runGit(t *testing.T, dir string, args ...string) string {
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

func setupBareRepo(t *testing.T) (gitBase string, bareDir string, rev string) {
	t.Helper()
	root := t.TempDir()
	bareDir = filepath.Join(root, "team", "app.git")
	if err := os.MkdirAll(bareDir, 0700); err != nil {
		t.Fatal(err)
	}
	runGit(t, bareDir, "init", "--bare", "--initial-branch=main", "-q")

	work := t.TempDir()
	runGit(t, work, "init", "--initial-branch=main", "-q")
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit(t, work, "add", "README.md")
	runGit(t, work, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "initial")
	runGit(t, work, "remote", "add", "origin", bareDir)
	runGit(t, work, "push", "-q", "origin", "main")
	rev = runGit(t, work, "rev-parse", "HEAD")
	return "file://" + filepath.ToSlash(root), bareDir, rev
}

func TestAllowed(t *testing.T) {
	if Allowed("github", "team", "app", nil) {
		t.Fatal("empty allowlist must deny")
	}
	if !Allowed("github", "Team", "App", []string{"team/*"}) {
		t.Fatal("github wildcard should match case-insensitively")
	}
	if !Allowed("github", "team", "app", []string{"team/app"}) {
		t.Fatal("exact match failed")
	}
	if Allowed("github", "other", "app", []string{"team/*"}) {
		t.Fatal("wrong owner accepted")
	}
	if Allowed("gitlab", "Team", "app", []string{"team/*"}) {
		t.Fatal("gitlab should be case-sensitive")
	}
	if Allowed("github", "../team", "app", []string{"../team/*"}) {
		t.Fatal("traversal owner accepted")
	}
	if Allowed("github", "team", "a/b", []string{"team/*"}) {
		t.Fatal("slash in repo name accepted")
	}
}

func TestValidateEndpoints(t *testing.T) {
	if err := (GitHub{BaseURL: "http://api.github.com"}).Validate(); err == nil {
		t.Fatal("accepted non-loopback http baseUrl")
	}
	if err := (GitHub{GitURL: "http://github.com"}).Validate(); err == nil {
		t.Fatal("accepted non-loopback http gitUrl")
	}
	if err := (GitHub{BaseURL: "https://user:pass@github.example.com"}).Validate(); err == nil {
		t.Fatal("accepted embedded credentials in baseUrl")
	}
	if err := (GitHub{BaseURL: "http://127.0.0.1:8080", GitURL: "file:///tmp/repos"}).Validate(); err != nil {
		t.Fatalf("rejected valid local test config: %v", err)
	}
}

func TestGitHubFetchAndPublish(t *testing.T) {
	gitBase, bareDir, rev := setupBareRepo(t)

	var gotAuth string
	var gotPR map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/repos/team/app/pulls" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&gotPR); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"html_url": "https://github.com/team/app/pull/42",
			"number":   42,
			"draft":    gotPR["draft"],
		})
	}))
	defer srv.Close()

	token := "ghp_supersecretvalue1234567890"
	gh := GitHub{
		Token:   token,
		BaseURL: srv.URL,
		GitURL:  gitBase,
		Allow:   []string{"team/*"},
	}

	if _, err := gh.Fetch(t.Context(), plugin.RepoSpec{Forge: "github", Owner: "evil", Name: "app"}); err == nil {
		t.Fatal("fetched unauthorized repository")
	}

	snap, err := gh.Fetch(t.Context(), plugin.RepoSpec{Forge: "github", Owner: "team", Name: "app"})
	if err != nil {
		t.Fatalf("fetch failed: %v", err)
	}
	if snap.Revision != rev || snap.Ref != "main" || snap.Repository != "github/team/app" || len(snap.Pack) == 0 {
		t.Fatalf("unexpected snapshot: rev=%s ref=%s repo=%s pack=%d", snap.Revision, snap.Ref, snap.Repository, len(snap.Pack))
	}

	// Build a valid git patch against the fetched commit.
	patchWork := t.TempDir()
	runGit(t, patchWork, "init", "-q")
	runGit(t, patchWork, "fetch", "-q", bareDir, rev)
	runGit(t, patchWork, "checkout", "-q", "--detach", "FETCH_HEAD")
	if err := os.WriteFile(filepath.Join(patchWork, "README.md"), []byte("hello\nupdated by agent\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit(t, patchWork, "add", "-A")
	patch := []byte(runGit(t, patchWork, "diff", "--cached", "--binary", "--no-ext-diff") + "\n")

	pubReq := plugin.PublishRequest{
		Repository:   snap.Repository,
		Forge:        "github",
		Owner:        "team",
		Name:         "app",
		BaseRef:      snap.Ref,
		BaseRevision: snap.Revision,
		HeadBranch:   "ofr/run-123",
		Title:        "Update README",
		Body:         "Automated change",
		Draft:        true,
		RunID:        "run-123",
		Patch:        patch,
		SourcePack:   snap.Pack,
	}

	// Refuse pushing to the base branch.
	bad := pubReq
	bad.HeadBranch = "main"
	if _, err := gh.Publish(t.Context(), bad); err == nil {
		t.Fatal("allowed pushing to base branch")
	}

	pub, err := gh.Publish(t.Context(), pubReq)
	if err != nil {
		t.Fatalf("publish failed: %v", err)
	}
	if pub.URL != "https://github.com/team/app/pull/42" || pub.Number != 42 || !pub.Draft || pub.Branch != "ofr/run-123" || pub.Base != "main" || pub.Revision == "" {
		t.Fatalf("unexpected publication: %+v", pub)
	}
	if gotAuth != "Bearer "+token {
		t.Fatalf("unexpected auth header: %q", gotAuth)
	}
	if gotPR["head"] != "ofr/run-123" || gotPR["base"] != "main" || gotPR["draft"] != true {
		t.Fatalf("unexpected PR payload: %+v", gotPR)
	}

	// Verify remote main is untouched and new branch exists with commit.
	mainRev := runGit(t, bareDir, "rev-parse", "refs/heads/main")
	if mainRev != rev {
		t.Fatalf("main moved from %s to %s", rev, mainRev)
	}
	branchRev := runGit(t, bareDir, "rev-parse", "refs/heads/ofr/run-123")
	if branchRev != pub.Revision {
		t.Fatalf("branch rev %s != published rev %s", branchRev, pub.Revision)
	}

	// Pushing the same branch again must fail (no force push).
	if _, err := gh.Publish(t.Context(), pubReq); err == nil {
		t.Fatal("overwrote existing remote branch")
	} else if strings.Contains(err.Error(), token) {
		t.Fatal("token leaked in error")
	}
}
