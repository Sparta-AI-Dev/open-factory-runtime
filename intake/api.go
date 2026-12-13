package intake

import (
	"crypto/hmac"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Sparta-AI-Dev/open-factory-runtime/plugins/forges"
	"github.com/Sparta-AI-Dev/open-factory-runtime/runtime"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
)

type api struct {
	h     *runtime.Host
	sched *scheduler
}
type fields = map[string]any

func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func decodeStrict(raw []byte, dst any) error {
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("trailing JSON")
	}
	return nil
}

func readIdempotent(w http.ResponseWriter, req *http.Request) (string, []byte, bool) {
	k := req.Header.Get("Idempotency-Key")
	if strings.TrimSpace(k) == "" || len(k) > 200 {
		send(w, 400, fields{"error": "Idempotency-Key required (max 200 bytes)"})
		return "", nil, false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 1<<20))
	if err != nil {
		send(w, 413, fields{"error": "body exceeds 1 MiB"})
		return "", nil, false
	}
	return k, raw, true
}

func problem(w http.ResponseWriter, e error) {
	switch {
	case errors.Is(e, runtime.ErrInvalidAnswer):
		send(w, 400, fields{"error": "invalid gate answer"})
	case errors.Is(e, runtime.ErrInvalidRef), errors.Is(e, runtime.ErrPublishUnavailable), errors.Is(e, runtime.ErrInvalidFactory):
		send(w, 400, fields{"error": e.Error()})
	case errors.Is(e, sql.ErrNoRows), errors.Is(e, runtime.ErrFactoryNotFound):
		send(w, 404, fields{"error": "not found"})
	case errors.Is(e, storage.Conflict):
		send(w, 409, fields{"error": "request conflict or stale version"})
	default:
		send(w, 503, fields{"error": "state or verified artifact unavailable"})
	}
}

func summary(r *storage.Run) fields {
	out := fields{"id": r.ID, "version": r.Version, "stage": r.Stage, "status": r.Status, "updated": r.Updated}
	if r.Factory != "" {
		out["factory"] = r.Factory
	}
	if r.Repository != "" {
		out["repository"] = r.Repository
	}
	return out
}

func (a api) routes(mux *http.ServeMux) {
	if len(a.h.Config.Service.Clients) == 0 || a.h.Config.Service.Deployment == "" {
		return
	}
	routes := map[string]string{
		"GET /v1/runs":                              "read",
		"GET /v1/runs/{id}":                         "read",
		"GET /v1/runs/{id}/artifacts/{artifact}":    "read",
		"POST /v1/runs":                             "submit",
		"POST /v1/runs/{id}/cancel":                 "cancel",
		"POST /v1/runs/{id}/gates/{gate}/decisions": "approve",
		"POST /v1/runs/{id}/publish":                "publish",
	}
	if a.h.IsMulti() {
		routes["GET /v1/factories"] = "read"
		routes["GET /v1/factories/{factory}"] = "read"
		routes["POST /v1/factories"] = "admin"
		routes["POST /v1/factories/{factory}/sync"] = "admin"
		routes["DELETE /v1/factories/{factory}"] = "admin"
	}
	for pattern, perm := range routes {
		p := pattern
		required := perm
		mux.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			for who, c := range a.h.Config.Service.Clients {
				token, ok := a.h.Secrets.Lookup(c.Token)
				if !ok || len(token) < 24 || !hmac.Equal([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) {
					continue
				}
				// A deployment is one authorization domain. Roles apply to every run in it.
				if !slices.Contains(c.Permissions, required) {
					send(w, 403, fields{"error": "forbidden"})
					return
				}
				switch {
				case strings.HasPrefix(p, "GET /v1/factories"):
					a.readFactory(w, r)
				case required == "admin":
					a.writeFactory(w, r, who, p)
				case required == "read":
					a.readRun(w, r)
				default:
					a.writeRun(w, r, who, required)
				}
				return
			}
			send(w, 401, fields{"error": "authentication required"})
		})
	}
}

func (a api) readFactory(w http.ResponseWriter, req *http.Request) {
	key := req.PathValue("factory")
	if key == "" {
		list, err := a.h.ListRecords()
		if err != nil {
			problem(w, err)
			return
		}
		send(w, 200, fields{"factories": list})
		return
	}
	rec, plan, err := a.h.Record(key)
	if err != nil {
		problem(w, err)
		return
	}
	out := fields{"factory": rec}
	if plan != nil {
		out["plan"] = plan
	}
	send(w, 200, out)
}

func (a api) writeFactory(w http.ResponseWriter, req *http.Request, actor, pattern string) {
	k, raw, ok := readIdempotent(w, req)
	if !ok {
		return
	}
	factoryKey := req.PathValue("factory")
	scope, _ := json.Marshal([]string{a.h.Config.Service.Deployment, actor, pattern, factoryKey, k})
	write := &storage.Write{Key: storage.Hash(scope), Actor: actor, Hash: storage.Hash(raw)}
	replyFactory := func(rec storage.FactoryRecord) {
		w.Header().Set("Location", "/v1/factories/"+rec.Factory)
		send(w, 202, rec)
	}
	replay := func() bool {
		b, e := a.h.Store.ReplayRaw(write)
		if errors.Is(e, sql.ErrNoRows) {
			return false
		}
		if e != nil {
			problem(w, e)
			return true
		}
		var rec storage.FactoryRecord
		if err := json.Unmarshal(b, &rec); err != nil {
			problem(w, err)
			return true
		}
		replyFactory(rec)
		return true
	}
	if replay() {
		return
	}

	var rec storage.FactoryRecord
	var err error
	switch pattern {
	case "POST /v1/factories":
		var input struct {
			Repository string `json:"repository"`
			Factory    string `json:"factory"`
			Ref        string `json:"ref"`
			Subdir     string `json:"subdir"`
		}
		if decodeStrict(raw, &input) != nil {
			send(w, 400, fields{"error": "invalid JSON body"})
			return
		}
		rec, err = a.h.SyncFactory(req.Context(), runtime.FactoryTarget{
			Repository: input.Repository,
			Factory:    input.Factory,
			Ref:        input.Ref,
			Subdir:     input.Subdir,
		}, write)
		if err == nil {
			if rt := a.h.ByRepo(rec.Repository); rt != nil {
				if serr := a.sched.sync(rec.Repository, rt); serr != nil {
					log.Printf("schedule sync %s: %v", rec.Repository, serr)
				}
			}
		}
	case "POST /v1/factories/{factory}/sync":
		if len(strings.TrimSpace(string(raw))) > 0 {
			var empty struct{}
			if decodeStrict(raw, &empty) != nil {
				send(w, 400, fields{"error": "invalid JSON body"})
				return
			}
		}
		rec, err = a.h.ResyncFactory(req.Context(), factoryKey, write)
		if err == nil {
			if rt := a.h.ByRepo(rec.Repository); rt != nil {
				if serr := a.sched.sync(rec.Repository, rt); serr != nil {
					log.Printf("schedule sync %s: %v", rec.Repository, serr)
				}
			}
		}
	case "DELETE /v1/factories/{factory}":
		if len(strings.TrimSpace(string(raw))) > 0 {
			send(w, 400, fields{"error": "DELETE does not accept a request body"})
			return
		}
		rec, err = a.h.DisableFactory(factoryKey, write)
		if err == nil {
			a.sched.remove(rec.Repository)
		}
	}
	if err != nil {
		if !replay() {
			problem(w, err)
		}
		return
	}
	replyFactory(rec)
}

func (a api) readRun(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	db := a.h.Store
	if id == "" {
		n := 25
		if v := req.URL.Query().Get("limit"); v != "" {
			n, _ = strconv.Atoi(v)
		}
		if n < 1 || n > 100 {
			send(w, 400, fields{"error": "limit must be 1 to 100"})
			return
		}
		filterScope := ""
		repoQ := req.URL.Query().Get("repository")
		facQ := req.URL.Query().Get("factory")
		if repoQ != "" {
			spec, err := forges.ParseRepo(repoQ)
			if err != nil {
				send(w, 400, fields{"error": "invalid repository filter"})
				return
			}
			filterScope = spec.ID()
		}
		if facQ != "" {
			facScope := ""
			if rt := a.h.ByName(facQ); rt != nil {
				facScope = rt.Plan.Repository
				if facScope == "" {
					facScope = rt.Factory.Name
				}
			} else if rec, _, err := a.h.Record(facQ); err == nil {
				facScope = rec.Repository
			} else {
				send(w, 200, fields{"runs": []fields{}, "next": ""})
				return
			}
			if filterScope != "" && filterScope != facScope {
				send(w, 400, fields{"error": "repository and factory filters refer to different factories"})
				return
			}
			filterScope = facScope
		}
		rows, e := db.PageScope(filterScope, req.URL.Query().Get("after"), n+1)
		if e != nil {
			problem(w, e)
			return
		}
		list := []fields{}
		after := ""
		for i := range rows {
			if i == n {
				after = rows[n-1].ID
				break
			}
			list = append(list, summary(&rows[i]))
		}
		send(w, 200, fields{"runs": list, "next": after})
		return
	}
	r, e := db.Get(id)
	if e != nil {
		problem(w, e)
		return
	}
	if key := req.PathValue("artifact"); key != "" {
		i, e := strconv.Atoi(key)
		if e != nil || i < 0 || i >= len(r.Artifacts) {
			problem(w, sql.ErrNoRows)
			return
		}
		b, e := db.Read(req.Context(), id, r.Artifacts[i])
		if e != nil {
			problem(w, e)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", "attachment")
		w.Write(b)
		return
	}
	info := summary(r)
	if r.Revision != "" {
		info["revision"] = r.Revision
	}
	if r.Status == "waiting" {
		info["gate"] = fields{"id": r.GateID, "prompt": r.GatePrompt, "answers": r.Answers, "digest": r.Reviewed, "expires": r.Expires}
	}
	if r.Publication != nil {
		info["publication"] = r.Publication
	}
	files := []fields{}
	for i, ref := range r.Artifacts {
		files = append(files, fields{"name": filepath.Base(ref), "href": fmt.Sprintf("/v1/runs/%s/artifacts/%d", id, i)})
	}
	info["artifacts"] = files
	send(w, 200, info)
}

func (a api) writeRun(w http.ResponseWriter, req *http.Request, actor, op string) {
	k, raw, ok := readIdempotent(w, req)
	if !ok {
		return
	}
	scope, _ := json.Marshal([]string{a.h.Config.Service.Deployment, actor, op, req.PathValue("id"), req.PathValue("gate"), req.PathValue("factory"), k})
	write := &storage.Write{Key: storage.Hash(scope), Actor: actor, Hash: storage.Hash(raw)}
	accepted := func(v storage.Receipt) { w.Header().Set("Location", "/v1/runs/"+v.ID); send(w, 202, v) }
	replay := func() bool {
		v, e := a.h.Store.Replay(write)
		if errors.Is(e, sql.ErrNoRows) {
			return false
		}
		if e != nil {
			problem(w, e)
		} else {
			accepted(v)
		}
		return true
	}
	if replay() {
		return
	}
	var r *storage.Run
	var err error
	if op == "submit" {
		var input struct {
			Task, Ref, Repository, Factory string
		}
		if decodeStrict(raw, &input) != nil || strings.TrimSpace(input.Task) == "" {
			send(w, 400, fields{"error": "invalid JSON body"})
			return
		}
		var target *runtime.Runtime
		target, err = a.h.Resolve(input.Repository, input.Factory)
		if err == nil {
			r, err = target.SubmitContext(req.Context(), runtime.Request{Prompt: input.Task, Ref: input.Ref, Write: write})
		}
	} else {
		r, err = a.h.Store.Get(req.PathValue("id"))
		if err != nil {
			problem(w, err)
			return
		}
		target := a.h.ForRun(r)
		switch op {
		case "cancel":
			var input struct{ Version *int }
			if decodeStrict(raw, &input) != nil || input.Version == nil {
				send(w, 400, fields{"error": "expected version"})
				return
			}
			if r.Version != *input.Version || target == nil {
				err = storage.Conflict
			} else {
				err = target.Cancel(r, write)
			}
		case "publish":
			var input struct {
				Title, Body, Base string
				Version           *int
				Draft             *bool
			}
			if decodeStrict(raw, &input) != nil || input.Version == nil {
				send(w, 400, fields{"error": "expected version"})
				return
			}
			if r.Version != *input.Version || target == nil {
				err = storage.Conflict
			} else {
				_, err = target.PublishRun(req.Context(), r, runtime.PublishOptions{Title: input.Title, Body: input.Body, Base: input.Base, Draft: input.Draft}, write)
			}
		default:
			var input struct {
				Answer, Digest string
				Version        *int
			}
			if decodeStrict(raw, &input) != nil || input.Version == nil {
				send(w, 400, fields{"error": "expected version"})
				return
			}
			switch {
			case r.Version != *input.Version || target == nil:
				err = storage.Conflict
			case r.GateID != req.PathValue("gate") || r.Reviewed != input.Digest:
				err = storage.Conflict
			default:
				err = target.Decide(req.Context(), r, input.Answer, write)
			}
		}
	}
	if err != nil {
		if !replay() {
			problem(w, err)
		}
		return
	}
	accepted(storage.Receipt{ID: r.ID, Status: r.Status, Version: r.Version, Publication: r.Publication})
}
