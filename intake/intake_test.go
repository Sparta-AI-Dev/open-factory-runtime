package intake

import (
	"github.com/Sparta-AI-Dev/open-factory-runtime/runtime"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebhook(t *testing.T) {
	t.Setenv("MONITORING_TOKEN", "private")
	cfg := runtime.Config{}
	cfg.Storage.State.Type = "memory"
	rt, e := runtime.New("../examples/triggers/webhook", cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer rt.Close()
	send := func(token, severity string) int {
		req := httptest.NewRequest("POST", "/webhooks/monitoring", strings.NewReader(`{"severity":"`+severity+`"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Delivery-ID", "123")
		w := httptest.NewRecorder()
		Handler(rt).ServeHTTP(w, req)
		return w.Code
	}
	if send("bad", "high") != 401 || send("private", "low") != 202 || send("private", "high") != 202 || send("private", "high") != 202 {
		t.Fatal("incorrect response")
	}
	ids, e := rt.Store.IDs("queued", 2, 0)
	if e != nil || len(ids) != 1 {
		t.Fatal(ids, e)
	}
	row, e := rt.Store.Get(ids[0])
	if e != nil || strings.Contains(row.Prompt, "private") || !strings.Contains(row.Prompt, "high") {
		t.Fatal(row, e)
	}
	if e = rt.Execute(t.Context(), row); e != nil {
		t.Fatal(e)
	}
}
