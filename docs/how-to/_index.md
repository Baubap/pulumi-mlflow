---
title: MLflow Guides
meta_desc: Guides for the Pulumi MLflow provider, covering model promotion with aliases, adopting existing experiments, tagging and access control.
layout: package
---

Task-oriented guides for the Pulumi MLflow provider. Each one is a complete, copyable pattern for a common job.

- [Promote a model with aliases](promote-model-with-aliases/) — blue/green model rollouts with `champion` and `challenger` aliases.
- [Register a model from an existing experiment](register-model-from-existing-experiment/) — look an experiment up with a function and build the registry entry around it.
- [Tag a model you don't own](tag-existing-registry-entities/) — attach one governance tag, such as the serving host, to a model owned elsewhere.
- [Set up access control](access-control/) — manage users and per-experiment and per-model permissions.
