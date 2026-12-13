package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	f "github.com/Sparta-AI-Dev/open-factory-runtime/factory"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
)

func secretFactory(t *testing.T) *Runtime {
	t.Helper()
	dir := t.TempDir()
	check(t, os.MkdirAll(filepath.Join(dir, "workers/lead"), 0700))
	check(t, os.WriteFile(filepath.Join(dir, "workers/lead/worker.md"), []byte("---\nworkerRole: foreman\n---\nReview"), 0600))
	check(t, os.WriteFile(filepath.Join(dir, "factory.yaml"), []byte(`schemaVersion: '0.1'
name: demo
repositories: []
workerDefaults: {harness: {type: mock, model: ''}}
secrets: [PACKAGE_TOKEN]
`), 0600))
	rt, err := New(dir, Config{})
	check(t, err)
	t.Cleanup(rt.Close)
	return rt
}

func TestFactorySecretAccess(t *testing.T) {
	t.Setenv("PACKAGE_TOKEN", "ambient")
	t.Setenv("OFR_SECRET_PACKAGE_TOKEN", "")
	rt := secretFactory(t)
	if err := rt.Ready(); err == nil || !strings.Contains(err.Error(), "OFR_SECRET_PACKAGE_TOKEN") {
		t.Fatal(err)
	}
	t.Setenv("OFR_SECRET_PACKAGE_TOKEN", "granted")
	t.Setenv("OFR_SECRET_OTHER", "not-requested")
	rt.Check()
	check(t, rt.Ready())
	verify := func(want string) {
		t.Helper()
		b, err := rt.binding("lead", "")
		check(t, err)
		if len(b.env) != 1 || b.env["PACKAGE_TOKEN"] != want {
			t.Fatal("unexpected worker environment")
		}
	}
	verify("granted")
	t.Setenv("OFR_SECRET_PACKAGE_TOKEN", "rotated")
	verify("rotated")
	rt.Factory.Workers["lead"].Data["secrets"] = []any{}
	b, err := rt.binding("lead", "")
	check(t, err)
	if len(b.env) != 0 {
		t.Fatal("worker did not clear inherited secret")
	}
}

func TestRuntimeConfigRejectsWorkerSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	check(t, os.WriteFile(path, []byte("secrets: [PACKAGE_TOKEN]\n"), 0600))
	if _, err := ReadConfig(path); err == nil || !strings.Contains(err.Error(), "secrets") {
		t.Fatalf("expected unknown secrets field, got %v", err)
	}
}

func TestInlineSecretAssignmentIsRejected(t *testing.T) {
	rt := secretFactory(t)
	rt.Factory.Root["secrets"] = []any{"PACKAGE_TOKEN=private-test-value"}
	rt.Check()
	if err := rt.Ready(); err == nil || strings.Contains(err.Error(), "private-test-value") {
		t.Fatal("inline value accepted or printed")
	}
}

func TestControllerSecretsStayPrivate(t *testing.T) {
	t.Setenv("OFR_SECRET_PACKAGE_TOKEN", "reserved")
	rt := secretFactory(t)
	const key = "OFR_SECRET_PACKAGE_TOKEN"
	for _, set := range []func(*Config){
		func(c *Config) { c.Storage.State.ConnectionString.Env = key },
		func(c *Config) { c.Service.Clients = map[string]Principal{"app": {Token: key}} },
		func(c *Config) { c.Forges = map[string]ForgeConfig{"github": {Token: key}} },
	} {
		rt.Config = Config{}
		set(&rt.Config)
		if _, err := rt.binding("lead", ""); err == nil {
			t.Fatal("controller credential reached worker")
		}
	}
	rt.Factory.Webhooks["hook"] = f.Doc{Data: f.Map{"secretName": key}}
	rt.Config = Config{}
	if _, err := rt.binding("lead", ""); err == nil {
		t.Fatal("webhook credential reached worker")
	}
}

type secretEcho struct{ fail bool }

func (a secretEcho) Run(_ context.Context, req plugin.Request) (string, error) {
	value := req.Secrets["CODEX_API_KEY"]
	if value != "sensitive-test-value" || len(req.Secrets) != 1 {
		return "", errors.New("incorrect agent credential binding")
	}
	if a.fail {
		return "", errors.New("error: " + value)
	}
	return "result: " + value, nil
}

func TestNamedHarnessCredential(t *testing.T) {
	const value = "sensitive-test-value"
	t.Setenv("OFR_SECRET_TEAM_KEY", value)
	rt := secretFactory(t)
	rt.Factory.Root["secrets"] = []any{}
	rt.Factory.Workers["lead"].Data["harness"] = f.Map{"type": "codex", "auth": f.Map{"source": "secret", "secretName": "TEAM_KEY"}}
	for _, fail := range []bool{false, true} {
		rt.Agents["codex"] = secretEcho{fail}
		rt.Check()
		check(t, rt.Ready())
		r, err := rt.Run(t.Context(), Request{Prompt: "test"})
		if r == nil || (err != nil) != fail {
			t.Fatal("unexpected run outcome")
		}
		if !fail && r.Output != "result: [redacted]" {
			t.Fatal("output was not redacted")
		}
		saved, e := rt.Store.Get(r.ID)
		check(t, e)
		b, e := json.Marshal([]any{rt.Plan, saved, rt.Factory})
		check(t, e)
		if strings.Contains(string(b), value) || err != nil && strings.Contains(err.Error(), value) {
			t.Fatal("credential leaked")
		}
	}
}
