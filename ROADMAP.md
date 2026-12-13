# Roadmap

Keep one Go interpreter for the standalone CLI and private service. Prioritize teams running OFR behind their own applications. Track implemented behavior in the [OFS compatibility matrix](docs/compatibility.md).

## Next release priorities

1. **Controlled Docker access to models.** Keep service workers offline by default. Let operators bind a restricted network to a model gateway. Enforce the intersection of deployment policy and factory restrictions. Test permitted model calls, blocked destinations, attempts to bypass the gateway and loss of the gateway. Require a working isolated Docker deployment before adding Kubernetes Jobs.
2. **Recovery verification.** Exercise the [release criteria](docs/proposals/ofr-core-replacement.md#release-criteria), including a lost response after dispatch, stale backup reconciliation and replacement on a blank host. Count actual worker invocations. Preserve uncertain attempts for operator review.
3. **OFS worker boundaries.** Separate inline session continuation from child runs, scope handoffs and support bounded context. Validate structured routing results against declared choices. Preserve gate order and reject ambiguous responses. Evaluate ACP behind the harness interface.
4. **Evaluation.** Execute one scorer against a completed run before adding benchmark matrices. Pin inputs and revisions and record the rubric, configuration, grade and evidence. Reuse existing execution and storage paths. Review CLI changes against the ten-command interface.

## Follow-up work

- Let applications follow authorized run events with a resumable read-only stream. Distinguish durable state changes from optional tool and usage telemetry.
- Before cloud beta, replace inline Git packs with attempt-scoped object transfers. Verify content digests and test expired grants and interrupted uploads. Keep the local executable independent of cloud tooling.
- Support deferred repositories and explicit publication of reviewed patches. Keep publication separate from generating a patch.
- Expand the section-level matrix into tested requirements before claiming full OFS conformance.

A bundled UI, multi-tenant hosting, another workflow engine and Liatrio export interoperability remain outside the current scope.
