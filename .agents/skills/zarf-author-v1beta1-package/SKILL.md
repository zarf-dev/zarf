---
name: zarf-author-v1beta1-package
description: Writes a new Zarf package definition (zarf.yaml) using apiVersion zarf.dev/v1beta1, or adds components, charts, manifests, images, actions, package values or reusable component configs to an existing v1beta1 package. Use this skill when the user wants to create a Zarf package, package an application or Helm chart for an air-gapped cluster, make a v1beta1 package configurable at deploy time, or split a package into reusable components. Do not use it to convert an existing v1alpha1 package, or to edit a package that has no apiVersion or uses zarf.dev/v1alpha1.
compatibility: Requires a zarf CLI that supports apiVersion zarf.dev/v1beta1. Building a package needs network access to the images, charts and repositories it references.
metadata:
  api-version: zarf.dev/v1beta1
---

# Author a Zarf v1beta1 package

A Zarf package is an archive holding everything an application needs to run without internet access: container images, Helm charts, Kubernetes manifests, Git repositories and files. `zarf.yaml` declares what goes in and how it is deployed.

Check the top of any existing `zarf.yaml` first. If it has no `apiVersion`, or `zarf.dev/v1alpha1`, the field names in this skill do not apply. Stop and tell the user the package must be converted to v1beta1 first.

**Extending an existing v1beta1 package:** skip to the step for what you are adding, then always redo step 5 (images) and step 7 (verify). If the directory contains `zarf.tpl.yaml`, edit that file and re-render it; never edit `zarf.gen.yaml`.

## Step 1: Decide the shape

Settle these before writing YAML. Ask the user when the request does not say.

| Question                                             | Outcome                                                                         |
| ---------------------------------------------------- | ------------------------------------------------------------------------------- |
| How is the application installed upstream?           | A Helm chart goes under `charts`; raw YAML or Kustomize goes under `manifests`. |
| What must the person deploying it be able to change? | Each becomes a package value (step 4).                                          |
| Are any parts optional at deploy time?               | Separate components marked `optional: true`.                                    |
| Are there build variants (base image, architecture)? | Same-named components with different `selector.flavor`, one package per flavor. |
| Is any part shared by several packages?              | A `ZarfComponentConfig` file that packages import.                              |

Components deploy in the order they are listed. Within a component the order is: `before` actions, files, image and repository pushes, charts, then manifests, then `onSuccess` actions.

## Step 2: Write the skeleton

```yaml
apiVersion: zarf.dev/v1beta1
kind: ZarfPackageConfig
metadata:
  name: my-app                 # lowercase letters, digits, hyphens; keep it stable across releases
  description: What this package deploys
  version: 1.0.0               # required if the package will be published to a registry

components:
  - name: app                  # same naming rule; required by default
    charts: []
    manifests: []
    images: []
```

Every package needs at least one component. Field-by-field detail is in [references/definition.md](references/definition.md).

## Step 3: Add what gets deployed

**A Helm chart.** Give exactly one source: `helmRepository`, `oci`, `git` or `local`. `namespace` is mandatory, and `name` is at most 40 characters.

```yaml
charts:
  - name: podinfo
    namespace: podinfo
    oci:
      url: oci://ghcr.io/stefanprodan/charts/podinfo
      ref:
        tag: 6.9.2
    valuesFiles:
      - path: podinfo-values.yaml
```

**Plain manifests or Kustomize.**

```yaml
manifests:
  - name: app
    namespace: my-app
    files:
      - manifests/deployment.yaml
      - manifests/service.yaml
```

Rules that cause real failures when missed:

- **Always set a namespace other than `default` or `kube-system`.** Zarf's agent intentionally ignores resources there, so image references are not rewritten to the in-cluster registry and pods fail to pull. `zarf dev lint` does not catch a missing namespace.
- Zarf creates the namespace. Do not add a Namespace manifest unless you need labels or annotations on it. `namespace` on a manifest entry applies only to resources that do not set their own `metadata.namespace`.
- **Leave image references pointing at their original registry.** The webhook rewrites them at deploy time. Do not hand-edit them to a private registry address.
- Files in one `manifests` entry are applied in Helm's resource-kind order, not the listed order. When order matters, split the files across separate entries in the `manifests` list, which are applied in order.
- Paths are relative to the directory containing `zarf.yaml`.

## Step 4: Make it configurable with package values

Package values are a YAML map baked into the package and overridable at deploy time.

```yaml
# zarf.yaml
values:
  files:
    - package-values.yaml
```

```yaml
# package-values.yaml
app:
  replicas: 2
```

Consume a value in one of three ways:

| Where                           | How                                                                                            |
| ------------------------------- | ---------------------------------------------------------------------------------------------- |
| A Helm chart value              | Map it: `values: [{sourcePath: .app.replicas, targetPath: .replicaCount}]` on the chart.       |
| A manifest, file or values file | Write `{{ .Values.app.replicas }}` in the file and set `enableTemplating: true` on that entry. |
| An action command               | Write `{{ .Values... }}` in `cmd` and set `enableTemplating: true` on the action.              |

Templating is off unless `enableTemplating: true` is set, and then the **whole file** is rendered. Escape any literal braces meant for another tool as `{{ "{{" }} ... {{ "}}" }}`.

Then add a schema so bad input fails early. Generate a starting point, save it, and reference it:

```bash
zarf dev generate-schema . > values.schema.json
```

```yaml
values:
  files:
    - package-values.yaml
  schema: values.schema.json
```

Run `generate-schema` **before** adding the `schema:` line; the command fails if the definition names a schema file that does not exist yet. Check that the file is not empty; a failed run still creates it. Then tighten the result by hand: add `required`, `pattern`, `enum`, or `const`.

Cluster state (`.State`), package metadata (`.Pkg`), available functions, `setValues`, and create-time `[[ ]]` templates are covered in [references/values-and-templating.md](references/values-and-templating.md). Read it before using any of them.

## Step 5: Find the images

Create values files first; image discovery renders the charts with them.

```bash
zarf dev find-images . --skip-cosign          # print what was found
zarf dev find-images . --skip-cosign --update # write them into zarf.yaml (reformats the file)
zarf dev find-images . --why <image>          # show which manifest references an image
```

Pass `--flavor`, `--set-values` or `--values` when they change what is rendered. Images that only appear at runtime (operators that create pods, init jobs) are not discovered; add those by hand from the upstream documentation.

The list can include images used only by a chart's Helm test hooks. **Keep them**: they are needed if someone runs the chart's tests in the air-gapped cluster. Use `--why <image>` to identify which ones are test-only, and name them in your report so the user can decide whether to drop them.

```yaml
images:
  - name: ghcr.io/stefanprodan/podinfo:6.9.2
```

Prefer digest-pinned references (`name:tag@sha256:...`); `zarf dev lint` warns about tag-only images. Get a digest with `zarf tools registry digest <image>`. Images that exist only in the local Docker daemon need `source: daemon`.

## Step 6: Add readiness checks and actions

Zarf already waits for chart and manifest resources to become ready. Add a `wait` action only for something outside that, such as a resource an operator creates:

```yaml
actions:
  onDeploy:
    onSuccess:
      - wait:
          cluster:
            kind: Pod                    # core kinds stand alone; others are <kind>.<version>.<group>, e.g. Deployment.v1.apps
            name: app.kubernetes.io/instance=my-db   # a resource name, or a label selector
            namespace: my-app
            condition: Ready
```

Do not add a wait for a Deployment or other resource that this component's own chart or manifest creates; that is redundant. With no `condition`, the wait is for readiness. Use `condition: exists` to wait only for existence. Action sets, options and `setValues` are in [references/definition.md](references/definition.md).

## Step 7: Verify

```bash
zarf dev lint .
zarf dev inspect definition . --no-color
zarf dev inspect manifests .
```

- `lint` must report no errors; no findings and exit code 0 means clean. Explain any warnings you leave.
- Read the `inspect manifests` output: every `{{ }}` must be resolved, and every value you made configurable should change when you pass `--set-values key.path=value`.
- A leftover literal `{{ ... }}` means `enableTemplating` is missing on that entry.
- `zarf dev inspect values-files .` shows the merged values each chart receives. Use it to check `values:` mappings.
- A value marked `required` in the schema with no default must be passed with `--set-values` here, or templates using it fail with `map has no entry for key`.

What these commands cannot show, and you must report as unverified unless you deploy:

- Action `cmd` templates and `setValues` are not rendered.
- `.State` values are placeholders (for example a registry address of `127.0.0.1:31999`).
- Schema `required` is enforced only at deploy time. Types and patterns are checked earlier.

Then build, if you have network access and registry credentials. Write the archive outside the package directory:

```bash
zarf package create . --confirm -o /path/to/output
```

The archive is named `zarf-package-<name>-<arch>-<version>.tar.zst`. Deploying needs a cluster prepared with `zarf init`. If you cannot build or deploy, say so plainly in your summary.

## Going further

Read [references/reuse-and-variants.md](references/reuse-and-variants.md) when the package needs flavors, a component shared between packages, a component published to a registry, or values that are fixed at build time.

## Report to the user

End with: the files you created, the values a deployer can set and how (`--set-values key.path=value` or `--values file.yaml`), any images you added by hand or could not confirm, any test-hook-only images you kept, and which verification steps you ran.
