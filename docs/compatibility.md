# Experimental OFS 0.1 profile

Pinned [specification](../spec/upstream/SPEC.md) and nine schemas from `a2e08ab586c0c962b19a74cec89781c8bd6f88fa`. Update together with provenance and rerun the example suite.

| Feature | Current execution profile |
|---|---|
| Validation | Offline JSON Schema plus cross-resource, worker, gate, graph, trigger and evaluation checks. This is partial conformance. |
| Workers | One foreman, named direct tasks, blueprint stages, worker skill precedence and inherited model or harness settings. Single operator-bound checkout. No free-form sibling spawning. |
| Blueprints | Nested scopes, directed transitions, ordered gates with optional worker-evaluated conditions, explicit human decisions and bounded loops. Conditional edges ask the scope worker to select a declared target unless a gate matches exactly. CLI sessions use reconstructed transcript context. Native session continuity and independent child run IDs are pending. |
| Intake | Top-level exact JSON filters combined with AND. Webhook provider uses the resource name as event. Bearer, token query parameter and GitHub SHA-256 signatures. Five-field UTC cron and standard descriptors. No missed-tick backfill. |
| Runners | Trusted standalone processes, Docker and an experimental AgentCore adapter. Service Docker workers use offline networking. Empty network policy uses Docker offline mode. Custom egress, setup commands, hardware requirements and MCP bindings are unsupported. |
| Evaluation | Scorer and benchmark files are validated only. No quality decision, publication or release is implied. |
| Extensions | Unknown x- fields contribute to the digest but do not grant new capabilities. |

Use `validate` to check syntax and invariants and `plan` to see detected execution blockers. A passing plan cannot guarantee provider authentication, container contents, network access or model availability. It does not contact a provider.

## Operator configuration

Select `--config PATH` explicitly or use `~/.ofr/config.yaml`. OFR does not auto-execute configuration from a factory. For model shorthand set `agent: codex`. An explicit harness wins unless `--agent` is supplied. Overrides that would switch a pinned model or auth binding are rejected.

```yaml
agent: codex
agents:
  codex:
    command: /opt/tools/codex
    credential: CODEX_API_KEY
secrets: [TEAM_CODEX_KEY]
```

Named secrets require an operator allowlist. Agent credential variables are scoped to the selected adapter. Select a worker image with `--image IMAGE` or `image: IMAGE` in the operator file. Docker execution expects the credential variable and agent executable in the configured environment and image respectively. For webhooks set the declared secretName in the listener environment. Do not place values in YAML.
