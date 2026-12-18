# Flavors, reusable components and publishing

## Contents

- [Flavors](#flavors)
- [Component configs](#component-configs)
- [How an import is combined](#how-an-import-is-combined)
- [Variants](#variants)
- [Publishing a component](#publishing-a-component)

## Flavors

A flavor produces a different package from the same definition. Give the alternatives the **same name** and different `selector.flavor` values. Components with no selector are in every flavor.

```yaml
components:
  - name: base-image
    selector:
      flavor: upstream
    images:
      - name: docker.io/library/nginx:1.27
        id: web
  - name: base-image
    selector:
      flavor: hardened
    images:
      - name: registry.example.com/hardened/nginx:1.27
        id: web
  - name: app
    manifests:
      - name: app
        namespace: my-app
        enableTemplating: true
        files:
          - deployment.yaml
```

```yaml
# deployment.yaml: one manifest serves both flavors
          image: {{ ((.Pkg.GetComponent "base-image").GetImageByID "web").Reference }}
```

```bash
zarf package create . --flavor hardened
```

Pass the same `--flavor` to `zarf dev lint`, `zarf dev inspect` and `zarf dev find-images`. A flavor is chosen at build time; it is not a deploy-time option. For a deploy-time choice use `optional: true` components.

## Component configs

A `ZarfComponentConfig` is a file that defines one component for packages to import.

```yaml
# components/web-server.yaml
apiVersion: zarf.dev/v1beta1
kind: ZarfComponentConfig
metadata:
  name: web-server
  description: Reusable web server
  version: 1.0.0                 # needed only for publishing
component:
  images:
    - name: docker.io/library/nginx:1.27
      id: web
  charts:
    - name: web-server
      namespace: web-server
      local:
        path: chart              # relative to this file
values:                          # optional; merged into the importing package
  files:
    - web-server-values.yaml
  schema: web-server.schema.json
```

```yaml
# zarf.yaml
components:
  - name: site
    import:
      local:
        - path: components/web-server.yaml
    charts:
      - name: web-server         # matched by name with the imported chart
        namespace: site
        values:
          - sourcePath: .site
            targetPath: .
```

- Paths inside a component config are relative to that file.
- `optional` and `selector` do not exist in a component config. Set them on the importing component.
- The importing component keeps its own `name` and `description`.
- A component config may itself import another.

## How an import is combined

The importing component is laid over the imported one.

| Field                                                   | Result                                                                                                   |
| ------------------------------------------------------- | -------------------------------------------------------------------------------------------------------- |
| `charts`, `manifests`                                   | Matched by `name`. Settings such as `namespace` override; `valuesFiles`, `values`, `files` are appended. |
| Chart source                                            | Only the version or ref may be overridden. A different URL or path is an error.                          |
| `images`                                                | Matched by `id`, then by `name`. A match takes the importer's non-empty fields.                          |
| `files`, `repositories`, `imageArchives`, `stateAccess` | Appended.                                                                                                |
| `actions`                                               | The importer's actions run after the imported ones; `defaults` are replaced.                             |
| `target.os`                                             | Overridden when the importer sets it.                                                                    |
| `values.files`                                          | Imported files load first, so the package's own values win.                                              |
| `values.schema`                                         | Merged; the package's own schema takes precedence.                                                       |

Boolean settings such as `skipWait` and `enableTemplating` can be switched on by the importer but not off.

Swap an imported image by giving it the same `id`:

```yaml
- name: site
  import:
    local:
      - path: components/web-server.yaml
  images:
    - id: web
      name: registry.example.com/mirror/nginx:1.27   # replaces the imported image
```

Inspect the combined result with `zarf dev inspect definition . --no-color`.

## Variants

`import.local` and `import.remote` are lists so a component can have per-flavor or per-architecture implementations. Each component config declares what it is for:

```yaml
variant:
  flavor: hardened          # optional
  architecture: arm64       # optional; amd64 or arm64
```

```yaml
import:
  local:
    - path: components/db-upstream.yaml
    - path: components/db-hardened.yaml
```

**Exactly one** entry must match the active flavor and architecture. An empty variant field matches anything, so two entries without `variant` conflict.

| Error                                                                         | Usual cause                                 |
| ----------------------------------------------------------------------------- | ------------------------------------------- |
| `no imported component variant is compatible with the package target`         | Missing or misspelled `--flavor`            |
| `multiple imported component variants are compatible with the package target` | Two entries with overlapping or no variants |

## Publishing a component

```bash
zarf component publish components/web-server.yaml oci://ghcr.io/example/components
```

The component is stored at `<repository>/<metadata.name>:<metadata.version>`.

```yaml
import:
  remote:
    - url: oci://ghcr.io/example/components/web-server:1.0.0
```

A published component:

- must set `metadata.version`;
- cannot contain `onCreate` actions; put those in the importing package;
- cannot use `kustomize.allowAnyDirectory: true`;
- cannot contain `[[ ]]` templates. Render it with `zarf dev template` first and publish the generated file.

A local component that needs build-time values is rendered on its own, and the generated file is what gets imported:

```bash
zarf dev template components/web-server.tpl.yaml --set VERSION=1.0.0
```

```yaml
import:
  local:
    - path: components/web-server.gen.yaml
```
