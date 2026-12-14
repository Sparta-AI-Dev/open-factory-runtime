# Work across repositories

One factory can work across multiple repositories and defer fetching a repository until a worker needs it.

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

Run `ofr plan --config .runtime/config.yaml` and `ofr run --config .runtime/config.yaml "Update the orders API and client"`. OFR fetches each repository once per run when needed. The worker sees `github/my-org/orders/` and `github/my-org/client/` in one workspace.

Inspect the pinned commits with `ofr runs ID --config .runtime/config.yaml` and the combined patch with `--artifacts`.

See [repository selection and approvals](faq.md#how-does-ofr-know-which-repository-to-work-on) for single-repository, origin verification, and PR publication rules, and [persistence and execution](deployment.md) for deployment configuration.
