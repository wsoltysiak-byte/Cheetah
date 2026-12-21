# Select affected Go tests

`cheetah-cli selective` prints package arguments for `go test`; it does not run tests or need a Cheetah server. Selection is opt-in. The selector uses the checked-out module's Go imports, including test imports and imports behind build tags. A changed package also selects every package that imports it, directly or indirectly.

## CI and coding-agent loops

Run this from the Go module root. In CI, fetch the base ref (including enough history for the comparison) and check out the head you want to test. `--base` and `--head` compare two endpoints; pass the merge-base commit as `--base` if you only want changes introduced by a branch.

```sh
packages=$(cheetah-cli selective --enable --base origin/main) || packages='./...'
# The command emits a space-separated list of Go test arguments.
go test $packages
```

For a local coding agent, use `--base HEAD --head WORKTREE` to include staged, unstaged, and non-ignored untracked files. Use `--json` to inspect `direct_packages`, `affected_packages`, `ratio`, and `fallback_reason`, and pass the `packages` array to `go test`. During rollout, use the selected run for fast feedback and keep a required full-suite check. Agents should run `go test ./...` before handing off a change. Do not treat a passing full rerun as a way to suppress a failed selected run.

## Flags and fallback

| Flag                       | Behavior                                                                                                                                                                                          |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--enable` / `--selective` | Opt in. Alternatively set `CHEETAH_SELECTIVE_TESTS=true` (legacy alias: `WOODPECKER_SELECTIVE_TESTS`).                                                                                            |
| `--repo-root`              | Go module root, default `.`. Run `go test` from this same directory. For a checkout with multiple modules, plan each module separately; `./...` is module-local.                                  |
| `--base`, `--head`         | Base and head Git refs. Head defaults to `HEAD`; `WORKTREE` compares the working tree to the base. Analysis always reads the checked-out source.                                                  |
| `--changed-files`          | Explicit module-relative paths instead of Git, comma-separated or repeatable. A base is not required with this override.                                                                          |
| `--path-rules`             | Repeatable mapping for non-Go inputs, e.g. `--path-rules 'templates/*.tmpl=internal/render,internal/web'` or `--path-rules 'schema=FULL'`. Targets are exact module-relative package directories. |
| `--full-suite-pattern`     | Repeatable additional path pattern that always requires the full suite, even when another rule targets packages.                                                                                  |
| `--max-ratio`              | Maximum affected packages divided by discovered packages, from 0 to 1. The default is `0.5`; a ratio strictly above it requires the full suite.                                                   |
| `--full`                   | Force `./...`, even when selection is enabled.                                                                                                                                                    |
| `--json`                   | Output a structured plan instead of space-separated package arguments.                                                                                                                            |

Patterns use slash-separated paths. A directory prefix like `schema` covers its descendants but not `schema-old`; `*` matches within one path segment. Map shared fixtures, assets, and other non-Go inputs to all packages that use them, or use `FULL` when their impact isn't known.

A fallback succeeds and returns `./...` (`mode: "full"` and `full_suite: true` in JSON, with a `fallback_reason`). This happens when selection is disabled or forced full, a required Git ref or diff is unavailable, module or package discovery fails, a changed Go file cannot be associated with a discovered package, a non-Go change has no matching rule, no affected packages are found, or the affected ratio exceeds the limit. Changes to `go.mod`, `go.sum`, `go.work`, `go.work.sum`, `Makefile`, `.cheetah*`, `.woodpecker*`, `.github/workflows/`, and other common CI config paths always fall back. The import graph does not infer runtime or cross-module dependencies; keep the full-suite gate for those cases.

## Why not DiffCI Core?

[DiffCI Core](https://github.com/DiffCI/core) is MIT-licensed and offers local test-impact analysis and verification reports with its own conservative fallbacks. Cheetah ships the native Go selector first: a deterministic standard-library AST import graph, no new dependencies or services, and offline operation on Go monorepos with local refs. If you later need multi-language or finer-grained symbol- or test-level impact, pilot DiffCI alongside the full suite. Check language and test-runner coverage, compare selections against full-run failures and timing, and review its runtime and telemetry settings before relying on it.
