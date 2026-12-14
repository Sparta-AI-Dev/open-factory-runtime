# Open Factory Runtime

[![Open Factory Spec v0.1](https://img.shields.io/badge/OFS-v0.1-blue)](spec/upstream/SPEC.md)
[![Status: Experimental](https://img.shields.io/badge/status-Experimental-orange)](docs/compatibility.md)

Open Factory Runtime (OFR) is an independent implementation of the [Open Factory Spec (OFS)](spec/upstream/SPEC.md) maintained by [Sparta](https://www.sparta.dev). It provides a self-hosted control plane for operationalizing **Factory as Code**. Instead of ad-hoc single-agent prompts, you declare agent roles (`foreman`, `architect`, `engineer`, `reviewer`), prompts, skills, repositories, human approval gates, and triggers in version-controlled files.

Give a factory a task (from your terminal, a CI job, a webhook, or your own web application) and OFR checks out the declared repository (or repositories) into a clean workspace, coordinates each stage, pauses for human approval where required, and records an auditable log and Git patch.

One Go executable runs tasks locally or serves your application over HTTP using the same workflow interpreter, with no external workflow server required.

[Glossary](docs/glossary.md) · [FAQ](docs/faq.md) · [CLI](docs/cli.md) · [HTTP API](docs/api.md) · [Examples](examples/README.md)

## What do I configure?

**Deploy one `.factory/` directory alongside OFR.** The service loads it at startup. One factory can work across many repositories.

| Who                 | What they supply                                                           |
| ------------------- | -------------------------------------------------------------------------- |
| Platform team       | Storage, credentials, access rules and a worker environment.               |
| Factory authors     | One versioned directory with the workflow, worker instructions and skills. |
| Application or user | A task or event, then any requested approvals.                             |

The [Open Factory Spec](spec/upstream/SPEC.md#2-directory-layout--identity) defines how the files fit together.

```text
.factory/
  factory.yaml                # Repositories, worker defaults and workflow
  workers/foreman/worker.md   # Required foreman
  workers/engineer/worker.md  # Additional worker
  skills/review/SKILL.md      # Optional shared instructions
```

Run OFR from the directory containing `.factory/`. In Docker, mount the entire folder read-only at `/project/.factory`. The service also requires `--config` for deployment settings such as storage and API clients. See the [Docker deployment example](docs/deployment.md#docker-volume).

## Try a task locally

[Install OFR](docs/install.md) and Git. To use this checkout before release, run `make build` with Go 1.26+ and add the repository’s `bin` directory to your PATH. In an empty directory, run

```sh
ofr init
ofr run "Add CSV export to the orders page"
ofr runs
```

`ofr init` creates `.factory/` in the current directory. The [default factory](templates/default) simulates four workers with no model key or code edits. Inspect a run with `ofr runs ID --logs` or `ofr runs ID --artifacts`. OFR saves run history, logs and patches in `.runtime/` alongside `.factory/`. Git ignores this generated data.

## Give workers access to a secret

If your workers need a token to download private packages, list its name in `.factory/factory.yaml`. Keep the value in your secret manager.

```yaml
secrets: [PACKAGE_TOKEN]
```

Set `PACKAGE_TOKEN` in OFR’s environment. OFR passes it to workers under the same name. All workers inherit this list by default. If only the engineer needs the token, put the line between the two `---` lines in `.factory/workers/engineer/worker.md` instead.

Try the setup in Bash or Zsh with a dummy value.

```sh
PACKAGE_TOKEN=demo ofr plan
```

Review which variables the factory requests before deploying it. See [worker secrets](docs/secrets.md) for local, AWS, Azure and Google Cloud examples.

## Work across repositories

Suppose a change to the orders API also needs a client update. Declare both in `.factory/factory.yaml` and defer the client until a worker needs it.

```yaml
codeForges: [github]
repositories:
  - { owner: my-org, name: orders }
  - { owner: my-org, name: client, deferred: true }
```

To fetch the client repository when the engineer starts, open `.factory/workers/engineer/worker.md`. Add `requiredRepos` between the two `---` lines at the top. Keep the existing settings and instructions.

```markdown
---
workerRole: implement
requiredRepos: [{ owner: my-org, name: client }]
---

Make focused changes in the workspace.
```

In `.runtime/config.yaml`, authorize the repositories and name the environment variable holding the forge credential.

```yaml
forges:
  github:
    allow: [my-org/orders, my-org/client]
    token: GITHUB_TOKEN
```

Run `ofr plan --config .runtime/config.yaml` and `ofr run --config .runtime/config.yaml "Update the orders API and client"`. OFR fetches each repository once per run when needed. The worker sees `github/my-org/orders/` and `github/my-org/client/` in one workspace. Inspect the pinned commits with `ofr runs ID --config .runtime/config.yaml` and the combined patch with `--artifacts`. [Repository selection and approvals](docs/faq.md#how-does-ofr-know-which-repository-to-work-on)

## Architecture

### Where OFR fits in a team’s stack

Your team’s web server owns the product UI, sign-in and access rules. OFR runs as a separate service with its own HTTP listener. The controller loads one factory definition and uses it for incoming requests. In this AWS example, it fetches source snapshots from GitHub and sends work to AgentCore.

```mermaid
flowchart LR
    User[Developer or reviewer] --> UI[Browser]
    subgraph Team[Team application]
        UI --> Web[Web server • Express, Spring or FastAPI]
    end
    subgraph Service[OFR service]
        Factory["Factory definition · .factory/"] -->|Load at startup| Controller[OFR controller]
        HTTP[Private HTTP API] --> Controller
        Controller --> Executor[Worker dispatch]
    end
    Web -->|Submit, inspect, approve| HTTP
    GitHub[Source repositories on GitHub] -->|Selected commits| Controller
    Controller <-->|Workflow state| DB[(PostgreSQL)]
    Executor <-->|Source, patches and logs| Objects[(S3)]
    subgraph AWS[Amazon Bedrock AgentCore Runtime]
        Worker[Deployed OFR worker] --> Agent[Codex or Claude Code]
        Agent <-->|Edit and test| Repo[Temporary workspace]
    end
    Executor <-->|Invoke and collect result| Worker
    Agent <-->|Inference| Model[Configured model provider]
```

The AgentCore adapter is experimental. A team can also use Docker workers on its own host. The local quickstart uses embedded SQLite, files and a mock worker. [Deployment and recovery](docs/architecture.md)

### What starts a run?

```mermaid
flowchart LR
    Person[User requests a change] --> App[Team web server]
    GitHub[GitHub issue opened] --> Actions[GitHub Actions job]
    Pager[PagerDuty incident] --> Bridge[Team integration verifies and maps alert]
    subgraph OFR[Open Factory Runtime]
        subgraph HTTP[One HTTP server]
            API["REST API · POST /v1/runs"]
            Hook["Webhook · POST /webhooks/{name}"]
        end
        Hook --> Rules[Select workflows subscribed to the event]
        Cron[Built-in UTC scheduler] --> Rules
        Rules --> Queue[(Run queue)]
        API --> Queue
        Queue --> Work[Dispatch a worker]
    end
    App --> API
    Actions -->|task| Hook
    Bridge -->|monitoring| Hook
    Work --> Host[AgentCore or Docker]
```

**Both routes use the same OFR server.** The web app requests a run directly through the REST management API. GitHub Actions and the PagerDuty integration deliver events through the webhook API. OFR checks the event name and any filters in the factory definition before queuing work. Schedules originate inside OFR.

#### How does GitHub Actions start work?

The following steps use the factory created by `ofr init --template webhook`.

1. GitHub starts the [Actions job](examples/ci/notify-service.yaml) when someone opens an issue. The job uses curl to send a body like `{"task":"Triage issue #42"}` to `$OFR_URL/webhooks/task` with a bearer token and a delivery ID.
2. OFR looks up [webhooks/task.yaml](templates/webhook/webhooks/task.yaml), verifies the token and reads the delivery ID. The URL gives this event its name, `task`.
3. The [automation](templates/webhook/automations/task/automation.md) subscribes to `provider: webhook` and `event: task`. OFR queues the work, returns HTTP 202 with an array of new run IDs and executes the workflow in the background. Retrying the same delivery returns `[]`.

The [monitoring example](examples/triggers/webhook) illustrates filtering. A team-provided integration verifies a PagerDuty alert and sends a normalized payload. The rule starts a review when the payload includes `"severity":"high"`. The [scheduled report](examples/triggers/schedule/automations/report/automation.md) runs every minute while `ofr start` is active. Its trigger is defined in [OFS §5.4](spec/upstream/SPEC.md#L136). For CI without a running service, [use ofr dispatch](examples/README.md#ci).

## Connect a web application

From this repository’s root, use the mock [approval workflow](examples/workflows/human-approval). The demo grants one local client permission to submit, read, approve and cancel runs. Generate a token and start the service in one shell.

```sh
export OFR_API_TOKEN="$(openssl rand -hex 32)"
ofr storage init -f examples/workflows/human-approval --config examples/service/local.yaml
ofr start -f examples/workflows/human-approval --config examples/service/local.yaml &
listener=$!
curl --retry 5 --retry-connrefused -fsS http://127.0.0.1:8080/health
curl -fsS http://127.0.0.1:8080/v1/runs \
  -H "Authorization: Bearer $OFR_API_TOKEN" \
  -H "Idempotency-Key: demo-1" -H "Content-Type: application/json" \
  -d '{"task":"Plan a CSV export"}'
```

Follow the [approval walkthrough](docs/api.md) in the same shell. Stop with `kill "$listener"`. Repeat the same request and key to retrieve the original receipt. Use a new key for a new task. The management API is disabled by default. Keep tokens on the backend and use a private TLS proxy for remote access.

## Run a real coding agent

From the directory where you ran `ofr init`, supply `CODEX_API_KEY` through the environment and use your own Docker image containing Codex. Replace `../orders` with the path to a Git checkout.

```sh
ofr plan --agent codex --image my-codex:local --repo ../orders
ofr run --agent codex --image my-codex:local --repo ../orders "Improve the README"
ofr runs ID --artifacts
```

OFR works on a temporary copy of the committed revision and saves a patch. Real agents may incur charges. See [container boundaries](docs/containers.md), [agent examples](examples/agents/multi-agent) and [security](SECURITY.md).

## More ways to use OFR

- Use `ofr init --template webhook` in a fresh project or [share a custom template](docs/templates.md).
- Use [dispatch in CI, scheduled jobs and webhooks](examples/README.md).
- See [architecture](docs/architecture.md), [deployment](docs/deployment.md), [plugins](docs/plugins.md) and the [roadmap](ROADMAP.md).
- [Contribute](CONTRIBUTING.md) · [Apache-2.0](LICENSE) · [Upstream MIT notice](spec/upstream/LICENSE)
