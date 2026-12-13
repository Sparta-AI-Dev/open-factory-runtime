# OFR as a service for web applications

**Status** — Architecture proposal for community review. The API and remote execution described below are proposed changes.

## Decision

Keep one Go workflow engine. Let operators opt in to a private HTTP API on the existing `ofr start` listener. Express, Spring, FastAPI and other backends use the same versioned HTTP contract. Keep `ofr run` available without a server or cloud account. A Go application can still embed the engine.

The web application authenticates its users, presents progress and collects decisions. OFR owns the workflow, including which worker runs next, which decision is outstanding, and which result counts. A managed agent host runs a worker on OFR’s behalf. The coding agent selects tools and calls its configured model.

```text
Browser → application backend → private OFR HTTP API ─┐
Schedules / authenticated webhooks ───────────────────┴→ Go workflow engine
                                                               │
                                                   durable runs and attempts
                                                               │
                                                     background executor
                                                      /               \
                                           isolated worker      hosted worker
                                            on local host       on AgentCore
```

Start with one organization, one operator-configured factory and checkout, and one active controller per deployment. The API and executor may share a process. Require durable run and artifact storage. Separate deployments can serve different organizations. Shared SaaS tenancy is outside this first design.

**Service mode** owns its store exclusively. Use a dedicated OS account and database permissions or directory ownership to exclude standalone clients. Mark the store as service-managed and make ordinary standalone commands refuse it. Only privileged `storage` administration may access it directly, subject to ownership checks. Status is read-only. Migration and recovery require exclusive offline access. Any future remote CLI must use the authenticated API. In this mode, all triggers, including webhooks and schedules, require restricted disposable workers with scoped credentials, resource limits and enforced network policy. Reject unsafe configurations at startup.

**Standalone mode** keeps separate state and the existing CLI workflow. Direct host execution inherits the host account and remains restricted to explicitly trusted standalone work. A mock worker suffices for API tests.

For a single app that only fires jobs, the existing webhook may be enough. The reason to add an API is to let the app follow a run, answer a gate, cancel work and retrieve results without shell or database access. Framework-specific runtimes would duplicate those semantics. Generating language clients can wait until the API stabilizes.

## What the application calls

Keep the [current listener](../../intake/intake.go) and its health, webhook and schedule behavior. Management routes stay disabled by default and require separate authentication. Publish an OpenAPI contract. Start with polling.

| Proposed operation | Contract |
|---|---|
| `POST /v1/runs` | Accept a task for the configured factory. Return `202 Accepted`, the run ID and a `Location` URL after committing the queued run. |
| `GET /v1/runs` | List authorized run summaries in bounded pages, including scheduled and webhook runs. |
| `GET /v1/runs/{id}` | Return state, version, current stage, any authorized pending decision, and result links. |
| `GET /v1/runs/{id}/artifacts/{artifactId}` | Authorize the read and return the verified artifact. |
| `POST /v1/runs/{id}/gates/{gateId}/decisions` | Accept a declared answer such as `approve` or `revise` for a specific pending gate occurrence. Queue the continuation in the same transaction. |
| `POST /v1/runs/{id}/cancel` | Record cancellation intent and block further dispatch. Report whether execution has stopped. |

Require an idempotency key on writes, scoped to caller, principal, deployment and operation including path. Store the request hash and receipt transactionally with the change. Exact retries return the original receipt. Reject changed inputs for that key with `409`. Require the expected run version for decisions and cancellation. Check authorization before replaying receipts and check replay before rejecting a stale version.

Use a private TLS endpoint, authenticated service identity and verified delegated identity for human decisions. Authorize each operation against the specific run and artifact. Never trust an approver name in JSON. Operators pin factory, Git revision, deployment, worker image, tool policy, network limits and credential references. Clients submit task data only. Separate webhook callers, workers and approvers. Limit concurrency, request size, execution time and output size. Keep controller credentials out of workers and restrict access and retention for sensitive outputs.

## One run, several disposable sessions

For a CSV export request, the app receives a run ID and can disconnect. OFR asks an architect worker for a plan and saves it. An authorized reviewer can approve that exact plan tomorrow. OFR starts an engineer in a fresh workspace at the pinned commit with the approved inputs. The app retrieves the resulting patch and test report. No agent needs to stay alive overnight.

* **Run** — OFR persists the workflow position, input revision, plan and policy digests, history, decisions and artifact references. Use the existing SQL store with a schema migration. SQLite on a single host or PostgreSQL is sufficient.
* **Step attempt** — OFR assigns a unique attempt ID and saves the dispatch intent, input hashes, deadline and target before sending anything. The executor claims work by version. Accept a result only for the active attempt, then commit the verified checkpoint, receipt and next workflow state together. Ignore stale completions for advancement.
* **Provider session** — The adapter records a separate session reference for the attempt. A session can expire without ending the workflow. Persist checkpoints outside the session at each completed step, including routing decisions. A checkpoint includes the base revision, cumulative patch and required outputs. Only advance after verifying these are retrievable.

For a **workflow gate**, persist a unique occurrence ID, question, allowed answers, reviewed content digest, eligible principals, expiry and run version. The app displays the immutable content and submits its digest, occurrence ID, expected version and answer. Verify all three identifiers and current authority in the decision transaction. Record the authenticated decision and timestamp. A revision creates a new occurrence even when the gate name repeats. Expiry closes the run as `expired` without dispatch. Restore the exact inputs on continuation or block for review. Extract a queue transition from [the current synchronous resume path](../../runtime/run.go) so the HTTP request can finish before the next worker starts.

For a **live tool permission**, the worker enforces preconfigured limits. If it needs an unsupported interactive grant, deny the operation and report the block. Adding a live bridge later requires a compatible harness, a specific action and scope, and an unexpired request. A workflow approval grants no extra system privileges.

## AWS pilot and portability

Deploy a versioned worker application to AgentCore ahead of time. Persist a fresh AWS session ID with the dispatch intent before calling [InvokeAgentRuntime](https://docs.aws.amazon.com/bedrock-agentcore/latest/APIReference/API_InvokeAgentRuntime.html) against the configured endpoint. The worker implements the [AgentCore service contract](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/runtime-service-contract.html). OFR can wait for a bounded response in a background executor, independently of the app’s HTTP request.

Disable automatic redispatch across the entire invocation path, including [AWS SDK retries](https://docs.aws.amazon.com/sdk-for-go/v2/developer-guide/configure-retries-timeouts.html), proxies and job handlers. Permit retries only with proven durable deduplication at the receiving worker. Retrying a client request to OFR with the same key is safe because OFR returns the stored receipt.

Define a small versioned step protocol. OFR sends the attempt ID, task, limits, input manifest and scoped artifact access. The worker reconstructs a disposable checkout, runs the configured harness, uploads outputs to attempt-specific storage and returns a structured outcome and manifest with hashes. Restrict the pilot to producing patches and reports. No Git push, merge or production credentials. Enforce the same restrictions on the local test worker.

OFR checks identity, allowed paths, size and hashes while copying outputs into immutable, controller-owned storage. Commit only references to those verified copies. Recheck hashes when restoring or serving content and block on mismatch. A worker cannot replace the plan an approver reviewed by overwriting its original upload.

Use an adapter around the existing [agent and runner contracts](../../plugin/plugin.go) for local execution. Keep hosting and harness selection independent where supported. Require only bounded invocation and a structured outcome. Declare optional support for reconciliation, stop, streaming and live permissions. Reject incompatible plans before dispatch. Do not assume a common cloud job API. Evaluate [Microsoft Foundry hosted agents](https://learn.microsoft.com/azure/foundry/agents/concepts/hosted-agents) and [Google Cloud Agent Runtime](https://docs.cloud.google.com/gemini/platform/build/runtime/setup) separately before claiming cloud portability.

## Failure rules

* If the controller restarts, resume queued work and verified checkpoints under the original plan. If a dispatch might have reached the worker, reconcile by attempt ID when possible. Otherwise mark the run `outcome_unknown` for operator review. A provider session ID alone proves neither completion nor deduplication.
* An operator may close an unknown run as `abandoned` through an audited maintenance procedure with the controller stopped. Record identity, evidence and reason. Preserve uncertainty about external effects. Closing never dispatches work. Any replacement requires a separate reviewed submission.
* Cancel queued or waiting work atomically. For active work, record `cancel_requested`, request a stop where supported and prevent late results from advancing the run. Report `cancelled` only with evidence of termination. If evidence cannot be obtained by the deadline, expose the uncertainty. Cancellation cannot undo external effects.
* Use the same version check for competing decisions, cancellation and completion. One transition wins. Keep the audit history for rejected late results.

## Delivery and acceptance

1. Extend persistence, recovery and gate handling first. Exercise the existing CLI and webhook suite against upgraded stores. Verify that service mode rejects volatile storage and direct host execution, and local `resume` cannot bypass a service gate.
2. Ship the private API with a restricted disposable worker. Demonstrate two unrelated application languages using only HTTP. Test duplicate submissions, unauthorized reads and decisions, expiry and concurrent cancellation.
3. Repeat the plan → approval → patch flow on AgentCore. Destroy the first sandbox and restart OFR while waiting. Replace a worker upload after approval and verify that the engineer still receives the approved bytes. Reject stale approvals and changed inputs. Drop a response after execution and count exactly one request at the worker boundary, including any SDK or proxy retries. This tests one failure scenario and gives no general exactly-once guarantee. Test late completion, missing artifacts and closing an unknown run without replay.
4. Use the same tests on another managed host before stabilizing the provider contract. Defer multi-controller scheduling, dynamic factory registration, generated SDKs and live event streaming until needed.

## CLI and service boundaries

**Keep `run` and `start`.** A developer running a task needs to know when the shell will return. An operator starting a service needs a process that stays alive. The existing listener already fills the second role. Drop the earlier suggestion of `serve` entirely. No alias, `run --server` flag or implicit mode switch.

| Entry point | Work accepted | Process lifetime |
|---|---|---|
| `ofr run "Review the README"` | One standalone task | Returns the run ID and state at a gate or terminal result, then exits. |
| `ofr dispatch --event - --provider github --type issue_opened` | One CI event from stdin, matched against zero or more automations | Drives matched runs to their stopping points and exits. Preserves delivery deduplication with a stable delivery ID and durable state. The proposed JSON result is always an array on success, including `[]` when no new runs are created. |
| `ofr start --config service.yaml` | Configured webhooks, schedules and optionally the private management API | Owns recovery and the work queue until shutdown. Starting it submits no task of its own. |

All three feed the same workflow engine. Standalone commands drive only their own work. In service mode a background executor drives the queue. The web backend submits via HTTP and receives a run ID. No request handler shells out to the CLI.

**Service access.** The first service release uses HTTP for management. Local history, resume and cancellation commands operate only on standalone stores. They refuse service-owned state even when the controller is down. There is no automatic switch between local and remote operation. A future remote CLI must authenticate through the same API.

The sixth API operation, `GET /v1/runs`, lets the web app discover runs created by schedules and webhooks without opening the database. Apply authorization before pagination. Return a cursor and summaries containing ID, state, stage and timestamp. Fetch details and artifacts separately. With management disabled, a listener can still run unattended automations. Reject service startup if a workflow requires human decisions and no authorized decision channel is configured.

See the [CLI migration plan](ofr-core-replacement.md#cli-simplification) for command names, compatibility and tests.
