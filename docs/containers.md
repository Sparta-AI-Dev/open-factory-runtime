# Run OFR with Docker

For a service behind a web application, mount the complete `.factory/` directory alongside OFR. The [Compose walkthrough](deployment.md#docker-volume) mounts the definition at `/project/.factory` and uses `--config /config.yaml` for service settings and `/data` for persistent state. You can also copy the definition into your own image. Restart the service to load a changed definition.

The following standalone examples mount a project at `/project`, the image’s working directory. To launch a separate Docker container for each worker, run OFR on the Docker host.

## Put OFR in a container

[Download](install.md) the Linux archive matching the container's CPU and compare its SHA-256 hash with `SHA256SUMS`. Each Linux archive includes a Dockerfile, the executable and license notices. Build directly from the archive. On ARM64 substitute `ofr-linux-arm64.tar.gz`.

```sh
docker build -t ofr:local - < ofr-linux-amd64.tar.gz
```

From your project root in a POSIX shell, mount the project so the files survive each invocation.

```sh
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/project" ofr:local init
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/project" ofr:local run "Check setup"
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/project" ofr:local runs
```

Skip `init` for a project that already has a factory. The image includes Git and runs as UID 1000 by default. The commands above match your host user so OFR can write to the mounted folder.

To include OFR in an existing Linux image with Git, copy the binary and license notices from that build into your Dockerfile.

```dockerfile
COPY --from=ofr:local /usr/local/bin/ofr /usr/local/bin/ofr
COPY --from=ofr:local /usr/share/doc/ofr /usr/share/doc/ofr
```

In an isolated job image that also contains a coding tool, run `ofr run --trusted --agent codex --repo . "Review the README"` from a trusted checkout with the corresponding credentials. The agent has the job user's permissions, including access to mounted files. Keep the Docker socket out of that container.

## Listen on one host

Start with the [service example](../README.md#connect-a-web-application). Run OFR on a Docker host when launching worker containers. The [Compose example](deployment.md#docker-volume) runs the built-in mock worker inside the controller container.

### Use a coding agent

For standalone work, use an operator-built image with the tool on PATH. Supply only the relevant credential in the environment.

```sh
ofr plan --agent codex --image my-codex:local --repo .
ofr run --agent codex --image my-codex:local --repo . "Review the README"
```

| Agent | Tool | Default credential |
|---|---|---|
| codex | codex | CODEX_API_KEY |
| claude-code | claude | ANTHROPIC_API_KEY |
| antigravity | agy | GEMINI_API_KEY |
| opencode | opencode | OPENAI_API_KEY |

OFR mounts the workspace at `/work`, sets HOME to `/tmp` and runs the tool as the host UID and GID. Docker workers have a 2 GiB memory limit, two CPUs and 256 processes. Pin the image by digest. Keep the Docker socket out of workers.

Service mode takes `image` and `repository` from operator YAML. Its Docker workers always run with networking disabled. Use this mode for offline tasks. Online inference requires a separately configured remote worker or trusted standalone execution. See [AgentCore](architecture.md#agentcore-pilot).
