// Package intake authenticates and routes events. It never executes an agent in an HTTP handler.
package intake

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"

	f "github.com/Sparta-AI-Dev/open-factory-runtime/factory"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugins/forges"
	"github.com/Sparta-AI-Dev/open-factory-runtime/runtime"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
	"github.com/robfig/cron/v3"
)

func Match(t f.Map, event plugin.Event) bool {
	if t["provider"] != event.Provider || t["event"] != event.Event {
		return false
	}
	for k, v := range f.Obj(t["filter"]) {
		got, ok := event.Payload[k]
		if !ok || !reflect.DeepEqual(got, v) {
			return false
		}
	}
	return true
}

func submit(ctx context.Context, rt *runtime.Runtime, event plugin.Event, name string) (*storage.Run, error) {
	b, e := json.Marshal(event.Payload)
	if e != nil {
		return nil, e
	}
	key := ""
	if event.Delivery != "" {
		key = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%q/%q/%q/%q", event.Provider, event.Event, name, event.Delivery))))
	}
	return rt.SubmitContext(ctx, runtime.Request{Automation: name, Prompt: string(b), Delivery: key})
}

func Dispatch(rt *runtime.Runtime, event plugin.Event) ([]*storage.Run, error) {
	return DispatchContext(context.Background(), rt, event)
}

func DispatchContext(ctx context.Context, rt *runtime.Runtime, event plugin.Event) ([]*storage.Run, error) {
	result := []*storage.Run{}
	for _, n := range f.Keys(rt.Factory.Automations) {
		a := rt.Factory.Automations[n].Data
		if a["enabled"] == false {
			continue
		}
		for _, v := range f.List(a["triggers"]) {
			if Match(f.Obj(v), event) {
				r, e := submit(ctx, rt, event, n)
				if e != nil {
					return result, e
				}
				if r != nil {
					result = append(result, r)
				}
				break
			}
		}
	}
	return result, nil
}

type scheduler struct {
	mu      sync.Mutex
	cron    *cron.Cron
	entries map[string][]cron.EntryID
	ctx     context.Context
}

func newScheduler(ctx context.Context) *scheduler {
	return &scheduler{
		cron:    cron.New(cron.WithLocation(time.UTC)),
		entries: map[string][]cron.EntryID{},
		ctx:     ctx,
	}
}

func (s *scheduler) sync(key string, rt *runtime.Runtime) error {
	if s == nil {
		return nil
	}
	// Validate all cron expressions before mutating active schedules.
	type job struct {
		expr, autoName string
		trig, schedDef f.Map
		idx            int
	}
	var pending []job
	if rt != nil {
		for name, doc := range rt.Factory.Automations {
			if doc.Data["enabled"] == false {
				continue
			}
			for i, v := range f.List(doc.Data["triggers"]) {
				t := f.Obj(v)
				sc := f.Obj(t["schedule"])
				if sc == nil {
					continue
				}
				expr := f.Str(sc["cron"])
				if _, err := cron.ParseStandard(expr); err != nil {
					return err
				}
				pending = append(pending, job{expr: expr, autoName: name, trig: t, schedDef: sc, idx: i})
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.entries[key] {
		s.cron.Remove(id)
	}
	delete(s.entries, key)
	var ids []cron.EntryID
	for _, j := range pending {
		j := j
		id, err := s.cron.AddFunc(j.expr, func() {
			event := plugin.Event{
				Provider: "schedule",
				Event:    "cron_fired",
				Delivery: fmt.Sprintf("%d-%d", j.idx, time.Now().Unix()),
				Payload:  f.Map{"name": j.schedDef["name"]},
			}
			if Match(j.trig, event) {
				if _, err := submit(s.ctx, rt, event, j.autoName); err != nil {
					log.Print(err)
				}
			}
		})
		if err != nil {
			for _, prev := range ids {
				s.cron.Remove(prev)
			}
			return err
		}
		ids = append(ids, id)
	}
	if len(ids) > 0 {
		s.entries[key] = ids
	}
	return nil
}

func (s *scheduler) remove(key string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.entries[key] {
		s.cron.Remove(id)
	}
	delete(s.entries, key)
}

func handleWebhook(w http.ResponseWriter, r *http.Request, rt *runtime.Runtime, name string) {
	if rt == nil {
		http.NotFound(w, r)
		return
	}
	h := rt.Factory.Webhooks[name].Data
	if h == nil || h["enabled"] == false {
		http.NotFound(w, r)
		return
	}
	raw, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if e != nil {
		w.WriteHeader(413)
		return
	}
	secret, _ := rt.Secrets.Lookup(f.Str(h["secretName"]))
	if secret == "" {
		w.WriteHeader(503)
		return
	}
	got, want := r.Header.Get("Authorization"), "Bearer "+secret
	switch h["authMode"] {
	case "url-token":
		got = r.URL.Query().Get("token")
		want = secret
	case "signature":
		if h["signatureScheme"] != "github" {
			w.WriteHeader(403)
			return
		}
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(raw)
		got = r.Header.Get("X-Hub-Signature-256")
		want = fmt.Sprintf("sha256=%x", mac.Sum(nil))
	}
	if !hmac.Equal([]byte(want), []byte(got)) {
		w.WriteHeader(401)
		return
	}
	var payload f.Map
	if json.Unmarshal(raw, &payload) != nil || payload == nil {
		w.WriteHeader(400)
		return
	}
	id := ""
	if key := f.Str(h["deliveryIdHeader"]); key != "" {
		id = r.Header.Get(key)
		if strings.TrimSpace(id) == "" {
			w.WriteHeader(400)
			return
		}
	}
	runs, e := DispatchContext(r.Context(), rt, plugin.Event{Provider: "webhook", Event: name, Payload: payload, Delivery: id})
	if e != nil {
		w.WriteHeader(503)
		return
	}
	writeRunIDs(w, runs)
}

func writeRunIDs(w http.ResponseWriter, runs []*storage.Run) {
	ids := []string{}
	for _, run := range runs {
		ids = append(ids, run.ID)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(202)
	json.NewEncoder(w).Encode(ids)
}

func handleGitHubOrgWebhook(w http.ResponseWriter, r *http.Request, h *runtime.Host, sched *scheduler) {
	fc := h.Config.Forges["github"]
	if fc.WebhookSecret == "" {
		http.NotFound(w, r)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		w.WriteHeader(413)
		return
	}
	secret, _ := h.Secrets.Lookup(fc.WebhookSecret)
	if secret == "" {
		w.WriteHeader(503)
		return
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(raw)
	want := fmt.Sprintf("sha256=%x", mac.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(r.Header.Get("X-Hub-Signature-256"))) {
		w.WriteHeader(401)
		return
	}
	ghEvent := strings.TrimSpace(r.Header.Get("X-GitHub-Event"))
	if ghEvent == "ping" {
		w.WriteHeader(200)
		fmt.Fprintln(w, "ok")
		return
	}
	delivery := strings.TrimSpace(r.Header.Get("X-GitHub-Delivery"))
	if ghEvent == "" || delivery == "" {
		w.WriteHeader(400)
		return
	}
	var payload f.Map
	if json.Unmarshal(raw, &payload) != nil || payload == nil {
		w.WriteHeader(400)
		return
	}
	fullName := f.Str(f.Obj(payload["repository"])["full_name"])
	if fullName == "" {
		writeRunIDs(w, nil)
		return
	}
	spec, err := forges.ParseRepo("github/" + fullName)
	if err != nil || !forges.Allowed("github", spec.Owner, spec.Name, fc.Allow) {
		writeRunIDs(w, nil)
		return
	}
	rt := h.ByRepo(spec.ID())
	if rt == nil {
		writeRunIDs(w, nil)
		return
	}
	// Optional auto-sync ONLY on pushes to the factory's configured trusted branch (never PR heads).
	if fc.AutoSync && ghEvent == "push" {
		if rec, _, err := h.Record(spec.ID()); err == nil && rec.Ref != "" && f.Str(payload["ref"]) == "refs/heads/"+rec.Ref {
			syncCtx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			_, err := h.ResyncFactory(syncCtx, spec.ID(), &storage.Write{Actor: "github:autoSync"})
			cancel()
			if err != nil {
				log.Printf("auto-sync %s: %v", spec.ID(), err)
			} else if updated := h.ByRepo(spec.ID()); updated != nil {
				rt = updated
				if err := sched.sync(spec.ID(), updated); err != nil {
					log.Printf("reschedule %s: %v", spec.ID(), err)
				}
			}
		}
	}
	runs, err := DispatchContext(r.Context(), rt, plugin.Event{
		Provider: "github",
		Event:    ghEvent,
		Delivery: delivery,
		Payload:  payload,
	})
	if err != nil {
		w.WriteHeader(503)
		return
	}
	writeRunIDs(w, runs)
}

func Handler(rt *runtime.Runtime) http.Handler {
	return HandlerHost(runtime.SingleHost(rt))
}

func HandlerHost(h *runtime.Host) http.Handler {
	return handlerHost(h, nil)
}

func handlerHost(h *runtime.Host, sched *scheduler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	if h.Config.Forges["github"].WebhookSecret != "" {
		mux.HandleFunc("POST /webhooks/github", func(w http.ResponseWriter, r *http.Request) {
			handleGitHubOrgWebhook(w, r, h, sched)
		})
	}
	if !h.IsMulti() {
		rt := h.Single()
		mux.HandleFunc("POST /webhooks/{name}", func(w http.ResponseWriter, r *http.Request) {
			handleWebhook(w, r, rt, r.PathValue("name"))
		})
	} else {
		mux.HandleFunc("POST /webhooks/{factory}/{name}", func(w http.ResponseWriter, r *http.Request) {
			handleWebhook(w, r, h.ByName(r.PathValue("factory")), r.PathValue("name"))
		})
	}
	api{h: h, sched: sched}.routes(mux)
	return mux
}

func Start(ctx context.Context, rt *runtime.Runtime, addr string) error {
	if e := rt.Ready(); e != nil {
		return e
	}
	for name, hook := range rt.Factory.Webhooks {
		key := f.Str(hook.Data["secretName"])
		if value, _ := rt.Secrets.Lookup(key); hook.Data["enabled"] != false && value == "" {
			return fmt.Errorf("set %s before starting webhook %s", key, name)
		}
	}
	return StartHost(ctx, runtime.SingleHost(rt), addr)
}

func StartHost(ctx context.Context, h *runtime.Host, addr string) error {
	if err := h.PrepareService(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sched := newScheduler(ctx)
	for key, rt := range h.Active() {
		if err := sched.sync(key, rt); err != nil {
			return err
		}
	}
	srv := http.Server{
		Addr:              addr,
		Handler:           handlerHost(h, sched),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
	}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe(); cancel() }()
	sched.cron.Start()
	jobs := make(chan struct{}, 4)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-ticker.C:
			if err := h.Store.Alive(); err != nil {
				log.Print(err)
				cancel()
				break loop
			}
			if err := h.Expire(); err != nil {
				log.Print(err)
				continue
			}
			free := cap(jobs) - len(jobs)
			if free == 0 {
				continue
			}
			ids, e := h.Store.IDs("queued", free, 0)
			if e != nil {
				log.Print(e)
				continue
			}
			for _, id := range ids {
				r, e := h.Store.Get(id)
				if e != nil {
					log.Print(e)
					continue
				}
				rt := h.ForRun(r)
				if rt == nil {
					r.Error = "OFR201: factory disabled or unregistered"
					if err := h.Store.Save(r, "blocked", ""); err != nil && !errors.Is(err, storage.Conflict) {
						log.Print(err)
					}
					continue
				}
				jobs <- struct{}{}
				go func(run *storage.Run, target *runtime.Runtime) {
					defer func() { <-jobs }()
					if err := target.Execute(ctx, run); err != nil && !errors.Is(err, storage.Conflict) {
						log.Print(err)
					}
				}(r, rt)
			}
		}
	}
	<-sched.cron.Stop().Done()
	srv.Shutdown(context.Background())
	for range cap(jobs) {
		jobs <- struct{}{}
	}
	e := <-done
	if errors.Is(e, http.ErrServerClosed) {
		return nil
	}
	return e
}
