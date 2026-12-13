# OFR glossary

For a request like “Add CSV export,” the **factory** describes who should work on it, **OFR** coordinates that work, and the **agent** edits a copy of the code inside a **workspace**.

| Term | Meaning in OFR |
|---|---|
| Software factory | A team of workers and the workflow they follow to produce software. |
| Factory as Code | Declaring the factory in version-controlled files so a team can review, reproduce and run it across environments. |
| Open Factory Spec (OFS) | The portable file format for the factory. See the [pinned specification](../spec/upstream/SPEC.md). |
| Factory definition | The files deployed together in `.factory/`, including `factory.yaml`, worker files and any skills, automations or other OFS resources. |
| Factory root | The directory containing `factory.yaml`, normally `.factory/`. OFR resolves worker and resource paths relative to it. |
| Deployment configuration | The file passed to `ofr start --config` that sets service identity, API permissions, storage and other environment settings. |
| Forge | A code hosting service. The built-in GitHub adapter fetches repositories authorized by the operator. |
| Repository | A source of code for workers to edit. One factory can target many repositories without adding factory files to them. |
| Deferred repository | A repository marked `deferred: true`. OFR waits until a worker or automation requests it through `requiredRepos`. |
| Source snapshot | A saved copy of a specific Git commit. Each fetched repository has its own snapshot for the run. |
| Blueprint | A workflow with a start, named stages, ordered transitions and an end. A stage can contain another scope. |
| Foreman | The worker responsible for the root scope. |
| Worker secret | A named value the deployment supplies to a worker. For example, OFR maps `OFR_SECRET_PACKAGE_TOKEN` to `PACKAGE_TOKEN`. See [worker secrets](secrets.md). |
| Worker | A named role with instructions and execution settings, such as an engineer. |
| Skill | Reusable instructions shared by a factory or specific to a worker. |
| Automation | A binding between a trigger and work to perform. |
| Webhook | An authenticated HTTP delivery from another system. One event can match several automations. |
| Runtime or controller | The OFR process that reads the factory and advances runs. |
| Application backend | The customer-facing application's server. It authenticates users, makes authorized OFR requests and presents results. |
| Agent or harness | Software such as Codex or Claude Code that asks a model what to do, uses tools and observes the results. |
| Model | The system that generates responses or proposes tool calls. |
| Model provider | A service supplying model inference, such as OpenAI, Anthropic or Amazon Bedrock. |
| Runner | The mechanism that executes a worker command, such as Docker. |
| Sandbox | An environment that restricts access to compute, files, credentials and networks. Its actual boundaries depend on configuration. |
| Workspace | The temporary directory a worker uses. Multiple repositories share one workspace under separate forge, owner and repository paths. |
| AgentCore Runtime | An AWS service that can host OFR’s optional remote worker application. |
| Run | A request tracked by a stable ID across stages, decisions and restarts. |
| Attempt | One recorded invocation of a worker. Its outcome may be uncertain after a connection failure. |
| Session | Provider-side execution context. A single OFR run can span several sessions. |
| Gate | A point in a workflow where a human answer is required. |
| Artifact | A saved file such as a log or Git patch. |
| Checkpoint | The saved position, inputs and verified results needed to continue work. |
| Idempotency key | The client's identifier for one HTTP mutation. Reuse it with the same body when retrying that request. |
| Delivery ID | The sender’s stable identifier for an event. OFR uses it to suppress repeat deliveries per automation. |

[FAQ](faq.md) · [Architecture diagrams](../README.md#architecture)
