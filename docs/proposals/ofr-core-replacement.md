# Replace OFR’s execution core

**Proposed change plan** · Companion to [OFR as a service](ofr-service.md). The baseline describes the current checkout. Everything under the target design and delivery plan is proposed.

## Decision

Rebuild the code that owns run state, scheduling and worker execution. Keep the Go binary, factory format, verified parser behavior, CLI experience and release tooling. Retire the old execution path once the replacement passes the same workflows and failure tests. Keep one engine for standalone and server use.

A complete restart would spend effort recreating validation and packaging. Adding REST handlers around today’s execution loop would expose a recovery problem to more callers. The first deliverable is a run that survives controller loss with a trustworthy record of what happened.

## What the current implementation actually costs

* The checkout contains 2,349 production Go lines in 13 files and 676 Go test lines. The approximately 3.4 GB working directory includes 2.3 GB under ignored `.build` and about 1 GB in ignored Terraform caches. A local stripped darwin/amd64 build was 13,612,624 bytes. Disk usage here says little about architecture.
* [Execution](../../runtime/run.go) mixes routing, Git, prompts, worker calls, gates and uploads. [Planning](../../runtime/plan.go) mixes factory interpretation with host tools, credentials and provider checks. [CLI cancellation](../../cmd/ofr/main.go) writes status directly. [The listener](../../intake/intake.go) loads every queued run each second for four slots.
* [Storage](../../storage/store.go) rewrites the full JSON record with history, output and patch, and duplicates results in the effects table. The cloud path uploads files through command-line tools. It lacks a verified read and restore contract. `storage migrate` currently initializes schema v1. It cannot perform the conversion below.

**Local measurements.** On a clean copy of the mock human-approval example, submit “Baseline”, answer `revise` 11 times and then `approve`, each from a new process. The final JSON was 7,906 bytes. Across the 12 resumes, a SQLite update trigger counted 48 replacements totaling 216,060 bytes using `length(CAST(NEW.data AS BLOB))`. This measures logical run payload bytes only, excluding the initial run, SQL overhead, journal, events and artifacts. Use this as a regression fixture.

**Crash reproduction.** I killed a disposable OFR process after its local stub worker acknowledged startup. The stub wrote a completion marker after OFR exited. The reopened SQLite database passed its integrity check and still reported a running run with a started effect. OFR had saved the truth it knew before the crash. Retrying that effect could perform the same work twice. This exercised process loss only.

**Local recovery simulation.** With OFR stopped at a mock gate, I copied the complete local state directory and moved the original installation offline. A fresh directory with the same binary and factory showed no runs. A second fresh directory with the saved state showed the original waiting run, could read the prior log and completed the same run ID on approval. This demonstrates a local restore from a consistent copy. A real server destruction test is still required.

## Target design

### Persistence belongs to OFR

Ship SQLite **inside** the executable. No database daemon, broker or installer is necessary for local use. Keep the existing split between `storage.state` and `storage.artifacts` in operator configuration. The application talks to OFR by API and never needs OFR’s database credentials.

| Deployment | Workflow state | Checkpoints and artifacts | Loss boundary |
|---|---|---|---|
| Standalone default | Embedded SQLite at `<project>/.runtime/runtime.db` | `<project>/.runtime/artifacts/` | Losing the local data directory loses unbacked runs. |
| Explicit single-host service | SQLite on retained local disk under a service account | Dedicated retained directory | Restart on the same intact storage. Restore backups after disk loss. |
| Replaceable service hosts | Operator-provided PostgreSQL, for example Amazon RDS | External verified object storage, initially S3 | Rebuild the controller from deployment configuration, database and objects. |
| Disposable tests | In-memory state | Temporary files or memory | No recovery or durable approvals. |

Require explicit service configuration. Never fall back from an unavailable external store to a fresh local one. Keep OFR data in a separate database or restricted schema and object prefix even when sharing a PostgreSQL server with the web app. Keep source bundles, policies and deployment bindings versioned outside the controller. Resolve credentials by reference. A replacement host must not depend on the old host’s checkout, temp directory or agent session.

Today’s [PostgreSQL example](../../examples/persistence/postgres/ofr.yaml) still uses local artifacts. The proposed replaceable-host profile requires both external stores, verified reads and a restore drill. Provisioning and backing up those stores is an operator responsibility. OFR owns schema versioning, record integrity and recovery. See [SQLite atomic commit](https://www.sqlite.org/atomiccommit.html) for the storage guarantees required during crashes.

### One owner for every transition

```text
CLI / REST / webhook / schedule
              ↓
     command and authorization
              ↓
   workflow decisions → SQL transaction → bounded ready queue in the same DB
                               ↑                        ↓
                       verified result ← executor → isolated worker
                               ↑
                 immutable checkpoint storage
```

The engine takes current state and a command and computes a transition. No Git, SQL, network, environment, SDK or clock reads inside that decision. Supply facts as inputs. Keep transaction boundaries in one application layer. The controller and executor can share a process. Do not introduce a separate queue service, event replay framework or a provider SDK in the workflow model.

| State | Persistence rule |
|---|---|
| Run and current step | Store status, version, workflow cursor, deadline, current attempt and pinned references. Index ready work by deployment, state, ready time and ID. Claim only as many rows as free slots. |
| Attempts | Save unique attempt ID, input digest, target version, session reference and intent before sending. Record outcomes separately from the run. |
| Gates and receipts | Persist each gate occurrence, reviewed digest, expiry, identity, decision and client retry key. Enforce delivery uniqueness and reject conflicting key reuse. |
| Checkpoints and audit | Append compact transition facts and immutable object references. Keep transcript segments, logs, source snapshots, cumulative patches and reports out of the queue row. |

The executor stores and verifies output in controller-owned immutable storage **before** committing the reference, result and next state in one SQL transaction. Verify again on restore. If the SQL commit fails, reconcile the original attempt before any further execution. Clean orphaned uploads only after the reconciliation and backup retention windows. Never delete objects reachable from a retained checkpoint or backup.

### Destroy the server and rebuild it

For the production pilot, the OFR server is disposable. Keep its launch definition, pinned image, service identity configuration and secret references in the deployment system. Keep the approved factory definition, policy digest, source bytes and verified step results outside that server. AWS is the first example.

```text
Application backend → stable private endpoint → one replaceable OFR controller
                                                       ├── RDS PostgreSQL
                                                       ├── S3 checkpoint objects
                                                       └── AgentCore worker sessions

Independent backups → restore database plus referenced object versions
```

1. **Initialize deliberately.** Service initialization registers a deployment ID, schema, storage identity and a known object with a digest. Ordinary startup only opens an existing deployment. Compare expected identity from deployment configuration with both stores. Check the known object before readiness. An empty database, missing disk, wrong bucket or missing permissions must keep the service offline. Standalone initialization can still create a new local store.
2. **Replace a lost host.** Stop intake. Confirm the old host is gone or prevent it from dispatching before takeover. Launch the same approved deployment on a blank host. Allow downtime. Acquire a local exclusive process lock for SQLite or a dedicated [PostgreSQL session lock](https://www.postgresql.org/docs/current/explicit-locking.html#ADVISORY-LOCKS). Advance the recorded controller generation. Check ownership and generation on every mutation. On loss, stop accepting commands and dispatching immediately. Locks alone cannot stop a remote worker.
3. **Recover before serving.** Verify the pinned inputs, current policy and checkpoints. Resume queued work with no outstanding dispatch. Preserve waiting gates and evaluate expiry. Leave terminal records closed. Reconcile outstanding attempts, including cancellation, by durable evidence. Quarantine ambiguous work as `outcome_unknown`. Block a run with missing or altered artifacts. Reopen intake after classification. The web application retries an unanswered submission with the same key and retrieves the same receipt.
4. **Treat backup restoration separately.** If the stores themselves were lost, restore the database and referenced object versions into a paused deployment from independent backups. A stale backup can omit an entire run and its delivery key. Keep affected senders and schedules paused until the gap is reconciled with upstream and worker records or an operator explicitly accepts and records the residual risk. Quarantine known unresolved attempts. Operators set acceptable data loss and downtime targets and measure both in restore drills.

A crash after intent but before sending can leave work marked uncertain even when it never ran. Accept that cost. Read back a lost SQL acknowledgment. Disable implicit retries at the SDK, proxy and job layers for non-deduplicated execution. Deadline expiry cannot prove termination. Never use an old approval for a newly generated plan. The first release provides recovery with downtime, without a promise of exactly-once execution.

### Cutover without dual writers

Freeze schema v1 as a compatibility input. Keep a reproducible baseline binary and source snapshot, including current untracked source files. Stop new deliveries, drain the old executor and stop scheduled intake. Inventory running, queued and waiting work. Finish it in the old deployment or explicitly archive it as unresolved. Preserve old gate answers as history only. Do not manufacture authenticated approvals or replay pending attempts.

Back up v1 and its artifacts together. A dry run must report counts by status, missing files, delivery collisions and unrecognized schemas. Refuse unknown schemas. Convert offline to a separate v2 destination. Preserve run IDs, factory scopes, original delivery keys, audit history and verified artifact references. Compare manifests, digests, counts and deduplication outcomes. Rehearse a blank-host restore before directing traffic to v2. Keep v1 read-only. Reverting to v1 is safe only before new v2 writes or dispatches. After that, stop intake, reconcile and fix forward. Do not operate old and new controllers on the same writable store.

## Delivery plan

Each change below is independently reviewable. Use isolated test stores for replacement work. Compare deterministic fixtures offline. Never run a second real agent for comparison.

| Change | Build or preserve | Retire or prevent | Required proof |
|---|---|---|---|
| 0. Record behavior | Preserve `spec/`, `factory/`, templates, installer, CLI and plugin fixtures. Record hashes of a complete baseline, build size, dependency list, queue latency and write volume. | Dependence on an incomplete Git snapshot. | Regression fixtures for nested stages, routing, gate order, prompt assembly, Git patches, delivery deduplication, stale writes and CLI output. |
| 1. Replace the workflow loop | Extract workflow rules from `runtime/run.go` into deterministic decisions. Split `runtime/plan.go` into definition resolution and deployment capability checks. | Coupled execution and routing in the replacement path. | A fake worker drives design → revise → approve → patch. An unsupported policy fails before dispatch. |
| 2. Prove a recoverable run | Implement the SQL transactions and verified local artifact store. Reach a gate on SQLite, stop the process, remove the workspace, restore and finish in another process. Run the same suite against PostgreSQL in CI. | Whole-run JSON updates, duplicate effect output and unbounded queue reads. | Identical step results on both stores and a verified cumulative patch after restart. |
| 3. Route every caller through the engine | Move CLI, schedules and webhooks onto the same commands. Keep the CLI synchronous by driving the queued work. Implement the offline converter and operator recovery commands. | Direct CLI writes, inline resume logic and old listener polling. | Existing behavior tests pass. Compare old and new fixtures. Restore v1 data into v2 offline and verify rollback before production writes. |
| 4. Deliver the private API | Enable the [six operations](ofr-service.md#what-the-application-calls) on `ofr start`. Add service ownership, verified identities, authorization, restricted disposable workers and polling. | Direct host execution for service work, arbitrary client deployment settings and standalone run commands accessing service state. | Two different language clients pass the same HTTP tests. Unauthorized decisions, stale digests and duplicate requests fail safely or return the original receipt. |
| 5a. Prove replaceable hosting | Implement verified external object reads and writes. Use PostgreSQL and a deterministic stub worker without model credentials. | Dependence on controller-local source, credentials, prior session or upload-only artifact plugins for recovery. | Destroy the controller during a run. Recover on a clean host using the external stores. Count worker invocations and measure downtime. |
| 5b. Prove AWS execution | Implement one bounded AgentCore worker call. Reuse compatible harness adapters. Limit output to patches and reports. | Any assumption that an agent session survives a controller crash. | Repeat the destruction and recovery drill with RDS, S3 and AgentCore before claiming production AWS support. |
| 6. Cut over and delete | Complete migration, update examples, docs and release tests. Keep only the offline v1 reader and documented compatibility adapters. | Delete superseded execution loop, JSON writer, full-queue scan and duplicate decision paths. | One production engine, one state mutation path, no permanent legacy-mode switch. Repeat contract tests on a second managed host before promising portability. |

### Release criteria

* Run a queue of 10,000 fixtures with four free slots. Select at most four eligible work items per claim without loading payloads or histories for other runs. Verify the indexed query plan. Report queue latency and SQL bytes under the same workload as the baseline.
* Keep the mutable cursor size independent of prior output volume. Compare equivalent runs with small and large prior transcripts. Report total bytes across all tables and artifacts separately so moving duplication cannot count as an improvement.
* Kill the controller before and after dispatch intent, during execution, after upload, during a gate and after commit before HTTP reply. Count calls at the worker boundary, verify no replay of uncertain work and ensure one decision wins cancellation races.
* Test two controllers, loss of ownership, expired gates, missing mounts, altered objects and a stale backup. Redeliver a request absent from the restored database and verify it stays blocked during reconciliation. Demonstrate restored approval content matches the exact approved bytes. For local files require durable writes and atomic publication.
* Retain trusted local CLI operation without an external daemon. Run the CLI, packaging, race, SQLite, PostgreSQL and container suites. Require a real blank-host recovery exercise before advertising replaceable-host support.

Defer generated SDKs, multiple active controllers, dynamic factory registration, SaaS tenancy, live tool permission forwarding and more cloud adapters. The first useful milestone ends at change 2. The first production web deployment requires changes 3–6 and the release criteria above.

## CLI simplification

Reduce the [current CLI](../../cmd/ofr/main.go) from **17 to 10 advertised top-level product commands**, excluding built-in help and completion. Lead the quickstart with just `init`, `run` and `runs`. Document [service operation](ofr-service.md#cli-and-service-boundaries) separately.

| Help group | Commands | Distinction |
|---|---|---|
| Get started | `init`, `run`, `runs [ID]` | Create a factory, run a task, list runs or view one. |
| Manage local work | `resume ID`, `cancel ID` | Continue an eligible standalone run or request cancellation. |
| Check a factory | `validate`, `plan` | Validate the definition offline, or resolve the deployment and report blockers without running an agent. |
| Automate | `dispatch`, `start` | Process one CI event or operate a persistent listener. |
| Operate storage | `storage` | Keep initialization, read-only status, migration and audited offline recovery separate from ordinary work. |

### Seven names to retire

| Current spelling | Proposed replacement |
|---|---|
| `doctor` | `plan` already executes the same check. |
| `plugins`, `agents` | `plan --capabilities` shows one inventory, including configured agent commands, without loading a factory, opening storage or resolving secrets. |
| `explain CODE` | Put the remedy directly in the error and publish a searchable diagnostic code index. |
| `inspect ID` | `runs ID` shows a stable run summary and any pending gate. Keep internal storage records private. |
| `logs ID`, `artifacts ID` | `runs ID --logs` and `runs ID --artifacts` request the expensive views explicitly. Require an ID and reject both flags together. |

### Delivery and compatibility

1. **Change 0.** Capture public help, stdout, stderr, JSON and exit status for all 17 names. Include blocked plans, stdin event delivery, multiple matches, no matches, and invalid answers. Keep the result of `run` singular. Today `dispatch --json` emits `null` for unmatched events and fully deduplicated deliveries. In the new CLI, return `[]` for both so scripts can iterate over every successful response. Announce this change before cutover and test zero, one and multiple results. Scripts that test for `null` must switch to checking for an empty collection.
2. **Change 3.** Replace the shared flag switch with small command handlers using a common engine and result formatter. History views use read-only queries. Resume uses pinned inputs and rejects changed execution bindings. Allow `--ephemeral` only for standalone `run` or `dispatch` without gates. Drop ineffective flags. No CLI handler writes a run record directly.
3. **Change 4.** Require explicit service configuration for `start`. Keep `--listen` for the bind address. Move worker and storage choices to operator configuration. Reject host execution, ephemeral state and task overrides before opening a listener. Never silently ignore old flags. Keep `init` for factory files and `storage init` for explicit store provisioning. Only privileged `storage` operations may administer a service store directly. Verify deployment identity and ownership. Keep `storage status` read-only even on a missing store. Require exclusive offline ownership for migration and recovery. The new offline conversion requires an explicit destination and the offline checks above. Bare `storage migrate` must never initiate a conversion.
4. **Change 6.** Offer the seven retired spellings as hidden compatibility handlers for one release. Preserve existing safe behavior, JSON shape, stdout and exit status through the same engine, with migration notices on stderr. Block unsafe access immediately. Update the README, diagnostic hints, examples, CI, Compose, installer and container smoke tests together. Replace listener examples that read its database with authenticated HTTP queries. Remove the handlers in the following release and test that retired names and `serve` fail with a clear hint.

**Acceptance.** Help displays ten product commands. A local task exits at a gate and resumes after restart. Repeating an event with the same delivery ID in a durable store creates no second run. Starting the listener creates no synthetic task. Losing its store never creates an empty replacement. Test authorization across pages of service runs, refusal of standalone access to service state, exclusive offline administration and startup rejection of unreachable human gates.
