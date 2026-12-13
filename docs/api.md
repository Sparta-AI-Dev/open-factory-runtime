# Private HTTP API

[OpenAPI definition](openapi.yaml)

The [quickstart](../README.md#connect-a-web-application) provisions a local service. Configure named clients in operator YAML using environment variable names for bearer tokens, each distinct and at least 24 characters. Each role applies to **every run in this deployment**. Use one deployment per trust boundary. Give each reviewer a separate identity. OFR records the authenticated client name. A shared application token identifies the application only.

Use loopback for local development and a private TLS proxy for remote clients. Keep tokens out of browser code. `GET /health` is a liveness check. Webhook credentials are separate. With no clients configured the management routes are absent.

| Operation | Permission | Request |
|---|---|---|
| POST /v1/runs | submit | `{"task":"Plan CSV export"}` with optional `"ref"`, `"repository"` or `"factory"` (required in multi-factory mode). |
| GET /v1/runs | read | Optional `?limit=25&after=ID`, plus `?repository=` or `?factory=` filter. Use the returned `next` cursor until empty. Maximum 100. |
| GET /v1/runs/{id} | read | Returns status, stage, version, artifacts, any pending gate, and repository/publication metadata. |
| GET /v1/runs/{id}/artifacts/{index} | read | Follow the supplied href to retrieve verified bytes. |
| POST /v1/runs/{id}/gates/{gate}/decisions | approve | Send version, digest and answer. Use the gate occurrence ID. |
| POST /v1/runs/{id}/cancel | cancel | `{"version":3}` using the current version. |
| POST /v1/runs/{id}/publish | publish | `{"version":4}` with optional `title`, `body`, `base` and `draft` to open a PR from the verified patch. |
| GET /v1/factories | read | Multi-factory mode: list persisted `repository -> factory` registrations. |
| GET /v1/factories/{factory} | read | Multi-factory mode: inspect one factory registration and its active plan. |
| POST /v1/factories | admin | Multi-factory mode: register and sync a repo's `.factory/` from its trusted branch (`{"repository":"github/org/app"}`). |
| POST /v1/factories/{factory}/sync | admin | Multi-factory mode: re-sync an enabled factory from its trusted branch and reload schedules. |
| DELETE /v1/factories/{factory} | admin | Multi-factory mode: soft-disable a factory, remove active routes/schedules and preserve run history. |

For each POST include a new `Idempotency-Key` of up to 200 bytes. Retry the exact body with that key after a lost response. A successful write returns HTTP 202, a Location and a receipt with id, status and version. Poll for the latest state. Conflicting keys or stale decisions return 409. Invalid inputs return 400, oversized bodies 413, missing or insufficient credentials 401 or 403 and unavailable state or artifacts 503.

## Webhook intake on the same listener

In single-factory mode, `POST /webhooks/{name}` delivers an event using credentials defined by the factory. In multi-factory mode (`service.multi: true`), per-factory webhooks use `POST /webhooks/{factory}/{name}` and org-wide GitHub webhooks (when `forges.github.webhookSecret` is configured) use `POST /webhooks/github`, verifying `X-Hub-Signature-256` and routing by `repository.full_name` to the persisted 1:1 factory. With the webhook template, a sender can run the same request as the [GitHub Actions job](../examples/ci/notify-service.yaml).

```sh
curl -fsS "$OFR_URL/webhooks/task" \
  -H "Authorization: Bearer $OFR_WEBHOOK_TOKEN" \
  -H 'X-Delivery-ID: issue-42-opened' \
  -H 'Content-Type: application/json' \
  -d '{"task":"Triage issue #42"}'
```

This route uses the named webhook credential and the matching automation’s delivery key. It returns an array of new run IDs. A management client can fetch individual results with its own read token. See [the diagram and trigger definitions](../README.md#how-does-github-actions-start-work).

## Approve a plan

After submitting the README example, set `id` to the returned ID. These commands use curl and jq. Poll until the status is `waiting`.

```sh
base=http://127.0.0.1:8080
auth="Authorization: Bearer $OFR_API_TOKEN"
run=$(curl -fsS -H "$auth" "$base/v1/runs/$id")
echo "$run" | jq .
```

Review the plan before deciding. The first artifact in this mock workflow is its log.

```sh
curl -fsS -H "$auth" "$base$(echo "$run" | jq -er '.artifacts[0].href')"
```

To accept it, send the exact version and digest you reviewed. Substitute `revise` to request another design pass. A new gate occurrence requires a new review and key.

```sh
gate=$(echo "$run" | jq -er '.gate.id')
body=$(echo "$run" | jq -c '{version, digest: .gate.digest, answer: "approve"}')
curl -fsS -H "$auth" -H "Idempotency-Key: decision-$gate" \
  -H 'Content-Type: application/json' -d "$body" \
  "$base/v1/runs/$id/gates/$gate/decisions"
curl -fsS -H "$auth" "$base/v1/runs/$id"
```

Service gates expire after 168 hours by default. Configure `service.gateHours` from 1 to 8760. Cancellation stops new work and can leave a running attempt uncertain. See [recovery](architecture.md#recovery).
