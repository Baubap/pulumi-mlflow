# Roadmap

Where the provider is going, in the order we expect to do it. Nothing here is a commitment to a date. If something
you need is missing or in the wrong place, open an [issue](https://github.com/Baubap/pulumi-mlflow/issues) or a
[discussion](https://github.com/Baubap/pulumi-mlflow/discussions) — that is how this list gets reordered.

## Where it is today

The `0.x` line covers the part of MLflow that is the same in 2.x and 3.x: experiments, the model registry
(registered models, versions, aliases, single tags), promotion of a model version between tracking servers, and the
authentication app (users and permissions). All of it supports `pulumi import`, and the end-to-end suite runs against
the latest patch of every MLflow minor version from 2.9 up.

## 1. Pulumi Registry listing

- Publish the provider at `pulumi.com/registry/packages/mlflow`, with the overview page and generated API
  documentation. Process in [docs/registry-submission.md](docs/registry-submission.md).
- Contribute the [how-to guides](docs/how-to) to the Registry's Guides section.

## 2. Correctness of what already exists

Known gaps in the current resources. These come before new resources.

| Gap | What happens today | Direction |
|---|---|---|
| Re-creating an experiment under the same name | MLflow soft-deletes and keeps the name reserved, so `destroy` followed by `up`, or a replacement, fails with `RESOURCE_ALREADY_EXISTS`. | Decide between renaming on delete and restoring on create. |
| Renaming a registered model | It is a replacement: the old model and all its versions are deleted. | Rename in place with MLflow's `registered-models/rename`. |
| Tags MLflow sets on its own | System tags (`mlflow.*`) that MLflow adds to an experiment show up as drift. | Ignore system tags the program does not declare. |
| Large registries | `searchRegisteredModels` and `searchModelVersions` return one page. | Follow page tokens, as `searchExperiments` does. |
| Transient server errors | A `429` or `5xx` fails the operation at once. | Bounded retry with backoff. |
| Input validation | An invalid `stage` is rejected by the server after the model version already exists, which leaves the version behind. | Validate in `Check`, before anything is created. |
| Import round trips | Not every resource has a test that imports it and then shows no changes. | Add one per resource, including names that contain `/`. |
| Authentication app in CI | The end-to-end suite runs against servers without the auth app; `auth` resources are covered by unit tests only. | Add a `--app-name basic-auth` job to the matrix. |
| Promotion: large files between S3 stores | A file over 5 GB is rejected, because one S3 `CopyObject` call cannot copy it. | Multipart copy. |
| Promotion: other artifact stores | Only `s3://` and proxied (`mlflow-artifacts:/`) locations can be copied. | Google Cloud Storage and Azure Blob Storage. |
| Promotion: failed copies | A failed promotion deletes its run but leaves the files it had already copied. | Remove them, or resume the copy. |

## 3. MLflow 3 resources

Resources that exist only in MLflow 3.x, each enabled by the server version detected at run time:

- **Webhooks** — registry webhooks: events, target and signing secret.
- **Prompts** — registered prompts, versions and aliases.
- **AI Gateway** — secrets, endpoints, model definitions, endpoint bindings, budget policies and guardrails.
- **Logged models, scorers and evaluation datasets.**
- Agent, skill and MCP server registries, once their REST APIs settle upstream.

## 4. More languages

- .NET and Java SDKs. Once the provider is on the Registry, `pulumi package add mlflow` can generate one locally
  for those languages and for Pulumi YAML in the meantime.

## Upstream

MLflow has an open request for declarative management of its resources
([mlflow/mlflow#23202](https://github.com/mlflow/mlflow/issues/23202), which asks for a Terraform provider) and a
discussion about this provider ([mlflow/mlflow#25049](https://github.com/mlflow/mlflow/discussions/25049)). We follow
both. What this provider has learned running against real servers — how each resource maps to import, drift and
deletion, and which MLflow versions behave differently — is input we intend to bring to an RFC in
[mlflow/rfcs](https://github.com/mlflow/rfcs), so that a Terraform provider and this one can share the same resource
model.

## What `1.0.0` means

- Every gap in section 2 is closed or documented as intended behaviour.
- Every resource has end-to-end tests for create, update, delete, import, and refresh after an out-of-band change.
- The schema has gone two minor releases without a breaking change.
- The provider is listed on the Pulumi Registry.
