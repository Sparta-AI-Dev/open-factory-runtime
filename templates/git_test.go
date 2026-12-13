package templates_test

import (
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sparta-AI-Dev/open-factory-runtime/templates"
)

// Exercise the real Git HTTPS client against an isolated repository and tag.
func TestHTTPSGitTemplate(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "factory")
	if err := templates.Install(t.Context(), repo, "default", ""); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--quiet")
	git("add", "factory.yaml", "workers")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "Template")
	git("tag", "v1")
	write(t, filepath.Join(repo, "workers/engineer/worker.md"), "---\n---\nNew instructions")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qam", "New instructions")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if errors.Is(err, os.ErrPermission) {
		t.Skip("test environment disallows loopback")
	}
	if err != nil {
		t.Fatal(err)
	}
	handler := &cgi.Handler{
		Path: filepath.Join(git("--exec-path"), "git-http-backend"),
		Dir:  root,
		Env:  []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"},
	}
	server := &httptest.Server{Listener: listener, Config: &http.Server{Handler: handler}}
	server.StartTLS()
	defer server.Close()
	ca := filepath.Join(root, "ca.pem")
	write(t, ca, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})))
	t.Setenv("GIT_SSL_CAINFO", ca)
	for _, ref := range []string{"v1", ""} {
		dest := t.TempDir()
		if err := templates.Install(t.Context(), dest, server.URL+"/factory", ref); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dest, "workers/engineer/worker.md"))
		if err != nil || strings.Contains(string(b), "New instructions") != (ref == "") {
			t.Fatalf("wrong revision for %q: %s (%v)", ref, b, err)
		}
		if _, err := os.Stat(filepath.Join(dest, ".git")); !os.IsNotExist(err) {
			t.Fatal("installed Git metadata")
		}
	}
}
