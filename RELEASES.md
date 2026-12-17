# Zarf Release Process

This document provides guidance on how to create Zarf releases, address release issues, and other helpful tips.

This project uses [Release Please](https://github.com/googleapis/release-please) to automate release management and [goreleaser](https://github.com/goreleaser/goreleaser-action) for building and publishing release artifacts.

## How Releases Work

### Automated Releases (Release Please)

Release Please automatically:
1. Monitors commits to `main` and creates/updates a release PR with changelog entries
2. When the release PR is merged, it creates and pushes a version tag (e.g., `v0.71.0`)
3. The tag push triggers the existing release workflow ([`.github/workflows/release.yml`](.github/workflows/release.yml))

The release PR accumulates changes based on [Conventional Commits](https://www.conventionalcommits.org/):
- `feat:` commits trigger a minor version bump
- `fix:` commits trigger a patch version bump
- `feat!:` or `fix!:` (breaking changes) trigger a major version bump

### Manual Release Candidates

Release candidates are still created manually by pushing signed tags with an `-rcX` suffix. This allows testing the release process before cutting a final release.

## Release Cadence

The zarf release cadence aims to happen every 2 weeks at a minimum. Final scheduling is determined by the team once any release goals are met, ideally keeping to about a 1–2 week timeline between releases.

## Release Candidates

When there have been changes that could potentially impact the release process — such as updates to goreleaser, changes to GitHub runners, major testing updates, significant shifts in Zarf artifact size, or new artifacts being released — it is recommended to cut a Release Candidate (RC) first. To evaluate the criticality of a Release Candidate - perform the following:
- Review all changed files since the last tag
  - In the command-line: `git diff -stat <prev-tag>..origin/main` and then review specific files with `git diff <prev-tag>..origin/main -- path/to/file`
  - In the browser: `https://github.com/zarf-dev/zarf/compare/<prev-tag>...main`
- Check for changes to known areas of CI/Release failure
  - `goreleaser` updates
  - Testing structure refactor
  - Known brittle or flaky tests
- Review any changes to the GitHub Runners
  - [runner images](https://github.com/actions/runner-images)

Tag the candidate with a suffix of the form `-rcX` and push it:

```bash
# Example RC tag
git tag -sa v0.50.0-rc1 -m "v0.50.0-rc1"
git push origin v0.50.0-rc1
```

The `.goreleaser.yaml` configuration will automatically mark `-rc` tags as prereleases in GitHub:

```yaml
release:
  prerelease: auto
```

Once the prerelease artifacts are published, a Homebrew Tap PR is created. It is at the team's discretion whether to merge or close this PR to prevent publishing to brew users until the final release is ready.

## Release Checklist

### Standard Releases (via Release Please)

* [ ] Refresh the embedded Sigstore TrustedRoot used for keyless verification (see [Embedded TrustedRoot](#embedded-trustedroot))
* [ ] Review and merge the open Release Please PR
* [ ] The tag is automatically created and pushed, triggering the release workflow
* [ ] Review the GitHub release:
  * [ ] Add a summary of release updates and any required documentation around updates or breaking changes
* [ ] Ensure goreleaser workflows execute successfully and review the release assets
* [ ] Review, approve, and merge the [homebrew-tap](https://github.com/zarf-dev/homebrew-tap) PR for the zarf release

### Embedded TrustedRoot

Zarf binaries embed a Sigstore TrustedRoot JSON used by `zarf package verify` for keyless verification when `--trusted-root` is not supplied. The TUF-fetched copy is committed at `src/pkg/signing/embedded_trusted_root.json` and must be refreshed before each release so binaries ship with current Sigstore trust material.

```bash
make build
hack/refresh-trusted-root.sh
git add src/pkg/signing/embedded_trusted_root.json
git commit -m "chore: refresh embedded trusted root"
```

The script wraps `zarf tools trusted-root create --with-default-services`, which reaches `tuf-repo-cdn.sigstore.dev` and writes the verified TrustedRoot to the embed path. Users who run their own Sigstore infrastructure can bypass the embedded copy at runtime via `zarf package verify --trusted-root /path/to/custom.json`.

After refreshing, verify the output before committing:

```bash
# Confirm the file is valid, non-empty JSON containing expected Sigstore CA entries
jq '.certificateAuthorities | length' src/pkg/signing/embedded_trusted_root.json
jq '.tlogs | length' src/pkg/signing/embedded_trusted_root.json

# Optionally round-trip a keyless verify against the new root to confirm it functions
zarf package verify <package.tar.zst> --trusted-root src/pkg/signing/embedded_trusted_root.json \
  --certificate-identity <identity> --certificate-oidc-issuer <issuer>
```

If the refresh fails (network unavailable, TUF root mismatch), do not commit the file. The previous committed version remains valid until the next successful refresh.

### Verifying the Init Package

Each init package schema is signed with keyless Sigstore signing by a different workflow. Verify the published package by its OCI reference with the identity of the workflow that signed it. Add `-a arm64` for the arm64 package.

**v1beta1** (fetched by default by `zarf init` and `zarf tools download-init`), signed by `publish-v1beta1-init-package.yml`:
```bash
zarf package verify oci://ghcr.io/zarf-dev/packages/v1beta1/init:vX.Y.Z \
  --certificate-identity "https://github.com/zarf-dev/zarf/.github/workflows/publish-v1beta1-init-package.yml@refs/tags/vX.Y.Z" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com"
```

**v1alpha1** (attached to the GitHub release, fetched with `zarf tools download-init --api-version v1alpha1`), signed by `release.yml`:
```bash
zarf package verify oci://ghcr.io/zarf-dev/packages/init:vX.Y.Z \
  --certificate-identity "https://github.com/zarf-dev/zarf/.github/workflows/release.yml@refs/tags/vX.Y.Z" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com"
```

For a nightly build, use the nightly tag with `--certificate-identity-regexp` and the workflow ref `@refs/heads/`: `publish-v1beta1-init-package.yml` for v1beta1, `nightly-release.yaml` for v1alpha1. See [package signing](https://docs.zarf.dev/ref/package-signing/) for how keyless verification works.

### Manual Releases (if needed)

For cases where you need to manually create a release (e.g., release candidates):

* [ ] Review open [Pull Requests](https://github.com/zarf-dev/zarf/pulls)
* [ ] Cut the new release by tagging and pushing:

  ```bash
  git tag -sa vX.Y.Z -m "vX.Y.Z"
  git push origin vX.Y.Z
  ```
* [ ] Update `.release-please-manifest.json` to reflect the new version
* [ ] Review the GitHub release:
  * [ ] Add a summary of release updates and any required documentation around updates or breaking changes
* [ ] Ensure goreleaser workflows execute successfully and review the release assets
* [ ] Review, approve, and merge the [homebrew-tap](https://github.com/zarf-dev/homebrew-tap) PR for the zarf release

## Release Issues

### A release is "broken" and should not be used

Rather than removing a broken release, mark it in the release notes and cut a new release that fixes the issue(s).

* **Manual approach:**

  1. Find the impacted release on GitHub
  2. Edit the release notes and add this warning at the top:

     ```md
     >[!WARNING]
     >PLEASE USE A NEWER VERSION (there are known issues with this release)
     ```
  3. Create and publish a new release to address the issues
