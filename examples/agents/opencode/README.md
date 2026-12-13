# opencode review

Install [opencode](https://opencode.ai/docs/cli/) and authenticate with its local sign-in flow.
From this directory, set REPO to a trusted local Git checkout. Only committed files are copied.

```sh
opencode --version
ofr validate
ofr plan --trusted --repo "$REPO"
ofr run --trusted --repo "$REPO" "Review the README"
```

Expect a completed run ID and a text review. This calls your provider and may incur fees.
If planning fails, check PATH and repository HEAD. For a non-interactive job inject
`OPENAI_API_KEY` into the executor from a secret manager for the OpenAI provider. For another provider set `agents.opencode.credential` to its environment variable name.
Use an explicit `harness.model` in provider/model format to pin a model.
A blank model uses the configured CLI default. See [container and cloud execution](../../../docs/deployment.md).
