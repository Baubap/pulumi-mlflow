---
title: Promote a model across servers
meta_desc: Copy an MLflow model version and its artifacts from one tracking server to another, for example testing to production, with the Pulumi MLflow provider.
layout: package
weight: 2
---

When each environment has its own MLflow tracking server — a testing server where models are trained and registered,
a production server that serves them — promoting a model means getting a version **and its files** from one server
onto the other. `ModelVersionPromotion` does that copy, so production holds its own artifacts and cleaning up the
testing server can never break it.

If your environments share one tracking server, you do not need this: repoint an alias instead, as in
[Promote a model with aliases](https://github.com/Baubap/pulumi-mlflow/blob/main/docs/how-to/promote-model-with-aliases.md).

## Promote a version

The resource is created with the **destination** provider and reads the source through `sourceTrackingUri`.

```typescript
import * as pulumi from "@pulumi/pulumi";
import * as mlflow from "@baubap/mlflow";

const config = new pulumi.Config();

const prod = new mlflow.Provider("prod", {
    trackingUri: "https://mlflow-prod.example.com",
    token: config.requireSecret("prodToken"),
});

// Copy version 3 from testing to production, files included.
const promoted = new mlflow.registry.ModelVersionPromotion("fraud-v3", {
    sourceTrackingUri: "https://mlflow-test.example.com",
    sourceToken: config.requireSecret("testToken"),
    sourceName: "fraud-detector",
    sourceVersion: "3",
}, { provider: prod });

// Production's registry numbers the copy itself. Point the alias at that number.
new mlflow.registry.RegisteredModelAlias("fraud-champion", {
    modelName: "fraud-detector",
    alias: "champion",
    version: promoted.destVersion,
}, { provider: prod });

export const productionVersion = promoted.destVersion;
```

The same in Python:

```python
import pulumi
import baubap_mlflow as mlflow

config = pulumi.Config()

prod = mlflow.Provider("prod",
    tracking_uri="https://mlflow-prod.example.com",
    token=config.require_secret("prodToken"))

promoted = mlflow.registry.ModelVersionPromotion("fraud-v3",
    source_tracking_uri="https://mlflow-test.example.com",
    source_token=config.require_secret("testToken"),
    source_name="fraud-detector",
    source_version="3",
    opts=pulumi.ResourceOptions(provider=prod))

mlflow.registry.RegisteredModelAlias("fraud-champion",
    model_name="fraud-detector",
    alias="champion",
    version=promoted.dest_version,
    opts=pulumi.ResourceOptions(provider=prod))

pulumi.export("productionVersion", promoted.dest_version)
```

To promote the next version, change `sourceVersion` to `"4"` and run `pulumi up`. That is one reviewable diff: the
promotion is replaced, version 4 is copied into a new production version, and the alias follows it.

## What ends up on the destination

1. A run in the experiment named by `destExperiment` (by default, the name of the source run's experiment), with the
   source run's name, parameters, latest metric values and tags. Set `copyRunData: false` to skip those.
2. The model's files, under that run.
3. A new version of the registered model `destName` (by default, the same name as the source), pointing at the
   copied files. The model is created if it does not exist.

The run carries three tags that say where it came from — `promoted_from`, `promoted_from_model` and
`promoted_from_version` — and the new version's run link points back at the source run. That is the audit trail: from
any production version you can tell which server, model and version it was copied from.

## A promotion is a copy, not a mirror

- **Destroying it deletes nothing.** The production version, its run and its files stay. Removing a promotion from
  your program must not take a model out of production.
- **Replacing it copies again.** Changing the source server, `sourceName`, `sourceVersion`, `destName` or
  `destExperiment` makes a new production version. The earlier one stays where it is.
- **Rotating credentials copies nothing.** `sourceToken`, `sourceUsername`, `sourcePassword` and `copyRunData` update
  in place.
- **Later changes on the source are not followed.** The copy is what the source version was when it was promoted.

## Where the files are copied

The provider follows the artifact locations the two servers report.

| Source | Destination | How | Credentials |
|---|---|---|---|
| `s3://` | `s3://` | Copied inside S3. Nothing passes through the machine running Pulumi. | AWS credentials on that machine with read on the source bucket and write on the destination bucket. |
| `mlflow-artifacts:/` | `mlflow-artifacts:/` | Streamed through the two tracking servers. | None beyond the MLflow ones. |
| one of each | | Streamed through the machine running Pulumi. | AWS credentials for the S3 side. |

A server reports `s3://` when it runs with `--no-serve-artifacts` and an S3 artifact root, and `mlflow-artifacts:/`
when it serves artifacts itself, which is MLflow's default.

Limits to know about:

- Other stores (`gs://`, Azure Blob Storage, local paths) are not supported. Such a promotion fails before it creates
  anything on the destination.
- Between two `s3://` locations, a single file larger than 5 GB is rejected.
- Files are copied one at a time. A failed promotion removes the run it created; files already copied under that run
  are left in the artifact store.

Versions registered from an MLflow 3 logged model, whose source reads `models:/m-...`, are promoted like any other:
the files are read from the logged model's artifact location.

## Import an existing promotion

A version that was promoted by this resource can be brought back under management by its destination name and
version. The source is read from the tags on the destination run.

```bash
pulumi import mlflow:registry:ModelVersionPromotion fraud-v3 fraud-detector/7
```

The source credentials and `destExperiment` are not stored on the server. Add them to the program after the import;
if the program sets `destExperiment`, add it to
[`ignoreChanges`](https://www.pulumi.com/docs/iac/concepts/options/ignorechanges/) or the first `pulumi up` will
promote the version again.
