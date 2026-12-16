# Contributing to Zarf

First off, thanks so much for wanting to help out! :tada:

This document describes the steps and requirements for contributing a bug fix or feature in a Pull Request to Zarf! If you have any questions about the process or the pull request you are working on feel free to reach out in the [Zarf OpenSSF Slack Channel](https://openssf.slack.com/archives/C07AKUMBDMJ). The doc also details a bit about the governance structure of the project.

## Developer Experience

Continuous Delivery is core to our development philosophy. Check out [https://minimumcd.org](https://minimumcd.org/) for a good baseline agreement on what that means.

Specifically:

- We do trunk-based development (`main`) with short-lived feature branches that originate from the trunk, get merged into the trunk, and are deleted after the merge
- We don't merge code into `main` that isn't releasable
- We perform automated testing on all changes before they get merged to `main`
- We create immutable release artifacts

### Pre-Commit Hooks and Linting

We use [pre-commit](https://pre-commit.com/) to manage our pre-commit hooks, which lint and format code before it's committed.

#### Prerequisites

- **Go** matching the version in the project go.mod, available on your `PATH`. Our pre-commit hooks invoke `golangci-lint` directly from your `PATH` rather than managing a Go environment (see [Supply-chain notes](#supply-chain-notes) below).
- **Python 3**, required by pre-commit itself and by several of our hooks.
- **pre-commit**, installed per the [pre-commit installation guide](https://pre-commit.com/#installation).

#### Setup

```bash
# install hooks into .git/hooks
pre-commit install

# install golangci-lint (used by the goimports and lint hooks)
go install github.com/golangci/golangci-lint/cmd/golangci-lint@latest
```

Every commit now runs the hooks; linting can also be invoked directly via `make lint-go`.

#### Supply-chain notes

`.pre-commit-config.yaml` is deliberately configured to reduce the attack surface of the contributor loop:

- **External hook repos are pinned by commit SHA**, with the original tag in a trailing comment. Git tags are mutable on the server side; pinning by SHA ensures a fresh `pre-commit install` or `pre-commit autoupdate` cannot silently pull a retargeted tag. This matches the SHA-pinning convention we already use for GitHub Actions.
- **Go-based hooks use `language: system`** so pre-commit invokes the `golangci-lint` already on your `PATH` rather than managing its own Go environment or fetching a toolchain from `go.dev`. This keeps lint/format behavior aligned with CI and avoids introducing a second trust root.

When upgrading a pinned hook, run `pre-commit autoupdate --freeze` — the `--freeze` flag writes the resolved commit SHA (rather than the tag) back into `rev:`. Update the trailing tag comment to match, so the config stays auditable.

### Go Version Policy

Zarf is consumed as a Go library, so the `go` directive in `go.mod` sets the minimum Go version every downstream consumer must use to build zarf.

- Keep the directive at the oldest currently-supported Go major version (see [Go's release policy](https://go.dev/doc/devel/release#policy)). Setting it higher forces every downstream consumer to upgrade alongside us.
- Bump the directive only when zarf code adopts a language feature or stdlib API that requires it. Transitive dependencies can also force a bump if they raise their own `go` directive above ours.
- Patch-version bumps are optional for library consumers (they patch via their own toolchain), but appropriate when fixes affect code paths zarf exercises, the shipped CLI binary, or trigger scanner/SBOM noise against the declared version.
- Reassess on each Go major release.

Bumping the directive raises the minimum for every consumer; call it out in the PR description and reference it in release notes.

### Contributing Guidelines

Zarf is a tool used within the United States Government and as such security is our highest priority. Contributors will require two (2) core team reviews (Maintainers/Reviewers) on a Pull Request before merge.

Zarf maintainers will require one (1) core team review before merge. See the [contributing ladder](https://github.com/zarf-dev/zarf/blob/main/CONTRIBUTOR_LADDER.md) for more information.

### Issue Guidelines

Issues primarily move through the following statuses: `triage` → `accepted` → `ready`. Issues begin in `triage`. A Maintainer or Reviewer can move an issue to `accepted` once its scope and value to the project are clear. Once prioritized and assigned, the issue moves to `ready`.

To help move an issue forward, from `triage` to `accepted`, ask clarifying questions or clear up undefined behavior.

When creating or scoping issues, do not use AI to generate project feedback or use cases. Feedback grounded in experience with the project is extremely helpful to maintainers, while AI output can create noise that distracts from higher priorities.

### Pull Request Requirements

A pull request must reference an issue with `ready` status on the project board and its assignee must be the PR author. Otherwise the PR will be closed.

Issues labeled `open-for-contribution` or `good-first-issue` are looking for contributors. Comment to request assignment to an issue.

### Developer Workflow

:key: == Required by automation

1. Find an issue and follow the [Pull Request Requirements](#pull-request-requirements).
    - Questions during implementation can be discussed in the issue or in the [Zarf OpenSSF Slack Channel](https://openssf.slack.com/archives/C07AKUMBDMJ).
1. :key: Set up your Git config to GPG sign all commits. [Here's some documentation on how to set it up](https://docs.github.com/en/authentication/managing-commit-signature-verification/signing-commits). You won't be able to merge your PR if you have any unverified commits.
1. In addition to signing your commits, you will also need to sign-off on commits stating you agree to the contribution terms.
   - This can be done by using `-s` with your git commit - adding "Signed-off-by" line automatically.
   - Example: `git commit -s -m "fix: add missing newline"`
1. Create a Draft Pull Request as soon as you can. We lean towards working in the open. Ensure there is a link to the issue you're working on.
   - :key: We follow the [conventional commits spec](https://www.conventionalcommits.org/en/v1.0.0/) with the [commitlint conventional config](https://github.com/conventional-changelog/commitlint/tree/master/%40commitlint/config-conventional) as extended types for PR titles.
1. :key: Automated tests will begin based on the paths you have edited in your Pull Request.
   > ⚠️ **NOTE:** _If you are an external third-party contributor, the pipelines won't run until a [CODEOWNER](https://github.com/zarf-dev/zarf/blob/main/CODEOWNERS) approves the pipeline run._
1. Once the review is complete and approved, a core member of the zarf project will merge your PR. If you are a contributor, two core members of the zarf project will be required to approve the PR.

## Testing

> A more comprehensive guide to testing can be found [here](https://docs.zarf.dev/contribute/testing).

Our E2E tests can be found in the `src/test` folder and follow the journey of someone as they would use the Zarf CLI. In CI these tests run against our currently supported cluster distros and are the primary way that Zarf code is tested.

Our unit tests can be found as `*_test.go` files inside the package that they are designed to test. These are also run in CI and are designed to test small functions with clear interfaces that would be difficult to test otherwise.

### CLI Dependency Policy

Run `bash hack/verify-cli-dependencies.sh` from the repository root to check the CLI's production dependency graph. CI runs this check in the Go-module validation job for pull requests.

Add unwanted package import paths to `hack/cli-dependency-denylist.txt`, with a comment explaining why they are excluded. An entry matches the exact package and its subpackages at a `/` boundary, including transitive imports.

This policy checks packages reachable from the CLI, not every module in `go.mod` or `vendor/`, test-only dependencies, or downstream SDK consumers.

## Documentation

The CLI docs (located at `site/src/content/docs/commands`), and [`zarf.schema.json`](https://github.com/zarf-dev/zarf/blob/main/zarf.schema.json) are autogenerated from `make docs-and-schema`. Run this make target locally to regenerate the schema and documentation each time you make a change to the CLI commands or the schema, otherwise CI will fail.

We do this so that there is a git commit signature from a person on the commit for better traceability, rather than a non-person entity (e.g. GitHub CI token).

## Examples

Zarf maintains a gallery of different examples to give users living documentation on real-life Zarf use cases.
Contributions are highly welcome. When adding an example, be sure to also add it to the [make target](https://github.com/zarf-dev/zarf/blob/main/Makefile#L152) `build-examples`.

## Zarf Enhancement Proposals (ZEP)

Zarf Enhancement Proposals (ZEP) provides a process to propose and document important decision points. Proposal topics includes large features, significant changes to the UX, and architecture re-designs requiring considerable effort. Anyone can create a ZEP by visiting the [zarf-dev/proposals repository](https://github.com/zarf-dev/proposals).

ZEPs replace Architecture Decision Records (ADRs) which are kept at the base of the Zarf repository for historical purposes.

## Governance

### Technical Steering Committee

The Technical Steering Committee (the "TSC") will be responsible for all technical oversight of the project. The TSC may elect a TSC Chair, who will preside over meetings of the TSC and will serve until their resignation or replacement by the TSC. Current members of the TSC include:

#### Austin Abro

Affiliation: Defense Unicorns
GitHub: @AustinAbro321

#### Brandt Keller

Affiliation: Defense Unicorns
GitHub: @brandtkeller

#### Danny Gershman

Affiliation: Radius Method
GitHub: @dgershman

#### Jeff McCoy (TSC Chair)

Affiliation: Defense Unicorns
GitHub: @jeff-mccoy

#### Wayne Starr

Affiliation: Defense Unicorns
GitHub: @Racer159
