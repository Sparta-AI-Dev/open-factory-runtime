# Roadmap

1. Verify the [recovery and release criteria](docs/proposals/ofr-core-replacement.md#release-criteria) for the shared Go interpreter. Exercise controller loss during dispatch, restoration from stale backups and recovery on a blank host with external storage. Reconcile uncertain work before allowing another attempt.
2. Extend runner coverage, provider integration tests, storage retention, and safe publication adapters. Keep the base binary usable without external services.
3. Execute scorers and benchmarks. Publish a requirement-by-requirement conformance report before claiming full OFS support.
4. Stabilize CLI, Go and external plugin contracts through public review. Verify release provenance, migrations, cloud jobs and recovery.

Liatrio export interoperability is deferred.
