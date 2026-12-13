# Security

Use GitHub private vulnerability reporting if enabled. Otherwise contact a Sparta maintainer privately to arrange confidential disclosure. Do not post exploit details or credentials in public issues.

This experimental runtime assumes trusted operators and inputs. Local execution inherits the user account, PATH and HOME. An isolated Git working tree is **not a security boundary**. A Docker agent sees its mounted workspace, supplied credentials, and network unless explicitly blocked. Keep the host Docker socket out of workloads. Do not attach untrusted repositories or internet events to privileged workers.

Bind intake to loopback or put a TLS proxy with rate limits in front of it. Protect URL tokens from access logs. Use separate bearer credentials for management and webhooks. Give each approver a distinct token. API permissions apply to every run in a deployment. Restrict direct access to storage and maintenance commands to authorized operators. Anyone with database write access controls the factory.

State and artifacts contain prompts, events, model output, and patches. Use restricted, encrypted storage, a retention policy and tested backups. Never put secrets in prompts, Git files or webhook payloads. Exact value redaction cannot protect against transformed secrets or malicious tools. Keep the deployment config and executable search path under operator control.
