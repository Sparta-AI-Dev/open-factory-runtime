package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"strings"
)

var Programs = map[string]string{"mock": "", "codex": "codex", "claude-code": "claude", "antigravity": "agy", "opencode": "opencode"}
var Credentials = map[string]string{"codex": "CODEX_API_KEY", "claude-code": "ANTHROPIC_API_KEY", "antigravity": "GEMINI_API_KEY", "opencode": "OPENAI_API_KEY"}

type Adapter struct {
	Name, Program string
	Runner        plugin.Runner
}

func (a Adapter) Run(ctx context.Context, r plugin.Request) (string, error) {
	cmd := plugin.Command{Program: a.Program, Input: r.Prompt, Env: r.Secrets, Dir: r.Workspace}
	switch a.Name {
	case "mock":
		cmd.Input = "Mock result: " + r.Prompt[:min(len(r.Prompt), 256)]
		if cmd.Program == "" {
			return cmd.Input, nil
		}
		cmd.Env = nil
		return a.Runner.Execute(ctx, cmd)
	case "codex":
		cmd.Args = []string{"exec", "--skip-git-repo-check", "--sandbox", "workspace-write"}
	case "claude-code":
		cmd.Args = []string{"-p", "--output-format", "text"}
	case "antigravity":
		cmd.Args = []string{"-p", "Follow the instructions on stdin.", "--output-format", "text"}
	case "opencode":
		cmd.Args = []string{"run"}
	default:
		b, e := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "agent.v1.run", "params": map[string]string{"prompt": r.Prompt, "model": r.Model}})
		if e != nil {
			return "", e
		}
		cmd.Input = string(b) + "\n"
		raw, e := a.Runner.Execute(ctx, cmd)
		if e != nil {
			return "", e
		}
		var resp struct {
			JSONRPC string
			ID      int
			Result  *string
			Error   any
		}
		if json.Unmarshal([]byte(raw), &resp) != nil || resp.ID != 1 || resp.JSONRPC != "2.0" || resp.Result == nil || resp.Error != nil {
			return "", fmt.Errorf("invalid plugin response or plugin error")
		}
		return *resp.Result, nil
	}
	if r.Model != "" {
		cmd.Args = append(cmd.Args, "--model", r.Model)
	}
	if a.Name == "codex" {
		cmd.Args = append(cmd.Args, "-")
	}
	out, e := a.Runner.Execute(ctx, cmd)
	for _, v := range r.Secrets {
		if v != "" {
			out = strings.ReplaceAll(out, v, "[redacted]")
		}
	}
	return out, e
}
