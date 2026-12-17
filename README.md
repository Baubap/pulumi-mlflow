<div align="center">
  <img src="https://raw.githubusercontent.com/Baubap/pulumi-mlflow/main/docs/logo.svg" alt="MLflow" height="56" />
  <h1>Pulumi MLflow Provider</h1>
  <p><strong>Manage MLflow experiments, model registry and access control as code.</strong></p>

[![Build](https://github.com/Baubap/pulumi-mlflow/actions/workflows/build.yml/badge.svg)](https://github.com/Baubap/pulumi-mlflow/actions/workflows/build.yml)
[![Integration](https://github.com/Baubap/pulumi-mlflow/actions/workflows/integration.yml/badge.svg)](https://github.com/Baubap/pulumi-mlflow/actions/workflows/integration.yml)
[![npm](https://img.shields.io/npm/v/@baubap/mlflow.svg?label=%40baubap%2Fmlflow)](https://www.npmjs.com/package/@baubap/mlflow)
[![PyPI](https://img.shields.io/pypi/v/baubap-mlflow.svg?label=baubap-mlflow)](https://pypi.org/project/baubap-mlflow/)
[![Go Reference](https://pkg.go.dev/badge/github.com/Baubap/pulumi-mlflow.svg)](https://pkg.go.dev/github.com/Baubap/pulumi-mlflow/sdk/go/mlflow)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](./LICENSE)

</div>

A native [Pulumi](https://www.pulumi.com) provider for [MLflow](https://mlflow.org). It manages the parts of an
MLflow server that are configuration rather than training output — which experiments and registered models exist,
which version an alias such as `champion` points at, and who may read or change them — through the MLflow REST API,
so those changes are reviewed and rolled out like the rest of your infrastructure.

It does not log runs, metrics or artifacts. Training code keeps doing that with the MLflow client.

| Module | Resources | Functions |
|---|---|---|
| `index` | `Experiment` | `getExperiment`, `getExperimentByName`, `searchExperiments` |
| `registry` | `RegisteredModel`, `ModelVersion`, `RegisteredModelAlias`, `RegisteredModelTag`, `ModelVersionPromotion` | `getRegisteredModel`, `searchRegisteredModels`, `getLatestVersions`, `getModelVersion`, `searchModelVersions`, `getModelVersionByAlias`, `getModelVersionDownloadUri` |
| `auth` | `User`, `ExperimentPermission`, `RegisteredModelPermission` | `getUser`, `getExperimentPermission`, `getRegisteredModelPermission` |

The `auth` module needs the tracking server to run with MLflow's authentication app
(`mlflow server --app-name basic-auth`).

> **Status: `0.x`.** The resources above work against MLflow 2.9 and later, including 3.x, and are tested end to end
> on every supported minor version. The API may still change between minor releases until `1.0.0`. What comes next
> is in the [roadmap](https://github.com/Baubap/pulumi-mlflow/blob/main/ROADMAP.md).

## Installation

```bash
# TypeScript / JavaScript
npm install @baubap/mlflow

# Python
pip install baubap-mlflow

# Go
go get github.com/Baubap/pulumi-mlflow/sdk/go/mlflow
```

The SDK downloads the provider plugin on first use; there is nothing else to install. To fetch it by hand:

```bash
pulumi plugin install resource mlflow <version> --server https://github.com/Baubap/pulumi-mlflow/releases/download/v<version>
```

## Quick start

Point the provider at your tracking server:

```bash
pulumi config set mlflow:trackingUri https://mlflow.example.com
pulumi config set --secret mlflow:token <token>
```

Then declare resources:

```typescript
import * as mlflow from "@baubap/mlflow";

const experiment = new mlflow.Experiment("demo", {
    name: "fraud-detection",
    tags: { team: "ml-platform" },
});

const model = new mlflow.registry.RegisteredModel("fraud", {
    name: "fraud-detector",
    description: "Gradient-boosted fraud model",
});

const v1 = new mlflow.registry.ModelVersion("fraud-v1", {
    name: model.name,
    source: "s3://models/fraud/1",
});

// Point deployments at a mutable alias instead of a deprecated stage.
new mlflow.registry.RegisteredModelAlias("champion", {
    modelName: model.name,
    alias: "champion",
    version: v1.version,
});
```

```python
import baubap_mlflow as mlflow

experiment = mlflow.Experiment("demo", name="fraud-detection", tags={"team": "ml-platform"})
model = mlflow.registry.RegisteredModel("fraud", name="fraud-detector",
                                        description="Gradient-boosted fraud model")
v1 = mlflow.registry.ModelVersion("fraud-v1", name=model.name, source="s3://models/fraud/1")
mlflow.registry.RegisteredModelAlias("champion", model_name=model.name, alias="champion", version=v1.version)
```

More complete programs are in [`examples/`](https://github.com/Baubap/pulumi-mlflow/tree/main/examples) and in the [guides](#guides).

## Configuration

| Config key | Environment variable | Secret | Description |
|---|---|:---:|---|
| `mlflow:trackingUri` | `MLFLOW_TRACKING_URI` | | Base URL of the tracking server. Required. |
| `mlflow:token` | `MLFLOW_TRACKING_TOKEN` | yes | Bearer token. Takes precedence over basic auth. |
| `mlflow:username` | `MLFLOW_TRACKING_USERNAME` | | Username for HTTP basic auth. |
| `mlflow:password` | `MLFLOW_TRACKING_PASSWORD` | yes | Password for HTTP basic auth. |
| `mlflow:insecureSkipVerify` | | | Skip TLS certificate verification. For local testing only. |

A server with no authentication needs only `trackingUri`. Every request carries a
`User-Agent: pulumi-mlflow/<version>` header, so the provider's traffic can be told apart in server and proxy logs.

## How it behaves

- **Import.** Every resource supports `pulumi import`, so a server that is already in use can be brought under
  management without re-creating anything. Each resource's documentation gives its ID format.
- **Drift.** `pulumi refresh` reads the server. Something deleted outside Pulumi — an alias removed in the UI, a
  model version deleted by a script — is dropped from the state and re-created on the next `pulumi up`.
- **Aliases, not stages.** MLflow has deprecated model-version stages. Use `RegisteredModelAlias` to say which
  version is `champion`; `ModelVersion.stage` still works on servers that support it and warns on MLflow 3.
- **One tag on a model you don't own.** `RegisteredModelTag` manages a single tag without taking over the model.
  The `tags` map on `RegisteredModel` is for models the program owns.
- **One server per environment.** `ModelVersionPromotion` copies a model version and its artifact files from one
  tracking server to another (testing to production), between `s3://` stores or through the servers' artifact
  proxy, and records on the copy where it came from. It is a one-time copy: destroying it deletes nothing.

Three things about MLflow itself are worth knowing before you run `pulumi destroy`:

- **Deleting a registered model deletes every version, alias and tag under it.** Renaming one in your program is a
  replacement, so it does the same. Use the [`protect`](https://www.pulumi.com/docs/iac/concepts/options/protect/)
  option on models that must survive a mistake.
- **Deleting an experiment is a soft delete, and the name stays reserved.** An experiment with the same name cannot
  be created again until the deleted one is restored or permanently removed with `mlflow gc`. Changing
  `artifactLocation` replaces the experiment, so it needs a new `name` too.
- **Removing an experiment tag needs MLflow 3.2 or later.** Earlier servers have no endpoint for it: the provider
  warns and the tag stays.

## MLflow version support

| MLflow | Supported | Notes |
|---|:---:|---|
| 3.x | yes | Tested on the latest patch of every minor version. |
| 2.9 – 2.22 | yes | Tested on the latest patch of every minor version. Experiment tags cannot be removed in place. |
| before 2.9 | no | Aliases were not mature. |

The REST endpoints these resources use are the same in MLflow 2.x and 3.x, so one program works against both. The
provider's version is independent of MLflow's: it reads the server version at run time (`GET /version`) and uses it
only to warn about fields that server has deprecated. The end-to-end suite runs on every pull request against the
oldest supported version, the last 2.x and the newest 3.x, and every week against all of them — see
[`integration.yml`](https://github.com/Baubap/pulumi-mlflow/blob/main/.github/workflows/integration.yml).

## Guides

- [Promote a model with aliases](https://github.com/Baubap/pulumi-mlflow/blob/main/docs/how-to/promote-model-with-aliases.md)
- [Promote a model across servers](https://github.com/Baubap/pulumi-mlflow/blob/main/docs/how-to/promote-across-servers.md)
- [Register a model from an existing experiment](https://github.com/Baubap/pulumi-mlflow/blob/main/docs/how-to/register-model-from-existing-experiment.md)
- [Tag a model you don't own](https://github.com/Baubap/pulumi-mlflow/blob/main/docs/how-to/tag-existing-registry-entities.md)
- [Set up access control](https://github.com/Baubap/pulumi-mlflow/blob/main/docs/how-to/access-control.md)
- [Work alongside the MLflow UI](https://github.com/Baubap/pulumi-mlflow/blob/main/docs/how-to/work-alongside-the-mlflow-ui.md)

## Roadmap

In short: get listed on the Pulumi Registry, close the remaining correctness gaps on the resources that exist, then
add the MLflow 3 resources (webhooks, prompts, AI Gateway). The full list, and what `1.0.0` means, is in
[ROADMAP.md](https://github.com/Baubap/pulumi-mlflow/blob/main/ROADMAP.md).

## Contributing

Issues and pull requests are welcome. [CONTRIBUTING.md](https://github.com/Baubap/pulumi-mlflow/blob/main/CONTRIBUTING.md) covers the project layout, how to add a
resource or function, and the conventions the code follows.

```bash
make provider          # build the plugin into ./bin
make test_provider     # unit tests, no server needed
make mlflow-up && make test_e2e && make mlflow-down    # end to end against a real MLflow server in Docker
make test_matrix MLFLOW_TAGS="v2.22.4 v3.18.1"         # the same, across MLflow versions
make promotion-up && make test_e2e_promotion && make promotion-down   # ModelVersionPromotion, between real servers
make generate_schema generate_nodejs generate_python generate_go   # regenerate schema and SDKs
```

Tagging `vX.Y.Z` runs [`release.yml`](https://github.com/Baubap/pulumi-mlflow/blob/main/.github/workflows/release.yml), which builds the plugin, creates the GitHub
Release and publishes the SDKs to npm, PyPI and the Go module proxy. Before tagging, set that version in the HCL tab
of [`docs/_index.md`](https://github.com/Baubap/pulumi-mlflow/blob/main/docs/_index.md). [docs/registry-submission.md](https://github.com/Baubap/pulumi-mlflow/blob/main/docs/registry-submission.md) describes how the
provider is listed on the Pulumi Registry.

Questions go to [Discussions](https://github.com/Baubap/pulumi-mlflow/discussions). To report a vulnerability, see
[SECURITY.md](https://github.com/Baubap/pulumi-mlflow/blob/main/SECURITY.md).

## License

[Apache-2.0](https://github.com/Baubap/pulumi-mlflow/blob/main/LICENSE). This is a community project maintained by [Baubap](https://github.com/Baubap). It is not
affiliated with or endorsed by the MLflow project or by Pulumi. MLflow is a trademark of LF Projects, LLC.
