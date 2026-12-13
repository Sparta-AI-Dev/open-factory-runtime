// Package intake authenticates and routes events. It never executes an agent in an HTTP handler.
package intake

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	f "github.com/Sparta-AI-Dev/open-factory-runtime/factory"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"github.com/Sparta-AI-Dev/open-factory-runtime/runtime"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
	"github.com/robfig/cron/v3"
	"io"
	"log"
	"net/http"
	"reflect"
	"strings"
	"time"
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
func Handler(rt *runtime.Runtime) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("POST /webhooks/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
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
		ids := []string{}
		for _, run := range runs {
			ids = append(ids, run.ID)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(202)
		json.NewEncoder(w).Encode(ids)
	})
	api{rt}.routes(mux)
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
	if e := rt.PrepareService(ctx); e != nil {
		return e
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sched := cron.New(cron.WithLocation(time.UTC))
	for name, doc := range rt.Factory.Automations {
		if doc.Data["enabled"] == false {
			continue
		}
		for i, v := range f.List(doc.Data["triggers"]) {
			t := f.Obj(v)
			s := f.Obj(t["schedule"])
			if s == nil {
				continue
			}
			_, e := sched.AddFunc(f.Str(s["cron"]), func() {
				event := plugin.Event{Provider: "schedule", Event: "cron_fired", Delivery: fmt.Sprintf("%d-%d", i, time.Now().Unix()), Payload: f.Map{"name": s["name"]}}
				if Match(t, event) {
					if _, err := submit(ctx, rt, event, name); err != nil {
						log.Print(err)
					}
				}
			})
			if e != nil {
				return e
			}
		}
	}
	srv := http.Server{Addr: addr, Handler: Handler(rt), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 20 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe(); cancel() }()
	sched.Start()
	jobs := make(chan struct{}, 4)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-ticker.C:
			if err := rt.Store.Alive(); err != nil {
				log.Print(err)
				cancel()
				break loop
			}
			if err := rt.Expire(); err != nil {
				log.Print(err)
				continue
			}
			free := cap(jobs) - len(jobs)
			if free == 0 {
				continue
			}
			ids, e := rt.Store.IDs("queued", free, 0)
			if e != nil {
				log.Print(e)
				continue
			}
			for _, id := range ids {
				r, e := rt.Store.Get(id)
				if e != nil {
					log.Print(e)
					continue
				}
				jobs <- struct{}{}
				go func() {
					defer func() { <-jobs }()
					if err := rt.Execute(ctx, r); err != nil && !errors.Is(err, storage.Conflict) {
						log.Print(err)
					}
				}()
			}
		}
	}
	<-sched.Stop().Done()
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
