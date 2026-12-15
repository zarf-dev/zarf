# v1alpha1 to v1beta1 field mappings

`zarf dev upgrade` performs every mapping on this page. Use it to explain a diff or to convert by hand. `[]` denotes a list entry.

## Top level

| v1alpha1                                                                | v1beta1                                                                                   |
| ----------------------------------------------------------------------- | ----------------------------------------------------------------------------------------- |
| *(no `apiVersion`)* or `zarf.dev/v1alpha1`                              | `apiVersion: zarf.dev/v1beta1` (required)                                                 |
| `documentation`                                                         | `attachments`                                                                             |
| `metadata.allowNamespaceOverride`                                       | `metadata.preventNamespaceOverride`, boolean inverted. Overrides stay allowed by default. |
| `metadata.url`, `image`, `authors`, `documentation`, `source`, `vendor` | Same key under `metadata.annotations`. An existing annotation with that key wins.         |
| `values.files`, `values.schema`                                         | Unchanged                                                                                 |

## Component

Paths are relative to one entry in `components`.

| v1alpha1                            | v1beta1                                                                    |
| ----------------------------------- | -------------------------------------------------------------------------- |
| `required`                          | `optional`, boolean inverted. Omitted `required` becomes `optional: true`. |
| `only.flavor`                       | `selector.flavor` (filters at create)                                      |
| `only.cluster.architecture`         | `selector.architecture` (filters at create)                                |
| `only.localOS`                      | `target.os` (filters at deploy)                                            |
| `repos[]`                           | `repositories[]`, see below                                                |
| `images[]` (string)                 | `images[]` (object), see below                                             |
| `imageArchives[].images[]` (string) | `imageArchives[].images[].name`                                            |
| `healthChecks[]`                    | `wait` actions appended to `actions.onDeploy.onSuccess`                    |
| `scripts` (legacy)                  | `actions.onCreate.before` / `actions.onDeploy.before` / `onSuccess`        |
| `import.path`                       | `import.local[].path` — must then be pointed at a component config file    |
| `import.url`                        | `import.remote[].url` — must then be pointed at a published component      |
| `stateAccess`                       | Unchanged                                                                  |

In a `ZarfInitConfig`, the components named `zarf-registry`, `zarf-seed-registry`, `zarf-injector`, `zarf-agent` and `git-server` also gain `service.name` (`registry`, `seed-registry`, `injector`, `agent`, `git-server`). Only init packages may declare `service`.

## Manifests

| v1alpha1                     | v1beta1                       |
| ---------------------------- | ----------------------------- |
| `noWait`                     | `skipWait`                    |
| `template`                   | `enableTemplating`            |
| `kustomizations`             | `kustomize.files`             |
| `kustomizeAllowAnyDirectory` | `kustomize.allowAnyDirectory` |
| `enableKustomizePlugins`     | `kustomize.enablePlugins`     |

## Files

| v1alpha1                      | v1beta1                                                     |
| ----------------------------- | ----------------------------------------------------------- |
| `target`                      | `destination`                                               |
| `shasum`                      | `checksum`, prefixed `sha256:`. `sha512:` is also accepted. |
| `template`                    | `enableTemplating`                                          |
| `###ZARF_TEMP###` in `target` | `{{ .Runtime.TempDir }}` in `destination`                   |

## Actions

Applies to `onCreate`, `onDeploy` and `onRemove`.

| v1alpha1                             | v1beta1                                        |
| ------------------------------------ | ---------------------------------------------- |
| `after`                              | Prepended to `onSuccess`                       |
| `maxRetries` (action and `defaults`) | `retries`                                      |
| `mute` (action and `defaults`)       | `silent`                                       |
| `template`                           | `enableTemplating` (not allowed in `onCreate`) |
| `wait.cluster` with no `condition`   | `condition: exists` added                      |
| `setValues[].value`                  | Dropped. Only `key` and `type` remain.         |

A health check with `apiVersion: apps/v1`, `kind: Deployment` becomes wait kind `Deployment.v1.apps` (`<kind>.<version>.<group>`). Core resources such as `Pod` keep the bare kind.

```yaml
# Before
healthChecks:
  - apiVersion: apps/v1
    kind: Deployment
    name: app
    namespace: app
actions:
  onDeploy:
    after:
      - cmd: ./smoke-test.sh
        maxRetries: 3
```

```yaml
# After
actions:
  onDeploy:
    onSuccess:
      - cmd: ./smoke-test.sh
        retries: 3
      - wait:
          cluster:
            kind: Deployment.v1.apps
            name: app
            namespace: app
```

## Charts

| v1alpha1                                                | v1beta1                                                                     |
| ------------------------------------------------------- | --------------------------------------------------------------------------- |
| `noWait`                                                | `skipWait`                                                                  |
| `schemaValidation`                                      | `skipSchemaValidation`, boolean inverted. Validation stays on by default.   |
| `valuesFiles[]` (string)                                | `valuesFiles[].path`                                                        |
| `templatedValuesFiles[]`                                | `valuesFiles[]` with `enableTemplating: true`, listed after the plain files |
| `values[]` (`sourcePath`, `targetPath`, `excludePaths`) | Unchanged                                                                   |

Each chart must have **exactly one** source object. The flat source fields move into it:

| v1alpha1                                                      | v1beta1                                                                           |
| ------------------------------------------------------------- | --------------------------------------------------------------------------------- |
| `url` (HTTP Helm repo), `repoName`, `version`                 | `helmRepository.url`, `helmRepository.name`, `helmRepository.version`             |
| `url` ending in `.git`, `gitPath`, `version` or `@ref` in URL | `git.url`, `git.path`, `git.ref`                                                  |
| `url` starting `oci://`, `version`                            | `oci.url`, `oci.ref.tag`                                                          |
| `url` `oci://...@sha256:...`                                  | `oci.url` without the digest, `oci.ref.digest`                                    |
| `localPath`                                                   | `local.path`. `version` is dropped; the chart's own `Chart.yaml` version is used. |

Rules that validation enforces:

- `helmRepository` needs `url` and `version`.
- `git` needs `url` and a `ref` with exactly one of `tag`, `branch`, `commit` (40-character SHA). The URL must not contain `@ref`.
- `oci` needs `url` and a `ref` with exactly one of `tag`, `digest`. Keep the tag or digest out of the URL; this is **not** caught by `zarf dev lint`.
- Every chart needs `namespace`.

Git ref classification used by the converter: `refs/heads/<name>` is a branch, a full SHA is a commit, anything else is a tag. When the URL has no `@ref`, the chart `version` is used as the ref. **Check this**: a branch written as a bare name (for example `@main`) is converted to `tag: main` and must be corrected to `branch: main`.

```yaml
# Before
charts:
  - name: app
    namespace: app
    url: oci://ghcr.io/example/charts/app
    version: 1.0.0
    valuesFiles:
      - chart-values.yaml
    templatedValuesFiles:
      - runtime-values.yaml
```

```yaml
# After
charts:
  - name: app
    namespace: app
    oci:
      url: oci://ghcr.io/example/charts/app
      ref:
        tag: 1.0.0
    valuesFiles:
      - path: chart-values.yaml
      - path: runtime-values.yaml
        enableTemplating: true
```

## Images

```yaml
# Before
images:
  - ghcr.io/example/app:1.0.0
```

```yaml
# After
images:
  - name: ghcr.io/example/app:1.0.0
    source: registry        # default; use "daemon" for images only in the local Docker daemon
    id: app                 # optional, not added by the converter
```

`id` is optional and must be unique within a component. It lets templates look an image up, and lets an importing component replace an imported image:

```yaml
image: {{ ((.Pkg.GetComponent "app").GetImageByID "app").Reference }}
```

The returned object has `.Reference`, `.Repository`, `.Tag` and `.Digest`.

## Git repositories

```yaml
# Before
repos:
  - https://github.com/example/app.git@v1.0.0
  - https://github.com/example/lib.git@refs/heads/main
  - https://github.com/example/all.git
```

```yaml
# After
repositories:
  - url: https://github.com/example/app.git
    ref:
      tag: v1.0.0
  - url: https://github.com/example/lib.git
    ref:
      branch: main
  - url: https://github.com/example/all.git    # no ref: mirror all branches and tags
```

The same ref classification as Git charts applies, including the bare-branch-name caveat.
