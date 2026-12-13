package intake

import (
	"crypto/hmac"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Sparta-AI-Dev/open-factory-runtime/runtime"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
)

type api struct{ rt *runtime.Runtime }
type fields = map[string]any

func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func problem(w http.ResponseWriter, e error) {
	switch {
	case errors.Is(e, runtime.ErrInvalidAnswer):
		send(w, 400, fields{"error": "invalid gate answer"})
	case errors.Is(e, runtime.ErrPublishUnavailable), errors.Is(e, runtime.ErrInvalidRef):
		send(w, 400, fields{"error": e.Error()})
	case errors.Is(e, sql.ErrNoRows):
		send(w, 404, fields{"error": "not found"})
	case errors.Is(e, storage.Conflict):
		send(w, 409, fields{"error": "request conflict or stale version"})
	default:
		send(w, 503, fields{"error": "state or verified artifact unavailable"})
	}
}
func summary(r *storage.Run) fields {
	return fields{"id": r.ID, "version": r.Version, "stage": r.Stage, "status": r.Status, "updated": r.Updated}
}
func (a api) routes(mux *http.ServeMux) {
	if len(a.rt.Config.Service.Clients) == 0 || a.rt.Config.Service.Deployment == "" {
		return
	}
	for pattern, perm := range map[string]string{
		"GET /v1/runs": "read", "GET /v1/runs/{id}": "read", "GET /v1/runs/{id}/artifacts/{artifact}": "read",
		"POST /v1/runs": "submit", "POST /v1/runs/{id}/cancel": "cancel", "POST /v1/runs/{id}/gates/{gate}/decisions": "approve",
		"POST /v1/runs/{id}/publish": "publish",
	} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			for who, c := range a.rt.Config.Service.Clients {
				token, ok := a.rt.Secrets.Lookup(c.Token)
				if !ok || len(token) < 24 || !hmac.Equal([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) {
					continue
				}
				// A deployment is one authorization domain. Roles apply to every run in it.
				if !slices.Contains(c.Permissions, perm) {
					send(w, 403, fields{"error": "forbidden"})
					return
				}
				if perm == "read" {
					a.read(w, r)
				} else {
					a.write(w, r, who, perm)
				}
				return
			}
			send(w, 401, fields{"error": "authentication required"})
		})
	}
}
func (a api) read(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	db := a.rt.Store
	if id == "" {
		n := 25
		if v := req.URL.Query().Get("limit"); v != "" {
			n, _ = strconv.Atoi(v)
		}
		if n < 1 || n > 100 {
			send(w, 400, fields{"error": "limit must be 1 to 100"})
			return
		}
		rows, e := db.Page(req.URL.Query().Get("after"), n+1)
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
	if len(r.Sources) > 0 {
		info["repositories"] = r.Revisions()
	}
	if r.Repository != "" {
		info["repository"] = r.Repository
	}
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
func (a api) write(w http.ResponseWriter, req *http.Request, actor, op string) {
	k := req.Header.Get("Idempotency-Key")
	if strings.TrimSpace(k) == "" || len(k) > 200 {
		send(w, 400, fields{"error": "Idempotency-Key required (max 200 bytes)"})
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 1<<20))
	if err != nil {
		send(w, 413, fields{"error": "body exceeds 1 MiB"})
		return
	}
	var submit struct{ Task, Ref string }
	type versioned struct{ Version *int }
	var cancel versioned
	var decision struct {
		versioned
		Answer, Digest string
	}
	var publication struct {
		versioned
		runtime.PublishOptions
	}
	var input any
	var change *versioned
	switch op {
	case "submit":
		input = &submit
	case "cancel":
		input, change = &cancel, &cancel
	case "approve":
		input, change = &decision, &decision.versioned
	case "publish":
		input, change = &publication, &publication.versioned
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if d.Decode(input) != nil || d.Decode(new(any)) != io.EOF {
		send(w, 400, fields{"error": "invalid JSON body"})
		return
	}
	scope, _ := json.Marshal([]string{a.rt.Config.Service.Deployment, actor, op, req.PathValue("id"), req.PathValue("gate"), k})
	write := &storage.Write{Key: storage.Hash(scope), Actor: actor, Hash: storage.Hash(raw)}
	accepted := func(v storage.Receipt) { w.Header().Set("Location", "/v1/runs/"+v.ID); send(w, 202, v) }
	replay := func() bool {
		v, e := a.rt.Store.Replay(write)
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
	if op == "submit" {
		if strings.TrimSpace(submit.Task) == "" {
			send(w, 400, fields{"error": "supply task and optional ref only"})
			return
		}
		r, err = a.rt.SubmitContext(req.Context(), runtime.Request{Prompt: submit.Task, Ref: submit.Ref, Write: write})
	} else {
		r, err = a.rt.Store.Get(req.PathValue("id"))
		if err != nil {
			problem(w, err)
			return
		}
		if change.Version == nil {
			send(w, 400, fields{"error": "expected version"})
			return
		}
		switch {
		case r.Version != *change.Version:
			err = storage.Conflict
		case op == "cancel":
			err = a.rt.Cancel(r, write)
		case op == "publish":
			_, err = a.rt.PublishRun(req.Context(), r, publication.PublishOptions, write)
		case r.GateID != req.PathValue("gate") || r.Reviewed != decision.Digest:
			err = storage.Conflict
		default:
			err = a.rt.Decide(req.Context(), r, decision.Answer, write)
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
