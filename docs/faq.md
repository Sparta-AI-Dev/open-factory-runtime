# Frequently asked questions

## Is OFR a web server like Tomcat or Express?

In service mode, yes, OFR listens on an HTTP port. Its specific job is executing factory workflows. Tomcat hosts Java web applications and Express handles routes in a Node application. Your application can keep its existing server and call OFR privately. You can also run OFR from a terminal without an HTTP listener.

## Does each language need a different OFR?

One Go executable serves all HTTP clients. An Express handler, Spring controller or FastAPI endpoint can submit a task, save the returned ID and finish the request. The browser can disconnect. Your backend can check progress later using the [API](api.md). A Go program can also [embed the runtime](plugins.md).

## Why have run, dispatch and start? What happened to serve?

Use `run` for one task. Use `dispatch` for one event that may match zero or more automations. Both exit after reaching a stopping point. `start` keeps the listener and scheduler alive. It already covers serving HTTP. [CLI details](cli.md)

## Is a webhook part of the REST API?

Both routes belong to the same HTTP server. The versioned REST management API lets an authorized application create and manage runs. A webhook is an event delivery endpoint with a separate credential. A sender can trigger configured work without having permission to list runs or approve a gate. One event can match zero, one or several automations. See [the GitHub Actions example](../README.md#how-does-github-actions-start-work).

## Does OFR have its own scheduler? Is scheduling part of OFS?

Yes to both. [OFS §5.4](../spec/upstream/SPEC.md#L136) defines the schedule trigger in an automation. The [OFR listener](../intake/intake.go#L152) uses the Go cron library to evaluate it in UTC. For example, `0 9 * * 1-5` runs at 09:00 UTC on weekdays. The scheduler queues work internally and needs no webhook request. It runs only while `ofr start` is active. Missed times are not replayed. Work already queued is stored separately and can survive a restart.

## Who actually calls Codex, Claude or Bedrock?

OFR selects the worker and prepares the prompt. A harness adapter can start a coding CLI inside the worker. That tool requests model responses, edits files and runs tests subject to its permissions. A single OFR step can involve many model calls. The mock harness simply echoes a prompt preview.

[Claude Code can use Bedrock](https://code.claude.com/docs/en/amazon-bedrock) for model access with appropriate configuration. [AgentCore](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/runtime-service-contract.html) can host a worker application. Choosing AgentCore does not automatically configure the worker’s model access. The bundled adapters expose a limited credential set.

## Why can a coding CLI work locally and fail in a service Docker worker?

`ofr start` launches Docker workers with `--network=none`. The worker cannot reach a remote model API even with a valid key. Standalone Docker execution can have network access when the factory permits it. Run `ofr plan --config service.yaml` to see the service warning. For now, use an offline worker or evaluate the [experimental AgentCore adapter](architecture.md#agentcore-pilot) with a separately configured model connection.

## Can AWS spin up a sandbox? Does each agent need one?

Yes. A managed execution session or a [Fargate task](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/standalone-tasks.html) can provide disposable compute. OFR includes an experimental AgentCore integration. Fargate can host an externally launched job. Azure and Google storage examples demonstrate persistence only.

Standalone local execution inherits your account's permissions. Docker starts a container per invocation. A run can share a working copy until it pauses. The AgentCore pilot sends a separate session ID for each invocation. External writes and credentials still need restrictions.

## What if an agent needs permission while nobody is watching?

A blueprint can pause before implementation and ask a reviewer to approve a specific plan. The reviewer can come back later. The decision authorizes the next workflow step. It grants no extra operating system privileges.

A coding tool asking to install dependencies during a step is a different interaction. OFR’s batch adapters cannot forward that live prompt to your browser. Configure tool and sandbox permissions in advance. A blocked tool can fail or time out. Put predictable decisions at explicit gates.

## Why use native Go? What would LangGraph add?

LangGraph provides [graph persistence](https://docs.langchain.com/oss/python/langgraph/persistence) and [interrupts](https://docs.langchain.com/oss/python/langgraph/interrupts) for agent applications. OFR already reads OFS stages, transitions and gates. The native interpreter keeps one workflow definition and a standalone executable. No LangGraph or Temporal installation is required. See the [supported subset](compatibility.md).

## Does a database ship with OFR? What happens if the process crashes?

SQLite is embedded in OFR. The database is a separate file. Under normal [SQLite durability assumptions](https://www.sqlite.org/atomiccommit.html), committed state survives a process crash on intact storage. A worker may have continued after the crash. Service startup checks for unresolved attempts and flags them for review. The standalone CLI has no background recovery loop.

## What if the entire server is destroyed?

Losing the only copy of the database or artifacts loses that data. Keep a replaceable controller's database, objects, factory definition, configuration and credential references independently available. Restore the same deployment on another host after fencing the original. Expect downtime. PostgreSQL alone cannot replace missing patches or source objects. See [recovery](architecture.md#recovery).

## Can OFR guarantee an agent never runs twice?

A repeated API request can return the same receipt, and a repeated delivery can be suppressed. Neither proves what happened inside a worker that stopped responding. OFR records intent before dispatch and quarantines ambiguous service attempts. Check the external system before resubmitting. Cancellation cannot undo a push or other external change.

[Glossary](glossary.md) · [Quickstart](../README.md)
