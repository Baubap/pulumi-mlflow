---
title: MLflow
meta_desc: Use the Pulumi MLflow provider to manage MLflow experiments, registered models, model versions, aliases, and access control as code.
layout: package
---

The MLflow provider for Pulumi lets you manage [MLflow](https://mlflow.org) resources — experiments, the model
registry (registered models, model versions, aliases and tags), and access control (users and permissions) — as part
of your Pulumi programs. It talks to the MLflow REST API of a tracking server you already run, and works with MLflow
**2.9 and later, including 3.x**.

## Installation

{{< chooser language "typescript,python,go,csharp,java,yaml,hcl" >}}
{{% choosable language typescript %}}

npm:

```bash
npm install @baubap/mlflow
```

Yarn:

```bash
yarn add @baubap/mlflow
```

pnpm:

```bash
pnpm add @baubap/mlflow
```

Bun:

```bash
bun add @baubap/mlflow
```

{{% /choosable %}}
{{% choosable language python %}}

pip:

Add `baubap-mlflow` to `requirements.txt`, then run:

```bash
pip install -r requirements.txt
```

uv:

```bash
uv add baubap-mlflow
```

Poetry:

```bash
poetry add baubap-mlflow
```

{{% /choosable %}}
{{% choosable language go %}}

```bash
go get github.com/Baubap/pulumi-mlflow/sdk/go/mlflow
```

{{% /choosable %}}
{{% choosable language csharp %}}

No SDK is published for this language. Run the following command from your Pulumi project to generate one locally and record it in `Pulumi.yaml`:

```bash
pulumi package add mlflow
```

{{% /choosable %}}
{{% choosable language java %}}

No SDK is published for this language. Run the following command from your Pulumi project to generate one locally and record it in `Pulumi.yaml`:

```bash
pulumi package add mlflow
```

{{% /choosable %}}
{{% choosable language yaml %}}

```bash
pulumi package add mlflow
```

{{% /choosable %}}
{{% choosable language hcl %}}

Declare the provider in your program, then run `pulumi install`:

```hcl
terraform {
  required_providers {
    mlflow = {
      source  = "pulumi/mlflow"
      version = "0.3.1"
    }
  }
}
```

```bash
pulumi install
```

{{% /choosable %}}
{{< /chooser >}}

The plugin binary is downloaded automatically on first use; there is nothing else to install.

## Example Usage

The program below creates an experiment, registers a model with one version, and points the `champion` alias at
that version.

{{< chooser language "typescript,python,go" >}}
{{% choosable language typescript %}}

```typescript
import * as pulumi from "@pulumi/pulumi";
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
const champion = new mlflow.registry.RegisteredModelAlias("fraud-champion", {
    modelName: model.name,
    alias: "champion",
    version: v1.version,
});

export const experimentId = experiment.experimentId;
export const championVersion = champion.version;
```

{{% /choosable %}}
{{% choosable language python %}}

```python
import pulumi
import baubap_mlflow as mlflow

experiment = mlflow.Experiment("demo",
    name="fraud-detection",
    tags={"team": "ml-platform"})

model = mlflow.registry.RegisteredModel("fraud",
    name="fraud-detector",
    description="Gradient-boosted fraud model")

v1 = mlflow.registry.ModelVersion("fraud-v1",
    name=model.name,
    source="s3://models/fraud/1")

# Point deployments at a mutable alias instead of a deprecated stage.
champion = mlflow.registry.RegisteredModelAlias("fraud-champion",
    model_name=model.name,
    alias="champion",
    version=v1.version)

pulumi.export("experimentId", experiment.experiment_id)
pulumi.export("championVersion", champion.version)
```

{{% /choosable %}}
{{% choosable language go %}}

```go
package main

import (
	"github.com/Baubap/pulumi-mlflow/sdk/go/mlflow"
	"github.com/Baubap/pulumi-mlflow/sdk/go/mlflow/registry"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		experiment, err := mlflow.NewExperiment(ctx, "demo", &mlflow.ExperimentArgs{
			Name: pulumi.String("fraud-detection"),
			Tags: pulumi.StringMap{"team": pulumi.String("ml-platform")},
		})
		if err != nil {
			return err
		}
		model, err := registry.NewRegisteredModel(ctx, "fraud", &registry.RegisteredModelArgs{
			Name:        pulumi.String("fraud-detector"),
			Description: pulumi.String("Gradient-boosted fraud model"),
		})
		if err != nil {
			return err
		}
		v1, err := registry.NewModelVersion(ctx, "fraud-v1", &registry.ModelVersionArgs{
			Name:   model.Name,
			Source: pulumi.String("s3://models/fraud/1"),
		})
		if err != nil {
			return err
		}
		// Point deployments at a mutable alias instead of a deprecated stage.
		champion, err := registry.NewRegisteredModelAlias(ctx, "fraud-champion", &registry.RegisteredModelAliasArgs{
			ModelName: model.Name,
			Alias:     pulumi.String("champion"),
			Version:   v1.Version,
		})
		if err != nil {
			return err
		}
		ctx.Export("experimentId", experiment.ExperimentId)
		ctx.Export("championVersion", champion.Version)
		return nil
	})
}
```

{{% /choosable %}}
{{< /chooser >}}

Point the provider at your tracking server before running `pulumi up`:

```bash
pulumi config set mlflow:trackingUri https://mlflow.example.com
pulumi config set --secret mlflow:token <your-token>
```

## Configuration

- `trackingUri` (Required) — Base URL of the MLflow tracking server, e.g. `https://mlflow.example.com`. May also be
  set with the `MLFLOW_TRACKING_URI` environment variable.
- `token` (Optional, Secret) — Bearer token used to authenticate. May also be set with the `MLFLOW_TRACKING_TOKEN`
  environment variable. When set, it takes precedence over `username` and `password`.
- `username` (Optional) — Username for HTTP basic authentication. May also be set with the
  `MLFLOW_TRACKING_USERNAME` environment variable. Used together with `password`, and ignored when `token` is set.
- `password` (Optional, Secret) — Password for HTTP basic authentication. May also be set with the
  `MLFLOW_TRACKING_PASSWORD` environment variable. Used together with `username`, and ignored when `token` is set.
- `insecureSkipVerify` (Optional) — Skip TLS certificate verification when connecting to the tracking server.
  Defaults to `false`. Not recommended outside of local testing.
- `pluginDownloadURL` (Optional) — Where the Pulumi engine downloaded the provider plugin from. The engine sets it;
  you do not need to.

A server with no authentication needs only `trackingUri`.

### Bearer token

```bash
pulumi config set mlflow:trackingUri https://mlflow.example.com
pulumi config set --secret mlflow:token <your-token>
```

### HTTP basic authentication

```bash
pulumi config set mlflow:trackingUri https://mlflow.example.com
pulumi config set mlflow:username <user>
pulumi config set --secret mlflow:password <password>
```

## Resources

| Module | Resources | Functions |
|---|---|---|
| `index` | `Experiment` | `getExperiment`, `getExperimentByName`, `searchExperiments` |
| `registry` | `RegisteredModel`, `ModelVersion`, `RegisteredModelAlias`, `RegisteredModelTag`, `ModelVersionPromotion` | `getRegisteredModel`, `searchRegisteredModels`, `getLatestVersions`, `getModelVersion`, `searchModelVersions`, `getModelVersionByAlias`, `getModelVersionDownloadUri` |
| `auth` | `User`, `ExperimentPermission`, `RegisteredModelPermission` | `getUser`, `getExperimentPermission`, `getRegisteredModelPermission` |

- **Experiments** group training runs and their artifacts. The provider manages the experiment itself (name,
  artifact location, tags). Runs and metrics are logged at training time and are not managed by Pulumi.
- **Registered models** are named entries in the Model Registry, and **model versions** are immutable snapshots of a
  model's artifacts. A version's `source`, `runId` and `runLink` are set once, so changing them replaces the version.
- **Aliases** are mutable, named pointers (such as `champion` or `challenger`) from a registered model to one of its
  versions. They are the recommended way to drive deployments and replace model *stages* (`Staging`, `Production`),
  which MLflow has deprecated.
- **`RegisteredModelTag`** manages one tag on a model that something else owns, such as a training pipeline, without
  taking over the model.
- **`ModelVersionPromotion`** copies a model version and its artifact files from another tracking server onto this
  one, for teams that run one server per environment. It is a one-time copy: destroying it deletes nothing.
- **Access control** resources need the tracking server to run with MLflow's built-in authentication app:

  ```bash
  mlflow server --app-name basic-auth
  ```

  Against a server without it, these resources fail with an error saying the `mlflow.server.auth` app must be
  enabled.

## MLflow version support

The REST endpoints these resources use are the same in MLflow 2.x and 3.x, so one program works against either. The
provider reads the server version at run time and uses it only to warn when you set a field the server has
deprecated, for example `ModelVersion.stage` on a 3.x server. An end-to-end suite runs every week against the
latest patch of each MLflow minor version from 2.9 onward.

## Importing existing resources

Every resource supports `pulumi import`, so an MLflow server that is already in use can be brought under management
without re-creating anything:

```bash
pulumi import mlflow:registry:RegisteredModel fraud fraud-detector
pulumi import mlflow:registry:RegisteredModelAlias fraud-champion fraud-detector/champion
```

The **Import** section of each resource's page gives its ID format.

## Guides

- [Promote a model with aliases](https://github.com/Baubap/pulumi-mlflow/blob/main/docs/how-to/promote-model-with-aliases.md) — blue/green model rollouts with `champion` and `challenger` aliases.
- [Promote a model across servers](https://github.com/Baubap/pulumi-mlflow/blob/main/docs/how-to/promote-across-servers.md) — copy a version and its artifacts from one tracking server to another, such as testing to production.
- [Register a model from an existing experiment](https://github.com/Baubap/pulumi-mlflow/blob/main/docs/how-to/register-model-from-existing-experiment.md) — look an experiment up with a function and build the registry entry around it.
- [Tag a model you don't own](https://github.com/Baubap/pulumi-mlflow/blob/main/docs/how-to/tag-existing-registry-entities.md) — attach one governance tag, such as the serving host, to a model owned elsewhere.
- [Set up access control](https://github.com/Baubap/pulumi-mlflow/blob/main/docs/how-to/access-control.md) — manage users and per-experiment and per-model permissions.
- [Work alongside the MLflow UI](https://github.com/Baubap/pulumi-mlflow/blob/main/docs/how-to/work-alongside-the-mlflow-ui.md) — share a server with people who change it by hand, without undoing each other.
