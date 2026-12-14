# Experimental OFS 0.1 profile

Pinned [specification](../spec/upstream/SPEC.md) and nine schemas from `a2e08ab586c0c962b19a74cec89781c8bd6f88fa`. Update together with provenance and rerun the example suite.

## Validation and execution by OFS section

This table describes the experimental profile. The [pinned specification](../spec/upstream/SPEC.md) defines the requirements. A valid resource can still need capabilities outside this runtime.

| OFS section | What OFR checks | What OFR executes and where it stops |
|---|---|---|
| §§1–3 Files and identity | Offline schema, path, YAML and resource reference checks. | Unknown `x-` fields affect the digest and grant no capabilities. |
| §4 Inheritance and skills | Resolves worker defaults and overrides. Discovers nested `SKILL.md` files and rejects duplicate skill names within one scope. | A worker skill overrides a shared skill with the same containing directory name. Selected skill text goes into the prompt. Harness-native, on-demand loading is pending. |
| §5.1 Factory | Validates repository references, inherits a sole forge and combines worker and automation `requiredRepos`. | One local checkout or pinned service revision, or multiple authorized GitHub snapshots. Deferred sources load on first use. Multi-repository runs save one combined patch. PR publication is limited to a single non-deferred repository. |
| §5.2 Workers | Checks the foreman, runner references and `spawnableBy` names. A blueprint forbids `spawnableBy`. | Named workers and inherited harnesses. No dynamic sibling spawning. Reasoning levels and MCP bindings are unsupported. |
| §5.3 Blueprints | Checks scope, worker references, reachability and gate order. Stage [inputs and outputs](../spec/upstream/schemas/factory.schema.json#L371) must be prose strings. | Nested stages, ordered gates, exact answer routing and bounded loops. Other conditions require a worker to return a declared choice. Workers receive reconstructed transcript context. Shared inline sessions and separate child runs with scoped context are pending. |
| §5.4 Automations | Checks targets, triggers and cron expressions. | Top-level exact JSON filters combined with AND. Five-field UTC cron and standard descriptors. No missed-tick backfill. |
| §5.5 Runners | Checks platform definitions and binding compatibility. | Trusted standalone processes, Docker and experimental AgentCore. Service Docker workers are offline. Custom egress, setup commands and hardware requirements are unsupported. |
| §5.6 Webhooks | Checks delivery header restrictions and authentication configuration. | Resource name selects the event. Bearer, query token and GitHub SHA-256 signatures are supported. |
| §5.7 Scorers | Validates scorer files and references. | No grading or automatic sampling. |
| §5.8 Benchmarks | Validates suites, tasks and references. | No matrix execution or comparison reports. |

Use `validate` to check syntax and invariants and `plan` to see detected execution blockers. A passing plan cannot guarantee provider authentication, container contents, network access or model availability. It does not contact a provider.

## Operator configuration

OFR reads deployment settings only from the file you select with `--config PATH`. For example, save local settings in `.runtime/config.yaml` and run `ofr plan --config .runtime/config.yaml`. Choose a file you trust because it can specify commands to run on your host. Keep secret values in the environment.

For model shorthand set `agent: codex`. An explicit harness wins unless `--agent` is supplied. Overrides that would switch a pinned model or auth binding are rejected.

```yaml
agent: codex
agents:
  codex:
    command: /opt/tools/codex
    credential: CODEX_API_KEY
forges:
  github:
    token: GITHUB_TOKEN
    allow: [my-org/*]
    publish:
      enabled: true
      draft: true
      branchPrefix: ofr/
      requireApproval: true
```

With `requireApproval: true`, the latest human gate answer must be `approve`. This can be a plan approval before the final patch exists.

Declare [worker secret names](secrets.md) in the factory and set the corresponding environment variables on the OFR process. Forge access requires an operator allowlist. Forge tokens remain strictly in the controller and are never passed to workers. Agent credential variables are scoped to the selected adapter. Select a worker image with `--image IMAGE` or `image: IMAGE` in the operator file. Docker execution expects the credential variable and agent executable in the configured environment and image respectively. For webhooks set the declared secretName in the listener environment. Do not place values in YAML.
