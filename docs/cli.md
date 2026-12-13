# Command reference

| Command | Use |
|---|---|
| `ofr init` | Create a factory. See [templates](templates.md). |
| `ofr validate` | Check the factory definition offline. |
| `ofr plan` | Resolve bindings and readiness. `--capabilities` lists supported adapters without requiring a factory. |
| `ofr run "task"` | Execute a standalone task until a gate or terminal result. For a single non-deferred forge repository, use `--ref` to select a branch, tag or commit. Omit it for the default branch. |
| `ofr dispatch` | Match one event. JSON output is an array, including `[]` for duplicates and unmatched events. |
| `ofr start --config service.yaml` | Serve the configured factory. Provision first with `storage init`. |
| `ofr runs [ID]` | List standalone runs or inspect one. Use `--logs` or `--artifacts` to inspect a run. `ofr runs ID --publish` pushes a branch and opens a pull request using the run’s defaults when publication is enabled. |
| `ofr resume ID --answer approve` | Answer a waiting local gate. For queued work omit the answer. Use the original plan settings. |
| `ofr cancel ID` | Request cancellation of a standalone run. |
| `ofr storage` | Manage init, status, offline migration and abandonment. See [deployment](deployment.md). |

Run `ofr storage --help` to see the four storage actions. Only `storage migrate` accepts `--from` and `--apply`. Only `storage abandon ID` accepts `--reason`. Both require an explicit `--config`.

In a fresh directory, `ofr init` creates `.factory/`. Run commands from its parent directory. OFR checks for `factory.yaml` in the working directory first, then in `.factory/`. Use `-f PATH` to select another factory directory.

Use `--config FILE` for trusted operator settings and `--json` for scripts. The service requires an explicit config. Service runs use the [HTTP API](api.md). Only standalone run and dispatch support `--ephemeral` and only without gates.

## Moving from the previous CLI

Hidden compatibility commands emit deprecation notices on stderr. Replace `doctor` with `plan`, `agents` or `plugins` with `plan --capabilities`, and `inspect ID` with `runs ID` for a summary. Replace `logs ID` and `artifacts ID` with the corresponding `runs ID` flags. Scripts reading raw inspect records should select summary fields explicitly. Replace `explain` with this index.

| Code | Remedy |
|---|---|
| OFR100 | Correct the schema violation in the indicated resource. |
| OFR101 | Declare exactly one foreman. |
| OFR102 | Check referenced file and worker names. |
| OFR200 | Use `ofr plan` to identify unavailable workers, providers or capabilities. |
| OFR201 | Restore the original definition, checkout and settings or submit new work. |
