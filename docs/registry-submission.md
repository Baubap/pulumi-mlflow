# Publishing to the public Pulumi Registry

Getting `pulumi-mlflow` listed at `pulumi.com/registry/packages/mlflow` is a one-time pull request against
[`pulumi/registry`](https://github.com/pulumi/registry). Nothing generated is committed there: the Registry reads
`docs/_index.md` and `schema.json` from this repository at the release tag and publishes them. The authoritative
process is [Adding a new package](https://github.com/pulumi/registry/blob/master/docs/adding-a-new-package.md);
this page records how this repository meets it.

## What the Registry requires, and where it lives here

| Requirement | Where |
|---|---|
| `docs/_index.md` starting with YAML front matter (`title`, `meta_desc`, `layout: package`), with `## Installation`, `## Example Usage` and `## Configuration`, and no `#` heading | [`docs/_index.md`](_index.md), following the [Overview page guidelines](https://github.com/pulumi/registry/blob/master/docs/overview-page.md) |
| A `User-Agent` that names the provider and its version | `client.UserAgent()` in `provider/client/client.go` sends `pulumi-mlflow/<version>` on every request |
| `logoUrl` in the schema pointing at a web-accessible SVG | `WithLogoURL` in `provider/provider.go` → [`docs/logo.svg`](logo.svg) |
| A GitHub Release tagged `vX.Y.Z` | `.github/workflows/release.yml`, triggered by the tag |
| Each published SDK has a release matching that tag | the same workflow publishes npm (`@baubap/mlflow`), PyPI (`baubap-mlflow`) and the Go module tag |
| The committed schema is current | `provider/cmd/pulumi-resource-mlflow/schema.json`; CI fails when `make generate_schema` changes it |

## Before tagging a release

1. Set the exact release version in the HCL tab of `docs/_index.md` (`version = "X.Y.Z"`). HCL pins an exact
   version, and the Registry publishes the page from the tag.
2. Run `make generate_schema` and commit the result if it changed.

## Submission steps

1. Fork `pulumi/registry` and add one entry to `community-packages/package-list.json`:
   ```json
   {
     "repoSlug": "Baubap/pulumi-mlflow",
     "schemaFile": "provider/cmd/pulumi-resource-mlflow/schema.json"
   }
   ```
2. In the same pull request, add the publisher to `tools/resourcedocsgen/pkg/publishers/publisher-names.json`.
   `Baubap` is a new publisher, and publishing fails without the entry:
   ```json
   "Baubap": "baubap",
   ```
3. Open the pull request. Automated checks post a fact-sheet. Fix anything they flag in this repository, release
   again if the fix needs it, and comment `/check` to re-run them.
4. A Pulumi maintainer may comment `/preview` to build the pages, then reviews and merges. Nothing merges
   automatically. Pulumi asks for a contact person at the company that maintains the provider.

After the first listing, new versions are picked up by the Registry's twice-daily poll of community packages.

## Guides

The Registry's Guides section is the one part of a package's documentation that lives in `pulumi/registry` itself,
under `themes/default/content/registry/packages/mlflow/guides/`. The files in [`docs/how-to/`](how-to) are written
to be copied there unchanged: each starts with the front matter the Registry expects (`title`, `meta_desc`,
`layout: package`, and a `weight` that sets its order in the sidebar) and has no `#` heading, and
[`how-to/_index.md`](how-to/_index.md) is the section's landing page.

1. Wait for the package itself to be listed; the guides directory hangs off its page.
2. In a fork of `pulumi/registry`, copy `docs/how-to/*.md` into
   `themes/default/content/registry/packages/mlflow/guides/` and open a pull request.
3. Once it merges, change the links under `## Guides` in `docs/_index.md` from GitHub URLs to
   `/registry/packages/mlflow/guides/<file-name-without-.md>/`.

Nothing in the publish pipeline rewrites that directory, so a guide has to be updated there by hand when its copy
here changes.

## Checking locally what the Registry will generate

The same tool the Registry uses can be built from a checkout of `pulumi/registry`:

```bash
go build -C tools/resourcedocsgen -o ../../bin ./...

# What the maintainers run against a published release:
./bin/resourcedocsgen metadata from-github \
    --repoSlug Baubap/pulumi-mlflow \
    --schemaFile provider/cmd/pulumi-resource-mlflow/schema.json \
    --version vX.Y.Z --publisher Baubap

# The API docs, from the schema in a local checkout of this repository:
./bin/resourcedocsgen docs --schemaFile <path>/schema.json --version vX.Y.Z \
    --docsOutDir ./content/registry/packages/mlflow/api-docs \
    --packageTreeJSONOutDir ./static/registry/packages/navs
```

`resourcedocsgen gen-install` and `gen-config` generate the Installation and Configuration sections of
`docs/_index.md` from the schema. `gen-install` does not apply the schema's `namespace`, so it prints
`@pulumi/mlflow` and `pulumi-mlflow`; the published names are `@baubap/mlflow` and `baubap-mlflow`.
