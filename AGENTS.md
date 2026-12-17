# Repository Guidelines

## Project Structure & Module Organization

Zarf is a Go CLI (`main.go`, `go.mod`). Application code under `src/`. Unit tests stay alongside code; E2E and integration suites live in `src/test/`. Production support packages in `packages/`, Examples in `examples/`; Astro docs are in `site/`. Do not edit `vendor/` by hand.

## Build, Test, and Development Commands

- `make build` tidies, vendors, and builds the CLI.
- `make test-unit` runs tests with race detection and atomic coverage; `make test-unit-quick` skips both. Never run `go test .src/...` for unit tests as this will run the full e2e suite.
- `make lint-go` runs configured `golangci-lint` checks.
- During development, run the focused journey for quick feedback: `go test ./src/test/e2e/ -v -run TestName -count=1 -failfast`. `make test-e2e` is permitted as a final check when reasonable.
- Cluster-dependent E2E tests need a reachable `kubectl` context; validate it with `kubectl cluster-info`. For isolation, create `kind create cluster --name zarf-e2e-$(id -un)` and delete it after testing. Some tests also require a Zarf-initialized cluster.
- `make docs-and-schema` regenerates CLI reference docs and `zarf.schema.json`. Run it after changing commands or schema types.
- In `site/`, use `npm ci`, then `npm run dev`, `npm run check`, or `npm run build`.

## Coding Style & Naming Conventions

Write idiomatic Go; `golangci-lint fmt` applies `gofmt` and `goimports`. Keep packages and files lowercase and descriptive; use `PascalCase` for exported identifiers and `camelCase` otherwise. New Go files need the SPDX header. Keep comments concise and focused on intent, not a restatement of code. Handle errors and justify every `//nolint:<linter>` comment.

Keep CLI-specific validation and flag names in `src/cmd`. Validation errors outside of `src/cmd` should describe configuration options in API-neutral terms.

When removing functionality, delete its obsolete tests and do not add tests solely to prove the removed behavior is absent or rejected; test the remaining supported behavior.

Install hooks with `pre-commit install`; they enforce formatting, linting, credentials checks, and generated schema/docs consistency.

## Testing Guidelines

Add package-local tests for behavior changes, with `TestThing` / `TestThing_condition` names and table cases where useful. Use `testify` assertions. Add or update a numbered `src/test/e2e/` journey for new user-visible CLI features; avoid cluster requirements unless needed.

## Version Compatibility

Preserve package compatibility in both directions: packages created by older CLIs must deploy with newer CLIs, and packages created by newer CLIs should deploy with older CLIs. Exceptions require a `VersionRequirement` minimum version or a documented breaking change; include its impact and migration guidance in the handoff.

## Contribution Policy

Before drafting an issue or starting implementation on a pull request, enforce these checks:

1. **Read the guidelines:** Check the request against [CONTRIBUTING.md](CONTRIBUTING.md#issue-guidelines).
2. **New issues:** Confirm the bug or use case comes from the user's actual experience with the project. Do not scan, audit, or fuzz the codebase to find unreported bugs, edge cases, or enhancement ideas unless the user provides a specific error message, stack trace, or failing workflow they already encountered.
3. **Pull requests:** Verify that a linked issue exists, is marked `ready` on the project board, and is assigned to the intended PR author.
4. **Unmet PR requirements:** If a PR requirement is unmet or unverifiable, explain what needs to happen and pause. If the user explicitly asks to proceed anyway, continue locally and flag the unmet requirement in the handoff. Wait until all PR requirements are verified and met before proceeding to what is permited in the [Human Handoff](#human-handoff).
5. **Unmet issue requirements:** If firsthand context is missing, ask what the user tried and what happened before drafting. Never invent, extrapolate, or fabricate bug reports, reproduction steps, or accounts of using Zarf, even if the user explicitly asks to bypass this rule.

## Human Handoff

Human handoff is the process where agents provide all necessary context and materials to humans for final actions on commits, issues, and pull requests.
This is allowed only if the [contribution policy](#contribution-policy) has been followed and all requirements are met.
To be clear, humans own commits, issues, and pull requests. Agents may prepare changes, drafts, and handoff material, but must not author or create them. Give the human author factual context on the change, user impact, tests, and follow-up; it informs their own response, not copy-and-paste submission text.
