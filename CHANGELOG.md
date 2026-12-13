# Changelog

## Unreleased

- Introduced the private run API, service storage ownership, schema v2 and offline v1 import.
- Consolidated the CLI to ten visible commands and added ordered conditional gate evaluation.
- Added an experimental AgentCore worker, verified artifacts and recovery for interrupted service attempts.
- Standalone run summaries skip transcript loading. Worker output is stored once per transcript entry. Upgrade readers before writing new segments because older builds may show an empty latest output.
- `dispatch --json` returns `[]` for unmatched or duplicate deliveries. Storage actions reject unrelated flags.
- Standalone macOS, Linux and Windows executables, checksum verification, and a Dockerfile in each Linux archive.
- New projects use `.factory/` automatically. Use `ofr init -f .` for a standalone factory.
- `ofr init --template webhook` adds token-authenticated event intake. `--image` starts disposable worker containers. Execution flags now belong to their commands. Place them after the command name.
- `ofr init` now includes a foreman, architect, engineer and reviewer. Use `--template` to install a local folder or HTTPS Git repository.

Initial experimental OFS runtime, local and container execution adapters, event intake, durable checkpoints, example factories and cloud storage templates.
