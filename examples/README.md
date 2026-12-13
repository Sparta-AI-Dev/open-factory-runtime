# Run the examples

Run from the repository root with [OFR installed](../docs/install.md). All examples validate offline. Start with `ofr run --ephemeral -f examples/hello-world hello`. The mock adapter echoes a preview of its instructions.

## Human approval

Use a fresh copy for a durable example. `init --template` copies factory definitions and leaves existing run history in place. To keep working with older history, follow the [schema v1 migration guide](../docs/deployment.md#upgrade-from-schema-v1).

```sh
demo=$(mktemp -d)
ofr init --template examples/workflows/human-approval -f "$demo/.factory"
ofr run -f "$demo/.factory" "Plan a change"
ofr runs -f "$demo/.factory"
```

Replace `ID` with the waiting run's ID and run `ofr resume -f "$demo/.factory" ID --answer approve`. Use `revise` to request another design first.

## Webhook

Initialize a separate controller for the monitoring factory. This local example accepts an already verified and normalized alert. A team integrating PagerDuty must handle sender verification and mapping before posting to this endpoint.

```sh
export MONITORING_TOKEN="$(openssl rand -hex 24)"
export OFR_API_TOKEN="$(openssl rand -hex 32)"
cfg=examples/service/monitoring.yaml
factory=examples/triggers/webhook
ofr storage init -f "$factory" --config "$cfg"
ofr start -f "$factory" --config "$cfg" &
listener=$!
curl --retry 5 --retry-connrefused -fsS http://127.0.0.1:8080/webhooks/monitoring \
  -H "Authorization: Bearer $MONITORING_TOKEN" \
  -H 'X-Delivery-ID: alert-1' -d '{"severity":"high"}'
curl -fsS http://127.0.0.1:8080/v1/runs -H "Authorization: Bearer $OFR_API_TOKEN"
kill "$listener"
```

Repeated deliveries with the same ID return an empty array. A different severity matches nothing. Use a separate state path and deployment name for each factory.

## Schedule

In a fresh working directory, copy the [local service config](service/local.yaml), name the deployment `reports` and set `OFR_API_TOKEN` as above. Run `ofr storage init` and `ofr start` with `-f /path/to/examples/triggers/schedule --config local.yaml`. The controller queues a report every minute. Use the authenticated list request above to inspect runs.

## Web application

Try the [local service](../README.md#connect-a-web-application) and [approve a plan](../docs/api.md#approve-a-plan). For the managed worker pilot see [AWS deployment](../docs/architecture.md#agentcore-pilot).

## CI

For an existing service, [notify-service.yaml](ci/notify-service.yaml) sends issue metadata to an authenticated webhook. Use the factory created by `ofr init --template webhook`. Configure the sender's token in the listener environment as `OFR_WEBHOOK_TOKEN` and set the same GitHub Actions secret. Set the repository variable `OFR_URL` to the private HTTPS base URL. The trusted runner needs jq and curl.

[GitHub Actions](ci/github-actions.yaml) and [GitLab CI](ci/gitlab-ci.yaml) are opt-in templates for a checkout of this repository. Copy one to your CI configuration, set `OFR_VERSION` to a published release tag, and adapt its paths. They use the mock harness and make no writes to the source host. Simulate locally with

```sh
echo '{"issue":{"title":"Improve README"}}' | ofr dispatch -f examples/ci --event - --provider github --type issue_opened --ephemeral
```

Dispatch assumes an authenticated local caller. Do not pass arbitrary public payloads to a privileged worker. For cross-job recovery use durable storage and provide a unique --delivery value.

## More

- [Codex](agents/codex), [Claude Code](agents/claude-code), [Antigravity CLI](agents/antigravity), [OpenCode](agents/opencode)
- [Mixed tools](agents/multi-agent)
- [Review, rework and resume](workflows/human-approval)
- [State and artifact backends](../docs/deployment.md)
