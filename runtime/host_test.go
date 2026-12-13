package runtime_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Sparta-AI-Dev/open-factory-runtime/runtime"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
)

func initFactoryRepo(t *testing.T, root, owner, name, facName, prompt string) (bareDir, workDir, rev string) {
	t.Helper()
	bareDir = filepath.Join(root, owner, name+".git")
	if err := os.MkdirAll(bareDir, 0700); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, bareDir, "init", "--bare", "--initial-branch=main", "-q")

	workDir = t.TempDir()
	gitCmd(t, workDir, "init", "--initial-branch=main", "-q")
	if err := os.MkdirAll(filepath.Join(workDir, ".factory", "workers", "foreman"), 0700); err != nil {
		t.Fatal(err)
	}
	facYAML := "schemaVersion: '0.1'\nname: " + facName + "\ncodeForges: [github]\nrepositories:\n  - {owner: " + owner + ", name: " + name + "}\nworkerDefaults:\n  harness: {type: mock, model: ''}\n"
	if err := os.WriteFile(filepath.Join(workDir, ".factory", "factory.yaml"), []byte(facYAML), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, ".factory", "workers", "foreman", "worker.md"), []byte("---\nworkerRole: foreman\n---\n"+prompt+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "code.txt"), []byte(name+"-v1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, workDir, "add", ".")
	gitCmd(t, workDir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "init "+name)
	gitCmd(t, workDir, "remote", "add", "origin", bareDir)
	gitCmd(t, workDir, "push", "-q", "origin", "main")
	rev = gitCmd(t, workDir, "rev-parse", "HEAD")
	return bareDir, workDir, rev
}

func TestMultiFactoryHostPersistenceAndRouting(t *testing.T) {
	gitRoot := t.TempDir()
	_, _, revBilling := initFactoryRepo(t, gitRoot, "org", "billing", "billing", "Work on billing.")
	_, workOrders, revOrders := initFactoryRepo(t, gitRoot, "org", "orders", "orders", "Work on orders.")

	dir := t.TempDir()
	t.Setenv("TEST_GH", "ghp_multi_factory_token_12345")
	t.Setenv("TEST_ADMIN", storage.ID())

	var cfg runtime.Config
	cfg.Service.Deployment = "cloud-multi"
	cfg.Service.Multi = true
	cfg.Service.Clients = map[string]runtime.Principal{
		"admin": {Token: "TEST_ADMIN", Permissions: []string{"read", "submit", "admin"}},
	}
	cfg.Storage.State.Path = filepath.Join(dir, "state.db")
	cfg.Storage.Artifacts.Path = filepath.Join(dir, "artifacts")
	cfg.Forges = map[string]runtime.ForgeConfig{
		"github": {
			Token:  "TEST_GH",
			Allow:  []string{"org/*"},
			GitURL: "file://" + filepath.ToSlash(gitRoot),
		},
	}
	cfg.Factories = []runtime.FactoryTarget{
		{Repository: "github/org/billing"},
	}

	h := runtime.NewHost(cfg)
	if err := h.Provision(t.Context()); err != nil {
		t.Fatalf("provision failed: %v", err)
	}
	// Register a second factory dynamically via SyncFactory.
	recOrders, err := h.SyncFactory(t.Context(), runtime.FactoryTarget{Repository: "github/Org/Orders"}, nil)
	if err != nil {
		t.Fatalf("sync orders failed: %v", err)
	}
	if recOrders.Repository != "github/org/orders" || recOrders.Factory != "orders" || recOrders.Revision != revOrders || recOrders.Ref != "main" {
		t.Fatalf("unexpected orders record: %+v", recOrders)
	}
	// Unauthorized repository must fail closed.
	if _, err := h.SyncFactory(t.Context(), runtime.FactoryTarget{Repository: "github/evil/app"}, nil); err == nil {
		t.Fatal("synced unauthorized repo")
	}
	// Local path and PR refs must be rejected by SyncFactory.
	if _, err := h.SyncFactory(t.Context(), runtime.FactoryTarget{Repository: "github/org/billing", Path: t.TempDir()}, nil); err == nil {
		t.Fatal("accepted local path via SyncFactory")
	}
	if _, err := h.SyncFactory(t.Context(), runtime.FactoryTarget{Repository: "github/org/billing", Ref: "refs/pull/42/head"}, nil); err == nil {
		t.Fatal("accepted PR ref via SyncFactory")
	}
	if _, err := h.SyncFactory(t.Context(), runtime.FactoryTarget{Repository: "github/org/billing", Ref: revBilling}, nil); err == nil {
		t.Fatal("accepted raw commit SHA as factory ref")
	}
	// Controller secrets must never be allowed in worker Config.Secrets.
	badCfg := cfg
	badCfg.Secrets = []string{"TEST_GH"}
	if runtime.NewHost(badCfg).ServiceCheck() == nil {
		t.Fatal("accepted forge token in worker secrets allowlist")
	}
	h.Close()

	// Restart a fresh Host with NO Config.Factories — must hydrate both factories from SQL!
	cfg.Factories = nil
	h2 := runtime.NewHost(cfg)
	defer h2.Close()
	if err := h2.PrepareService(t.Context()); err != nil {
		t.Fatalf("prepare service failed: %v", err)
	}
	rtB, err := h2.Resolve("github/org/billing", "")
	if err != nil || rtB.Plan.Repository != "github/org/billing" {
		t.Fatalf("resolve billing: %v", err)
	}
	// Plan.Digest must not change when unrelated Config.Factories entries are added.
	digestBefore := rtB.Plan.Digest
	rtB.Config.Factories = []runtime.FactoryTarget{{Repository: "github/org/new-repo"}}
	if rtB.Check().Digest != digestBefore {
		t.Fatal("Config.Factories poisoned Plan.Digest")
	}
	rtO, err := h2.Resolve("", "orders")
	if err != nil || rtO.Plan.Repository != "github/org/orders" {
		t.Fatalf("resolve orders: %v", err)
	}
	// Conflicting repository + factory must fail.
	if _, err := h2.Resolve("github/org/billing", "orders"); err == nil {
		t.Fatal("accepted conflicting repository and factory")
	}

	// Submit and execute one run per factory.
	rB, err := rtB.SubmitContext(t.Context(), runtime.Request{Prompt: "Check billing"})
	if err != nil || rB.Factory != "github/org/billing" || rB.Revision != revBilling {
		t.Fatalf("submit billing: %+v err=%v", rB, err)
	}
	if err := rtB.Execute(t.Context(), rB); err != nil || rB.Status != "completed" {
		t.Fatalf("execute billing: %+v err=%v", rB, err)
	}

	// Update orders .factory/ on main and resync.
	if err := os.WriteFile(filepath.Join(workOrders, ".factory", "workers", "foreman", "worker.md"), []byte("---\nworkerRole: foreman\n---\nUpdated orders instructions.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, workOrders, "add", ".")
	gitCmd(t, workOrders, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "update factory")
	gitCmd(t, workOrders, "push", "-q", "origin", "main")
	revOrders2 := gitCmd(t, workOrders, "rev-parse", "HEAD")

	resynced, err := h2.ResyncFactory(t.Context(), "orders", &storage.Write{Actor: "admin"})
	if err != nil || resynced.Revision != revOrders2 {
		t.Fatalf("resync orders: %+v err=%v", resynced, err)
	}

	// Disable billing and verify it is unloaded, cannot be resynced silently, and audit trail is recorded.
	if _, err := h2.DisableFactory("billing", &storage.Write{Actor: "admin"}); err != nil {
		t.Fatal(err)
	}
	if h2.ByName("billing") != nil || h2.ByRepo("github/org/billing") != nil {
		t.Fatal("disabled factory still active")
	}
	if _, err := h2.ResyncFactory(t.Context(), "billing", nil); err != storage.Conflict {
		t.Fatalf("resyncing disabled factory should conflict, got %v", err)
	}
	events, err := h2.Store.FactoryEvents("github/org/billing")
	if err != nil || len(events) != 2 || events[0].Actor != "provision" || events[1].Action != "disable" || events[1].Actor != "admin" {
		t.Fatalf("unexpected billing audit events: %+v err=%v", events, err)
	}
	if _, err := h2.Store.Get(rB.ID); err != nil {
		t.Fatalf("history lost after disable: %v", err)
	}
}
