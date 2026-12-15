---
title: MLflow Guides
meta_desc: Guides for the Pulumi MLflow provider, covering model promotion with aliases and across servers, adopting existing experiments, tagging, access control and working alongside the MLflow UI.
layout: package
---

Task-oriented guides for the Pulumi MLflow provider. Each one is a complete, copyable pattern for a common job.

- [Promote a model with aliases](promote-model-with-aliases/) — blue/green model rollouts with `champion` and `challenger` aliases.
- [Promote a model across servers](promote-across-servers/) — copy a version and its artifacts from one tracking server to another, such as testing to production.
- [Register a model from an existing experiment](register-model-from-existing-experiment/) — look an experiment up with a function and build the registry entry around it.
- [Tag a model you don't own](tag-existing-registry-entities/) — attach one governance tag, such as the serving host, to a model owned elsewhere.
- [Set up access control](access-control/) — manage users and per-experiment and per-model permissions.
- [Work alongside the MLflow UI](work-alongside-the-mlflow-ui/) — share a server with people who change it by hand, without undoing each other.
