# Package values and templating

## Contents

- [Two kinds of template](#two-kinds-of-template)
- [Package values](#package-values)
- [Getting values into Helm charts](#getting-values-into-helm-charts)
- [Schema](#schema)
- [Template objects](#template-objects)
- [Functions](#functions)
- [Values produced by actions](#values-produced-by-actions)
- [Create-time templates](#create-time-templates)

## Two kinds of template

| Syntax  | Rendered                      | Used for                                              | Enabled by                             |
| ------- | ----------------------------- | ----------------------------------------------------- | -------------------------------------- |
| `{{ }}` | When the package is deployed  | Manifests, files, chart values files, action commands | `enableTemplating: true` on each entry |
| `[[ ]]` | Before the package is created | The definition itself (`zarf.tpl.yaml`)               | Running `zarf dev template`            |

Use `{{ }}` for anything the deployer may change. Use `[[ ]]` only for things fixed at build time, such as a version or an image tag.

## Package values

```yaml
# zarf.yaml
values:
  files:
    - package-values.yaml
    - package-values-overrides.yaml    # later files win
```

Keep real types. Use numbers, booleans, lists and maps instead of strings.

Precedence at deploy time, lowest to highest:

1. `values.files` baked into the package
2. `--values file.yaml` (repeatable; later wins)
3. `--set-values key.path=value`

`--set-values` infers booleans and whole integers; everything else is a string. Force a string with single quotes: `--set-values "version='123'"`. Lists and maps cannot be passed this way; use `--values`.

The same flags work on `zarf dev inspect manifests`, `zarf dev find-images` and `zarf package remove`.

## Getting values into Helm charts

Helm charts are not rendered by Zarf's template engine. Choose one:

**Map a value onto a chart value** (preferred):

```yaml
charts:
  - name: my-chart
    namespace: my-app
    local:
      path: charts/my-chart
    values:
      - sourcePath: .app.replicas        # path in package values
        targetPath: .replicaCount        # path in the chart's values
      - sourcePath: .app.image           # a whole map
        targetPath: .image
        excludePaths:
          - .app.image.reference         # sub-keys left out of the mapping
```

Mappings are applied in order; a later mapping to the same target wins. A mapped value overrides the chart's `valuesFiles`.

**Template a values file**, when you need `.State`, `.Pkg` or functions:

```yaml
    valuesFiles:
      - path: static-values.yaml
      - path: runtime-values.yaml
        enableTemplating: true
```

```yaml
# runtime-values.yaml
replicaCount: {{ .Values.app.replicas }}
global:
  imageRegistry: {{ .State.Registry.Address }}
```

## Schema

`values.schema` points at a JSON Schema (draft-07). Types, patterns, enums and `const` are checked whenever values are resolved, including by `zarf dev inspect manifests`. `required` is enforced only at deploy time.

```json
{
  "$schema": "http://json-schema.org/draft-07/schema#",
  "type": "object",
  "properties": {
    "app": {
      "type": "object",
      "properties": {
        "replicas": { "type": "integer", "minimum": 1 },
        "hostname": { "type": "string", "pattern": "^[a-z0-9.-]+$" },
        "tier": { "const": "standard" }
      },
      "required": ["hostname"]
    }
  },
  "required": ["app"]
}
```

| Need                             | Do                                                             |
| -------------------------------- | -------------------------------------------------------------- |
| The deployer must supply a value | List it under `required` and leave it out of the values files. |
| A value must match a format      | `pattern`, `enum`, `minimum`, ...                              |
| A value must never be overridden | `"const": <value>`                                             |

A required value that is missing does not stop `zarf dev lint`, `zarf dev inspect` or `zarf package create`. It fails at deploy, or earlier only if a template references the key.

`zarf dev generate-schema .` prints a schema inferred from the values files and mapped chart values. `--update` rewrites an existing schema file.

## Template objects

| Object    | Contents                                  |
| --------- | ----------------------------------------- |
| `.Values` | Resolved package values                   |
| `.State`  | Information about the initialised cluster |
| `.Pkg`    | The package definition                    |

Referencing a key that does not exist is an error, not an empty string.

### `.State`

| Field                          | Value                             |
| ------------------------------ | --------------------------------- |
| `.State.Registry.Address`      | In-cluster registry address       |
| `.State.Registry.Port`         | Registry port                     |
| `.State.Registry.Mode`         | `nodeport`, `proxy` or `external` |
| `.State.Registry.MTLSEnabled`  | Boolean                           |
| `.State.Registry.PushUsername` | Registry push user                |
| `.State.Registry.PullUsername` | Registry pull user                |
| `.State.Git.Address`           | Git server URL                    |
| `.State.Git.PushUsername`      | Git push user                     |
| `.State.Git.PullUsername`      | Git pull user                     |
| `.State.Git.IsInternal`        | Boolean                           |
| `.State.IPFamily`              | `ipv4`, `ipv6` or `dual`          |
| `.State.Agent.MutationPolicy`  | `all` or `labeled`                |

Credentials are available only when the component declares the matching `stateAccess` group. Without it, rendering fails.

| `stateAccess` value   | Unlocks                                                                 |
| --------------------- | ----------------------------------------------------------------------- |
| `registryCredentials` | `.State.Registry.PushPassword`, `.PullPassword`, `.Secret`, `.Htpasswd` |
| `gitCredentials`      | `.State.Git.PushPassword`, `.PullPassword`                              |
| `agentCerts`          | `.State.Agent.CA`, `.Cert`, `.Key` (base64)                             |

```yaml
components:
  - name: gitops
    stateAccess:
      - gitCredentials
    manifests:
      - name: git-secret
        namespace: flux-system
        enableTemplating: true
        files:
          - git-secret.yaml
```

Request only the groups a component uses.

### `.Pkg`

- `.Pkg.Metadata.Name`, `.Pkg.Metadata.Version`, and the rest of the definition
- `.Pkg.HasImages`
- `(.Pkg.GetComponent "name").GetImages` — list of image references
- `(.Pkg.GetComponent "name").GetImageByID "id"` — object with `.Reference`, `.Repository`, `.Tag`, `.Digest`

## Functions

Sprig functions are available except `env`, `expandenv` and `getHostByName`. Also `toYaml`, `fromYaml`, `fromYamlArray`, `toJson`, `fromJson`, `fromJsonArray`, `toToml`, `fromToml`.

Render structured values with `toYaml` and `nindent`:

```yaml
    spec:
      tolerations:
        {{- toYaml .Values.tolerations | nindent 8 }}
```

Keep literal braces intended for another tool:

```yaml
  summary: 'Pod {{ "{{" }} $labels.pod {{ "}}" }} is down'
```

## Values produced by actions

```yaml
actions:
  onDeploy:
    before:
      - cmd: openssl rand -hex 16
        silent: true
        setValues:
          - key: .database.password
```

The command's standard output is stored at that key and is visible to later actions, to this component's manifests and charts, and to later components. `type: json` or `type: yaml` parses the output into a structure. Not available in `onCreate`.

## Create-time templates

When the definition itself must vary per build:

1. Name the file `zarf.tpl.yaml` and write `[[ .KEY ]]` where a build-time value goes.
2. Render it. This writes `zarf.gen.yaml` beside it and validates the result.
3. Build from the generated file.

```yaml
# zarf.tpl.yaml
apiVersion: zarf.dev/v1beta1
kind: ZarfPackageConfig
metadata:
  name: my-app
  version: "[[ .VERSION ]]"
components:
  - name: app
    images:
      - name: "ghcr.io/example/app:[[ .VERSION ]]"
```

```bash
zarf dev template . --set VERSION=1.2.3
zarf package create zarf.gen.yaml
```

- Keys are case-sensitive and have no prefix: `[[ .VERSION ]]`.
- A missing key is an error. `--set-file file.yaml` supplies a YAML map; `--set` overrides it.
- `[[ .cli.version ]]` is always available.
- `{{ }}` inside the template file is left untouched for deploy time.
- `zarf package create --set` does nothing for a v1beta1 package. Always go through `zarf dev template`.
- Do not keep a `zarf.yaml` next to a `zarf.tpl.yaml`; a directory path resolves to `zarf.yaml` first.
- Agree with the user whether `*.gen.yaml` is committed or git-ignored.
