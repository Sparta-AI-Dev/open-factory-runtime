# Persistence and execution

For one host, start with [the CLI and Docker](containers.md#listen-on-one-host) and keep the default SQLite store. The optional examples below assume [OFR is installed](install.md) and you are in the root of this repository. All examples use the offline factory unless stated otherwise. Set an explicit `--config` for operator settings. Paths in deployment files are relative to the process working directory. By default, OFR stores the SQLite database and artifacts in `.runtime/` beside `.factory/`. When a project has `factory.yaml` directly at its root, `.runtime/` sits beside that file.

See [worker secrets](secrets.md) for environment mappings from AWS Secrets Manager, Azure Key Vault and Google Secret Manager.

## Local SQLite

```sh
ofr run -f examples/hello-world "persist this"
ofr runs -f examples/hello-world
ofr storage status -f examples/hello-world
```

State lives under `examples/hello-world/.runtime`. Run `ofr runs ID --artifacts -f examples/hello-world` for the stored log paths. To use a shared location on one machine add `--config examples/persistence/local/ofr.yaml` to each command. Back up the database and files together while OFR is stopped. Keep SQLite on local disk.

## Docker volume

The [Compose example](../examples/persistence/docker/compose.yaml) runs one OFR service. The container starts in `/project`, where OFR finds `.factory/` automatically. The mounts keep three kinds of files separate.

| Container path | Purpose |
|---|---|
| `/project/.factory` | The complete [factory definition](../examples/triggers/webhook), mounted read-only. OFR loads `factory.yaml` and the worker, webhook and automation files at startup. |
| `/config.yaml` | Read-only [deployment settings](../examples/persistence/docker/ofr.yaml) selected by `--config`. |
| `/data` | Writable volume for SQLite and artifacts. Set both paths explicitly when the factory directory is read-only. |

This example uses a mock worker and an empty workspace. To work on source repositories, [declare them in the factory](../README.md#work-across-repositories) and authorize the forge in the deployment settings. The controller fetches the code separately.

```sh
export MONITORING_TOKEN="$(openssl rand -hex 24)"
export COMPOSE_FILE=examples/persistence/docker/compose.yaml
export OFR_API_TOKEN="$(openssl rand -hex 32)"
docker compose build
docker compose run --rm ofr storage init --config /config.yaml
docker compose up -d
curl --retry 5 --retry-all-errors -fsS localhost:8080/webhooks/monitoring \
  -H "Authorization: Bearer $MONITORING_TOKEN" \
  -H "X-Delivery-ID: demo-1" -d '{"severity":"high"}'
docker compose down
docker compose up -d
curl --retry 5 --retry-connrefused -fsS localhost:8080/v1/runs -H "Authorization: Bearer $OFR_API_TOKEN"
docker compose down
unset COMPOSE_FILE
```

Allow a few seconds for execution. The volume survives container recreation. Repeating demo-1 cannot start a second run. Remove the named volume only after backing up anything needed.

## PostgreSQL on a laptop

```sh
export POSTGRES_PASSWORD="$(openssl rand -hex 24)"
docker compose -f examples/persistence/postgres/compose.yaml up -d --wait
export OFR_DATABASE_URL="postgres://postgres:$POSTGRES_PASSWORD@127.0.0.1:55432/ofr?sslmode=disable"
cfg=examples/persistence/postgres/ofr.yaml
ofr storage init -f examples/hello-world --config "$cfg"
ofr run -f examples/hello-world --config "$cfg" hello
ofr runs -f examples/hello-world --config "$cfg"
docker compose -f examples/persistence/postgres/compose.yaml down
```

Keep the password for subsequent restarts of this volume. The local-only example uses the bootstrap account. Shared deployments should initialize schema v2 with a migration identity, then grant runtime roles read/write access to OFR tables in an isolated database. Use `storage status` to check schema compatibility. Use a dedicated database for each service deployment. Keep the same factory name when reconnecting to a service store. New service stores bind the artifact marker to both the deployment and factory names. Early v2 stores check the factory against existing runs when available. Names alone are not tenant isolation.

## Provider examples

Each [Terraform directory](../examples/persistence) provisions a private PostgreSQL instance and object storage. It assumes existing networking, cloud account permissions, authenticated Terraform and a trusted job host. It does not create the execution service or grant identity roles. Use Terraform 1.6+ with an encrypted remote state backend and a test account. Database instances, backups, storage and networking can incur charges even between runs.

| Directory | Existing inputs and operator setup | Artifact access for job identity |
|---|---|---|
| [aws](../examples/persistence/aws) | Set region, DB subnet group and security group ID. Allow PostgreSQL only from job hosts. Retrieve the generated administrator secret via Secrets Manager. Use the ofr database. | Install AWS CLI, attach an ECS task role with s3:GetObject and s3:PutObject on the bucket's ofr prefix. |
| [azure](../examples/persistence/azure) | Set ARM_SUBSCRIPTION_ID, resource group, region, delegated PostgreSQL subnet, linked private DNS zone and TF_VAR_password. The password enters Terraform state. Create the ofr database using ofradmin. | Install Azure CLI, authenticate using managed identity and scope Storage Blob Data Contributor to the artifacts container. |
| [gcp](../examples/persistence/gcp) | Enable Cloud SQL and Storage APIs. Supply project and a network self-link with private services access. Create the ofr database and database user. Use the Cloud SQL Auth Proxy with private IP where appropriate. | Install gcloud CLI. Grant the job service account object creation and reads on the bucket and Cloud SQL Client if using the proxy. |

Choose a globally unique lowercase alphanumeric name starting with a letter, up to 24 characters. Set inputs using TF_VAR_name and the corresponding TF_VAR_ variables in main.tf.

```sh
cloud=aws
dir=examples/persistence/$cloud
terraform -chdir="$dir" init
terraform -chdir="$dir" validate
terraform -chdir="$dir" plan
# Review resources, networking and pricing before applying.
terraform -chdir="$dir" apply
terraform -chdir="$dir" output host
```

Copy the matching ofr.yaml outside the repository. Replace replace-with-name and region as appropriate. Inject OFR_DATABASE_URL from a secret manager, using a verified TLS connection or a secured provider proxy. From a host with network access run

```sh
cfg=/path/to/deployment.yaml
ofr storage init -f examples/hello-world --config "$cfg"
ofr run -f examples/hello-world --config "$cfg" "verify persistence"
ofr runs -f examples/hello-world --config "$cfg"
```

Verify the execution log exists in the configured object prefix. Start another job with the same configuration and inspect the recorded run. For backup, snapshot PostgreSQL and retain the corresponding object versions. Test restoration into a separate database before upgrading.

For teardown remove disposable test objects, check backups, then use `terraform -chdir="$dir" destroy`. GCP requires first changing deletion protection to false and applying. AWS retains a final snapshot, which may continue to cost money. Remove any separate job resources and access grants independently.

## One execution per job

Build a job image containing the OFR binary, Git, the `.factory/` directory under `/project`, the agent executable and chosen storage CLI. The supplied Dockerfile includes Git and OFR only. Run the task as an unprivileged user with a writable temporary directory and a read-only operator config. For ECS RunTask, Azure Container Apps Jobs or Cloud Run Jobs pass the same command arguments to the ofr entrypoint.

```text
dispatch -f /project/.factory --config /etc/ofr.yaml --provider github --type issue_opened --event /input/event.json --delivery UNIQUE_EVENT_ID --trusted
```

Have authenticated intake supply a sanitized JSON file and stable delivery ID. Bind a local checkout using --repo when required. Use --trusted only in a job environment designed for that agent and workload. Scope model credentials to the selected adapter. Cloud hosting does not establish compatibility with a managed inference provider. Verify the chosen CLI, provider, region, model and authentication method separately.

For host-managed workers see [Docker images and credentials](containers.md#use-a-coding-agent).

## Upgrade from schema v1

Stop writers and back up the entire v1 database and artifact directory. Finish pending work with the original binary where possible. Unfinished records are imported as abandoned history. The converter preserves run IDs, delivery IDs, event history and verified artifacts for the selected factory. Keep the old backup for legacy effect records.

Use two operator configs with distinct database and artifact destinations. In `old.yaml`, set the original state path and artifact path exactly as previously used, including the original working directory for relative paths. Configure a fresh destination in `new.yaml`. For instance, use `storage: {state: {path: .runtime/v2.db}, artifacts: {path: .runtime/v2-files}}`.

```sh
ofr storage migrate --from old.yaml --config new.yaml
ofr storage migrate --from old.yaml --config new.yaml --apply
ofr storage status --config new.yaml
```

The first invocation reads the source and verifies files. The second requires an empty target factory scope. Use the same `-f` on all commands when selecting a different factory. Compare the counts and inspect the destination before routing traffic. Keep using the destination config after cutover. Once new requests arrive, reconcile them before reverting to a backup. See [controller recovery](architecture.md#recovery).
