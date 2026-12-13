# Share a factory template

A template is an ordinary factory folder. Anyone with OFR can install a copy with `ofr init --template`. There is no registry or extra file format to learn.

## Make one

Create a directory for your team and initialize `.factory/` with the [built-in template](../templates/default).

```sh
mkdir team-factory
cd team-factory
ofr init
```

1. Give the factory a name in `.factory/factory.yaml`. Under `blueprint`, set the order of the steps and the worker for each step.
2. Edit the instructions in `.factory/workers/<name>/worker.md`. For example, ask the reviewer to check keyboard navigation when a change affects a form.
3. Run `ofr validate`. While the default tool is still `mock`, try `ofr run --ephemeral "Add an order form"` to check the handoffs without using a model.
4. Share `.factory/` locally. To publish a Git template, put its contents at the repository root so OFR can find `factory.yaml`. Keep credentials out of the template.

A custom template can have a different team. You need exactly one foreman. For a minimal example, see [hello-world](../examples/hello-world).

## Install a copy

From a project next to `team-factory`, run

```sh
ofr init --template ../team-factory/.factory
ofr validate
```

To install a published version, supply the HTTPS clone URL and optionally a branch or tag.

```sh
ofr init --template https://github.com/ORG/TEMPLATE.git --ref v1.0.0
```

Use your own URL and tag. For a private repository, configure Git authentication beforehand. To use a subfolder in a larger repository, clone it first and pass the path to the folder containing `factory.yaml`.

OFR copies `factory.yaml` and the contents of the standard `workers`, `stages`, `skills`, `automations`, `runners`, `webhooks`, `scorers`, and `benchmarks` folders. Keep file-based prompts in `stages/`. Hidden files and directories, including `.git` and `.runtime`, are skipped. Links and special files in the copied tree are rejected. Unrelated files such as a project README and deployment settings stay behind.

Review the copied instructions, automations and requested permissions before running a third-party template. Installation does not run the workers or set up a subscription to future changes. You can edit the installed copy freely. OFR keeps local run history in `.runtime/` alongside `.factory/` and writes its ignore rule inside `.runtime/`.
