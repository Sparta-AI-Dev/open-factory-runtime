# Frequently asked questions

## Getting started

### What is OFR, and how is it different from running Claude Code, Codex, or Antigravity CLI directly?

Coding CLIs like Claude Code, Codex, Antigravity CLI, and OpenCode run a single agent session in your terminal. OFR sits above them as a **Factory as Code** control plane: you declare a team of roles (`foreman`, `architect`, `engineer`, `reviewer`), prompts, skills, stage handoffs, human approval gates, and triggers in a version-controlled factory directory using the [Open Factory Spec (OFS)](../spec/upstream/SPEC.md).

OFR coordinates the workflow, gives each run a clean temporary Git snapshot, records logs and patches, and runs the same factory definition locally, in CI, or behind an HTTP API.

### Does every repository need a `.factory/` folder?

No. Deploy one [`.factory/` directory](../README.md#what-do-i-configure) with OFR. It contains `factory.yaml`, worker instructions and optional resources such as skills and automations.

List the repositories workers can edit under `repositories` in `.factory/factory.yaml`. Restart the service to load changes to the factory. A changed workflow can block pending runs.

### How do I try OFR locally in 2 minutes?

You only need the [`ofr` binary](install.md) and **Git**. Docker and model API keys are optional for your first run. In a fresh directory:

```sh
ofr init
ofr run "Add CSV export to the orders page"
ofr runs
```

`ofr init` creates `.factory/` in the current directory. Four simulated workers run without editing code or calling a model. Inspect the result with `ofr runs ID --logs` or `ofr runs ID --artifacts`. Keep the local history in `.runtime/` out of Git.

### What does OFR cost, and what runs locally vs. in Docker vs. in the cloud?

OFR is free, open-source ([Apache-2.0](../LICENSE)), and self-hosted—no Sparta account or hosted control plane is required.

- **Local (default):** One Go executable with embedded SQLite and local artifact files under `.runtime/`. Free with `mock`; with real agents you pay only your model provider.
- **Docker (optional):** Isolate each worker in a container (`--image`) or run the `ofr` CLI itself in Docker ([container guide](containers.md)).
- **Cloud (optional):** Point `--config` at PostgreSQL plus S3, Azure Blob, or GCS ([deployment guide](deployment.md)), and optionally use the experimental [AWS Bedrock AgentCore worker](architecture.md#agentcore-pilot). Any cloud infrastructure or inference charges remain on your own accounts.

## Coding agents and customization

### Which coding agents, models, and API keys are supported?

Run `ofr plan --capabilities` to inspect everything available in your build. Built-in harnesses:

| Harness (`--agent`) | CLI executable | Default credential variable |
|---|---|---|
| `mock` | *(built-in)* | *(none)* |
| `codex` | `codex` | `CODEX_API_KEY` |
| `claude-code` | `claude` | `ANTHROPIC_API_KEY` |
| `antigravity` | `agy` | `GEMINI_API_KEY` |
| `opencode` | `opencode` | `OPENAI_API_KEY` (override via `agents.opencode.credential`) |

You can mix harnesses across workers in one factory ([multi-agent example](../examples/agents/multi-agent)), pin a model per worker with `harness.model` (blank uses the CLI default), or wrap any external tool over JSON-RPC with `agents.<name>.command` ([plugins](plugins.md)).

### How do I wire up my first real coding agent safely?

Run `ofr plan` first to check bindings and missing prerequisites before spending tokens, then choose **Docker isolation** (recommended) or **trusted host execution**:

- **In Docker (`--image`):** Build an image containing the coding CLI, export its API key, and run:
  ```sh
  ofr plan --agent codex --image my-codex:local --repo .
  ofr run --agent codex --image my-codex:local --repo . "Improve the README"
  ```
- **On your host (`--trusted`):** Install and authenticate the CLI locally (`codex`, `claude`, `agy`, or `opencode`), then pass `--trusted --repo .` (see the [agent examples](../examples/agents/claude-code)). Only use `--trusted` on repositories you trust—it inherits your local account permissions.

You can save defaults such as `agent`, `image` and storage paths in [`.runtime/config.yaml`](compatibility.md#operator-configuration). Pass `--config .runtime/config.yaml` to use them.

### Do I need an operator file for worker secrets?

No. Declare `secrets: [PACKAGE_TOKEN]` in `.factory/factory.yaml` and inject `OFR_SECRET_PACKAGE_TOKEN` into OFR. The worker receives `PACKAGE_TOKEN`. See [worker secrets](secrets.md) for local setup and cloud examples.

### How do I customize the team, prompts, skills, and human approval gates?

Edit the files under `.factory/`, then run `ofr validate` from its parent directory.

- **Workflow and roles:** Edit `.factory/factory.yaml` to change stages, `blueprint` routing, or `workerDefaults`. Every factory must declare exactly one `foreman`.
- **Worker instructions:** Edit `.factory/workers/<name>/worker.md`—write the prompt in Markdown, and put per-worker settings like `harness` or `requiredRepos` in the YAML header between the `---` lines at the top of the file.
- **Skills:** Add reusable `SKILL.md` files under `.factory/skills/` (shared) or `.factory/workers/<name>/skills/` (worker-specific overrides).
- **Human approval gates:** Add `gates` to any blueprint stage (for example `outputs: approve|revise` with matching `when:` edges). Runs pause at `waiting` until you run `ofr resume ID --answer approve` or decide through the HTTP API ([human-approval example](../examples/workflows/human-approval)).
- **Templates:** Start from `ofr init --template webhook` or any local folder or HTTPS Git repository ([sharing templates](templates.md)).

## Repositories, changes, and publishing

### How does OFR know which repository to work on?

The `repositories` list in `.factory/factory.yaml` determines which code OFR uses.

| Declaration in `factory.yaml` | Source selection |
|---|---|
| `repositories: []` | Empty workspace unless you pass `--repo PATH` or a provisioned snapshot. |
| One repository | Uses `--repo PATH`, a matching checkout containing the factory directory (preferred in standalone mode), a pinned service snapshot, or an authorized forge (preferred in service mode). |
| Multiple or `deferred: true` repositories | Fetches authorized GitHub snapshots into separate `forge/owner/name/` paths in one shared workspace. |

Key rules to know:

- **Committed files only:** Workers always receive a temporary copy of committed history (`HEAD` or `--ref`). Uncommitted working-tree edits are never included, and your local checkout is never edited in place.
- **Origin verification:** For a single declared repository, OFR checks the local checkout’s `origin` URL (recognizing GitHub, GitLab, Bitbucket, and Azure DevOps) and blocks planning on a mismatch.
- **Multi-repository and deferred fetching:** Non-deferred repositories are fetched at submission; `deferred: true` repositories are fetched once when first requested via `requiredRepos` on a worker or automation and remain in the shared workspace for subsequent stages. Authorize access in operator YAML (`forges.github.allow` and `token`), omit `--repo`/`--ref`/`service.revision`, and use persistent artifact storage (not `--ephemeral`). See the [cross-repository example](../README.md#work-across-repositories).

Run `ofr plan` to inspect source selection before starting, and `ofr runs ID` to inspect the commits pinned to a run.

### How do I review or publish changes?

Workers never push directly to your Git remote. Instead, OFR records verified Git patch artifacts:

- **Inspect the patch:** Run `ofr runs ID --artifacts` (or fetch artifacts through the [HTTP API](api.md)). Multi-repository runs produce a single combined patch with `forge/owner/name/` paths.
- **Open a pull request:** For a **single non-deferred GitHub repository**, an operator can opt in to controller-side PR creation with `forges.github.publish.enabled: true` (plus optional `draft`, `branchPrefix`, and `requireApproval` policy). An authorized caller then runs `ofr runs ID --publish` or `POST /v1/runs/{id}/publish`. Workers never receive push credentials.

## Local CLI, CI, or service

### When should I use `ofr run`, `ofr dispatch`, or `ofr start`?

- **`ofr run "task"`** — Run one standalone task locally and exit (or pause at a human gate for `ofr resume`). Use `--ephemeral` for disposable mock or gate-free runs.
- **`ofr dispatch`** — Match one JSON event (for example from GitHub Actions or GitLab CI) against the factory’s automations without running a persistent server ([CI examples](../examples/README.md#ci)).
- **`ofr start --config service.yaml`** — Run a persistent single-factory service with a private REST API (`/v1/runs`), authenticated webhooks (`/webhooks/{name}`), and a built-in UTC cron scheduler (missed ticks while offline are skipped). Provision storage first with `ofr storage init --config service.yaml`. See [CLI reference](cli.md) and [HTTP API](api.md).

## Safety, troubleshooting, and roadmap

### How do sandboxing, credentials, and approvals keep runs safe?

- **Host vs. container isolation:** `--trusted` runs directly under your user account (`PATH`/`HOME`)—a temporary Git copy is *not* a security boundary. Docker workers (`--image`) mount only the workspace at `/work` (`HOME=/tmp`) with 2 GiB RAM, 2 CPUs, and 256 processes. Keep the Docker socket out of worker containers.
- Declare only secret names in factory files. Keep values out of Git and prompts. Use separate credentials for the controller and workers.
- **Workflow gates vs. live tool prompts:** Human gates bind approval to the exact run version, pinned commits, and reviewed content digest (changing the workflow can block pending gates, so finish reviews before changing the factory definition). Because OFR invokes coding CLIs in non-interactive batch mode, it cannot forward live tool-approval prompts—configure CLI permissions ahead of time. See [SECURITY.md](../SECURITY.md).

### Why does a coding agent work locally but fail in a service Docker worker—and what happens if a run fails?

- **Offline service Docker workers:** `ofr start` launches Docker workers with `--network=none`, so remote model APIs are unreachable even with a valid key. Today, service mode supports offline workers or the experimental [AgentCore remote worker](architecture.md#agentcore-pilot); controlled model-gateway egress for Docker is on the roadmap.
- **Failures and controller recovery:** Standalone runs record their error and transcript in `ofr runs ID`. In service mode, OFR records dispatch intent before invoking a worker and marks interrupted attempts `outcome_unknown` so an operator can inspect external side effects before resubmitting or closing with `ofr storage abandon`. For backups and controller replacement, see [recovery](architecture.md#recovery).

### What works today vs. what is experimental or on the roadmap?

OFR is **experimental** and implements a tested subset of [OFS v0.1](compatibility.md):

- **Works today:** Offline OFS validation and planning; multi-stage and nested blueprints; ordered human gates and bounded loops; shared and worker skills; single- and multi-repository GitHub fetching with `deferred: true` and `requiredRepos`; single-repo controller-side PR publication; webhooks, UTC schedules, and CI dispatch; SQLite/PostgreSQL and local/S3/Azure/GCS storage.
- **Experimental / limited today:** AWS Bedrock AgentCore remote worker (8 MiB inline pack limit); service-mode Docker workers run offline (`--network=none`).
- **Planned on the [roadmap](../ROADMAP.md):** Controlled Docker model-gateway networking, dynamic sibling spawning (`spawnableBy`), MCP bindings, reasoning levels, scorer grading and benchmark suites, and multi-repository PR publication. A bundled web UI and multi-tenant SaaS hosting remain out of scope.

[Glossary](glossary.md) · [Quickstart](../README.md) · [Compatibility](compatibility.md)
