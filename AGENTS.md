# AGENTS.md

## What this project is

netweather is a self-hosted internet weather station written in Go. One small
container probes configured targets over HTTP, TLS, TCP, DNS, DoH, DoT, QUIC,
NTP and ICMP, classifies the results (including bot protection instead of
evading it), stores them in SQLite, and serves a live status board and API.
It is not a scraper, load tester, port scanner or paging system; read
`docs/ACCEPTABLE_USE.md` before changing probe behaviour.

## Repository layout

- `cmd/netweather/` — main binary entry point (`serve`, `agent`, and subcommands).
- `internal/` — application packages: `probe`, `classify`, `schedule`,
  `store`, `api`, `web`, `feeds`, `incidents`, `correlate`, `corridor`, `ihi`,
  `config`, `agent`, `devtool`, and others; each has its own tests.
- `config/` — example and shipped target/calendar configuration.
- `docs/` — design and quality docs (`QUALITY.md`, `DESIGN.md`, `API.md`,
  `SCHEMA.md`, `CLASSIFIER.md`, `ACCEPTABLE_USE.md`); `docs/README.md` indexes them.
- `testdata/` — deterministic fixtures: `internet/` (fake internet scenarios),
  `feeds/` (captured feed payloads), and other test data.
- `scripts/` — maintenance and operator scripts (shell, PowerShell, Python).
- `deploy/` — deployment overlays and config; `Dockerfile`, `Dockerfile.tor`,
  and `compose*.yaml` wrap the container.
- Root docs: `README.md`, `CONTRIBUTING.md`, `CHANGELOG.md`, `ROADMAP.md`,
  `THIRD_PARTY_NOTICES.md`, `SECURITY.md`, `CITATION.cff`, `LICENSE`.
- Lint config: `.golangci.yml`, `.markdownlint-cli2.jsonc`, `ruff.toml`,
  `.yamllint.yml`, `.gitleaks.toml`, `.hadolint.yaml`, `.githooks/`.

## Setup and offline commands

Requirements: Go 1.27+ (version in `go.mod`); no C compiler is required to
build (`CGO_ENABLED=0`, pure-Go SQLite). Go tools are pinned as `tool`
directives in `go.mod`, so no global installs are needed. Run these from the
repository root; they work offline once module dependencies are present.

```sh
go build ./...
go test ./...
go run ./internal/devtool test     # race when cgo is available, shuffled, count=1
go run ./internal/devtool cover    # coverage profile and per-package floors
go run ./internal/devtool fmt      # write gofumpt + gci formatting
go run ./internal/devtool fmt -check
go run ./internal/devtool vet
go run ./internal/devtool lint     # go tool golangci-lint run
go run ./internal/devtool verify   # fmt -check, modules, vet, test, cover, build
go tool gofumpt -w .
go tool gci write -s standard -s default .
go tool golangci-lint run
go tool govulncheck ./...
```

Markdown lint (same pinned version as CI; needs Node/npm and `npx`):

```sh
npx --yes markdownlint-cli2@0.18.1 "**/*.md"
```

Optional pre-commit hook: `git config core.hooksPath .githooks` (runs
`fmt -check`, `vet`, and the test task). Extra suites are opt-in and may need
browsers, Docker, Docker networks, or real internet access: `devtool ui`,
`devtool compose`, `devtool e2e` with `NETWEATHER_E2E=1`, and `devtool lint-all`
(Go + Dockerfiles + full-history gitleaks). Do not rely on them for the default
offline loop.

## Code style and conventions

- Format Go with gofumpt and gci (standard then default imports); keep changes
  consistent with surrounding code and package structure.
- Follow `.golangci.yml`: enable errorlint, contextcheck, exhaustive,
  noctx, gosec, bodyclose, and testpackage. Tests generally use the external
  `_test` package; main packages and `export_test.go`/`ratelimit_test.go` stay
  in-package.
- Keep code deterministic and injectable: use the `Clock` interface, not
  `time.Now()` outside `internal/clock`, and avoid globals. Switches over enums
  should have a default arm where forward compatibility matters.
- Probe safety rules from `CONTRIBUTING.md` are non-negotiable: no evasion
  (User-Agent rotation, TLS impersonation, CAPTCHA solving, proxy pools);
  no new outbound ports or HTTP methods without measurement justification and
  a guardrail test; no response bodies stored (one summary line, 200 bytes);
  every limit is enforced in code and covered by a test. Justify new
  dependencies in the PR; the dependency set is deliberately small.
- One logical change per commit; explain why in the message; sign off with
  `git commit -s`.
- If you change a guardrail, update `docs/DESIGN.md` §14; if you change what
  leaves the container, update `docs/ACCEPTABLE_USE.md` §3.

## Testing expectations

- Tests must be offline and deterministic. Use `internal/fakeinternet` and
  `httptest`; never dial a live site. `TestMain` network guards make accidental
  real connections fail loudly.
- Add tests for behaviour changes. Bug fixes need a test that fails before the
  fix. Classifier changes need a recorded fixture (see `docs/CLASSIFIER.md` §13).
- Avoid `sleep` in browser tests; use `data-testid` selectors and Playwright
  auto-waiting assertions. A failure writes a screenshot to `testdata/out/`.
- Coverage floors live in `internal/devtool` and are mirrored in
  `docs/QUALITY.md` §7; a test fails if they drift. Run `devtool cover` after
  changing code. `go test -race` needs a C compiler; `devtool test` skips race
  when cgo is unavailable.
- `testdata/feeds/` payloads are recorded fixtures, not live calls; see
  `testdata/feeds/README.md` before refreshing one.

## Docs conventions

- Record behaviour changes in `CHANGELOG.md` under `## [Unreleased]` using
  Keep a Changelog sections (`Added`, `Changed`, `Fixed`, etc.). Describe the
  operator-visible effect and tests, not every internal edit.
- `ROADMAP.md` is a living plan: keep the Status/ready queue truthful, check
  open PRs before claiming an item, and remove a ready row when its PR merges.
- All Markdown is linted by markdownlint (`**/*.md`) with
  `.markdownlint-cli2.jsonc` (line length, duplicate heading siblings, and
  selected structural rules relaxed). Keep new docs within that config.
- `docs/QUALITY.md` coverage tables must match `internal/devtool` floors and
  are checked by a Go test (`TestCoverageFloorsMatchQualityDoc`).

## Lessons and gotchas

- Merge conflicts usually happen only in `CHANGELOG.md` and `ROADMAP.md`
  because nearly every PR edits the top of both. Resolve by keeping both sides'
  entries rather than choosing one; then re-read the combined section and
  remove any duplicate wording.
- Tools may be missing locally: `golangci-lint`, `gofumpt`, `gci`, and
  `govulncheck` are available via `go tool` from the module cache, not global
  binaries. Docker is required for `lint-all`, container tests and compose
  flows; `shellcheck`, `ruff`, `bandit`, `yamllint`, `actionlint`,
  PSScriptAnalyzer and `npx`/Node are only needed for the corresponding lint
  jobs and may be absent. `go test -race` fails without cgo; use `devtool test`
  or a non-race `go test ./...` when no C compiler is available.
- The default `devtool verify` does not run browser, compose, real-endpoint
  E2E, mutation (advisory), or markdown/Python/shell/YAML lint jobs; run those
  separately when relevant.
- Do not commit generated artefacts (`dist/`, `coverage.out`, `testdata/out/`,
  local databases or secrets directories), and keep local config overrides out
  of the tree.

## Do not change without owner approval

- CI workflows (`.github/workflows/`) and related automation config.
- Deploy configuration (`deploy/`, compose files, Dockerfiles, release/image
  settings, infrastructure).
- Secrets or authentication (`docs/SECRETS.md`, token handling, auth guards).
- Licenses and third-party notices.
- Database migrations (`internal/store/migrations/`) or schema changes.
- Dependency major-version upgrades (`go.mod`/`go.sum`, toolchain pins).
