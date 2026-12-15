# Replacing features removed in v1beta1

Make these changes while the definition is still v1alpha1. The "after" snippets on this page are therefore written in v1alpha1 syntax (`template`, `after`, `localPath`, `templatedValuesFiles`); `zarf dev upgrade` renames them afterwards.

## Contents

- [Variables to package values](#variables-to-package-values)
- [Built-in placeholders to `.State`](#built-in-placeholders-to-state)
- [Constants](#constants)
- [Data injections](#data-injections)
- [Component groups to flavors](#component-groups-to-flavors)

## Variables to package values

Package values are a YAML map baked into the package, overridable at deploy time, and read through Go templates as `.Values`.

### 1. Declare the values

Turn each variable into a key in a values file. Group related variables into nested maps, and keep real types (numbers, booleans, lists) instead of strings.

```yaml
# Before: zarf.yaml
variables:
  - name: DATABASE_USERNAME
    default: postgres
  - name: REPLICA_COUNT
    default: "3"
```

```yaml
# After: zarf.yaml
values:
  files:
    - package-values.yaml
```

```yaml
# After: package-values.yaml
database:
  username: postgres
app:
  replicas: 3
```

Keep a mapping of old variable name to new value path. The user needs it for step 8 of the main workflow.

### 2. Replace every reference

Search all files in the package, not only `zarf.yaml`.

**Manifests and files** — replace the placeholder and opt the entry in:

```yaml
# Before: config.yaml
data:
  username: ###ZARF_VAR_DATABASE_USERNAME###
```

```yaml
# After: config.yaml
data:
  username: {{ .Values.database.username }}
```

```yaml
# After: zarf.yaml
manifests:
  - name: config
    template: true
    files:
      - config.yaml
```

**Helm charts** — prefer mapping a value straight onto a chart value. This replaces both `###ZARF_VAR_###` inside a values file and the chart-level `variables` block:

```yaml
# Before
charts:
  - name: my-chart
    namespace: my-app
    localPath: charts/my-chart
    variables:
      - name: REPLICA_COUNT
        path: replicaCount
```

```yaml
# After
charts:
  - name: my-chart
    namespace: my-app
    localPath: charts/my-chart
    values:
      - sourcePath: .app.replicas      # path in package values
        targetPath: .replicaCount      # path in the chart's values
```

If a values file needs `.State`, `.Pkg` or template functions, keep the file, write Go templates in it, and move it from `valuesFiles` to `templatedValuesFiles`:

```yaml
# chart-values.yaml
replicaCount: {{ .Values.app.replicas }}
imageRegistry: {{ .State.Registry.Address }}
```

**Actions** — placeholders in `cmd` need `template: true`. Output capture moves from `setVariables` to `setValues`:

```yaml
# Before
actions:
  onDeploy:
    after:
      - cmd: echo "user is ###ZARF_VAR_DATABASE_USERNAME###"
      - cmd: ./generate-password.sh
        setVariables:
          - name: DATABASE_PASSWORD
            sensitive: true
```

```yaml
# After
actions:
  onDeploy:
    after:
      - cmd: echo "user is {{ .Values.database.username }}"
        template: true
      - cmd: ./generate-password.sh
        setValues:
          - key: .database.password      # type: string (default), json or yaml
```

Commands that read `$ZARF_VAR_NAME` / `${ZARF_VAR_NAME}` from the environment must be rewritten the same way. Templating and `setValues` are not available in `onCreate` actions.

### 3. Carry over variable options

| Variable option         | Replacement                                                                                                                                                  |
| ----------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `default`               | The value in the values file                                                                                                                                 |
| `pattern`               | `pattern` on the property in a JSON schema, referenced by `values.schema`                                                                                    |
| `prompt`, `description` | No prompt exists. Mark the property `required` in the schema and omit it from the values file so deploy fails without it. Put the description in the schema. |
| `autoIndent`            | Store structured data natively and render with `{{- toYaml .Values.x \| nindent N }}`                                                                        |
| `sensitive`             | No per-value flag. Avoid echoing the value in action output.                                                                                                 |
| `type: file`            | No equivalent. Pass the content through a `--values` file at deploy time.                                                                                    |

```yaml
# zarf.yaml
values:
  files:
    - package-values.yaml
  schema: values.schema.json
```

```json
{
  "$schema": "http://json-schema.org/draft-07/schema#",
  "type": "object",
  "properties": {
    "database": {
      "type": "object",
      "properties": {
        "username": { "type": "string", "pattern": "^[a-z][a-z0-9_]{2,31}$" }
      },
      "required": ["username"]
    }
  },
  "required": ["database"]
}
```

Structured data example:

```yaml
# package-values.yaml
tolerations:
  - key: dedicated
    operator: Exists
    effect: NoSchedule
```

```yaml
# deployment.yaml
      tolerations:
        {{- toYaml .Values.tolerations | nindent 8 }}
```

The template engine provides sprig functions (except `env`, `expandenv`, `getHostByName`) plus `toYaml`, `fromYaml`, `toJson`, `fromJson`, `toToml` and `fromToml`.

## Built-in placeholders to `.State`

v1beta1 does not substitute any `###ZARF_...###` text. Replace built-ins with `.State` fields and enable templating on the resource.

| v1alpha1 placeholder                              | v1beta1 template                                                     |
| ------------------------------------------------- | -------------------------------------------------------------------- |
| `###ZARF_REGISTRY###`                             | `{{ .State.Registry.Address }}`                                      |
| `###ZARF_REGISTRY_PORT###`, `###ZARF_NODEPORT###` | `{{ .State.Registry.Port }}`                                         |
| `###ZARF_SEED_REGISTRY###`                        | `{{ .State.Registry.SeedAddress }}`                                  |
| `###ZARF_REGISTRY_PROXY###`                       | `{{ eq .State.Registry.Mode "proxy" }}`                              |
| `###ZARF_REGISTRY_MTLS_ENABLED###`                | `{{ .State.Registry.MTLSEnabled }}`                                  |
| `###ZARF_IPV6_ONLY###`                            | `{{ eq .State.IPFamily "ipv6" }}`                                    |
| `###ZARF_GIT_PUSH###`                             | `{{ .State.Git.PushUsername }}`                                      |
| `###ZARF_GIT_PULL###`                             | `{{ .State.Git.PullUsername }}`                                      |
| `###ZARF_INJECTOR_IMAGE###`                       | `{{ .State.Injector.Image }}`                                        |
| `###ZARF_INJECTOR_HOSTPORT###`                    | `{{ .State.Injector.Port }}`                                         |
| `###ZARF_INJECTOR_PAYLOAD_CONFIGMAPS###`          | `{{ .State.Injector.PayloadConfigMaps }}`                            |
| `###ZARF_INJECTOR_SHASUM###`                      | `{{ .State.Injector.PayloadShaSum }}`                                |
| `###ZARF_AGENT_MUTATION_POLICY###`                | `{{ .State.Agent.MutationPolicy }}`                                  |
| `###ZARF_STORAGE_CLASS###`                        | None. Add a package value, for example `{{ .Values.storageClass }}`. |
| `###ZARF_DATA_INJECTION_MARKER###`                | None. Removed with data injections.                                  |

Also available with no v1alpha1 counterpart: `.State.Git.Address`, `.State.Git.IsInternal`, `.State.Registry.PushUsername`, `.State.Registry.PullUsername`.

Sensitive fields fail at deploy time unless the component declares the matching `stateAccess` group:

| v1alpha1 placeholder            | v1beta1 template                     | `stateAccess`         |
| ------------------------------- | ------------------------------------ | --------------------- |
| `###ZARF_REGISTRY_AUTH_PUSH###` | `{{ .State.Registry.PushPassword }}` | `registryCredentials` |
| `###ZARF_REGISTRY_AUTH_PULL###` | `{{ .State.Registry.PullPassword }}` | `registryCredentials` |
| `###ZARF_REGISTRY_SECRET###`    | `{{ .State.Registry.Secret }}`       | `registryCredentials` |
| `###ZARF_HTPASSWD###`           | `{{ .State.Registry.Htpasswd }}`     | `registryCredentials` |
| `###ZARF_GIT_AUTH_PUSH###`      | `{{ .State.Git.PushPassword }}`      | `gitCredentials`      |
| `###ZARF_GIT_AUTH_PULL###`      | `{{ .State.Git.PullPassword }}`      | `gitCredentials`      |
| `###ZARF_AGENT_CA###`           | `{{ .State.Agent.CA }}`              | `agentCerts`          |
| `###ZARF_AGENT_CRT###`          | `{{ .State.Agent.Cert }}`            | `agentCerts`          |
| `###ZARF_AGENT_KEY###`          | `{{ .State.Agent.Key }}`             | `agentCerts`          |

```yaml
components:
  - name: app
    stateAccess:
      - gitCredentials
    manifests:
      - name: git-secret
        template: true
        files:
          - git-secret.yaml
```

## Constants

Constants have no direct replacement, because any package value can be overridden at deploy time. Choose by why the constant existed:

- **It must not change.** Declare it as a value and pin it with `"const": <value>` in the values schema, so an override fails validation.
- **It only feeds a Helm chart.** Hardcode it in a static chart values file.
- **It repeats package data.** Read it from `.Pkg`, for example `{{ .Pkg.Metadata.Version }}`, or an image reference via `GetImageByID` (v1beta1 only).
- **It was set from `###ZARF_PKG_TMPL_###` at create time.** Use a `[[ .KEY ]]` package template to write the value into the definition or a values file (main workflow, step 6).

## Data injections

Package the data as an OCI image and let Kubernetes deliver it.

1. Build an image that contains the data. `FROM scratch` is enough for image volumes; the init-container approach needs a shell.

   ```dockerfile
   FROM alpine:3.18
   COPY your-data-file /your-data/your-data-file
   ```

2. In `zarf.yaml`, delete `dataInjections` and add the data image to `images`. If the image is too large to push to a registry, save it to a tarball and reference it with `imageArchives` instead.

3. In the workload manifest, remove the init container that waited on `###ZARF_DATA_INJECTION_MARKER###` and mount the data one of two ways.

   **Image volume** (preferred; needs Kubernetes 1.35+):

   ```yaml
   spec:
     containers:
       - name: my-app
         image: ghcr.io/my-app:1.0.0
         volumeMounts:
           - name: data
             mountPath: /data
     volumes:
       - name: data
         image:
           reference: your-registry/your-data:tag
   ```

   **Init container** (works everywhere):

   ```yaml
   spec:
     initContainers:
       - name: data-loader
         image: your-registry/your-data:tag
         command: ["sh", "-c", "cp -r /your-data/. /data/"]
         volumeMounts:
           - name: data
             mountPath: /data
     containers:
       - name: my-app
         image: ghcr.io/my-app:1.0.0
         volumeMounts:
           - name: data
             mountPath: /data
     volumes:
       - name: data
         emptyDir: {}
   ```

The image volume is read-only. With the init container, an `emptyDir` is enough because the data is re-copied on every pod start.

## Component groups to flavors

A `group` let the deployer pick one component from a set. There is no deploy-time equivalent. Give each former member a flavor and the **same component name**, then build one package per flavor.

```yaml
# Before
components:
  - name: db-postgres
    group: database
    default: true
    images: [postgres:16]
  - name: db-mysql
    group: database
    images: [mysql:8]
```

```yaml
# After (still v1alpha1; becomes selector.flavor on conversion)
components:
  - name: database
    required: true
    only:
      flavor: postgres
    images: [postgres:16]
  - name: database
    required: true
    only:
      flavor: mysql
    images: [mysql:8]
```

```bash
zarf package create . --flavor postgres
```

If the user needs the choice at deploy time, the alternative is separate `optional` components selected with `zarf package deploy --components`. Ask which they want; do not decide silently.
