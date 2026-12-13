package intake

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
