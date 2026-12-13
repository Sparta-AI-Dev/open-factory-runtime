package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugins/agents"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugins/runners"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// The pilot uses bounded inline inputs and outputs. No controller credentials
// or storage write capabilities are delegated to the worker.
const maxMessage = 8 << 20

type invocation struct {
	Protocol, Attempt, Revision, Agent, Model, Prompt string
	Pack, Patch                                       []byte
	Deadline                                          int64
}
type result struct {
	Protocol, Attempt, Output string
	Patch                     []byte
}

func (rt *Runtime) remote(ctx context.Context, r *storage.Run, w workspace, b binding, prompt string) (string, error) {
	c := rt.Config.AgentCore
	q := invocation{Protocol: "ofr.step.v1", Attempt: r.Attempt, Revision: r.Revision, Agent: b.name, Model: b.model, Prompt: prompt, Patch: r.Patch, Deadline: r.Deadline}
	var err error
	if len(r.Sources) > 0 {
		head, e := w.git(ctx, "rev-parse", "HEAD")
		if e != nil {
			return "", e
		}
		q.Revision = strings.TrimSpace(string(head))
	}
	if q.Revision != "" {
		q.Pack, err = w.input(ctx, []byte(q.Revision+"\n"), "pack-objects", "--stdout", "--revs")
		if err != nil {
			return "", err
		}
	}
	data, err := json.Marshal(q)
	if err != nil || len(data) > maxMessage {
		return "", errors.New("remote input exceeds 8 MiB")
	}
	d, err := os.MkdirTemp("", "ofr-call-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(d)
	in, out := filepath.Join(d, "input"), filepath.Join(d, "output")
	if err = os.WriteFile(in, data, 0600); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "aws", "bedrock-agentcore", "invoke-agent-runtime", "--agent-runtime-arn", c.ARN, "--region", c.Region, "--qualifier", c.Qualifier, "--runtime-session-id", r.Session, "--content-type", "application/json", "--accept", "application/json", "--payload", "fileb://"+in, "--cli-read-timeout", "1800", out)
	cmd.Env = append(os.Environ(), "AWS_MAX_ATTEMPTS=1", "AWS_PAGER=")
	if err = cmd.Run(); err != nil {
		return "", errors.New("agent invocation did not return a confirmed result")
	}
	if info, e := os.Stat(out); e != nil || info.Size() > maxMessage {
		return "", errors.New("missing or oversized worker response")
	}
	data, err = os.ReadFile(out)
	if err != nil {
		return "", err
	}
	var res result
	if json.Unmarshal(data, &res) != nil || res.Protocol != q.Protocol || res.Attempt != q.Attempt {
		return "", errors.New("invalid worker receipt")
	}
	if len(r.Patch) > 0 {
		if _, err = w.input(ctx, r.Patch, "apply", "-R", "--index", "-"); err != nil {
			return "", err
		}
	}
	return res.Output, apply(ctx, w, res.Patch)
}

// WorkerHandler is intended exclusively for deployment behind AgentCore IAM.
func WorkerHandler(tool string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ping", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "Healthy"})
	})
	mux.HandleFunc("POST /invocations", func(w http.ResponseWriter, r *http.Request) {
		var q invocation
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxMessage))
		if dec.Decode(&q) != nil || q.Protocol != "ofr.step.v1" || q.Agent != tool || q.Attempt == "" || time.Now().Unix() >= q.Deadline || q.Deadline > time.Now().Add(30*time.Minute).Unix()+60 {
			http.Error(w, "invalid invocation", 400)
			return
		}
		ctx, cancel := context.WithDeadline(r.Context(), time.Unix(q.Deadline, 0))
		defer cancel()
		res, e := perform(ctx, q)
		data, err := json.Marshal(res)
		if e != nil || err != nil || len(data) > maxMessage {
			http.Error(w, "worker failed", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
	})
	return mux
}
func perform(ctx context.Context, q invocation) (result, error) {
	var res result
	prog, ok := agents.Programs[q.Agent]
	if !ok || (q.Revision != "") != (len(q.Pack) != 0) || strings.Trim(q.Revision, "0123456789abcdef") != "" {
		return res, errors.New("unsupported invocation")
	}
	d, e := os.MkdirTemp("", "ofr-worker-")
	if e != nil {
		return res, e
	}
	defer os.RemoveAll(d)
	w, e := checkout(ctx, d, "", "")
	if e != nil {
		return res, e
	}
	if e = restorePack(ctx, w, q.Revision, q.Pack); e != nil {
		return res, e
	}
	if e = apply(ctx, w, q.Patch); e != nil {
		return res, e
	}
	secrets := map[string]string{}
	if key := agents.Credentials[q.Agent]; key != "" {
		if val := os.Getenv(key); val != "" {
			secrets[key] = val
		}
	}
	a := agents.Adapter{Name: q.Agent, Program: prog, Runner: runners.Local{}}
	text, e := a.Run(ctx, plugin.Request{Prompt: q.Prompt, Workspace: w.dir, Secrets: secrets, Model: q.Model})
	if e != nil {
		return res, e
	}
	patch, e := w.patch(ctx)
	if e != nil {
		return res, e
	}
	for _, v := range secrets {
		if strings.Contains(string(patch), v) {
			return res, errors.New("credential in patch")
		}
	}
	return result{q.Protocol, q.Attempt, text, patch}, nil
}
