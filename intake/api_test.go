package intake

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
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
		URL:      "https://github.com/" + req.Owner + "/" + req.Name + "/pull/99",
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
