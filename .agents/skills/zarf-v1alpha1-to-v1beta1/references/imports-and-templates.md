# Component imports and package templates in v1beta1

## Contents

- [Component imports](#component-imports)
- [Publishing a component for remote import](#publishing-a-component-for-remote-import)
- [Package templates](#package-templates)

## Component imports

v1alpha1 imported a component out of another package directory (`import.path`) or a published skeleton package (`import.url`), optionally choosing it with `import.name`. v1beta1 imports a `ZarfComponentConfig`: a file that defines exactly one component.

`zarf dev upgrade` rewrites `import.path: dir` to `import.local: [{path: dir}]`, which is **not valid yet** because it still points at a directory. Finish it by hand:

1. Convert the imported package definition with `zarf dev upgrade` so its fields use v1beta1 names.
2. Create one component config file per imported component.
3. Move the component's `name` and `description` into `metadata`. Move its resources (`images`, `charts`, `manifests`, `files`, `repositories`, `actions`, `target`, `stateAccess`, nested `import`) under `component`.
4. `optional` and `selector` do not exist in a component config. Keep them on the component in the consuming package. If the imported component itself was restricted by flavor or architecture, express that as top-level `variant`.
5. If the component relies on package values, declare them in the component config's own `values` block. They are merged into the consuming package automatically.
6. Point the consumer at the file and delete `import.name`.

```yaml
# Before: consuming zarf.yaml
components:
  - name: app
    required: true
    import:
      path: ../common
      name: app
```

```yaml
# Before: ../common/zarf.yaml
kind: ZarfPackageConfig
metadata:
  name: common
components:
  - name: app
    description: The app
    only:
      flavor: upstream
    images:
      - ghcr.io/example/app:1.0.0
    manifests:
      - name: app
        namespace: app
        files:
          - manifests/app.yaml
```

```yaml
# After: ../common/app.yaml
apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: app
  description: The app
  version: 1.0.0            # required only for publishing
variant:
  flavor: upstream
component:
  images:
    - name: ghcr.io/example/app:1.0.0
  manifests:
    - name: app
      namespace: app
      files:
        - manifests/app.yaml
values:                      # optional
  files:
    - app-values.yaml
```

```yaml
# After: consuming zarf.yaml
components:
  - name: app
    import:
      local:
        - path: ../common/app.yaml
```

Relative paths inside a component config are resolved from that file's directory, as they were for an imported package.

### Variants

`import.local` and `import.remote` are lists so one component can have per-flavor or per-architecture implementations. At create time **exactly one** entry must match the active `--flavor` and architecture. An empty `variant` field matches anything, so two entries that both omit `variant` conflict.

```yaml
import:
  local:
    - path: components/app-upstream.yaml     # variant.flavor: upstream
    - path: components/app-hardened.yaml     # variant.flavor: hardened
```

Errors you will see when this is wrong: `no imported component variant is compatible with the package target` (often just a missing `--flavor`) and `multiple imported component variants are compatible with the package target`.

### How the consumer's fields combine with the import

The consuming component is laid over the imported one:

| Field                                                   | Result                                                                                                                                        |
| ------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| `charts`, `manifests`                                   | Matched by `name`. Namespace, release name and flags override; `valuesFiles`, `values` and `files` are appended. Unmatched entries are added. |
| Chart source                                            | Only the version or ref can be overridden. Changing the URL or path is an error.                                                              |
| `images`                                                | Matched by `id` first, then by `name`. A match replaces the imported image's non-empty fields.                                                |
| `files`, `repositories`, `imageArchives`, `stateAccess` | Appended                                                                                                                                      |
| `actions`                                               | Lists appended after the imported actions; `defaults` replaced                                                                                |
| `target.os`                                             | Overrides when set                                                                                                                            |
| Values files                                            | Imported files load first, so the consuming package's values win                                                                              |

Replacing an imported image by ID:

```yaml
# Imported component config
component:
  images:
    - id: registry
      name: registry:3
---
# Consuming component
images:
  - id: registry
    name: enterprise.example.com/registry:3    # only this image is packaged
```

## Publishing a component for remote import

Skeleton packages (`zarf package publish <directory>`) do not exist for v1beta1. Publish the component config instead. `metadata.version` is required and becomes the tag.

```bash
zarf component publish components/app.yaml oci://ghcr.io/example/components
```

```yaml
import:
  remote:
    - url: oci://ghcr.io/example/components/app:1.0.0
```

A published component:

- cannot contain `onCreate` actions — move them to the consuming package;
- cannot use `kustomize.allowAnyDirectory: true`;
- needs `metadata.version`, otherwise publishing fails;
- must be fully rendered before publishing. It cannot contain `[[ ]]` templates that the consumer fills in.

## Package templates

Create-time substitution is no longer part of `zarf package create`. It is a separate step that turns a template file into a generated definition.

| v1alpha1                                         | v1beta1                                                                               |
| ------------------------------------------------ | ------------------------------------------------------------------------------------- |
| `zarf.yaml` containing `###ZARF_PKG_TMPL_KEY###` | `zarf.tpl.yaml` containing `[[ .KEY ]]`                                               |
| `zarf package create --set KEY=value`            | `zarf dev template --set KEY=value`, then `zarf package create zarf.gen.yaml`         |
| `package.create.set` in the Zarf config file     | `dev.template.set`, or `dev.template.set_file`                                        |
| Interactive prompt for a missing key             | Error                                                                                 |
| `###ZARF_PKG_ARCH###`                            | No built-in. Pass it yourself, for example `--set ARCH=amd64`, and use `[[ .ARCH ]]`. |
| `###ZARF_COMPONENT_NAME###`                      | No built-in. Write the component name literally.                                      |

Rules:

- The template file name must end in `.tpl.yaml`. Output is written beside it with `.gen.yaml` in place of `.tpl.yaml`.
- Templates use Go template syntax with `[[` and `]]` delimiters, so deploy-time `{{ }}` templates in the same file pass through untouched.
- Keys are case-sensitive and referenced directly: `[[ .VERSION ]]`, not `[[ .Values.VERSION ]]`.
- `--set-file values.yaml` supplies a YAML mapping of keys. `--set` overrides it.
- `[[ .cli.version ]]` is always available and holds the Zarf CLI version.
- The rendered file must be `apiVersion: zarf.dev/v1beta1` and is validated against the schema.
- Pointing a command at a directory uses `zarf.yaml` if present, otherwise `zarf.gen.yaml`. Do not leave a stale `zarf.yaml` next to the template.
- Re-render whenever inputs change. Decide with the user whether `*.gen.yaml` is committed or git-ignored.

```yaml
# zarf.tpl.yaml
apiVersion: zarf.dev/v1beta1
kind: ZarfPackageConfig
metadata:
  name: app
  version: "[[ .VERSION ]]"
components:
  - name: app
    images:
      - name: "[[ .IMAGE ]]"
```

```bash
zarf dev template . --set VERSION=1.0.0 --set IMAGE=ghcr.io/example/app:1.0.0
zarf package create zarf.gen.yaml
```

### Templated local components

Render each component template separately and import the generated file:

```bash
zarf dev template components/app.tpl.yaml --set VERSION=1.0.0
zarf dev template . --set VERSION=1.0.0
```

```yaml
import:
  local:
    - path: components/app.gen.yaml
```
