# Isolate ORAS from the Zarf SDK

Make ORAS a private implementation dependency behind one internal OCI adapter. Establish the boundary on ORAS v2, then upgrade the adapter to v3 in a separate change. An SDK caller that has migrated to the Zarf API should be able to publish, pull, and supply registry credentials across that upgrade without changing its Go code.

Jump to the [open questions](#open-questions) at the bottom of this plan.

## Where the dependency reaches callers

- [x] `component.PublishTo` takes and returns `oci.Reference`. The CLI uses it, and `component.Publish` remains available as a deprecated wrapper. [Component publishing](src/pkg/component/publish.go)
- [x] Component publishing resolves, uploads, and tags through the internal repository adapter. `OrasRemote.Repo()` and `oci.UpdateIndexWithDescriptor` remain available as deprecated APIs. `zoci.Remote` still promotes `Repo()` for legacy callers. [Component publishing](src/pkg/component/publish.go) · [Index updates](src/internal/ocitransport/index.go) · [Legacy remote](src/pkg/oci/common.go)
- [x] `OrasRemote.PullLayersToDir` takes a directory, selected descriptors, and concurrency. Package pulls use it directly, and skeleton imports stream individual blobs into their cache. `CopyToTarget` and `GetDefaultCopyOpts` remain available as deprecated methods. [Directory pulls](src/pkg/oci/pull.go) · [Package pulls](src/pkg/zoci/pull.go) · [Internal transfers](src/internal/ocitransport/transfer.go)
- [ ] `oci.WithRetryPolicy` accepts `retry.Policy`. [Retry policy](src/pkg/oci/common.go)
- [ ] `oci/cache.New` accepts `oras.ReadOnlyTarget` and `content.Storage`, and returns `oras.ReadOnlyTarget`. [Cache constructor](src/pkg/oci/cache/cache.go)
- [x] Zarf constructs Docker-authenticated registry clients internally. `images.NewAuthClientFromDocker` remains available as a deprecated wrapper. [Legacy image authentication](src/pkg/images/common.go) · [Internal authentication](src/internal/ocitransport/credentials.go)
- [x] `images.GetCosignArtifacts` looks up a batch of images and manages registry authentication internally. `utils.GetCosignArtifacts` remains available as a deprecated wrapper. [Image lookup](src/pkg/images/cosign.go) · [Legacy API](src/pkg/utils/oci_artifacts.go)
- [x] Image, package, and component transfers use the internal OCI progress helpers. The `images` progress APIs remain available as deprecated aliases and wrappers. [Legacy progress APIs](src/pkg/images/progress.go) · [Internal progress](src/internal/ocitransport/progress.go)

The importable `src/test/testutil` package exposes `*remote.Repository` through `NewRepo` and its registry push helpers. Step 4 allows direct ORAS use in test fixtures. [Registry test helpers](src/test/testutil/ociregistry.go)

Some coupling is behavioral. Package layout exposes an ORAS error sentinel through methods that already use standard Go and OCI types. Package index updates mutate the tag on the underlying repository and clear the cached root. [Package layout](src/pkg/packager/layout/oci.go) · [Package index updates](src/pkg/oci/push.go)

## Proposed architecture

| Layer | Responsibility |
| --- | --- |
| `src/pkg/oci` | Own the small set of types SDK callers need, including a reference, registry credentials and a provider, and error categories such as `ErrNotFound`. Use OCI image-spec types for descriptors, manifests, and platforms. Use standard Go types for streams and HTTP customization. |
| `src/internal/ocitransport` | Own the ORAS-backed repository and store handles, Docker credential integration, HTTP retries and resumable reads, graph copy, content verification, and transfer progress. Translate errors at the adapter boundary so callers can use `errors.Is`. Introduce small interfaces where a caller needs a capability such as fetching a descriptor. |
| `zoci`, `packager`, `component`, and `images` | Own workflow policy, including package layer selection and file restoration, platform and tag rules, component signing order, and image fallback. Store adapter handles in named private fields so transport methods stay out of the SDK method set. |

Model repository identity independently of artifact selection. A handle identifies a registry and repository. Resolve, copy, and tag operations take the selector they need. Settle how Zarf parses and formats tag-plus-digest references, handles registry aliases, and accepts registry-only publish destinations. Translate the Zarf credential provider to the backend inside the adapter.

This addresses concrete upgrade risks. ORAS v3 moves shared connection settings onto the registry, requires repository constructors to receive a repository-only reference, and supplies a resource to credential callbacks. Changes to retry defaults and file-store annotations also need behavior checks even after the Go API is insulated. [ORAS v3 migration guide](https://github.com/oras-project/oras-go/blob/v3.0.0/MIGRATION_GUIDE.md)

## Implementation sequence

1. **Start with package publish and copy on v2.** Introduce the Zarf reference contract and migrate one complete workflow onto the adapter. Preserve copy-by-digest, destination tag overrides, and per-architecture index updates. This exercises reference handling, registry setup, graph transfer, and tag publication before the adapter grows.
2. **Move the remaining workflows onto the adapter.** Migrate package pulls and component imports, component publishing, then image transfers, artifact discovery, registry listing, Helm reference parsing, and agent lookups. Keep package layout responsible for artifact contents and preserve deterministic output, verified reads, selective pulls, and duplicate layer restoration. Keep component publication ordered as immutable upload, signing, then tagging.
3. **Give existing SDK callers a migration path.** Ship Zarf-native replacements for affected publish and client APIs while v2 is in use. Deprecate the existing Go entry points and forward where their contracts allow it. Keep raw accessors such as `Repo()` available on the legacy surface through the deprecation window. Record the replacement, announcing release, and earliest removal release in Go documentation and release notes. The current policy requires retention through at least three subsequent minor releases. [Deprecation and compatibility policy](DEPRECATION_POLICY.md#deprecation-lifecycle)
4. **Enforce the boundary and upgrade the adapter.** Restrict production imports of both ORAS module paths to the adapter, with explicit temporary exceptions for legacy SDK code. Let test fixtures use ORAS directly where useful. Check public signatures, exported fields, type aliases, and promoted methods for leaks on the new SDK surface. Run the same external SDK consumer and registry behavior tests against the v2 and v3 implementations.

## Verification

- Reuse the registry-backed tests for deterministic publishing, digest and tag copies, selective pulls, component signing failure, and retry recovery. Keep coverage for Docker credentials, caller-provided credentials and transports, plain HTTP negotiation, and multi-platform image copies.
- Add a small external consumer example that publishes and pulls, supplies credentials, and checks a stable error category using only Zarf, OCI image-spec, and standard Go APIs. Compile the same consumer before and after the adapter upgrade.
- Exercise package interoperability in both directions with the pre-upgrade and upgraded CLIs. Include signed and multi-platform artifacts and a deterministic fixture that can detect changes to manifest bytes and digests. Handle any intentional format change under the compatibility policy. [Deprecation and compatibility policy](DEPRECATION_POLICY.md#compatibility-directions)

## Open questions

1. **Release timing.** Which release should announce the SDK deprecations? If the v3 upgrade needs to ship before the removal window closes, are we willing to carry v2 for the deprecated raw client APIs while the new adapter uses v3? My default is to land and announce the boundary on v2 first, then decide from the release schedule.
  - don't worry about this
2. **Low-level SDK hooks.** Which integrations depend on supplying their own copy targets, cache stores, retry policies, or verified readers? I would use known consumer workflows to decide which need Zarf-native replacements and how narrow those replacements can be.
  - For now assume that only Zarf is calling the oci package but others are calling the zoci package
3. **Reference and credential identity.** Should the new reference preserve both a tag and digest for round trips, with the digest taking precedence for reads? Should credential providers receive repository context, or is a documented canonical registry identity enough for known integrations? I would keep existing CLI formatting and credential lookup behavior during the migration.
  - Behavior should sta the same here
4. **Artifact identity.** Which workflows depend on identical manifest digests across CLI versions, beyond digest verification and package interoperability? I would require the boundary refactor to preserve bytes for fixed inputs and assess any digest changes separately during the v3 upgrade.
  - I think identical manifest digests across versions doesn't really matter
5. **ORAS v3 defaults.** Which changes in token flow, native credential-store discovery, or retry timing should Zarf adopt? I would preserve the v2 behavior where practical for the adapter upgrade and evaluate each new default on its own merits.
  - So long as it isn't an obvious breaking with large user impacts, just a better default especially if a user isn't expcility setting it, then just keep it


## What I'd change (ignore for now)

1. Major · 100% — Fix the destination contract before shipping CopyFrom. If the destination remote points to :release and the source points to :candidate, CopyFrom with zero options writes :candidate. The CLI avoids this by passing the destination selector again in opts.Tag. The low-level API also lets the source and destination specify different platforms, so it can index an amd64 manifest as arm64. Give the new API one validated destination tag and derive or validate the publishing platform from the artifact. Preserve source-tag fallback in the legacy wrapper. CopyFrom (src/pkg/zoci/copier.go:24) · CLI-facing copy (src/pkg/packager/publish.go:95)
2. Major · 100% — Finish the package read path before treating the SDK as insulated. PackageRemote handles publish and copy. Pull and component imports still construct Remote, which embeds *oci.OrasRemote. The new client also lacks the existing cache and custom HTTP transport options. I'd route both APIs through a common implementation and keep raw ORAS access in the compatibility wrapper. Apply the same boundary to behavior. Resolution translates ErrNotFound, blob reads can return the ORAS error directly, and skeleton imports match ORAS error text to detect a missing platform. PackageRemote (src/pkg/zoci/package_remote.go:21) · Package pull (src/pkg/packager/pull.go:125) · Blob fetch (src/pkg/oci/fetch.go:67) · Skeleton import (src/pkg/packager/load/import.go:124)
3. Major · 99% — Make selective pull a package operation. The existing pull can resolve a mutable tag again after selecting layers. The working-tree CopyLayers keeps that behavior and exposes ORAS-shaped source and target interfaces. Underneath, ORAS can skip an entire subtree when the target already has its root, which is a poor contract for copying a selection into a partial store. I'd pin the package manifest and stream the selected, verified descriptors to paths chosen by Zarf. That also makes it explicit that two filenames can share one digest and both need to be restored. Pull orchestration (src/pkg/packager/pull.go:135) · Working-tree copy helper (src/pkg/oci/pull.go:37) · ORAS traversal (/home/austin/go/pkg/mod/oras.land/oras-go/v2@v2.6.2/copy.go:229)
4. Minor · 98% — Keep artifact policy with the workflow. Package index updates live in ocipackage, while component index updates live in the transport adapter. Both workflows should own their index contents, platform matching, and when a tag becomes visible. The adapter can provide the same verified read and digest or tag write primitives for both. That preserves the different package and component publication rules without teaching the transport about either. Package index (src/internal/ocipackage/index.go:16) · Component index update (src/internal/ocitransport/index.go:18)
