package runtime_test

import (
	"context"
	"errors"
	"github.com/Sparta-AI-Dev/open-factory-runtime/runtime"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentProcesses(t *testing.T) {
	for _, name := range []string{"codex", "claude-code", "antigravity", "opencode", "custom"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "adapter")
			script := "#!/bin/sh\ncat > instructions.txt\nprintf 'hello from " + name + "'\n"
			if name == "custom" {
				script = `#!/bin/sh
cat > instructions.txt
printf '{"jsonrpc":"2.0","id":1,"result":"hello from custom"}'
`
			}
			if e := os.WriteFile(path, []byte(script), 0700); e != nil {
				t.Fatal(e)
			}
			cfg := config(t)
			cfg.Trusted = true
			cfg.Override = name
			cfg.Agents = map[string]struct{ Command, Credential string }{name: {Command: path, Credential: "OFR_EMPTY_FIXTURE"}}
			rt, e := runtime.New("../examples/hello-world", cfg)
			if e != nil {
				t.Fatal(e)
			}
			defer rt.Close()
			r, e := rt.Run(t.Context(), runtime.Request{Prompt: "Canary task"})
			if e != nil {
				t.Fatal(e)
			}
			if r.Output != "hello from "+name || !strings.Contains(string(r.Patch), "Canary task") {
				t.Fatal(r)
			}
		})
	}
}

type failUpload struct{}

func (failUpload) Put(context.Context, string, string, []byte) (string, error) {
	return "", errors.New("offline")
}
func TestUploadFailure(t *testing.T) {
	rt, e := runtime.New("../examples/hello-world", config(t))
	if e != nil {
		t.Fatal(e)
	}
	defer rt.Close()
	rt.Artifacts = failUpload{}
	r, e := rt.Run(t.Context(), runtime.Request{})
	if e == nil || r.Status != "failed" || len(r.Artifacts) != 0 {
		t.Fatal(r, e)
	}
}
func TestSharedResume(t *testing.T) {
	if os.Getenv("OFR_TEST_URL") == "" {
		t.Skip("set OFR_TEST_URL")
	}
	cfg := config(t)
	cfg.Storage.State.Type = "postgres"
	cfg.Storage.State.ConnectionString.Env = "OFR_TEST_URL"
	open := func() *runtime.Runtime {
		rt, e := runtime.New("../examples/workflows/human-approval", cfg)
		if e != nil {
			t.Fatal(e)
		}
		if e = rt.Open(true); e != nil {
			t.Fatal(e)
		}
		return rt
	}
	rt := open()
	r, e := rt.Run(t.Context(), runtime.Request{Prompt: storage.ID()})
	rt.Close()
	if e != nil {
		t.Fatal(e)
	}
	rt = open()
	defer rt.Close()
	r, e = rt.Resume(t.Context(), r.ID, "approve")
	if e != nil || r.Status != "completed" {
		t.Fatal(r, e)
	}
}
