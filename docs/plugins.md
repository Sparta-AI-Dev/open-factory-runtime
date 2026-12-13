# Extend OFR

Import `github.com/Sparta-AI-Dev/open-factory-runtime/runtime`. Construct a runtime with `runtime.New(directory, runtime.Config{})`, defer `rt.Close()`, then use `rt.Run(ctx, runtime.Request{Prompt: "review"})` or use `intake.Start(ctx, rt, "127.0.0.1:8080")` with a separate [provisioned service configuration](api.md).

For an in-process adapter implement [plugin.Agent](../plugin/plugin.go), register it in `rt.Agents["my-tool"]` before standalone execution, and call `rt.Check()`. In-process plugins are restricted to trusted standalone execution. Runner, secret and artifact contracts are small Go interfaces. Event sources can feed `intake.Dispatch` with authenticated plugin.Event values.

## External agent

Set `workerDefaults.harness` to `{type: echo, model: ""}`. Install this executable on a trusted path and supply its absolute path through `agents.echo.command` in the operator configuration. Local execution requires --trusted.

```python
#!/usr/bin/env python3
import json, sys
req = json.loads(sys.stdin.readline())
assert req["method"] == "agent.v1.run"
print(json.dumps({"jsonrpc": "2.0", "id": req["id"], "result": req["params"]["prompt"]}))
```

Each invocation is one process with a single JSON-RPC 2.0 request over stdin. The params contain prompt and model. The working directory is the candidate. Return a string result and reserve stderr for diagnostics. A nonzero exit, error response or mismatched ID fails the step. The runtime never downloads executables from a factory. This v1 method covers agents only. See [adapter tests](../plugins/agents/agents_test.go).
