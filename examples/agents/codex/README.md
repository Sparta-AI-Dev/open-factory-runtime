# codex review

Install [codex](https://developers.openai.com/codex/noninteractive/) and authenticate with its local sign-in flow.
From this directory, set REPO to a trusted local Git checkout. Only committed files are copied.

```sh
codex --version
ofr validate
ofr plan --trusted --repo "$REPO"
ofr run --trusted --repo "$REPO" "Review the README"
```

Expect a completed run ID and a text review. This calls your provider and may incur fees.
If planning fails, check PATH and repository HEAD. For a non-interactive job inject
`CODEX_API_KEY` into the executor from a secret manager.
Use an explicit `harness.model` available to your account to pin a model.
A blank model uses the configured CLI default. See [container and cloud execution](../../../docs/deployment.md).
