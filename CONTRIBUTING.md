# Contributing

Use Go 1.26+ and Git. Start with `make demo` and `make check`. Offline tests need no inference keys. To exercise an isolated local database set OFR_TEST_URL to a disposable PostgreSQL database. Set OFR_TEST_DOCKER=1 for the Docker smoke test.

Open an issue for design changes. Include a failing scenario, implementation, tests and example updates in your pull request. Keep vendor dependencies in adapters and use the pinned schemas for compatibility claims. Run gofmt on changed Go files.

Sign off commits with `git commit -s` to certify the [Developer Certificate of Origin](https://developercertificate.org/). Submit original or appropriately licensed work and retain notices. Do not submit private provider credentials or customer fixtures. See [governance](GOVERNANCE.md).

## Package a release

Run `make build` for a local `bin/ofr`. Run `make test-dist VERSION=v0.1.0-alpha.1` with Go, Git, tar and zip to build and verify the distribution in `dist/`. Substitute the release version you intend to test. The smoke test checks initialization and dispatch without Go on PATH, then checks that the installer rejects a corrupt archive.

With Docker running, use `sh scripts/test-container.sh` to build directly from the Linux archive, initialize a mounted project, and test a webhook with temporary worker containers. Set `OFR_TEST_PORT` if port 18087 is in use.

Maintainers can run [Package OFR](.github/workflows/release.yml) manually to produce a downloadable workflow artifact. Pushing a reviewed `v*` tag builds and tests the packages on Linux, macOS and Windows and stages a draft GitHub release. Tags with a hyphen are marked as prereleases. Review the checksums, binaries and release notes before publishing. Each tagged installer defaults to the same tag, including prereleases.
