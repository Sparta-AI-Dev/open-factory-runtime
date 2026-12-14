# Worker secrets

Declare the environment variable your worker needs in `.factory/factory.yaml`. For example, a worker that downloads private packages might need a token.

```yaml
secrets: [PACKAGE_TOKEN]
```

Configure your secret manager to supply `PACKAGE_TOKEN` to OFR. Workers receive the same variable. Keep the value out of the factory files.

**Review factory changes before deploying them.** A factory can request any environment variable available to OFR except configured controller credentials. Give the OFR process only the variables it needs.

Use letters, digits and underscores for names, starting with a letter or underscore. Factory settings are inherited. To limit access to one worker, put the list in that worker’s `worker.md` between the `---` lines instead. Worker and automation lists replace inherited lists. Use `secrets: []` to clear one.

## Local development

To verify the declaration in Bash or Zsh with a dummy value before running a task:

```sh
PACKAGE_TOKEN=demo ofr plan
```

For a local run in Bash, enter the real value at a hidden prompt in a project that declares `PACKAGE_TOKEN`.

```bash
read -rs -p 'Package token: ' PACKAGE_TOKEN
export PACKAGE_TOKEN
ofr plan
ofr run "Check package metadata"
unset PACKAGE_TOKEN
```

`ofr validate` checks the definition offline. `ofr plan` checks that requested secrets are available. OFR looks them up again before each worker starts. Missing or empty values block execution. Keep values out of commands, prompts and Git. OFR redacts exact values from worker output and rejects patches containing them. This cannot protect against a malicious worker or an encoded copy.

## Cloud deployments

These examples configure an existing job or container running OFR. Replace resource identifiers with your own. Each example supplies the same variable without placing the value in YAML or command arguments.

### AWS ECS

Grant the [task execution role](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/secrets-envvar-secrets-manager.html) access to the specific Secrets Manager secret. Add this entry to the OFR container definition, using the full secret ARN. Launch a new task after rotation.

```json
{
  "secrets": [
    {
      "name": "PACKAGE_TOKEN",
      "valueFrom": "arn:aws:secretsmanager:us-east-1:123456789012:secret:prod/package-token-AbCdEf"
    }
  ]
}
```

### Azure Container Apps Jobs

Grant the job’s managed identity [Key Vault Secrets User](https://learn.microsoft.com/en-us/azure/container-apps/manage-secrets) access to the secret. Set `IDENTITY_ID` to the resource ID of the user-assigned identity attached to the job. [Reference the Key Vault secret](https://learn.microsoft.com/en-us/cli/azure/containerapp/job/secret#az-containerapp-job-secret-set) and [map it into the job environment](https://learn.microsoft.com/en-us/cli/azure/containerapp/job#az-containerapp-job-update).

```sh
az containerapp job secret set -g "$GROUP" -n "$JOB" \
  --secrets "package-token=keyvaultref:https://$VAULT.vault.azure.net/secrets/package-token,identityref:$IDENTITY_ID"
az containerapp job update -g "$GROUP" -n "$JOB" \
  --set-env-vars PACKAGE_TOKEN=secretref:package-token
```

The versionless URI follows the latest version. Allow for refresh and verify the new value with a fresh execution after rotation.

### Google Cloud Run Jobs

Grant the job’s service account [Secret Manager Secret Accessor](https://docs.cloud.google.com/run/docs/configuring/jobs/secrets) on the secret. Pin a version and update the job to the new version when rotating.

```sh
gcloud run jobs update "$JOB" --region "$REGION" \
  --update-secrets=PACKAGE_TOKEN=package-token:3
```

## Agent and controller credentials

To supply a model credential under a logical name, use the harness’s `auth` setting. For example, this worker gets the value of `TEAM_KEY` as `CODEX_API_KEY`. There is no need to list `TEAM_KEY` again under `secrets`.

```yaml
harness:
  type: codex
  model: ""
  auth: {source: secret, secretName: TEAM_KEY}
```

The default agent credential variables still work. AgentCore workers manage credentials in their own environment and reject controller-supplied secrets.

OFR blocks worker requests for the environment variables configured as database, management API, forge or webhook credentials. Give these credentials separate names and values.
