---
name: zarf-v1alpha1-to-v1beta1
description: Converts a Zarf package definition (zarf.yaml) from apiVersion zarf.dev/v1alpha1 to zarf.dev/v1beta1. Use this skill when the user wants to migrate, upgrade or convert a Zarf package to v1beta1, asks how to replace a feature removed in v1beta1 (variables, constants, dataInjections, yolo, component groups, skeleton imports, ###ZARF_PKG_TMPL_ templates, healthChecks), hits "is removed" or "can't convert" errors from `zarf dev upgrade`, or wants to act on Zarf's v1alpha1 deprecation warning. Do not use it for editing a package that is staying on v1alpha1, or for writing a new v1beta1 package from scratch.
compatibility: Requires a zarf CLI that supports apiVersion zarf.dev/v1beta1 and provides `zarf dev upgrade` and `zarf dev template`.
metadata:
  source-api-version: zarf.dev/v1alpha1
  target-api-version: zarf.dev/v1beta1
---

# Convert a Zarf package from v1alpha1 to v1beta1

A definition with no `apiVersion` is v1alpha1. v1beta1 requires `apiVersion: zarf.dev/v1beta1`.

The conversion has two kinds of work:

- **Mechanical renames**, which `zarf dev upgrade` does for you.
- **Removed features**, which you must redesign by hand. Most of these fail loudly, but several fail **silently** (see step 3). Those are where migrations go wrong.

Work through the steps in order. Do not hand-edit renames that the CLI performs.

## Step 1: Take a baseline

Before changing anything, capture what the package currently renders so you can compare at the end. Use a scratch directory outside the package:

```bash
WORK=$(mktemp -d)
zarf dev inspect manifests . > "$WORK/before-manifests.yaml"
```

Add the inputs the package normally needs. On `zarf dev inspect manifests` the flags are:

- `--flavor NAME`
- `--create-set KEY=value` for each `###ZARF_PKG_TMPL_KEY###`. Supply every key: a missing one triggers an interactive prompt that fails with `EOF` when there is no terminal.
- `--deploy-set-variables NAME=value` for variables that have no default.

Write down the exact command and values. You need the same effective inputs in step 7.

Then inventory the work. Run the first command from the package directory, and the second against `zarf.yaml` and every definition it imports:

```bash
grep -rnIE '###ZARF_[A-Z0-9_]+###|ZARF_VAR_|ZARF_CONST_' .
grep -nE '^\s*(- )?(variables|constants|dataInjections|setVariables?|group|default|yolo|distros|import|healthChecks|scripts):' zarf.yaml
```

A placeholder that is an entire unquoted YAML value, such as `version: ###ZARF_PKG_TMPL_VERSION###`, is a YAML comment and will vanish during conversion. Quote those now.

Also find every imported definition. Each `import.path` and `import.url` target is a separate file that needs its own migration (step 5).

## Step 2: Remove features that have no v1beta1 equivalent

Do this while the file is **still v1alpha1**, so the package stays buildable and testable after each change. `zarf dev upgrade` refuses to convert until all of these are gone, and it lists every offender in one run:

```bash
zarf dev upgrade . > /dev/null
```

| v1alpha1 field                                                                        | What to do                                                                                                                                                                                                       |
| ------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `variables`, `constants`, `charts[].variables`, action `setVariables` / `setVariable` | Move to package values. See [references/removed-features.md](references/removed-features.md).                                                                                                                    |
| `components[].dataInjections`                                                         | Ship the data as an OCI image. See [references/removed-features.md](references/removed-features.md).                                                                                                             |
| `metadata.yolo`                                                                       | Delete it. Deploy with `zarf package deploy --connected` instead.                                                                                                                                                |
| `components[].group`                                                                  | Replace with `only.flavor` (one flavor per former group member). This moves the choice from deploy time to create time, so tell the user.                                                                        |
| `components[].default`                                                                | Delete it. There is no default-selection equivalent.                                                                                                                                                             |
| `components[].only.cluster.distros`                                                   | Delete it. It was never enforced.                                                                                                                                                                                |
| `components[].import.name`                                                            | Leave it until everything else in this table is done. Record which component each import selects, then delete `import.name` immediately before step 4. The package may not build again until step 5 is finished. |

Repeat `zarf dev upgrade . > /dev/null` until it exits without `can't convert` or `is removed` errors.

## Step 3: Fix what the CLI will not warn about

These are not reported by `zarf dev upgrade`, and a v1beta1 package that still contains them will **build and deploy with wrong content**.

Fix items 1 to 5 and 7 **now, before converting**, using v1alpha1 field names (`template: true`, `templatedValuesFiles`). Go templates already work in v1alpha1 and render the same output, so `zarf dev inspect manifests` should still match the step 1 baseline after each change. Do item 6 after step 4.

1. **`###ZARF_...###` placeholders are no longer substituted.** In v1beta1 they are left in the output as literal text. This covers `###ZARF_VAR_*###`, `###ZARF_CONST_*###`, and built-ins such as `###ZARF_REGISTRY###`, in manifests, files, chart values files and action commands. Replace each with a Go template (`{{ .Values... }}`, `{{ .State... }}`) and opt the resource in to templating. The built-in to `.State` table is in [references/removed-features.md](references/removed-features.md).
2. **Templating is opt-in per resource.** v1alpha1 substituted variables into every manifest, text file and values file automatically. v1beta1 only renders entries marked `enableTemplating: true` (in v1alpha1: `template: true` on manifests, files and actions, or listing a values file under `templatedValuesFiles`).
3. **Enabling templating renders the whole file.** If a file you opt in already contains literal `{{ ... }}` meant for another tool (Prometheus rules, Argo CD templates, etc.), escape those as `{{ "{{" }} ... {{ "}}" }}` or split them into a file that is not templated.
4. **`###ZARF_PKG_TMPL_*###`, `###ZARF_PKG_ARCH###` and `###ZARF_COMPONENT_NAME###` are copied through unchanged** and are never substituted in v1beta1. See step 6.
5. **`setValues[].value` is dropped.** v1beta1 `setValues` entries only have `key` and `type`; the value is always the command's stdout. Rewrite a static value as `cmd: echo <value>`.
6. **Images no longer fall back to the local Docker daemon.** Every converted image gets `source: registry`. For images that only exist in the local daemon, set `source: daemon` after converting.
7. **`setValues` and `enableTemplating` are rejected on `onCreate` actions.**

## Step 4: Convert

```bash
zarf dev upgrade . > zarf-v1beta1.yaml
```

Only the YAML goes to stdout; log lines go to stderr. Review the output, then replace `zarf.yaml` with it.

- **YAML comments and formatting are lost.** Re-apply important comments from the old file by hand.
- Imported definitions are **not** converted. A line like `component "x" uses .components.import` on stderr means that import still needs work: read [references/imports-and-templates.md](references/imports-and-templates.md).
- Everything the command renames is listed in [references/field-mappings.md](references/field-mappings.md). Consult it to explain a diff, or to convert by hand when the CLI is unavailable.

Behaviour is preserved, which sometimes makes the output look odd:

- A component with no `required` key becomes `optional: true`, because v1alpha1 components were optional by default. v1beta1 components are required by default.
- Wait actions with no condition gain `condition: exists`. In v1beta1 an omitted condition means "wait until ready", not "wait until it exists".
- `healthChecks` become `wait` actions appended to `actions.onDeploy.onSuccess`, with no condition (so they wait for readiness).
- `actions.*.after` entries are placed at the front of `onSuccess`.

## Step 5: Migrate component imports

Skip this step if no component uses `import`.

v1beta1 cannot import a directory, a whole package, or a skeleton package. An import must reference a `ZarfComponentConfig` file containing one component. Follow [references/imports-and-templates.md](references/imports-and-templates.md).

## Step 6: Migrate create-time package templates

Skip this step if the definition contains no `###ZARF_PKG_TMPL_`, `###ZARF_PKG_ARCH###` or `###ZARF_COMPONENT_NAME###`.

Create-time templating is now a separate render step with a different syntax:

1. Rename `zarf.yaml` to `zarf.tpl.yaml`.
2. Replace `###ZARF_PKG_TMPL_KEY###` with `[[ .KEY ]]`. Keys are case-sensitive and have no `.Values` prefix.
3. Render, then build from the generated file:

```bash
zarf dev template . --set KEY=value      # writes zarf.gen.yaml next to the template
zarf package create zarf.gen.yaml
```

A missing key is an error, not a prompt. `zarf package create --set` is silently ignored for v1beta1 packages, so update build scripts and CI. Details, including `--set-file` and config-file keys, are in [references/imports-and-templates.md](references/imports-and-templates.md).

A v1beta1 definition that uses no `[[ ]]` templates can keep the name `zarf.yaml`.

## Step 7: Verify

Use `zarf.gen.yaml` as the path if you created a template in step 6. Pass the same `--flavor` as in step 1, and pass former variables as `--set-values key.path=value` (or `--values file.yaml`) so the inputs match the baseline.

```bash
zarf dev lint .
zarf dev inspect definition . --no-color > "$WORK/after-definition.yaml"
zarf dev inspect manifests . > "$WORK/after-manifests.yaml"
grep -viE '^# ?source:' "$WORK/before-manifests.yaml" > "$WORK/before.txt"
grep -viE '^# ?source:' "$WORK/after-manifests.yaml" > "$WORK/after.txt"
diff "$WORK/before.txt" "$WORK/after.txt"
grep -nE '###ZARF_' "$WORK/after-manifests.yaml" "$WORK/after-definition.yaml"
```

- The `source:` comment lines contain a random temporary path and always differ, which is why the diff filters them out. The remaining diff should be empty, or contain only differences you can explain.
- The final `grep` must print nothing. Any hit is an unconverted placeholder that would be deployed as literal text.
- `--no-color` is required on `inspect definition`; without it the redirected file contains terminal colour codes.

Then build the package, if you have network access and credentials for its images, charts and repositories. It can be large, so write it outside the package directory:

```bash
zarf package create . --confirm -o "$WORK"
```

If you could not build it, or could not deploy it to a test cluster, say so clearly in your summary.

## Step 8: Tell the user what changes for people who deploy the package

Report these in your summary; they affect scripts and documentation outside the package:

- Deploy-time variables no longer exist. `zarf package deploy --set-variables` fails on a v1beta1 package, and `ZARF_VAR_*` environment variables and the `package.deploy.set` config key must be dropped. Deployers use `--set-values key.path=value`, `--values file.yaml`, or the `package.deploy.set_values` / `package.deploy.values` config keys.
- Former `group` choices are now made at create time with `--flavor`, producing one package per flavor.
- Former `yolo` packages need `--connected` at deploy time.
- Interactive variable prompts no longer exist. Required inputs should be enforced with a values schema.
- A v1beta1 package usually records a minimum Zarf version, and older CLIs refuse to deploy it. Check `build.versionRequirements` with `zarf package inspect definition` on the built package.
- List anything from step 3 or the verification diff that you could not confirm.
