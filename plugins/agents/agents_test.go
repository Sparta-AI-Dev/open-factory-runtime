package agents

import (
	"context"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"strings"
	"testing"
)

type capture struct{ cmd plugin.Command }

func (c *capture) Execute(ctx context.Context, cmd plugin.Command) (string, error) {
	c.cmd = cmd
	return "example private", nil
}
func TestAdapters(t *testing.T) {
	for agent, prefix := range map[string]string{"codex": "exec", "antigravity": "-p", "claude-code": "-p", "opencode": "run"} {
		c := &capture{}
		out, e := (Adapter{agent, Programs[agent], c}).Run(t.Context(), plugin.Request{Prompt: "hello", Model: "test", Secrets: map[string]string{"TOKEN": "private"}})
		if e != nil || strings.Contains(out, "private") || c.cmd.Input != "hello" || c.cmd.Args[0] != prefix || !strings.Contains(strings.Join(c.cmd.Args, " "), "--model test") {
			t.Fatal(agent, out, c.cmd, e)
		}
	}
}
