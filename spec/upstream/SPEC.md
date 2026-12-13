# Open Factory Spec (v0.1)

The **Open Factory Spec** defines a portable, repository-native file format for declaring a **Software Factory**: its workers, skills, multi-stage blueprint workflows, event-driven automations, execution runners, webhooks, quality scorers, and benchmark suites.

Field-level types and single-file constraints are defined by the accompanying JSON Schema 2020-12 documents under [`schemas/`](./schemas/). This document specifies the directory layout, frontmatter conventions, inheritance rules, cross-file invariants, and execution semantics that JSON Schema alone cannot express.

---

## 1. Versioning & Extensibility

- Every Factory tree MUST declare `schemaVersion: "0.1"` in `factory.yaml`.
- **Strict core, open extensions:** Core schema objects reject unknown keys (`additionalProperties: false`) except extension fields prefixed with `x-` (`patternProperties: { "^x-": {} }`). Runtimes and tools SHOULD place platform-specific configuration under a namespaced extension key (for example, `x-warp: { ... }`) rather than adding unprefixed top-level keys.

---

## 2. Directory Layout & Identity

A Factory tree is rooted at the directory containing `factory.yaml`. All paths below are relative to that root. Symlinks SHOULD NOT be followed when reading a Factory tree.

```text
factory.yaml                                    # required, exactly one
stages/<name>.md                                # optional; stage prompt files referenced by blueprint
workers/<name>/worker.md                        # at least one; exactly one must have workerRole: foreman
workers/<name>/skills/**                        # optional; skills scoped to a single worker
skills/**                                       # optional; skills shared by all workers
automations/<name>/automation.md                # optional; event- or schedule-driven triggers
runners/<name>.yaml                             # optional; sandbox / execution environments
webhooks/<name>.yaml                            # optional; custom inbound webhook sources
scorers/<slug>/scorer.md                        # optional; run / stage / task quality evaluators
benchmarks/<suite-slug>/suite.yaml              # optional; benchmark suite manifest
benchmarks/<suite-slug>/tasks/<task-slug>.yaml  # optional; benchmark task definitions
```

### Resource Identity

- **Path-derived identity:** Workers (`<name>`), automations (`<name>`), runners (`<name>`), and webhooks (`<name>`) derive their canonical identity from their directory or file name, never from a field inside the file. Renaming one means moving or renaming its path.
- **Field-derived identity with stable slugs:** Scorers (`scorers/<slug>/scorer.md`) and benchmark suites (`benchmarks/<suite-slug>/suite.yaml`) use their `name` field as their unique display identity within the Factory, while `<slug>` serves as a stable filesystem path. Benchmark tasks (`tasks/<task-slug>.yaml`) use `<task-slug>` as their stable reference key in `suite.yaml`, distinct from their display `title`.

---

## 3. File Formats

### YAML files
`factory.yaml`, `runners/<name>.yaml`, `webhooks/<name>.yaml`, `benchmarks/<suite-slug>/suite.yaml`, and `benchmarks/<suite-slug>/tasks/<task-slug>.yaml` are UTF-8 YAML documents representing a single mapping object. Duplicate mapping keys MUST be rejected.

### Markdown files with YAML frontmatter
`worker.md`, `automation.md`, and `scorer.md` consist of a YAML frontmatter block fenced by `---` lines, followed by a raw Markdown body:

```markdown
---
# YAML mapping validated against the resource's JSON Schema
---
Markdown body (prompt or rubric)
```

- The file MUST begin with an opening `---` fence and contain a matching closing `---` fence.
- The frontmatter is parsed as a YAML mapping (an empty frontmatter block is treated as an empty mapping `{}`).
- The body after the closing fence is treated as raw text (not parsed into a Markdown AST):
  - For `worker.md`, the body is the worker's system prompt / instructions.
  - For `automation.md`, the body is the run prompt dispatched when a trigger fires.
  - For `scorer.md`, the body is the **required** evaluation rubric.
- Parsers SHOULD normalize line endings (`CRLF` / `CR` → `LF`).

---

## 4. Inheritance & Override Semantics

Execution settings cascade along two independent chains:

1. **Workers & Automations:** `factory.yaml` (`workerDefaults`) → `workers/<name>/worker.md` → `automations/<name>/automation.md`
2. **Scorers:** `factory.yaml` (`scorerDefaults`) → `scorers/<slug>/scorer.md` (scorers do **not** inherit `model` from `workerDefaults`)

### Field override rules

- **Omitted field:** Inherits from the parent level.
- **`null` value:**
  - On nullable overrides (`model`, `runner`, `networkPolicy`, `harness.type`), `null` inherits from the parent level.
  - On clearable fields (`harness.reasoningLevel`, `harness.auth`), `null` explicitly clears an inherited value rather than inheriting it.
- **Lists & maps (`secrets`, `mcpServers`):** Declaring the field at a lower level **replaces** the inherited list or map completely (it does not merge). An explicit empty list `[]` or empty map `{}` clears the inherited value.
- **Additive repositories (`requiredRepos`):** An automation's `requiredRepos` are prepared **in addition to** the target worker's `requiredRepos`.
- **`model` vs. `harness`:**
  - `model` and `harness` are mutually exclusive wherever both appear.
  - `workerDefaults` MUST declare exactly one of `model` or `harness`; workers and automations may omit both to inherit.
  - `model: <id>` is shorthand for selecting `<id>` on the runtime's default agent harness.
  - `harness` selects an explicit harness (`type`, `model`, optional `reasoningLevel` and `auth`).

### Skills Precedence

Skills follow the standard `SKILL.md` directory convention. A worker sees skills from `workers/<name>/skills/**` and `skills/**`, with worker-specific skills taking precedence over Factory-wide skills on name collision.

---

## 5. Resources & Cross-File Invariants

### 5.1 Factory (`factory.yaml`)
- Declares `schemaVersion`, `name`, `repositories`, and `workerDefaults` (all required).
- If `codeForges` lists more than one forge, every entry in `repositories` MUST declare `codeForge`. If `codeForges` lists a single forge, repository entries may omit `codeForge` and inherit it.
- Repositories marked `deferred: true` are attached to the Factory without being eagerly checked out unless listed in a worker/automation `requiredRepos` or requested at launch.
- Every `requiredRepos` entry on a worker or automation MUST match a repository declared in `factory.yaml` (and MUST specify `codeForge` if the same `owner`/`name` exists on multiple forges).
- `secrets` lists secret **names** only; secret values are managed by the runtime and MUST never appear in Factory files.
- `networkPolicy`: an empty object `{}` denies all non-platform egress; omitting or setting `null` inherits (or allows egress when no policy applies).

### 5.2 Workers (`workers/<name>/worker.md`)
- A Factory tree MUST declare at least one worker.
- Exactly **one** worker MUST declare `workerRole: foreman`. Omitting `workerRole` (or setting `null`) defaults to `custom`.
- `spawnableBy` controls which sibling workers may spawn this worker as a child run:
  - Omitted: only the `foreman` worker may spawn it.
  - `[]`: no sibling worker may spawn it.
  - Non-empty list: exact allowlist of worker directory names (every name MUST exist in `workers/`).
  - `spawnableBy` MUST NOT be declared when `factory.yaml` defines a `blueprint`; the blueprint graph determines all spawning relationships.
- If `runner` is specified, `runners/<runner>.yaml` MUST exist.

### 5.3 Blueprint (`factory.yaml` → `blueprint`)
A `blueprint` defines an explicit, multi-stage orchestration graph driven by workers:
- **Root scope:** `blueprint.worker` MUST name the `foreman` worker.
- **Stages:** Each stage under `stages` is either:
  - a **leaf stage** with a `prompt` (inline text or `{ file: "<relative-path>" }` pointing to an existing file inside the Factory root, conventionally `stages/<name>.md`), or
  - a **nested scope** with its own `start` and `stages`.
- **Stage names:** Globally unique across the entire blueprint (including nested scopes), non-empty, without `/`, and not equal to the reserved names `start`, `end`, or `foreman`.
- **Execution model:**
  - The enclosing scope's `worker` drives execution of that scope.
  - When a stage's `worker` equals the enclosing scope's `worker`, the stage runs **inline** in that worker's session.
  - When a stage's `worker` differs, the scope's worker dispatches it as a **child run**, passing `inputs` from context and reading `outputs` from the child's result.
- **Containment & reachability:**
  - Worker containment across nested scopes MUST be acyclic (a worker cannot directly or indirectly contain a scope staffed by itself), and the root `foreman` worker MUST NOT be staffed inside a nested scope.
  - `start.to` targets MUST be sibling stages in the same scope (never `end`).
  - Stage `to` edges target sibling stages in the same scope or `end` (which completes the scope). Edges in a conditional list are evaluated in order.
  - `end` MUST be reachable from `start` in every scope. Disconnected stages are permitted and may be entered directly by stage-targeted automations or benchmarks.
- **Human gates (`gates`):** Ordered pause points checked during or upon completion of a stage. When a gate opens (`when` holds, or unconditionally when `when` is omitted), the stage pauses until a human response satisfies `outputs`. Outgoing `to` edges may reference gate answers by gate name.

### 5.4 Automations (`automations/<name>/automation.md`)
- MUST declare at least one entry in `triggers`.
- Targets either a `worker` (defaults to the `foreman` when omitted) or a blueprint `stage` (mutually exclusive):
  - Targeting `stage` requires a `blueprint` in `factory.yaml`, MUST reference an existing stage name, and MUST NOT declare per-run overrides (`model`, `harness`, `runner`, `secrets`, `mcpServers`, `requiredRepos`).
- Trigger `filter` predicates combine with logical AND; absent keys act as wildcards. Specific provider/event names and filter keys are runtime-defined.
- Scheduled triggers (`provider: schedule`, `event: cron_fired`) MUST declare `schedule.cron` (interpreted in UTC). At most one inline schedule per automation may omit `schedule.name`. Non-schedule triggers MUST NOT declare `schedule`.

### 5.5 Runners (`runners/<name>.yaml`)
- Defines sandbox OS, architecture, container image / OS version, compute shape (`instanceShape`), setup commands, and optional capabilities (`computerUse`).
- `platform.os` defaults to `linux`.
- Linux runners MUST declare `platform.linux.dockerImage` and MUST NOT declare `platform.mac`.
- macOS runners MUST NOT declare `platform.linux`; Windows runners MUST NOT declare `platform.linux` or `platform.mac`.

### 5.6 Webhooks (`webhooks/<name>.yaml`)
- Declares a custom inbound webhook source authenticated by `token` (default), `url-token`, or `signature`.
- `secretName` is always required and references a runtime-managed secret; secret material is never stored in the file.
- `signatureScheme` is required when `authMode: signature` and forbidden otherwise.
- `deliveryIdHeader`, if present, MUST be a valid HTTP header name and MUST NOT name a credential-bearing header (such as `Authorization` or `Cookie`).

### 5.7 Scorers (`scorers/<slug>/scorer.md`)
- Evaluates completed work using the Markdown body as its rubric (body MUST be non-empty).
- MUST target exactly one of: `workers` (existing worker names), `stages` (existing blueprint stages; requires a blueprint), or `scopeMode: task` (evaluates the entire logical task tree).
- `name` MUST be unique across all scorers in the Factory.
- `labels` MUST contain at least 2 entries with unique `value` strings, including at least one label with `score >= passingScore` and at least one label with `score < passingScore`.
- `samplingRate` is a percentage in `[0, 100]` (defaults to `100`; `0` disables automatic scoring).

### 5.8 Benchmarks (`benchmarks/<suite-slug>/suite.yaml` & `tasks/<task-slug>.yaml`)
- A suite manifest MUST declare a unique `name` and target exactly one of: `worker`, `stage` (requires a blueprint), or `scopeMode: task`.
- Every slug in `suite.yaml`'s `tasks` list MUST have a matching `benchmarks/<suite-slug>/tasks/<task-slug>.yaml` file, and every task file in `tasks/` MUST appear in `tasks` exactly once.
- `configurations` defines named comparison variants overriding `model` or `harness` for specific workers (every referenced worker MUST exist in `workers/`, and configuration names MUST be unique within the suite).
- Task `startingRepoRefs` pin repositories to exact 40-character hexadecimal commit SHAs so benchmark trials are reproducible.
