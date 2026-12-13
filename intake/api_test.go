package intake

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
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

func TestServiceLifecycle(t *testing.T) {
	dir := t.TempDir()
	var cfg runtime.Config
	cfg.Storage.State.Path = filepath.Join(dir, "state.db")
	cfg.Storage.Artifacts.Path = filepath.Join(dir, "files")
	cfg.Service.Deployment = "demo"
	cfg.Service.Clients = map[string]runtime.Principal{
		"reviewer": {Token: "TEST_REVIEW", Permissions: []string{"read", "approve", "cancel"}},
		"app":      {Token: "TEST_APP", Permissions: []string{"submit"}},
	}
	token, app := storage.ID(), storage.ID()
	t.Setenv("TEST_REVIEW", token)
	t.Setenv("TEST_APP", app)
	fresh := func() *runtime.Runtime {
		rt, e := runtime.New("../examples/workflows/human-approval", cfg)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(rt.Close)
		return rt
	}
	rt := fresh()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	if rt.PrepareService(t.Context()) == nil {
		t.Fatal("created service during startup")
	}
	if _, e := os.Stat(cfg.Storage.State.Path); !os.IsNotExist(e) {
		t.Fatal("created missing database")
	}
	must(rt.Provision(t.Context()))
	rt.Close()
	rt = fresh()
	must(rt.PrepareService(t.Context()))
	if _, e := storage.Open(cfg.Storage.State, cfg.Storage.Artifacts, rt.Factory.Name, false); e == nil {
		t.Fatal("standalone bypass")
	}
	call := func(auth, path, key, body string, code int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, "/v1/runs"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+auth)
		req.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		Handler(rt).ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("%s: %d expected %d: %s", path, w.Code, code, w.Body.String())
		}
		return w.Body.String()
	}
	call("bad", "", "", "", 401)
	call(app, "", "", "", 403)
	body := `{"task":"plan"}`
	call(app, "", "", body, 400)
	call(app, "", "bad-ref", `{"task":"plan","ref":"main"}`, 400)
	call(app, "", "bad-field", `{"task":"plan","title":""}`, 400)
	receipt := call(app, "", "one", body, 202)
	if call(app, "", "one", body, 202) != receipt {
		t.Fatal("receipt changed")
	}
	call(app, "", "one", `{"task":"other"}`, 409)
	var got storage.Receipt
	must(json.Unmarshal([]byte(receipt), &got))
	load := func() *storage.Run { r, e := rt.Store.Get(got.ID); must(e); return r }
	r := load()
	must(rt.Execute(t.Context(), r))
	rt.Close()
	rt = fresh()
	must(rt.PrepareService(t.Context()))
	r = load()
	if r.Status != "waiting" || r.GateID == "" {
		t.Fatal(r.Status)
	}
	if !strings.Contains(call(token, "?limit=1", "", "", 200), r.ID) {
		t.Fatal("list missing run")
	}
	path := "/" + r.ID
	if !strings.Contains(call(token, path, "", "", 200), r.Reviewed) {
		t.Fatal("gate missing")
	}
	call(token, path+"/artifacts/0", "", "", 200)
	decision := fmt.Sprintf(`{"answer":"approve","version":%d,"digest":"%s"}`, r.Version, r.Reviewed)
	gate := path + "/gates/" + r.GateID + "/decisions"
	call(app, gate, "two", decision, 403)
	call(token, gate, "wrong", strings.Replace(decision, r.Reviewed, "changed", 1), 409)
	call(token, gate, "two", strings.Replace(decision, "approve", "typo", 1), 400)
	call(token, path+"/cancel", "cancel", decision, 400)
	res := call(token, gate, "two", decision, 202)
	if call(token, gate, "two", decision, 202) != res {
		t.Fatal("decision replay")
	}
	call(token, gate, "other", decision, 409)
	r = load()
	must(rt.Execute(t.Context(), r))
	if load().Status != "completed" {
		t.Fatal("approval failed")
	}
	call(token, path+"/cancel", "cancel", `{"version":0}`, 409)
	must(json.Unmarshal([]byte(call(app, "", "third", body, 202)), &got))
	call(token, "/"+got.ID+"/cancel", "stop", `{"version":0}`, 202)
	if load().Status != "cancelled" {
		t.Fatal("cancel failed")
	}
	must(json.Unmarshal([]byte(call(app, "", "lost", body, 202)), &got))
	r = load()
	r.Step = 1
	r.Attempt = storage.ID()
	must(rt.Store.Save(r, "running", "started"))
	rt.Close()
	rt = fresh()
	must(rt.PrepareService(t.Context()))
	if load().Status != "outcome_unknown" {
		t.Fatal("unsafe replay")
	}
	rt.Close()
	must(fresh().Abandon(t.Context(), r.ID, "checked worker logs"))
}
func TestNoManagementByDefault(t *testing.T) {
	rt, e := runtime.New("../examples/hello-world", runtime.Config{})
	if e != nil {
		t.Fatal(e)
	}
	w := httptest.NewRecorder()
	Handler(rt).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/runs", nil))
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}

type stubForge struct {
	snap  plugin.SourceSnapshot
	calls int
}

func (s *stubForge) Fetch(_ context.Context, spec plugin.RepoSpec) (plugin.SourceSnapshot, error) {
	out := s.snap
	if spec.Ref != "" {
		out.Ref = spec.Ref
	}
	return out, nil
}
func (s *stubForge) Publish(_ context.Context, req plugin.PublishRequest) (plugin.Publication, error) {
	s.calls++
	return plugin.Publication{
		URL:      "https://github.com/" + req.Repo.Owner + "/" + req.Repo.Name + "/pull/99",
		Number:   99,
		Branch:   req.HeadBranch,
		Base:     req.BaseRef,
		Revision: req.BaseRevision,
		Draft:    req.Draft,
	}, nil
}

func TestServiceForgeFetchAndPublish(t *testing.T) {
	dir := t.TempDir()
	facDir := filepath.Join(dir, "factory")
	if err := os.MkdirAll(filepath.Join(facDir, "workers", "foreman"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(facDir, "workers", "foreman", "worker.md"), []byte("---\nworkerRole: foreman\n---\nWork."), 0600); err != nil {
		t.Fatal(err)
	}
	facYAML := "schemaVersion: '0.1'\nname: api-forge\ncodeForges: [github]\nrepositories: [{owner: team, name: app}]\nworkerDefaults: {harness: {type: mock, model: ''}}\n"
	if err := os.WriteFile(filepath.Join(facDir, "factory.yaml"), []byte(facYAML), 0600); err != nil {
		t.Fatal(err)
	}

	var cfg runtime.Config
	cfg.Storage.State.Path = filepath.Join(dir, "state.db")
	cfg.Storage.Artifacts.Path = filepath.Join(dir, "files")
	cfg.Service.Deployment = "forge-svc"
	cfg.Service.Clients = map[string]runtime.Principal{
		"app":       {Token: "TEST_SVC_APP", Permissions: []string{"submit", "read"}},
		"publisher": {Token: "TEST_SVC_PUB", Permissions: []string{"read", "publish"}},
	}
	cfg.Forges = map[string]runtime.ForgeConfig{
		"github": {
			Allow:   []string{"team/*"},
			Publish: runtime.PublishPolicy{Enabled: true},
		},
	}
	appTok, pubTok := storage.ID(), storage.ID()
	t.Setenv("TEST_SVC_APP", appTok)
	t.Setenv("TEST_SVC_PUB", pubTok)

	rt, err := runtime.New(facDir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	fg := &stubForge{snap: plugin.SourceSnapshot{
		Repository: "github/team/app",
		Revision:   "1111111111111111111111111111111111111111",
		Ref:        "main",
		Pack:       []byte("stub-pack-bytes"),
	}}
	rt.Forges["github"] = fg
	rt.Check()
	if err := rt.Provision(t.Context()); err != nil {
		t.Fatal(err)
	}
	rt.Close()

	rt, err = runtime.New(facDir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	rt.Forges["github"] = fg
	rt.Check()
	if err := rt.PrepareService(t.Context()); err != nil {
		t.Fatal(err)
	}

	call := func(auth, method, path, key, body string, code int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/v1/runs"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+auth)
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		Handler(rt).ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("%s %s: %d expected %d: %s", method, path, w.Code, code, w.Body.String())
		}
		return w.Body.String()
	}

	receiptRaw := call(appTok, "POST", "", "sub-1", `{"task":"Update docs","ref":"release"}`, 202)
	var rec storage.Receipt
	if err := json.Unmarshal([]byte(receiptRaw), &rec); err != nil {
		t.Fatal(err)
	}
	r, err := rt.Store.Get(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.Repository != "github/team/app" || r.BaseRef != "release" || r.Revision != fg.snap.Revision {
		t.Fatalf("unexpected run metadata: %+v", r)
	}
	// Simulate completed run with verified patch artifact.
	ref, err := rt.Store.Put(t.Context(), r.ID, "changes.patch", []byte("diff --git a/a b/a\n"))
	if err != nil {
		t.Fatal(err)
	}
	r.PatchRef = ref
	r.Artifacts = append(r.Artifacts, ref)
	if err := rt.Store.Save(r, "completed", ""); err != nil {
		t.Fatal(err)
	}

	// Client without publish permission gets 403.
	pubBody := fmt.Sprintf(`{"version":%d,"title":"Docs update"}`, r.Version)
	call(appTok, "POST", "/"+r.ID+"/publish", "pub-1", pubBody, 403)
	// Stale version gets 409.
	call(pubTok, "POST", "/"+r.ID+"/publish", "pub-stale", `{"version":0}`, 409)
	// Authorized publish succeeds and replays idempotently.
	pubResp := call(pubTok, "POST", "/"+r.ID+"/publish", "pub-1", pubBody, 202)
	if !strings.Contains(pubResp, "https://github.com/team/app/pull/99") {
		t.Fatalf("missing publication URL: %s", pubResp)
	}
	if call(pubTok, "POST", "/"+r.ID+"/publish", "pub-1", pubBody, 202) != pubResp || fg.calls != 1 {
		t.Fatalf("publish replay mismatch or double call: calls=%d", fg.calls)
	}
	// Duplicate publish with a new key gets 409.
	call(pubTok, "POST", "/"+r.ID+"/publish", "pub-2", fmt.Sprintf(`{"version":%d}`, r.Version+1), 409)
	// GET /v1/runs/{id} exposes repository, revision, and publication.
	got := call(pubTok, "GET", "/"+r.ID, "", "", 200)
	if !strings.Contains(got, `"publication"`) || !strings.Contains(got, `"github/team/app"`) {
		t.Fatalf("GET run missing forge fields: %s", got)
	}
}

func makeBareFactoryRepo(t *testing.T, root, owner, name string) string {
	t.Helper()
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, b, err)
		}
	}
	bare := filepath.Join(root, owner, name+".git")
	if err := os.MkdirAll(bare, 0700); err != nil {
		t.Fatal(err)
	}
	git(bare, "init", "--bare", "--initial-branch=main", "-q")

	work := t.TempDir()
	git(work, "init", "--initial-branch=main", "-q")
	for _, sub := range []string{".factory/workers/foreman", ".factory/automations/issues", ".factory/automations/hook", ".factory/webhooks"} {
		if err := os.MkdirAll(filepath.Join(work, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	facYAML := "schemaVersion: '0.1'\nname: " + name + "\ncodeForges: [github]\nrepositories:\n  - {owner: " + owner + ", name: " + name + "}\nworkerDefaults:\n  harness: {type: mock, model: ''}\n"
	if err := os.WriteFile(filepath.Join(work, ".factory/factory.yaml"), []byte(facYAML), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, ".factory/workers/foreman/worker.md"), []byte("---\nworkerRole: foreman\n---\nHandle "+name+".\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, ".factory/automations/issues/automation.md"), []byte("---\ntriggers:\n  - {provider: github, event: issues, filter: {action: opened}}\n---\nTriage GitHub issue.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, ".factory/automations/hook/automation.md"), []byte("---\ntriggers:\n  - {provider: webhook, event: task}\n---\nHandle task webhook.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, ".factory/webhooks/task.yaml"), []byte("secretName: TEST_TASK_HOOK\ndeliveryIdHeader: X-Delivery-ID\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git(work, "add", ".")
	git(work, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "init")
	git(work, "remote", "add", "origin", bare)
	git(work, "push", "-q", "origin", "main")
	return bare
}

func TestMultiFactoryServiceHTTP(t *testing.T) {
	dir := t.TempDir()
	gitRoot := filepath.Join(dir, "repos")
	makeBareFactoryRepo(t, gitRoot, "org", "billing")
	makeBareFactoryRepo(t, gitRoot, "org", "orders")

	adminTok, appTok := storage.ID(), storage.ID()
	ghSecret, taskSecret := storage.ID(), storage.ID()
	t.Setenv("TEST_MF_ADMIN", adminTok)
	t.Setenv("TEST_MF_APP", appTok)
	t.Setenv("TEST_MF_GH_TOKEN", "ghp_multi_http_secret_12345")
	t.Setenv("TEST_MF_GH_HOOK", ghSecret)
	t.Setenv("TEST_TASK_HOOK", taskSecret)

	var cfg runtime.Config
	cfg.Service.Deployment = "mf-http"
	cfg.Service.Multi = true
	cfg.Service.Clients = map[string]runtime.Principal{
		"admin": {Token: "TEST_MF_ADMIN", Permissions: []string{"read", "submit", "admin"}},
		"app":   {Token: "TEST_MF_APP", Permissions: []string{"read", "submit"}},
	}
	cfg.Storage.State.Path = filepath.Join(dir, "state.db")
	cfg.Storage.Artifacts.Path = filepath.Join(dir, "files")
	cfg.Forges = map[string]runtime.ForgeConfig{
		"github": {
			Token:         "TEST_MF_GH_TOKEN",
			WebhookSecret: "TEST_MF_GH_HOOK",
			Allow:         []string{"org/*"},
			GitURL:        "file://" + filepath.ToSlash(gitRoot),
		},
	}

	h := runtime.NewHost(cfg)
	if err := h.Provision(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.Close()

	h = runtime.NewHost(cfg)
	defer h.Close()
	if err := h.PrepareService(t.Context()); err != nil {
		t.Fatal(err)
	}
	handler := HandlerHost(h)

	req := func(tok, method, path, key, body string, code int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if tok != "" {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s %s: %d expected %d: %s", method, path, w.Code, code, w.Body.String())
		}
		return w.Body.String()
	}

	// Non-admin cannot register factories; HTTP must reject local path & PR refs.
	req(appTok, "POST", "/v1/factories", "reg-0", `{"repository":"github/org/billing"}`, 403)
	req(adminTok, "POST", "/v1/factories", "reg-path", `{"repository":"github/org/billing","path":"/tmp"}`, 400)
	req(adminTok, "POST", "/v1/factories", "reg-pr", `{"repository":"github/org/billing","ref":"refs/pull/1/head"}`, 400)
	// Admin registers billing and orders via HTTP, with idempotent replay.
	regBody := `{"repository":"github/org/billing"}`
	regResp := req(adminTok, "POST", "/v1/factories", "reg-1", regBody, 202)
	if req(adminTok, "POST", "/v1/factories", "reg-1", regBody, 202) != regResp {
		t.Fatal("factory registration replay mismatch")
	}
	req(adminTok, "POST", "/v1/factories", "reg-2", `{"repository":"github/org/orders"}`, 202)

	// List & get factories.
	list := req(appTok, "GET", "/v1/factories", "", "", 200)
	if !strings.Contains(list, "github/org/billing") || !strings.Contains(list, "github/org/orders") {
		t.Fatalf("missing factories in list: %s", list)
	}
	if !strings.Contains(req(appTok, "GET", "/v1/factories/billing", "", "", 200), `"plan"`) {
		t.Fatal("missing plan in factory detail")
	}

	// Submit runs: omitting repository/factory fails in multi-factory mode.
	req(appTok, "POST", "/v1/runs", "run-bad", `{"task":"No target"}`, 400)
	rBilling := req(appTok, "POST", "/v1/runs", "run-1", `{"repository":"github/org/billing","task":"Fix invoice"}`, 202)
	rOrders := req(appTok, "POST", "/v1/runs", "run-2", `{"factory":"orders","task":"Fix cart"}`, 202)
	if !strings.Contains(rBilling, `"queued"`) || !strings.Contains(rOrders, `"queued"`) {
		t.Fatalf("unexpected run receipts: %s / %s", rBilling, rOrders)
	}
	// Filter runs by repository and by factory.
	filtered := req(appTok, "GET", "/v1/runs?repository=github/org/billing", "", "", 200)
	if !strings.Contains(filtered, "github/org/billing") || strings.Contains(filtered, "github/org/orders") {
		t.Fatalf("repository filter leaked runs: %s", filtered)
	}
	filteredFac := req(appTok, "GET", "/v1/runs?factory=orders", "", "", 200)
	if !strings.Contains(filteredFac, "github/org/orders") || strings.Contains(filteredFac, "github/org/billing") {
		t.Fatalf("factory filter leaked runs: %s", filteredFac)
	}
	req(appTok, "GET", "/v1/runs?repository=github/org/billing&factory=orders", "", "", 400)

	// Per-factory webhook route: POST /webhooks/{factory}/{name}
	whReq := httptest.NewRequest("POST", "/webhooks/billing/task", strings.NewReader(`{"task":"From Actions"}`))
	whReq.Header.Set("Authorization", "Bearer "+taskSecret)
	whReq.Header.Set("X-Delivery-ID", "act-1")
	whRec := httptest.NewRecorder()
	handler.ServeHTTP(whRec, whReq)
	if whRec.Code != 202 || strings.TrimSpace(whRec.Body.String()) == "[]" {
		t.Fatalf("per-factory webhook failed: %d %s", whRec.Code, whRec.Body.String())
	}
	// Single-factory /webhooks/{name} must NOT match in multi-factory mode.
	oldWh := httptest.NewRequest("POST", "/webhooks/task", strings.NewReader(`{"task":"Legacy"}`))
	oldWh.Header.Set("Authorization", "Bearer "+taskSecret)
	oldRec := httptest.NewRecorder()
	handler.ServeHTTP(oldRec, oldWh)
	if oldRec.Code != 404 {
		t.Fatalf("expected 404 on /webhooks/task in multi-factory mode, got %d", oldRec.Code)
	}

	// Org-level GitHub webhook: POST /webhooks/github
	sign := func(body string) string {
		mac := hmac.New(sha256.New, []byte(ghSecret))
		mac.Write([]byte(body))
		return fmt.Sprintf("sha256=%x", mac.Sum(nil))
	}
	ghCall := func(event, delivery, body, sig string, code int) string {
		t.Helper()
		r := httptest.NewRequest("POST", "/webhooks/github", strings.NewReader(body))
		r.Header.Set("X-GitHub-Event", event)
		r.Header.Set("X-GitHub-Delivery", delivery)
		r.Header.Set("X-Hub-Signature-256", sig)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("gh webhook %s: %d expected %d: %s", event, w.Code, code, w.Body.String())
		}
		return strings.TrimSpace(w.Body.String())
	}
	// Bad signature rejected before JSON parse.
	ghCall("issues", "gh-1", `not-json`, "sha256=bad", 401)
	// Ping succeeds.
	ghCall("ping", "gh-ping", `{}`, sign(`{}`), 200)
	// Issue opened on registered org/orders dispatches a run!
	issueBody := `{"action":"opened","repository":{"full_name":"org/orders"}}`
	ids := ghCall("issues", "gh-del-1", issueBody, sign(issueBody), 202)
	if ids == "[]" || !strings.HasPrefix(ids, `["`) {
		t.Fatalf("expected run ID from GitHub org webhook, got %s", ids)
	}
	// Duplicate delivery deduplicated to [].
	if dup := ghCall("issues", "gh-del-1", issueBody, sign(issueBody), 202); dup != "[]" {
		t.Fatalf("expected [] for duplicate delivery, got %s", dup)
	}
	// Unregistered repo in same org fails closed with 202 [].
	unregBody := `{"action":"opened","repository":{"full_name":"org/unregistered"}}`
	if got := ghCall("issues", "gh-del-2", unregBody, sign(unregBody), 202); got != "[]" {
		t.Fatalf("expected [] for unregistered repo, got %s", got)
	}

	// Resync & disable factory via admin API.
	req(adminTok, "POST", "/v1/factories/orders/sync", "sync-1", `{}`, 202)
	req(adminTok, "DELETE", "/v1/factories/orders", "del-bad", `{"extra":true}`, 400)
	req(adminTok, "DELETE", "/v1/factories/orders", "del-1", "", 202)
	req(adminTok, "POST", "/v1/factories/orders/sync", "sync-disabled", `{}`, 409)
	req(appTok, "POST", "/v1/runs", "run-disabled", `{"factory":"orders","task":"Should 404"}`, 404)
}
