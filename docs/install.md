# Install OFR

OFR ships as one executable with the default team, webhook template, OFS schemas and SQLite built in. Install Git for workspaces. Docker is optional.

## Get a build

Choose a version on [GitHub Releases](https://github.com/Sparta-AI-Dev/open-factory-runtime/releases), including prereleases. Before the first release, use a maintainer's distribution folder or the `ofr-distribution` artifact from a successful [Package OFR workflow](https://github.com/Sparta-AI-Dev/open-factory-runtime/actions/workflows/release.yml). Extract the workflow ZIP before installing.

| System | Archive |
|---|---|
| macOS, Apple silicon | `ofr-darwin-arm64.tar.gz` |
| macOS, Intel | `ofr-darwin-amd64.tar.gz` |
| Linux, x86-64 | `ofr-linux-amd64.tar.gz` |
| Linux, ARM64 | `ofr-linux-arm64.tar.gz` |
| Windows, x86-64 | `ofr-windows-amd64.zip` |

## macOS and Linux

Download `install.sh` from the release you chose. Review it and run

```sh
sh install.sh
export PATH="$HOME/.local/bin:$PATH"
ofr --version
```

The release installer downloads that version's archive and `SHA256SUMS` over HTTPS. It checks the archive before replacing the executable. Set `OFR_INSTALL_DIR` to change the destination. Add the PATH line to your shell profile to keep it for future terminals.

For a local distribution, run the following **inside the folder containing the archives and checksums**.

```sh
sh install.sh --from .
export PATH="$HOME/.local/bin:$PATH"
ofr --version
```

You can also pass `--from https://your-host.example/releases/VERSION` for a trusted mirror containing the same files.

## Windows

Download the ZIP and `SHA256SUMS` to the same folder. From that folder in PowerShell, verify the checksum and install for the current shell.

```powershell
$zip = "ofr-windows-amd64.zip"
$hash = (Get-FileHash $zip -Algorithm SHA256).Hash
if ((Get-Content SHA256SUMS) -notcontains "$hash  $zip") { throw "Checksum mismatch" }
Expand-Archive $zip -DestinationPath "$HOME\ofr" -Force
$env:Path = "$HOME\ofr;$env:Path"
ofr --version
```

Add the same folder to your user PATH for future terminals. Use a Linux host for Docker workers.

## Check the installation

Run `ofr init` in a new folder, then `ofr run "Check setup"`. Expect a completed run ID and a mock result. See [container setup](containers.md) to run the CLI in Docker or [Contributing](../CONTRIBUTING.md) to build from source.
