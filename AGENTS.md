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

## Logging

Help operators follow the work, know whether it succeeded and understand what failed.

- Configure the CLI logger once per invocation and carry it in the command context through terminal error reporting. Use Zarf's fixed default logger for startup and library callers that need a fallback. Pass alternate backends through the logger's shared handler setup so lifecycle and duration formatting stay consistent.
- Use the Zarf logger package for logger construction, levels and attributes. Keep `log/slog` imports and handler setup inside the logger package. Build dynamic field lists with typed logger attributes. Configure each logger through constructor options. Use the options constructor in new code and retain deprecated SDK entry points for the deprecation window.
- Use `info` for selected starts, successful completions and intentional skips of bounded work with a clear target and an outcome the operator needs to know. Give a reason for each skip. Show the current image position against the original batch total at `info`. Report periodic byte progress for slow image transfers. Show starts and successful completions of deployment wait actions at `info` with the same verification label and a typed event attribute. Log command actions using the declared command or description, and avoid logging expanded commands or duplicating streamed output.
- Use `debug` for internal steps, including routine file copies, command actions, polling and retries. For cluster waits, include declared target fields, discovered resource details and the condition type. For network waits, use the action description when supplied, the declared protocol and the expected HTTP status. Keep expanded wait arguments and raw condition expressions out of debug logs. Use the logger to replace error text that may expose expanded action inputs with a safe message. Report a failed cleanup hook with its operation context and a safe diagnostic. Identify HTTP wait failures by scheme, host, and port when available. Pass the full URL and returned error to the logger for cleanup. Omit user info, paths, queries, and fragments from the result, and preserve the original error for programmatic inspection. Add a `phase` attribute to the enclosing operation's context for internal work. Adding context emits no event. Report completion after all required work, checks and hooks succeed. If readiness checks are disabled, record that in the deployment's completion fields.
- Use `warn` for unexpected recovery, degraded behavior or a separate cleanup failure. Preserve operation and phase context when returning errors, along with `errors.Is` and `errors.As` behavior. Report the terminal error once at `error` after recovery work. For Zarf commands, report returned errors at the executable entry point before exiting.
- Define each operation in the package that owns the work. Describe it with an operation name (`Name: "<operation name>"`), target kind (`Scope: "<target kind>"`) and stable human-readable label (`Message: "<verb-first label>"`). Put target identities and counts in attributes. Use plural scopes for batches, even when the count is one.
- Bind the operation and its target attributes to the logging context. Emit starts and successful completions explicitly through `Info` with a typed event attribute and the same operation label. Use the scope to annotate returned errors. Use the logger's event constants so callers share the same vocabulary. Let the logger build the lifecycle message and carry operation context into nested work.
- Define logger-owned attribute keys as package-level constants so the attribute helpers and output formatter use the same names.
- Keep the existing timestamp and level presentation in console and dev output. When building console records in the logger, attach the nearest scoped fields before inherited fields. Print the event as a plain prefix followed by a colon and the operation label, as in `started: deploy package`. Carry operation and scope as attributes on debug logs. Keep `event`, `operation`, `scope` and target identity as separate JSON fields. Use `failedOperation` and `failedScope` to identify the failing child. Send logs to stderr and requested output to stdout.
- Pass elapsed time as a `time.Duration` through the logger's typed duration attribute. The logger handles millisecond precision and formats durations at every level. Omit the field when absent and put it last in human-readable output, as in `duration=5ms` or `duration=3s`.
- Update this guidance alongside code changes that establish or revise a logging convention.

## Testing Guidelines

Add package-local tests for behavior changes, with `TestThing` / `TestThing_condition` names and table cases where useful. Use `testify` assertions. Add or update a numbered `src/test/e2e/` journey for new user-visible CLI features; avoid cluster requirements unless needed.

## Version Compatibility

Preserve package compatibility in both directions: packages created by older CLIs must deploy with newer CLIs, and packages created by newer CLIs should deploy with older CLIs. Exceptions require a `VersionRequirement` minimum version or a documented breaking change; include its impact and migration guidance in the handoff.

## Human Handoff

Humans own commits, issues, and pull requests. Agents may prepare changes and handoff material, but must not author or create them. Give the human author factual context on the change, user impact, tests, and follow-up; it informs their own response, not copy-and-paste submission text.
