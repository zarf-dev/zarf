---
name: zarf-change-package-schema
description: Guides a change to the Zarf package definition schema inside the Zarf source repository - adding, renaming, removing or changing the meaning of a field in the zarf.dev/v1beta1 or zarf.dev/v1alpha1 package types or the ZarfComponentConfig type. Use this skill when a Zarf contributor asks to add a field or option to zarf.yaml, change a field's default or validation, or when a change touches the Go types under src/api. Covers the conversion layer, round-trip tests, validation, import merging, version requirements, generated schema and docs. Do not use it for writing or migrating a user's zarf.yaml.
compatibility: Only applies inside a checkout of the zarf-dev/zarf Go repository. Requires Go and make.
metadata:
  audience: zarf-contributors
---

# Change the Zarf package schema

A field in `zarf.yaml` exists in several places at once. Changing one and missing another produces a field that parses but is silently dropped, or a package that newer and older CLIs read differently. This skill is the checklist.

Paths below are directories and file roles, not exact locations. Find the precise spot by searching for a neighbouring field name, for example `grep -rn "SkipWait" src/`.

## How the schema is layered

| Layer             | Location                                                    | Role                                                                                                             |
| ----------------- | ----------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| Wire types        | `src/api/v1alpha1/`, `src/api/v1beta1/`                     | The exact YAML shape of each API version. Public. Field comments become schema descriptions.                     |
| Operational model | `src/api/` (package `api`)                                  | One version-neutral model that all package operations use.                                                       |
| Converters        | `src/internal/api/v1alpha1/`, `src/internal/api/v1beta1/`   | Wire type to operational model and back. Usually a pair of functions per type; small types are converted inline. |
| Public conversion | `src/api/convert/`                                          | Thin wrappers, including direct v1alpha1 to v1beta1.                                                             |
| Validation        | The `validate.go` beside each converter, and `src/api/`     | Semantic rules the JSON schema cannot express.                                                                   |
| Generated schema  | `src/pkg/schema/`, copied to `zarf.schema.json` at the root | Reflected from the wire types. Never edited by hand.                                                             |

Two facts drive most of the rules that follow:

1. **Create, deploy and remove code reads only the operational model.** A wire field that the converter does not copy does nothing at runtime.
2. **Load-time code works on the v1beta1 wire types, before conversion.** That covers schema and semantic validation, lint, import merging, path rebasing, remote-component checks and component publishing. A new field usually has to be handled in both worlds.
3. **A built v1beta1 package stores two definitions.** Its `zarf.yaml` holds a v1alpha1 rendering followed by a `---` separator and the v1beta1 definition. That fallback is how new packages remain deployable by old CLIs, and it is why a v1beta1-only behaviour may need a version requirement.

There are therefore two kinds of older CLI to reason about:

- **Pre-v1beta1 CLIs** read the v1alpha1 fallback document. A field with no v1alpha1 equivalent is simply absent for them.
- **v1beta1-aware CLIs older than your change** read the v1beta1 document and silently ignore a key they do not know. This applies even when the field is also mapped into v1alpha1.

## Step 1: Classify the change

Decide which of these it is before editing. If you cannot tell, ask.

| Change                                                         | Compatibility consequence                                                                                                    |
| -------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| New optional field, both kinds of old CLI can safely ignore it | None. No version requirement.                                                                                                |
| New field whose absence changes deploy behaviour on an old CLI | Needs a version requirement (step 6).                                                                                        |
| New default or new meaning for an existing field               | Breaking for existing definitions. Needs maintainer agreement, a version requirement, and migration guidance.                |
| Rename or removal in v1beta1                                   | Breaking. Existing v1beta1 definitions stop validating. Needs maintainer agreement and a documented breaking change.         |
| Anything in v1alpha1                                           | v1alpha1 is deprecated. Add nothing new there unless the maintainer asks for it. Never remove: old packages must still load. |

The repository rule is compatibility in both directions: packages built by older CLIs must deploy with newer CLIs, and packages built by newer CLIs should deploy with older CLIs. An exception needs a version requirement or a documented breaking change.

## Step 2: Edit the wire type

In `src/api/v1beta1/` (and `src/api/v1alpha1/` only if agreed):

```go
type Manifest struct {
	// ...
	// Example describes what the field does. This sentence becomes the schema description.
	Example string `json:"example,omitempty"`
}
```

- The JSON tag is the YAML key. Use `omitempty`, or `omitzero` for structs, unless the field is required.
- Constrain values with `jsonschema` tags, for example `jsonschema:"enum=a,enum=b,default=a"` or `jsonschema:"pattern=^[a-z]+$"`.
- Write the comment for a package author, not for a Go reader.
- New Go files need the SPDX licence header used by the neighbouring files.
- `Component` embeds `ComponentSpec`, and `ComponentConfig` uses the same `ComponentSpec`. A field that should exist in both a package component and a component config belongs in `ComponentSpec`. A field that only makes sense on the package side (like `optional` or `selector`) belongs on `Component`.

Regenerate the embedded schema straight away:

```bash
go generate ./src/pkg/schema
```

The generated schemas forbid unknown keys and are compiled into the binary, so until this is run any test, fixture or command that loads a definition using the new field fails with the unhelpful message `linting error found 1 instance(s)`.

## Step 3: Add it to the operational model

Add the equivalent field to the matching type in package `api` under `src/api/`. Use the form that is easiest for runtime code, which is not always the wire form. A wire-level boolean that is inverted between API versions, for example, is stored once in the model.

Fields that exist only for one deprecated API version carry a `// Deprecated:` comment in the model.

## Step 4: Convert in both directions

In `src/internal/api/v1beta1/` most types have a `...ToGeneric` and a `...FromGeneric` function; smaller types are converted inline in the component converter. Search for a sibling field and update both directions:

```go
func manifestToGeneric(m v1beta1.Manifest) api.Manifest {
	return api.Manifest{
		// ...
		Example: m.Example,
	}
}

func manifestFromGeneric(m api.Manifest) v1beta1.Manifest {
	return v1beta1.Manifest{
		// ...
		Example: m.Example,
	}
}
```

Then decide what the v1alpha1 converter in `src/internal/api/v1alpha1/` does with the model field:

- **v1alpha1 has an equivalent field:** map it in both directions.
- **v1alpha1 has no equivalent:** leave it out of the v1alpha1 output. The fallback document in built packages will not carry it.

Either way, step 6 asks whether an old CLI ignoring the field is safe.

If `zarf dev upgrade` must refuse or rewrite something related to the change, update the removed-field checks in the `dev upgrade` command under `src/cmd/`.

## Step 5: Update everything that enumerates fields

These places list fields explicitly and will not pick up a new one by themselves.

**No test, lint or schema check fails when one of these is missed.** The round-trip tests cover converters only. For each kind of thing your field is (a local path, a boolean, a list, a namespace, an image reference), grep a sibling field of the same kind across `src/`, excluding `_test.go`, and account for every hit. Add a test for each row you touch.

| Concern                               | Where to look                                                                                                | Needed when                                                                                                                 |
| ------------------------------------- | ------------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------- |
| Semantic validation                   | `validate.go` in `src/internal/api/v1beta1/`                                                                 | The field has rules beyond type and enum: mutual exclusion, required-with, uniqueness.                                      |
| Import merging                        | The v1beta1 import merge code in `src/pkg/packager/load/`                                                    | The field is in `ComponentSpec`. Decide: importer overrides, appends, or OR for booleans.                                   |
| Relative path rebasing                | The path-fixing function beside the merge code                                                               | The field holds a local file path.                                                                                          |
| **Remote component path validation**  | The function in `src/pkg/packager/load/` that checks a fetched component's paths against its artifact layers | The field holds a local file path. **Security boundary:** omitting it lets a remote component read files on the build host. |
| Published component resources         | The resource normalizer in `src/pkg/component/`                                                              | The field references a local file that must travel with a published component.                                              |
| Package assembly                      | `src/pkg/packager/assemble/`                                                                                 | The field names a file or artefact that must be copied into the built package.                                              |
| Model helper methods                  | Methods on the model types in `src/api/` (namespace override, image listing and removal, cluster-required)   | The field carries a namespace, an image, or a resource that needs a cluster.                                                |
| Inspect, schema generation, preflight | `src/pkg/packager/` (inspect, generate-schema and values-preflight code)                                     | The field affects chart values or what is rendered.                                                                         |
| Lint rules                            | `src/pkg/lint/`                                                                                              | There is a recommended practice worth a warning.                                                                            |
| Runtime behaviour                     | `src/pkg/packager/` and `src/internal/packager/`                                                             | Always, unless the field is purely descriptive. Grep a sibling field to find the call sites.                                |
| Test path helpers                     | The path helper in `src/test/testutil/`                                                                      | The field holds a local file path.                                                                                          |

If a v1alpha1 addition was agreed, note that v1alpha1 has its own separate import merge, path-fixing and skeleton code in the same `load` package.

Runtime code that must behave differently per API version checks the package's API version explicitly. Keep such branches rare and comment why.

Validation errors outside `src/cmd` must describe the configuration in API-neutral terms: name the YAML field, not a CLI flag.

## Step 6: Decide on a version requirement

A built package records minimum CLI versions in `build.versionRequirements`. The function that collects them lives in `src/pkg/packager/assemble/` (search for `VersionRequirement`).

Add an entry when an older CLI would deploy the package **incorrectly without failing**. Ask the question for both kinds of older CLI described at the top: one reading the v1alpha1 fallback without the field, and a v1beta1-aware one ignoring the unknown key.

```go
if usesExample {
	reqs = append(reqs, api.VersionRequirement{
		Version: "vX.Y.Z", // the release that will first contain this change
		Reason:  "This package uses manifest example which requires vX.Y.Z+",
	})
}
```

- Detect usage from the package contents, so packages that do not use the feature stay deployable by old CLIs.
- Do not add one for a field old CLIs can ignore harmlessly.
- Ask the maintainer for the release version instead of guessing it.
- Existing requirements for v1beta1-only behaviour are gated on the package's API version. Follow that pattern.
- Add a case to the assemble tests for the new requirement.
- Published component configs carry their own `publishData.versionRequirements`, which importers enforce, but publishing does not compute feature requirements the way package assembly does. If the field matters for published components, raise that with the maintainer.

## Step 7: Tests

Round-trip tests live beside each converter (`roundtrip_test.go`).

- The **fuzz** tests populate every wire field by reflection. A field you forgot to convert fails them with a diff showing the value becoming empty. Run it early, but remember it covers converters only, not step 5.

  The failure output is large. Filter it: `go test ./src/internal/api/v1beta1/ -run RoundTrip -count=1 2>&1 | grep -E '^\s+[-+]\s'`
- The **explicit** round-trip test builds one fully populated package by hand. Add your field to it.
- A v1beta1 field with no v1alpha1 equivalent fails the v1beta1-through-v1alpha1 fuzz test even when the converters are correct. That is expected. A field that genuinely cannot survive that trip is added to the documented exclusion list in the same test file, with a one-line reason in the comment above it. An exclusion without a reason will be questioned in review.

Also add:

- Table cases in the `validate_test.go` beside any validation you added.
- Merge, path-rebasing and remote-validation tests beside the import code if you changed it.
- A numbered journey under `src/test/e2e/` for a user-visible behaviour, with its fixture package under `src/test/packages/`. Avoid needing a cluster unless the behaviour is deploy-time.

Use `testify` assertions and `TestThing_condition` names. When removing a field, delete its tests; do not add tests that only prove it is gone.

## Step 8: Regenerate and document

```bash
make docs-and-schema
```

This regenerates every JSON schema in `src/pkg/schema/`, the root `zarf.schema.json` copy, and the CLI reference docs. It needs `yq` on the path.

- Include every regenerated file in the change. Check `git status` yourself: CI compares only some of them, and a change limited to the component-config types is not caught at all.
- `go test ./src/pkg/schema/...` does not detect a stale schema.
- Never hand-edit any JSON file under `src/pkg/schema/` or the root `zarf.schema.json`.

Then update the prose under `site/src/content/docs/`:

- The reference page for the area (`ref/components.mdx`, `ref/actions.mdx`, `ref/package-values.mdx`, ...). Field tables there are rendered from the schema, but examples and explanations are not. A new top-level component field also needs its own `<Properties>` entry in `ref/components.mdx`, which lists component fields explicitly; nested fields appear automatically.
- `best-practices/v1alpha1-to-v1beta1.mdx` when the change affects how a v1alpha1 field maps to v1beta1.
- An example under `examples/` when a new capability deserves one.
- The other skills under `.agents/skills/` that document package fields, if present. They list individual fields and will drift otherwise.

## Step 9: Verify

```bash
go test ./src/api/... ./src/internal/api/... -count=1
go test ./src/pkg/packager/load/... ./src/pkg/packager/assemble/... ./src/pkg/component/... -count=1
go test ./src/pkg/lint/... ./src/pkg/schema/... -count=1
make lint-go
make test-unit-quick
```

Never run `go test ./src/...` for unit tests; it starts the full end-to-end suite. Run one end-to-end journey at a time:

```bash
go test ./src/test/e2e/ -v -run TestName -count=1 -failfast
```

Then exercise the field for real with a throwaway definition:

```bash
make build
./build/zarf dev lint path/to/test-package
./build/zarf dev inspect definition path/to/test-package --no-color
```

The binary name under `build/` depends on the host platform (for example `zarf-mac-apple` on Apple silicon).

Confirm the field appears in the inspected definition. If it is missing there, a converter is not copying it or, for an imported component, the merge code is dropping it.

## Step 10: Hand off

Humans own commits, issues and pull requests in this repository. Do not create them. Give the author:

- which classification from step 1 applies, and why;
- whether a version requirement was added, the version used, and who confirmed it;
- any round-trip exclusion added and its reason;
- which rows of the step 5 table applied, and what you did for each;
- the impact on existing packages, and migration guidance if the change is breaking;
- which tests you ran and their results, and anything not run (for example cluster-dependent journeys).
