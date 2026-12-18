# v1beta1 definition reference

## Contents

- [Package](#package)
- [Component](#component)
- [Charts](#charts)
- [Manifests](#manifests)
- [Images and image archives](#images-and-image-archives)
- [Git repositories](#git-repositories)
- [Files](#files)
- [Actions](#actions)
- [Connect services](#connect-services)

## Package

```yaml
apiVersion: zarf.dev/v1beta1        # required
kind: ZarfPackageConfig             # ZarfInitConfig is only for packages that bootstrap a cluster
metadata:
  name: my-app                      # required; ^[a-z0-9][a-z0-9-]*$
  description: ...
  version: 1.0.0
  architecture: amd64               # usually omitted; taken from the build host or --architecture
  uncompressed: false               # true skips compression of the archive
  preventNamespaceOverride: false   # true forbids deploying into a different namespace
  annotations:                      # free-form strings: url, authors, source, vendor, ...
    url: https://example.com
values:
  files: [package-values.yaml]      # merged in order, later files win
  schema: values.schema.json
attachments:                        # files a user can read out of the built package
  readme: README.md
components: []                      # required, at least one
```

Any object may carry extra keys that start with `x-`. Use them for YAML anchors or notes; Zarf ignores them.

## Component

| Field                   | Purpose                                                                                    |
| ----------------------- | ------------------------------------------------------------------------------------------ |
| `name`                  | Required. `^[a-z0-9][a-z0-9-]*$`. Unique unless the duplicates have different selectors.   |
| `description`           | Shown when the deployer is asked about optional components.                                |
| `optional`              | Default `false`. `true` means the deployer chooses whether to install it.                  |
| `selector.flavor`       | Include the component only when built with `--flavor <value>`.                             |
| `selector.architecture` | Include the component only for `amd64` or `arm64` builds.                                  |
| `target.os`             | Run the component only on `linux`, `darwin` or `windows` deploy hosts.                     |
| `stateAccess`           | Grants templates access to cluster credentials. See `references/values-and-templating.md`. |
| `import`                | Pull the component body from a component config. See `references/reuse-and-variants.md`.   |

Resources: `charts`, `manifests`, `images`, `imageArchives`, `repositories`, `files`, `actions`.

`selector` is applied when the package is created; `target` when it is deployed.

Deployers select optional components with `--components`:

```bash
zarf package deploy pkg.tar.zst --confirm                       # required components only
zarf package deploy pkg.tar.zst --components=monitoring,logging
zarf package deploy pkg.tar.zst --components='*'                # everything
```

## Charts

Exactly one source per chart. `name` is at most 40 characters, and the release name (`releaseName`, or `name` if unset) must be a valid DNS label.

```yaml
charts:
  - name: from-helm-repo
    namespace: demo
    helmRepository:
      url: https://stefanprodan.github.io/podinfo
      name: podinfo             # chart name in the repo, if different from `name`
      version: 6.9.2            # required
  - name: from-oci
    namespace: demo
    oci:
      url: oci://ghcr.io/stefanprodan/charts/podinfo   # no tag or digest in the URL
      ref:
        tag: 6.9.2              # or digest: sha256:...
  - name: from-git
    namespace: demo
    git:
      url: https://github.com/stefanprodan/podinfo.git # no @ref in the URL
      path: charts/podinfo
      ref:
        tag: 6.9.2              # exactly one of tag, branch, commit (40-char SHA)
  - name: from-disk
    namespace: demo
    local:
      path: charts/my-chart     # version comes from Chart.yaml
```

| Chart option           | Purpose                                                                     |
| ---------------------- | --------------------------------------------------------------------------- |
| `namespace`            | Required.                                                                   |
| `releaseName`          | Helm release name. Defaults to the chart `name`.                            |
| `valuesFiles`          | List of `{path, enableTemplating}`. Later files win.                        |
| `values`               | List of `{sourcePath, targetPath, excludePaths}` mapping package values in. |
| `skipWait`             | Do not wait for resources to become ready.                                  |
| `skipSchemaValidation` | Skip the chart's own `values.schema.json` check.                            |
| `serverSideApply`      | `"true"`, `"false"` or `"auto"` (default).                                  |

Putting a tag in an `oci.url` is not caught by `zarf dev lint`. Keep it in `ref`.

Private Helm repositories must first be added on the build host with `zarf tools helm repo add`.

## Manifests

```yaml
manifests:
  - name: app                       # max 40 characters, no slashes
    namespace: my-app
    enableTemplating: true          # only if the files contain {{ }}
    files:
      - manifests/deployment.yaml   # local path
      - https://example.com/crds.yaml@<sha256>   # remote file with optional checksum
    kustomize:
      files:
        - kustomize/overlays/prod   # anything `kustomize build` accepts, local or remote
      allowAnyDirectory: false
      enablePlugins: false
    skipWait: false
    serverSideApply: auto
```

Each entry needs at least one of `files` or `kustomize.files`. Kustomizations are built when the package is created, so remote bases are fetched then, and Zarf templates apply to the built output.

## Images and image archives

```yaml
images:
  - name: ghcr.io/example/app:1.0.0@sha256:...   # full reference
    id: app                                       # optional, unique in the component
    source: registry                              # default; "daemon" reads the local Docker daemon

imageArchives:                                    # images from a tarball instead of a registry
  - path: build/images.tar                        # docker save / podman save --format=oci-archive
    images:
      - name: zarf.internal/my-data:1.0.0
        id: data
```

- A `registry` image is never looked up in the local daemon, and the reverse.
- Every image listed under an archive must exist in that tarball.
- Name locally built images under the reserved `.internal` domain (for example `zarf.internal/my-app:1.0.0`) so a missed rewrite can never pull from a public registry.
- `id` lets a template reference the image without repeating it:

```yaml
image: {{ ((.Pkg.GetComponent "app").GetImageByID "app").Reference }}
```

## Git repositories

Mirrored into the cluster's Git server for GitOps tools.

```yaml
repositories:
  - url: https://github.com/example/app.git
    ref:
      tag: v1.0.0          # recommended. Or branch: main, or commit: <40-char SHA>
  - url: https://github.com/example/everything.git   # no ref: all branches and tags
```

The URL must not contain `@ref`. A tag or commit is pushed to a branch named `zarf-ref-<tag or sha>`; a branch keeps its name. Shallow clones are not supported.

## Files

Placed on the host that runs the deploy, not in the cluster.

```yaml
files:
  - source: bin/tool                 # local path, or an http(s) URL
    destination: /usr/local/bin/tool
    checksum: sha256:<hex>           # sha256 (default when unprefixed) or sha512
    executable: true
    symlinks: [/usr/local/bin/t]
    extractPath: tool                # pull one file out of a source archive
    enableTemplating: false
```

`{{ .Runtime.TempDir }}` in `destination` resolves to a temporary directory for the deployment.

## Actions

| Action set | Runs                                             |
| ---------- | ------------------------------------------------ |
| `onCreate` | On the build host, during `zarf package create`  |
| `onDeploy` | On the deploy host, during `zarf package deploy` |
| `onRemove` | On the deploy host, during `zarf package remove` |

Omit a set you do not use; an empty one fails validation. Each set has:

| Key         | Runs                                              |
| ----------- | ------------------------------------------------- |
| `defaults`  | Not an action list; default options for this set. |
| `before`    | Before the component's resources are processed.   |
| `onSuccess` | After the component succeeds.                     |
| `onFailure` | After the component fails.                        |

An action is either a `cmd` or a `wait`, never both.

```yaml
actions:
  onDeploy:
    defaults:
      maxTotalSeconds: 300     # default: 0 (no limit) for cmd actions, 300 for wait actions
      retries: 0
    before:
      - cmd: ./preflight.sh
        description: Checking prerequisites
        dir: scripts
        env: [MODE=strict]
        silent: false
        retries: 2
        shell:
          linux: bash
      - cmd: ./zarf tools kubectl get ns my-app -o jsonpath='{.metadata.uid}'
        setValues:
          - key: .app.namespaceUID      # type: string (default), json or yaml
    onSuccess:
      - cmd: echo "Deployed {{ .Values.app.name }}"
        enableTemplating: true
      - wait:
          cluster:
            kind: Pod
            name: app=my-app            # a name or a label selector
            namespace: my-app
            condition: Ready            # omit for readiness; "exists"; a condition; or a jsonpath
      - wait:
          network:
            protocol: https             # tcp, http or https
            address: example.com:443
            code: 200
```

- `setValues` stores the command's standard output under a value key for later actions, manifests and components.
- `setValues` and `enableTemplating` are rejected on `onCreate` actions.
- A multi-line `cmd` stops at the first failing line.
- Binaries used in `cmd` must exist on the host. A leading `./zarf ` is replaced with the path of the running Zarf binary, so prefer `./zarf tools kubectl` over a bare `kubectl`.
- Avoid printing secrets; action output is logged unless `silent: true`.

## Connect services

A Service with these labels gives the deployer a `zarf connect <name>` shortcut that opens a tunnel:

```yaml
apiVersion: v1
kind: Service
metadata:
  name: my-app-connect
  labels:
    zarf.dev/connect-name: my-app
  annotations:
    zarf.dev/connect-description: "The my-app web UI"
    zarf.dev/connect-url: "/admin"      # optional path opened in the browser
spec:
  selector:
    app: my-app
  ports:
    - port: 8080
      targetPort: 8080
```

Add it to the component like any other manifest.
