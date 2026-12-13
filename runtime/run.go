package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	f "github.com/Sparta-AI-Dev/open-factory-runtime/factory"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
	"os"
	"slices"
	"strings"
	"time"
)

type Request struct {
	Prompt, Worker, Automation, Delivery, PlanDigest, Ref string
	Write                                                 *storage.Write
}

func (rt *Runtime) Submit(req Request) (*storage.Run, error) {
	return rt.SubmitContext(context.Background(), req)
}

var ErrInvalidRef = errors.New("ref requires a single forge repository, check ofr plan")

func (rt *Runtime) SubmitContext(ctx context.Context, req Request) (*storage.Run, error) {
	if req.PlanDigest != "" && req.PlanDigest != rt.Plan.Digest {
		return nil, fmt.Errorf("OFR201: plan digest mismatch")
	}
	if e := rt.Ready(); e != nil {
		return nil, e
	}
	if req.Ref != "" && (rt.Plan.Source != "forge" || len(rt.Plan.Repositories) > 0) {
		return nil, ErrInvalidRef
	}
	if e := rt.Open(false); e != nil {
		return nil, e
	}
	fac := rt.Factory
	r := &storage.Run{
		SourceRef:  rt.source,
		Write:      req.Write,
		Prompt:     req.Prompt,
		Worker:     req.Worker,
		Automation: req.Automation,
		Digest:     rt.Plan.Digest,
		Revision:   rt.Plan.Revision,
		Repository: rt.Plan.Repository,
	}
	if req.Automation != "" {
		a, ok := fac.Automations[req.Automation]
		if !ok || a.Data["enabled"] == false {
			return nil, fmt.Errorf("automation unavailable")
		}
		r.Worker = f.Str(a.Data["worker"])
		r.Stage = f.Str(a.Data["stage"])
		r.Prompt = a.Body + "\n" + r.Prompt
	}
	if r.Worker == "" {
		r.Worker = fac.Foreman
	}
	if fac.Workers[r.Worker].Data == nil {
		return nil, fmt.Errorf("unknown worker")
	}
	if r.Stage == "" && r.Worker == fac.Foreman && fac.Root["blueprint"] != nil {
		r.Stage = "start"
	}
	if len(rt.Plan.Repositories) > 0 {
		if err := rt.prepareRepos(ctx, r, r.Worker); err != nil {
			return nil, err
		}
	} else if rt.Plan.Source == "forge" {
		repo := rt.Plan.repo
		repo.Ref = req.Ref
		src, branch, err := rt.fetchSource(ctx, repo)
		if err != nil {
			return nil, err
		}
		r.Revision, r.SourceRef, r.BaseRef = src.Revision, src.Ref, branch
	} else if rt.Plan.Checkout != "" {
		r.BaseRef = localBranch(rt.Plan.Checkout)
	}
	r.SourceDigest = fac.Digest
	r.Workers = rt.Plan.Workers
	snapshot, e := json.Marshal(fac)
	if e != nil {
		return nil, e
	}
	r.Snapshot = snapshot
	created, e := rt.Store.Create(r, req.Delivery)
	if !created {
		return nil, e
	}
	return r, e
}
func (rt *Runtime) Run(ctx context.Context, req Request) (*storage.Run, error) {
	r, e := rt.SubmitContext(ctx, req)
	if e != nil || r == nil {
		return r, e
	}
	return r, rt.Execute(ctx, r)
}

func reviewed(r *storage.Run) string {
	fields := []any{r.Digest, r.Revision, r.Stage, r.GateID, r.GatePrompt, r.History, r.Artifacts, r.PatchRef}
	if len(r.Sources) > 0 {
		fields = append(fields, r.Sources)
	}
	b, _ := json.Marshal(fields)
	return storage.Hash(b)
}

var ErrInvalidAnswer = errors.New("invalid gate answer")

func (rt *Runtime) Decide(ctx context.Context, r *storage.Run, answer string, w *storage.Write) error {
	if r.Status != "waiting" || r.Digest != rt.Plan.Digest || r.Reviewed != reviewed(r) || r.Expires > 0 && time.Now().Unix() >= r.Expires {
		return storage.Conflict
	}
	if strings.TrimSpace(answer) == "" || strings.Contains(r.Answers, "|") && !slices.Contains(strings.Split(r.Answers, "|"), answer) {
		return fmt.Errorf("%w: expected %s", ErrInvalidAnswer, r.Answers)
	}
	for _, ref := range r.Artifacts {
		if _, e := rt.Store.Read(ctx, r.ID, ref); e != nil {
			return fmt.Errorf("invalid checkpoint: %w", e)
		}
	}
	if w == nil {
		w = &storage.Write{Actor: "standalone"}
	}
	w.Decision = answer
	r.Approved = strings.EqualFold(strings.TrimSpace(answer), "approve")
	r.Write = w
	r.History = append(r.History, "human "+r.Gate+": "+answer)
	if r.GateAnswers == nil {
		r.GateAnswers = map[string]string{}
	}
	r.GateAnswers[r.Gate] = answer
	r.GateOpen = false
	r.Gate = ""
	r.GatePrompt = ""
	r.Answers = ""
	r.Expires = 0
	r.GateIndex++
	return rt.Store.Save(r, "queued", "")
}
func (rt *Runtime) Resume(ctx context.Context, id, answer string) (*storage.Run, error) {
	if e := rt.Open(false); e != nil {
		return nil, e
	}
	r, e := rt.Store.Get(id)
	if e != nil {
		return nil, e
	}
	if r.Status == "waiting" {
		if e = rt.Decide(ctx, r, answer, nil); e != nil {
			return nil, e
		}
	} else if answer != "" {
		return nil, storage.Conflict
	}
	return r, rt.Execute(ctx, r)
}
func (rt *Runtime) Cancel(r *storage.Run, w *storage.Write) error {
	status := "cancelled"
	switch r.Status {
	case "running":
		status = "cancel_requested"
	case "queued", "waiting":
	default:
		return storage.Conflict
	}
	r.Write = w
	return rt.Store.Save(r, status, "")
}
func (rt *Runtime) Execute(parent context.Context, r *storage.Run) error {
	if e := rt.Ready(); e != nil {
		return e
	}
	if r.Status != "queued" {
		return fmt.Errorf("cannot start %s run", r.Status)
	}
	if r.Digest != rt.Plan.Digest {
		r.Error = "OFR201: factory changed"
		if e := rt.Store.Save(r, "blocked", ""); e != nil {
			return e
		}
		return errors.New(r.Error)
	}
	if e := rt.Store.Save(r, "running", ""); e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()
	id := r.ID
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				status, err := rt.Store.Status(id)
				if err != nil || status == "cancel_requested" || status == "cancelled" {
					cancel()
					return
				}
			}
		}
	}()
	e := rt.drive(ctx, r)
	if e == nil {
		return nil
	}
	// Reload before classifying a lost acknowledgement or a cancellation race.
	current, err := rt.Store.Get(id)
	if err != nil {
		return err
	}
	if current.Status == "cancel_requested" {
		status := "cancelled"
		effect := ""
		if current.Attempt != "" {
			status = "outcome_unknown"
			effect = "unknown"
		}
		return rt.Store.Save(current, status, effect)
	}
	if current.Status != "running" || current.Version != r.Version {
		return e
	}
	status, effect := "failed", ""
	if current.Attempt != "" {
		effect = "failed"
		if rt.Config.AgentCore.ARN != "" || ctx.Err() != nil {
			status = "outcome_unknown"
			effect = "unknown"
		}
	}
	current.Error = e.Error()
	if err = rt.Store.Save(current, status, effect); err != nil {
		return err
	}
	*r = *current
	return e
}
func (rt *Runtime) publish(ctx context.Context, r *storage.Run, name string, data []byte) (string, error) {
	ref, e := rt.Artifacts.Put(ctx, r.ID, name, data)
	if e != nil {
		return "", e
	}
	if ref != "" {
		if _, e = rt.Store.Read(ctx, r.ID, ref); e != nil {
			return "", e
		}
		if !slices.Contains(r.Artifacts, ref) {
			r.Artifacts = append(r.Artifacts, ref)
		}
	}
	return ref, nil
}
func (rt *Runtime) drive(ctx context.Context, r *storage.Run) error {
	base, e := os.MkdirTemp("", "ofr-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(base)
	var w workspace

	for {
		if e = ctx.Err(); e != nil {
			return e
		}
		s, err := transition(rt.Factory, r)
		if err != nil {
			return err
		}
		if s.worker == "" {
			if len(r.History) > 0 {
				if _, e = rt.publish(ctx, r, "execution.log", []byte(strings.Join(r.History, "\n"))); e != nil {
					return e
				}
			}
			if r.Gate == "" {
				return rt.Store.Save(r, "completed", "")
			}
			r.GateID = storage.ID()
			r.Reviewed = reviewed(r)
			if rt.Config.Service.Deployment != "" {
				hours := rt.Config.Service.GateHours
				if hours == 0 {
					hours = 168
				}
				r.Expires = time.Now().Add(time.Duration(hours) * time.Hour).Unix()
			}
			return rt.Store.Save(r, "waiting", "")
		}
		if r.Step >= 64 {
			return errors.New("execution budget exceeded")
		}
		b, err := rt.binding(s.worker, r.Automation)
		if err != nil {
			return err
		}
		loaded := len(r.Sources)
		if err := rt.prepareRepos(ctx, r, s.worker); err != nil {
			return err
		}
		if w.dir == "" || loaded != len(r.Sources) {
			dir, err := os.MkdirTemp(base, "step-")
			if err != nil {
				return err
			}
			w, e = rt.restore(ctx, r, dir)
			if e != nil {
				return e
			}
		}
		prompt := instructions(rt.Factory, r, s)
		if len(prompt) > 8<<20 {
			return errors.New("prompt budget exceeded")
		}
		r.Step++
		r.Attempt = storage.ID()
		r.Session = storage.ID() + storage.ID()
		r.Input = storage.Hash([]byte(prompt + "\x00" + r.Digest + "\x00" + r.PatchRef))
		r.Target = b.name + "@" + rt.Config.Image + rt.Config.AgentCore.ARN
		deadline, _ := ctx.Deadline()
		r.Deadline = deadline.Unix()
		if e = rt.Store.Save(r, "running", "started"); e != nil {
			return e
		}
		if e = rt.Store.Alive(); e != nil {
			return e
		}
		var out string
		if rt.Config.AgentCore.ARN != "" {
			out, err = rt.remote(ctx, r, w, b, prompt)
		} else {
			out, err = b.agent.Run(ctx, plugin.Request{Prompt: prompt, Workspace: w.dir, Secrets: b.env, Model: b.model})
		}
		if err != nil {
			for _, secret := range b.env {
				if secret != "" && strings.Contains(err.Error(), secret) {
					return errors.New("worker failed (credential redacted)")
				}
			}
			return err
		}
		if len(out) > 1<<20 {
			return errors.New("worker output exceeds 1 MiB")
		}
		patch, err := w.patch(ctx)
		if err != nil {
			return err
		}
		for _, secret := range b.env {
			if secret != "" {
				if strings.Contains(string(patch), secret) {
					return errors.New("refusing patch containing credentials")
				}
				out = strings.ReplaceAll(out, secret, "[redacted]")
			}
		}
		r.Patch = patch
		r.PatchRef = ""
		if len(patch) > 0 {
			if r.PatchRef, e = rt.publish(ctx, r, "changes.patch", patch); e != nil {
				return e
			}
		}
		r.Output = out
		r.History = append(r.History, s.worker+" ["+r.Stage+"]: "+out)
		if e = s.finish(r, out); e != nil {
			return e
		}
		if e = rt.Store.Save(r, "running", "finished"); e != nil {
			return e
		}
	}
}
