# Architecture

See [the team deployment and trigger diagrams](../README.md#architecture) and [terminology](glossary.md). One Go interpreter reads [OFS blueprints](../spec/upstream/SPEC.md). It tracks stages, nested scopes, routing and ordered human gates. Storage, HTTP, execution and provider adapters sit outside the transition function.

## One task through the system

1. The CLI or API submits a task. Webhooks and schedules match automations first. A SQL transaction records the queued run and any retry receipt.
2. The service polls indexed IDs each second for up to four free slots. A version check arbitrates competing updates. Standalone commands drive their own work directly.
3. OFR records an attempt before invoking the worker. Each continuation has 30 minutes and each run allows up to 64 worker invocations. The interpreter resolves exact gate answers and asks a worker to evaluate natural-language conditions. A conditional gate evaluator must return `open` or `skip`. Use unconditional gates for mandatory review.
4. OFR verifies stored patch bytes before committing the next position. The database keeps the current position separately from history segments, input, attempts and receipts. Worker tools see a temporary checkout. Approval binds to a particular gate occurrence, version and content digest.
5. The service releases the workspace while a gate waits. An authorized decision queues a continuation. OFR restores the pinned source and applies the cumulative patch.

## Local measurements

A SQLite test selected four IDs from 10,000 queued rows in about 57 microseconds per query on an Intel Mac. Run `go test ./storage -bench QueueSelection -benchmem` to repeat it. The test checks the covering index and uses invalid cursor JSON to catch accidental decoding. This measures in-memory queue selection only. The service polls once per second.

For a storage comparison, run the [mock approval example](../examples/workflows/human-approval) with the prompt `Baseline` in a fresh directory for each binary. After reaching the first gate, start a new process for each of 11 `revise` decisions and one `approve` decision.

| Measurement across 12 resumes | Previous binary | New binary |
|---|---:|---:|
| Run row updates | 48 | 60 |
| Run JSON bytes written | 211,200 | 56,059 |
| All SQL row bytes written, including run JSON | 220,584 | 84,110 |
| Final artifact file bytes | 26,017 | 26,017 |

SQLite triggers summed the byte lengths of all column values cast to blobs after each insert or update in every OFR table. Nulls counted as zero. These logical sizes exclude the initial submission, indexes, journal and SQL overhead. Timestamps and fixture paths can affect the totals. The additional updates record workflow progress while history grows separately.

## Recovery

Run a single controller per deployment. On startup it checks storage identity, takes an exclusive lock and advances the controller generation. PostgreSQL requires a dedicated session for its advisory lock. SQLite uses a companion lock file. Keep all local state on a persistent disk.

Before replacing a host, prevent the old controller from dispatching. Restore the same binary, factory files, configuration and secret bindings. Point the new controller at the existing database and artifacts and run `ofr start`. Never initialize replacement storage to fix a missing mount. Expect downtime.

The service requeues interrupted work without an outstanding attempt and preserves pending gates. A changed execution plan blocks queued work. An unresolved invocation becomes `outcome_unknown`. Inspect external records and stop any surviving worker before submitting a replacement. To close an unresolved service record, stop the controller and use `ofr storage abandon ID --config service.yaml --reason "evidence from worker records"`. Abandonment records an operator decision and never replays work.

Back up SQL and referenced objects together. If restoring an older backup, pause upstream senders and disable dispatch until you reconcile missing receipts, decisions and possible external actions. These precautions also apply if the backup predates an entire run. OFR cannot guarantee exactly-once external effects.

## AgentCore pilot

[Example configuration](../examples/service/aws.yaml) assumes an existing PostgreSQL database, S3 bucket, AWS CLI and [AgentCore HTTP runtime](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/runtime-service-contract.html). Build `./cmd/ofr-worker` for the target platform. Package it with Git and the selected coding tool. The worker listens on port 8080 with `/ping` and `/invocations`. Keep it behind AgentCore IAM. Set `OFR_WORKER_AGENT` to the factory harness name, defaulting to mock. Give model credentials only to the worker.

Set the runtime ARN, region and qualifier. Give the controller permission to invoke that endpoint and access its own S3 prefix. Set `repository` to the checkout during provisioning and pin `service.revision` to its full commit ID. After provisioning, the checkout path can be omitted with the same pinned revision. Keep a separate deployment copy of the factory definition.

The pilot sends a bounded inline JSON request including the Git pack, cumulative patch and prompt, with an 8 MiB limit in each direction. OFR invokes AWS once per attempt with a fresh session ID and stores returned patches itself. Use small repositories. Live AWS recovery and provider interoperability remain unverified.
