---
title: Work alongside the MLflow UI
meta_desc: Use the Pulumi MLflow provider on a tracking server that people also change by hand, without Pulumi and the MLflow UI undoing each other.
layout: package
weight: 6
---

A tracking server is rarely Pulumi's alone. Data scientists add tags, edit descriptions and move aliases from the
MLflow UI or a notebook, and training jobs create models and versions. This guide shows how to decide what Pulumi
owns, so `pulumi up` does not undo someone's work and their work does not show up as drift.

## How a manual change reaches Pulumi

Pulumi compares your program with its state. It only learns about a change made on the server when it reads the
server: on `pulumi refresh`, or `pulumi up --refresh`. After that, anything on a managed resource that differs from
the program is a difference Pulumi will remove.

So the rule is simple: **a resource Pulumi manages is managed in full**. The answer to sharing a server is to manage
less, on purpose.

## Manage one tag, not the whole model

The `tags` map on `RegisteredModel` covers every tag on the model. A tag someone adds in the UI is, after a refresh,
a tag your program does not have, and the next `pulumi up` deletes it.

When a pipeline or a person owns the model and you only need to attach something to it, use `RegisteredModelTag`. It
manages exactly one key and never looks at the others:

```typescript
import * as mlflow from "@baubap/mlflow";

new mlflow.registry.RegisteredModelTag("fraud-cost-center", {
    name: "fraud-detector",
    key: "cost_center",
    value: "cc-1042",
});
```

See [Tag a model you don't own](https://github.com/Baubap/pulumi-mlflow/blob/main/docs/how-to/tag-existing-registry-entities.md).

## Read instead of manage

To use something that exists without taking it over, look it up with a function. Nothing is written, so there is
nothing to drift:

```typescript
const experiment = mlflow.getExperimentByName({ name: "fraud-detection" });
const champion = mlflow.registry.getModelVersionByAlias({ name: "fraud-detector", alias: "champion" });
```

## Let someone else own one field

When Pulumi should create a resource but a person or another tool keeps one of its fields up to date, name that
field in [`ignoreChanges`](https://www.pulumi.com/docs/iac/concepts/options/ignorechanges/). Pulumi sets it once and
leaves it alone afterwards.

A model whose description is written by its authors:

```typescript
new mlflow.registry.RegisteredModel("fraud", {
    name: "fraud-detector",
    description: "Set by the model's authors in the MLflow UI.",
}, { ignoreChanges: ["description"] });
```

An alias that Pulumi creates but a deployment pipeline moves:

```typescript
new mlflow.registry.RegisteredModelAlias("fraud-challenger", {
    modelName: "fraud-detector",
    alias: "challenger",
    version: "1",
}, { ignoreChanges: ["version"] });
```

```python
import pulumi
import baubap_mlflow as mlflow

mlflow.registry.RegisteredModelAlias("fraud-challenger",
    model_name="fraud-detector",
    alias="challenger",
    version="1",
    opts=pulumi.ResourceOptions(ignore_changes=["version"]))
```

Experiments are the case to watch: the MLflow 3 UI can add tags of its own (such as `mlflow.experimentKind`) to
an experiment, and after a refresh they appear as differences on an `Experiment`. Until the provider filters them
out, add `tags` to `ignoreChanges` on experiments that people open in the UI.

## Make production read-only for people

For the server whose registry decides what is served, the cleanest arrangement is that people can look and only the
pipeline can change. MLflow's authentication app does that without a proxy in front:

1. Run the server with `mlflow server --app-name basic-auth` and keep `default_permission = READ` in its auth
   configuration (it is the default). A signed-in user can then read every experiment and model, and change only
   the ones they have been granted more on.
2. Grant more only to the account your CI uses for `pulumi up`.

The provider manages those grants too:

```typescript
import * as mlflow from "@baubap/mlflow";

// Only the deploy pipeline's account may change the production model.
// Everyone else keeps the default, READ.
new mlflow.auth.RegisteredModelPermission("ci-fraud-model", {
    name: "fraud-detector",
    username: "ci-deployer",
    permission: "MANAGE",
});
```

Grant `EDIT` with care: on a registered model it allows moving aliases and adding versions, not just editing text.

With that in place a promotion can only happen through a reviewed `pulumi up`. See
[Set up access control](https://github.com/Baubap/pulumi-mlflow/blob/main/docs/how-to/access-control.md).

## Check what changed by hand

Before a deployment, read the server and look at the plan:

```bash
pulumi preview --refresh --diff
```

Anything listed that your change did not ask for was changed outside Pulumi. Either put it in the program, or move
that field out of Pulumi's hands with one of the patterns above.
