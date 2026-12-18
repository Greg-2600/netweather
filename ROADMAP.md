# Roadmap

A living plan, not a promise. The **Status** column is the truth; anything marked
*Not planned* has a stated reason rather than a silent absence. `DESIGN.md` §15
keeps the phase record, `CHANGELOG.md` records what shipped, and this file says
what is next and how it will be judged done.

Legend: **Shipped** · **Complete** (kept as the acceptance record) ·
**Later** (deferred for a stated reason) · **Not planned** · **Ready** (in the
queue above)

> **Refreshed 2026-12-18.** The five basics-first items from the previous
> queue are all merged on `origin/main` (875476d): incident `open` query
> validation (#316), the board CSV filter link and its alias/encoded-region
> tests (#315, #319), buffered page templates returning 500 on render failure
> (#318), icon/logo/flag handler error-path tests (#317), and the stale
> coverage/soak-runbook doc fixes (#320). The incident annotation-history item
> still needs an owner-approved additive migration and stays deferred to
> section 4. No status row is left marked in flight. This snapshot repopulates
> the ready queue below with six fresh basics-first items verified against
> `origin/main` and the open PRs/issues: traceroute budget ordering,
> vantage-report batch validation, strict JSON media-type checks, stale API
> handler comments, generated-icon CSP hardening, and watcher-less SSE
> heartbeat coverage. The earlier pagination and export candidates stay
> deferred until those basics are done. It is a snapshot: check
> `gh pr list --state open` before claiming a row, and remove a row from the
> queue when its PR merges.

## Next (ready to pick)

| Item | Why | Done when |
|---|---|---|
| Traceroute budget is spent before preflight | `internal/api/trace.go:86` calls `s.traceBudget.Allow()` in `handleTrace` before id validation (`:93`), target lookup (`:101`), and resolution (`:113`); `internal/web/trace.go:98` also spends a unit before `Resolver.CheckHost` (`:113`). A typo, missing target, or unresolvable host burns one of the 10/hour instance runs without starting a walk. | Both surfaces consume the shared budget only after target/id validation and successful resolution, immediately before `Tracer.Run`. Offline tests prove 404/503 preflight failures leave budget available for 10 real runs then 429 on both API and UI, with method and auth behavior unchanged. |
| Vantage report batch body validation | `handleVantageReport` at `internal/api/api.go:1018` decodes the already-read body with a bare `json.NewDecoder(...).Decode(&batch)` (`:1068`) and checks no `Content-Type`; unlike the other JSON actions using `decodeJSONBody` and media-type checks, it accepts trailing JSON objects and unknown top-level fields and records them. | POST accepts only one JSON object with `Content-Type: application/json` (parameters allowed), rejects trailing data, unknown fields, and a wrong or missing media type as `400`/`415` before calling `ProbeRecorder`. HMAC still covers the raw body bytes, `cmd/netweather/agent.go:58` keeps working, and offline tests pin the strict cases plus existing signature, mTLS, and valid-batch behavior. |
| Exact JSON media-type validation for action handlers | Incident annotation (`internal/api/api.go:1528`), maintenance create (`internal/api/maintenance.go:95`), and debug-scope create (`internal/api/api.go:2693`) gate on `strings.HasPrefix(ct, "application/json")`, so prefix-spoofed values such as `application/jsonp` pass the check and reach body parsing. | One shared helper parses `Content-Type` with `mime.ParseMediaType` and accepts only `application/json` (parameters allowed), returning `415 invalid_argument` otherwise before any body decode. Offline table tests cover `application/json`, `application/json; charset=utf-8`, missing, `text/plain`, and `application/jsonp`. |
| Stale API handler comments contradict shipped behavior | `internal/api/api.go:2321` says `handleEvents` "does not implement Last-Event-ID" and refetches, while the handler resumes from the event ring and `docs/API.md` §6.17 documents `<epoch>:<sequence>` replay; `internal/api/api.go:559` says a store failure must return 503 on `/healthz`, while `docs/API.md` §6.1 defines liveness only and the handler never reads the store. The stale comments mislead the next maintainer about availability and replay behavior. | Both comments describe the shipped behavior and mirror `docs/API.md` §6.1 and §6.17 without changing responses; a grep/comment review finds no remaining API handler comment claiming `Last-Event-ID` is absent or that `/healthz` reads the store. |
| Generated icon SVG CSP hardening | `serveTargetIcon` at `internal/web/icons.go:63` sets Content-Type, Cache-Control, and nosniff but no `Content-Security-Policy`, while `handleLogo` (`internal/web/logos.go:49,55`) and `handleFlag` (`internal/web/flags.go:45`) set `default-src 'none'` so an SVG response cannot load script or network resources if opened directly. The icon is the shared fallback for missing logos. | Direct `/icon/{id}.svg` responses and the generated-icon logo fallback carry a `default-src 'none'` policy matching the logo route, with the markup unchanged; offline handler tests assert the header on direct icon, logo fallback, and cached-logo paths, and existing asset tests pass. |
| Watcher-less UI SSE heartbeat coverage | `internal/web/server.go:5860` routes `handleEvents` to `heartbeatOnly` (`:5956`) when no watcher is configured, but that path has no test coverage and its 15-second `time.NewTicker` is hard-coded, so the retry-preamble, heartbeat-only, no-state-frames contract can regress unnoticed. | The heartbeat interval is injectable (default 15s) and an offline test drives `/events` or `heartbeatOnly` with a short ticker, asserts `retry: 3000` then `: heartbeat`, confirms no state or data frames, and verifies a clean return on context cancellation; existing watcher, incident, and log stream tests stay unchanged. |

---

## 1. Where we are

**MVP is shipped.** Phases 0-3 are complete (OIDC deferred to Later). The
2026-12-01 DOWN analysis, its fixes, and the open follow ups are in section 7.

The open feature PR #47 (incident subscriptions, section 4) is not in the
queue above, and a second implementation must not be started. The other open
PRs are routine dependency bumps. The three
export rows queued at the
2026-12-13 refresh — corridor 24-hour history CSV, coverage trend CSV, and
incident log CSV — merged as #254, #255, and #256, the three queued at the
2026-12-14 refresh — board snapshot CSV, maintenance window CSV, and feed event
log CSV — merged as #261, #262, and #263, and the next three queued that day —
world country summary CSV, coverage blind-spot CSV, and hub endpoint CSV —
merged as #265, #266, and #267. The last three queued at the 2026-12-14
refresh — corridor summary CSV, feed status CSV, and coverage sector CSV —
merged as #270, #271, and #272. The three queued at the earlier 2026-12-15
refresh — IHI component CSV, target state-change CSV, and diagnostics log-ring
CSV — merged as #274, #275, and #276, and the three queued at the next refresh
— coverage stale-targets CSV, target recent-probes CSV, and active debug scopes
CSV — merged as #278, #279, and #280, so all of them are in the shipped record
rather than the queue. This refresh clears that exhausted queue, ships the
incident archived-probes CSV, incident attribution CSV, incident
feed-corroboration CSV, incident affected-targets CSV, target
feed-corroboration CSV, target provenance CSV, target vantages CSV, target
provider-status CSV, target Why CSV, incident timeline CSV, the target
24-hour hourly history CSV, the target planned-maintenance CSV, and the missing
CSV export links on the board, world, incidents, and feeds pages, and ships
the incident timeline, target 24-hour hourly history, target state-change,
target planned-maintenance, target feed-corroboration, target provider-status,
and target Why log-lines JSON API endpoints; the latest refreshes ship the
world country summary JSON API, the sector and country group daily history JSON
API, the target provenance JSON API, the US hub endpoint JSON API, the target
vantages JSON API, the corridor 24-hour history JSON API, the feed status JSON
API, the incident attribution JSON API, the incident archived-probes JSON API,
the incident feed-corroboration JSON API, and the incident affected-targets JSON
API; the incident annotation history migration item remains deferred to section
4 pending owner approval. The five basics-first items queued at the 2026-12-17
refresh have all merged: incident `open` query validation (#316), the board CSV
filter link with its alias and encoded-region tests (#315, #319), buffered page
templates returning 500 on render failure (#318), icon/logo/flag handler
error-path tests (#317), and the stale coverage/soak-runbook fixes (#320). After
the 2026-12-18 refresh against `origin/main` (875476d), the ready queue below is
repopulated with six fresh basics-first items: traceroute budget ordering,
vantage-report batch validation, strict JSON media-type checks, stale API
handler comments, generated-icon CSP hardening, and watcher-less SSE heartbeat
coverage. Pagination and export candidates stay out of the queue until those
basics are done.

Verified on the current project tree:

| Gate | Command | Evidence |
|---|---|---|
| Format, vet, lint, unit + integration, coverage gates, build | `go run ./internal/devtool verify` | `verify: ok`, library total above the 87% gate (94.6% at the 2026-12-18 refresh) |
| Real image + Docker network plane | `go run ./internal/devtool compose` | `ok … 110.7s` |
| Browser UI | `go test -tags=uitest ./internal/web/uitest` | `ok 7.9s` |
| Real internet, real instruments | `NETWEATHER_E2E=1 go test -tags=e2e ./internal/e2e -run TestRealEndpoints` | PASS 1.58s, 6/6 endpoints |
| Reproducible build | `go run ./internal/devtool repro` | `reproducible: a57b5fbd867af8ae` |
| Cross-platform release | `go run ./internal/devtool snapshot` | 5 binaries + `SHA256SUMS` |

Shipped: eight instruments plus on-demand traceroute, tiered scheduler with
pacing/ramp, confirmation rules, SQLite storage with retention and rollups,
baseline/anomaly detection, incidents with attribution, sectors/ASN/country
views, coverage, corridors, IHI, SSE with replay, the documented v1 API, auth
and browser hardening, feeds and enrichment (IODA, Radar, Statuspage, AWS, GCP,
Azure, Atlas, RIS Live), incident timelines and incident log CSV, incident archived-probes CSV, incident attribution CSV, incident attribution JSON API, incident archived-probes JSON API, incident feed-corroboration CSV and JSON API, incident affected-targets CSV and JSON API, incident timeline CSV, incident timeline JSON API, target feed-corroboration JSON API and CSV, target provider-status JSON API and CSV, target Why JSON API and CSV, target provenance JSON API and CSV, target vantages JSON API and CSV, board snapshot
CSV, maintenance window CSV, target planned-maintenance CSV, feed event log CSV, feed status JSON API and CSV, world country summary CSV and JSON API,
CSV export links on the board, world, incidents, and feeds pages,
coverage blind-spot CSV, coverage sector CSV, coverage stale-targets CSV, IHI
component CSV, hub endpoint CSV and JSON API, DNS divergence, certificate pins, the target daily
history API and CSV, target 24-hour hourly history JSON API and CSV, target state-change JSON API and CSV, target planned-maintenance JSON API and CSV, target recent-probes CSV, diagnostics log-ring CSV, diagnostics active debug scopes CSV, sector and country group daily history and JSON API, corridor 24-hour
history CSV and JSON API, corridor summary CSV, coverage trend CSV, feed freshness metrics,
buffered page-template 500 error handling, board-filter-preserving CSV links,
strict incident `open` validation, icon/logo/flag error-path tests, and the
stale setup/runbook documentation fixes,
and the operational CLI (seed, export, doctor, backup,
debug bundle, and the documented `doctor --json` error envelope). Containers:
hardened release image, Tor/Tailscale/RIPE/trace profiles, and a two-hour deploy
cadence. UI: board, world, corridors, coverage, incidents, feeds status, and a
FinViz-style treemap map view.

Known limits, stated rather than hidden: single shared token (no user accounts);
detection is floor-only until ~28 weeks of hour-of-week baseline exist; no
multi-day soak has been run; migrations are forward-only, with a pre-migration
copy as the rollback point.

---

## 2. Release hardening (complete, kept as the acceptance record)

All five items below are implemented and verified on this tree. The section is
kept as a record of what "release hardening" meant, so a future reader can see
the bar rather than re-deriving it.

### 2.1 Soak run — **Implemented (verification)**

**Outcome:** a documented 72-hour run at the default fleet, with no restart, no
unbounded growth, and a stable probe rate. The run itself is an operator step;
what is implemented is the evidence that the process is soak-ready, plus the
recipe.

- `docs/SOAK.md` gives the run recipe (`NETWEATHER_LOG_LEVEL=info`,
  `NETWEATHER_DAILY_MB` set, disk/free checks) and the numbers to record.
- Evidence on this tree: the compose suite ran the release image for ~110 s
  with no restart and no unbounded growth; the real-endpoint suite ran six
  public targets through the real instrument and classifier in 1.58 s; and three
  consecutive full-suite runs with `-shuffle=on` and `-count=1` passed with zero
  failures across api, web, probe, store, and e2e. No state flapping beyond the
  classifier's own low-confidence rule was observed.
- Acceptance met for the code side: database growth within the `SCHEMA.md` §16
  estimate, `dropped`/`write_errors` counters at zero, no state flapping beyond
  the low-confidence rule. The 72-hour wall-clock run is an operator step
  recorded in `docs/SOAK.md`.

### 2.2 First-run experience — **Implemented**

**Outcome:** a fresh install does not read as calm or broken while its first
probes are still being scheduled.

- The board renders a `cold-start` banner when at least half of the fleet is
  still `UNKNOWN`, stating that probes are being spread across each target's
  interval and that baselines need about 28 weeks of history before anomaly
  detection runs. It disappears as soon as the fleet is mostly probed.
- `TestColdStartBannerReflectsTheFleetState` pins the show/hide behaviour.
- Acceptance met: rendered on a fresh volume, with a UI test; no change to the
  state model.

### 2.3 Backup/restore drill — **Implemented**

**Outcome:** the documented restore path is exercised, not just described.

- `internal/store.TestRestoreFromBackupDrillsTheDocumentedProcedure` opens a
  database, seeds a target, takes a `VACUUM INTO` backup, deletes the live file
  and any `-wal`/`-shm` siblings, replaces the file from the backup, re-opens
  it, and asserts the schema version and the row survived. The stale-sibling
  hazard the procedure warns about is cleared before the open.
- The compose suite adds a `backup produces a usable copy` scenario: the live
  container runs `/netweather backup`, and a helper container opens the copy
  with `sqlite3` and runs `PRAGMA integrity_check`. This is the only honest
  test of the documented restore path, because the release image has no shell
  and the binary is the only tool available inside it.
- Acceptance met: both scenarios run in `devtool verify`/`devtool compose` and
  fail if the restore steps regress.

### 2.4 Flake budget — **Implemented**

**Outcome:** `devtool verify` is repeatable.

- The SSE tracker baseline race, the DNS TCP/UDP port pairing, and the web
  snapshot-on-connect bug are fixed. Every flaky test from the audit was fixed
  rather than widened.
- Acceptance met: three consecutive full-suite runs with `-shuffle=on` and
  `-count=1` passed with zero failures (api, web, probe, store, e2e, ui).

### 2.5 Continuous deployment every two hours — **Implemented**

**Outcome:** a fresh build of the working software lands in the running
field trial on a fixed cadence, so the running instance never drifts from the
repository, and a broken build never replaces a working one.

- `scripts/deploy_fieldtrial.ps1` builds the release and Tor sidecar images,
  seeds the external secret volume at mode 0600/uid 65532, recreates the
  `compose.yaml` + `compose.fieldtrial.yaml` stack, and gates on `/healthz`
  for up to two minutes. A failing health check retags the previous image and
  recreates the stack instead of leaving the instance down. `-DryRun` prints
  every command without touching Docker; `-NoBuild` reuses the current images.
- `scripts/deploy.ps1` (Windows) and `scripts/deploy.sh` (POSIX) remain the
  legacy standalone-demo path; `install-schedule.ps1 -Legacy` still selects it.
- `scripts/install-schedule.ps1` registers a Windows Task Scheduler job that
  runs the **field-trial** deploy every two hours; cron is the same job on
  Linux/macOS. The job runs from the repository root and falls back to an
  interactive logon when elevation is unavailable, so a non-admin user still
  gets a working schedule (runs while logged in; re-run as Administrator for
  runs while logged out).
- Acceptance: a dry run prints the build and compose commands; a real run leaves
  `/healthz` answering and the stack on the new image; a broken build leaves the
  previous image running and exits non-zero. **Verified on this host:** the
  `netweather-deploy` task is `Ready`, trigger `PT2H`, and its action now calls
  `scripts\deploy_fieldtrial.ps1`. A real run rebuilt both images, recreated
  the stack, tagged `netweather:fieldtrial-rollback`, and exited 0 with
  `/healthz` returning 200, `targets=749` at the time (1000 after the fleet
  expansion), and `vantages=local,tor`.
- The two-hour cadence is deliberately short: the build is reproducible
  (`devtool repro`) and the container starts in seconds, so a fresh image is
  cheap; a broken one is caught by the health gate before it serves traffic.

---

## 3. Phase 3 (complete except OIDC)

### 3.1 Remote vantage agent (federation-lite) — **Implemented**

**Outcome:** a second machine measures the same targets and reports a real
`REGIONAL` rather than a proxy's approximation.

- `netweather agent` runs the same instruments and classifier as the primary on
  a remote host and POSTs each batch to `/api/v1/vantages/{id}/reports`. The
  primary registers the vantage ids in `NETWEATHER_REMOTE_VANTAGES` and records
  the batch under that vantage, so REGIONAL detection compares the two paths.
  Only the primary may declare DOWN; remote vantages are corroborating.
- Transport is HTTPS + bearer token; batches can be signed with HMAC-SHA256 and
  the agent can present a client certificate when TLS terminates in front of
  the ingest path (`docs/API.md`).
- Acceptance met: unit tests for the ingest endpoint (auth, empty batch,
  mismatched vantage, malformed body, recorder error, disabled, batch
  signature, required client certificate) and for the agent's remote sink
  (posting, server-error surfacing, batch signing, client-certificate loading).
  The two-container compose scenario is covered too.

### 3.2 RIS Live feed plugin (BGP) — **Implemented (poller + opt-in stream)**

**Outcome:** BGP update history becomes corroborating feed events, not a second
detector.

- `internal/feeds/rislive` polls RIPEstat's bgp-updates endpoint for the ASNs
  the operator names (`NETWEATHER_RIS_ASNS`), with an optional HTTPS endpoint
  override (`NETWEATHER_RIS_URL`). It maps each update to an event: a
  withdrawal is severity 1.0, an announcement 0.0, both carrying the ASN and the
  prefix in the payload. This remains the default.
- `internal/feeds/rislive_ws.go` is the opt-in real-time stream over
  `wss://ris-live.ripe.net/v1/ws/`, enabled by `NETWEATHER_FEEDS=ris-live-ws` or
  `NETWEATHER_RIS_STREAM=true`. It subscribes to `UPDATE` frames for the same
  ASN list, maps them into the same `bgp_update` / `bgp_withdrawal` events under
  feed `ris-live-ws`, batches writes, and reconnects with bounded backoff. The
  TCP dial goes through `netx` and a plaintext URL override is ignored.
  (`docs/DESIGN.md` §8.3.)
- Both are read-only and spend no credits: they only read RIPE/RIPEstat.
- An event is evidence, not a verdict: it appears in the feed strip and the
  drawer's corroboration list.
- Acceptance met: a recorded-payload contract test for the poller and a
  scripted-socket contract test (subscribe, ping/pong, mapping, reconnect) for
  the stream, plus env-doc and API-path guards.

### 3.3 RIPE Atlas feed plugin — **Implemented**

**Outcome:** operator-created measurements can be attached as evidence where a
target id is known; never guessed.

- `internal/feeds/atlas` is a read-only adapter over the RIPE Atlas results API.
  It reads the measurement ids the operator names (`NETWEATHER_ATLAS_MEASUREMENTS`),
  with an optional operator key (`NETWEATHER_ATLAS_KEY`) for private measurements
  and an optional endpoint override (`NETWEATHER_ATLAS_URL`). It reads only the
  results endpoint, which costs no credits, and never creates a measurement.
- An Atlas result carries no target id, so it appears as evidence in the feed
  strip and the drawer's corroboration list rather than as a verdict about one
  of this monitor's targets.
- Acceptance met: a contract test with a recorded payload, plus the env-doc and
  API-path guards; `ACCEPTABLE_USE.md` §9 and `docs/RIPE_ATLAS.md` describe it
  as shipped.

### 3.4 Live per-country IODA overlay — **Implemented (events + bounded level)**

**Outcome:** the world view shows a current per-country level without turning a
page view into an API loop.

- The world view carries the highest-severity feed event for each country from
  the last 24 hours (`row.Feed`, `row.FeedSeverity`), from one query for the
  whole page. A missing reader, an empty window, and a failed query each state
  their case rather than leaving a tile looking quiet.
- The bounded level feed (`NETWEATHER_FEEDS=ioda-level`) polls IODA's single
  ranked `/v2/outages/summary` endpoint every five minutes and stores at most
  `NETWEATHER_IODA_LEVEL_LIMIT` countries (default 25, hard max 100) in
  `country_level` (migration `0025`). `/world` reads that map with one query.
  IODA's `overall` is an unbounded magnitude, not a 0–1 probability, so the tile
  shows a clearly labelled **relative** level beside the raw score and event
  count; no absolute probability is invented. The event and level notes are
  separate so one feed's failure cannot silence the other.

### 3.5 Multi-user auth (OIDC) — **Later**

**Outcome:** named operators and an audit trail that says who did what. Moved
from Next on first principles: the single shared token already carries the
subject on every audit line (token identity is the operator), and OIDC adds an
external IdP dependency plus a mock-IdP test harness that does not exist in
this repo. The auth surface (CSRF, secure cookies, rate limiting, trusted
proxy) is complete for the shipped single-team model; multi-user is a
deployment-scale concern, not a correctness one.

- OIDC authorization-code flow, roles `viewer`/`operator`, sessions keyed to
  the subject, and the existing token retained as a break-glass login.
- When it lands: the audit lines (`probe_control`, `incident_annotated`,
  `target_disabled`) carry the subject; `THREAT_MODEL.md` T6/T7 are rewritten
  with the new controls; a viewer cannot mutate.

### 3.6 Public incident timeline — **Implemented**

**Outcome:** incident detail pages expose a chronological open/closed/annotation
record without a separate status-page service or schema migration.

- The detail view renders open and close milestones from the existing incident
  row, plus an operator-annotation milestone when ground truth is recorded.
- Existing attribution, affected targets, feed corroboration, archived probes,
  and annotations remain in place below the timeline.
- The Atlas attention panel is the incident list a browser sees, because a
  browser request for `/incidents` is redirected to `/`. It shows every open
  incident from that read and the five most recently closed, newest close
  first, each linked to its timeline. It links the Atom feed, and the
  maintenance calendar when that reader is configured. An unconfigured log
  omits the links. The legacy incidents document keeps visible links to the
  same feeds for non-browser clients.
- Acceptance: open, closed, and annotation branches are covered by incident
  page tests. The Atlas panel is covered for ordering, the five-row cap, the
  feed links, and the case where the log is not configured.

---

## 4. Public status-page polish

| Item | Status |
|---|---|
| Incident subscriptions | **Later:** email or webhook opt-in, unsubscribe tokens, and delivery suppression for duplicate updates |
| Incident Atom feed | **Implemented:** `GET /incidents.atom` is an Atom 1.0 feed of the newest 50 incidents on the public timeline, linked from the incidents list and from the Atlas attention panel (the list a browser renders), with the same access as that list. Email and webhook subscriptions remain **Later** |
| Incident log CSV | **Implemented:** `GET /incidents.csv` downloads the same bounded newest-first list the incidents page reads, at most 100 incidents, as RFC 4180 CSV with `id`, `opened_at`, `closed_at`, `verdict`, `scope`, `headline`, and `annotation`. The annotation is in the export and stays out of the Atom feed. The route uses the same session access as the incidents page and is linked from the incidents page; an empty log is the header alone, and a missing or failed reader is `503` |
| Incident archived-probes CSV | **Implemented:** `GET /incidents/{id}/probes.csv` downloads the same oldest-first archived probes the incident page's Probes around the event table reads, with the same 40-row cap, as RFC 4180 CSV with `time` (RFC 3339 UTC), `state`, `stage`, `error_class`, `http_status`, `latency_ms`, `confidence`, and `detail`, linked beside that table. It uses the incident page's session access; an incident with no archived probes is the header alone, an unknown incident is `404`, and a missing or failed incident or archive reader is `503` |
| Incident archived-probes JSON API | **Implemented:** `GET /api/v1/incidents/{id}/probes` returns the same oldest-first archived probes the incident page and `probes.csv` show, from the same bounded 40-row `IncidentProbes` read, as bearer-authenticated JSON with `time`, `state`, `stage`, `error_class`, `http_status`, `latency_ms`, `confidence`, and `detail`. An incident with no archived probes is an empty list, an unknown incident is `404`, and an unconfigured or failed incident or archive reader is `503` |
| Incident attribution CSV | **Implemented:** `GET /incidents/{id}/attribution.csv` downloads the stored ranked attribution candidates the incident page's Attribution table renders, in rank order, as RFC 4180 CSV with `rank`, `kind`, `value`, `failing`, `total`, `share`, and `score`, linked beside that table. It uses the incident page's session access; an incident with no attribution is the header alone, an unknown incident is `404`, and a missing or failed incident reader is `503` |
| Incident attribution JSON API | **Implemented:** `GET /api/v1/incidents/{id}/attribution` returns the same stored ranked attribution rows the incident page and `attribution.csv` show, in rank order with equal ranks kept in the reader's order, from one `IncidentByID` read, as bearer-authenticated JSON with `rank`, `kind`, `value`, `failing`, `total`, `share`, and `score`. An incident with no attribution is an empty list, an unknown incident is `404`, and an unconfigured or failed incident reader is `503` |
| Incident feed-corroboration CSV | **Implemented:** `GET /incidents/{id}/corroboration.csv` downloads the same up-to-20 overlapping feed events the incident page reads from `Corroboration`, in the page's order, as RFC 4180 CSV with `feed`, `evidence`, `kind`, `place`, `severity` (the stored numeric value), `started_at` (RFC 3339 UTC), and `ended_at` (RFC 3339 UTC, empty while ongoing), linked beside the Feed corroboration table. It uses the incident page's session access; no overlapping event is the header alone, an unknown incident is `404`, and a missing or failed incident or corroboration reader is `503` |
| Incident feed-corroboration JSON API | **Implemented:** `GET /api/v1/incidents/{id}/corroboration` returns the same up-to-20 overlapping feed events the incident page and `corroboration.csv` show, in reader order, from the same `Corroboration` read and 20-event cap, as bearer-authenticated JSON with `feed`, `evidence`, `kind`, `place`, `severity`, `started_at`, and `ended_at` (omitted while ongoing). An incident with no overlapping event is an empty list, an unknown incident is `404`, and an unconfigured or failed incident or corroboration reader is `503` |
| Incident affected-targets CSV | **Implemented:** `GET /incidents/{id}/targets.csv` downloads the same affected targets the incident page lists from `IncidentByID`, in the reader's order, with `id`, `label` (the page's `Name (host)` point-lookup label, or the raw id when the target cannot be read), and `last_up` (RFC 3339 UTC against the page's last-seen-up timer, empty when no timer is shown), as RFC 4180 CSV linked beside the Affected targets list. It uses the incident page's session access; no targets is the header alone, an unknown incident is `404`, and a missing or failed incident reader is `503` |
| Incident affected-targets JSON API | **Implemented:** `GET /api/v1/incidents/{id}/targets` returns the same affected targets the incident page and `targets.csv` show, in reader order, from the same `IncidentByID` read and shared point-lookup builder, as bearer-authenticated JSON with `id`, `label` (the page's `Name (host)` label or raw id fallback), and `last_up` (RFC 3339 UTC against the page's last-seen-up timer, omitted when no timer is shown). An incident with no affected targets is an empty list, an unknown incident is `404`, and an unconfigured or failed incident reader is `503` |
| Incident timeline CSV | **Implemented:** `GET /incidents/{id}/timeline.csv` downloads the same opened, closed, and operator-annotation milestones the incident page renders, in page order, as RFC 4180 CSV with `time` (RFC 3339 UTC), `state`, and `text`, linked beside the Timeline. It uses the incident page's session access; an empty timeline is the header alone, an unknown incident is `404`, and a missing or failed incident reader is `503` |
| Incident timeline JSON API | **Implemented:** `GET /api/v1/incidents/{id}/timeline` returns the same opened, closed, and operator-annotation milestones in page order as a bearer-authenticated JSON list with `time` (RFC 3339 UTC), `state`, and `text`, from one shared builder with the page and CSV. The annotation text stays on the incident object; an unknown incident is `404`, and an unconfigured or failed reader is `503` |
| Incident annotation history | **Later:** a second annotation currently replaces the first, so the earlier ground truth is lost. An append-only history needs an owner-approved additive migration before it can be queued |
| Board snapshot CSV | **Implemented:** `GET /board.csv` downloads the rows the board renders, in source order, after the same `focus`, `country`, and `region` selection. `group` and `density` are layout only, so they do not change the rows or their order. The columns are id, name, host, class, country, sector, state label, stage, error class, and the newest detail sentence; an empty filtered fleet is the header alone, and a failed snapshot is `503`. Source order keeps two snapshots diffable when only a state changes. The board page links the export |
| World country summary CSV | **Implemented:** `GET /world.csv` downloads the country rows the world view renders, in the same worst-first order, with code, target count, worst state, per-state counts, and the optional feed event and bounded level fields. It uses the world page's session access and is linked from the world page; a header alone when no country has a target, and `503` on a failed snapshot |
| World country summary JSON API | **Implemented:** `GET /api/v1/world` returns the same worst-first country rows as the world page and `world.csv` from the shared `board.SummarizeCountries` builder, with the CSV's fields (`code`, target count, worst state label, per-state counts as numbers, and optional `feed`, `feed_severity`, `level`, `level_source`, `level_raw` omitted when absent). A fleet with no learned country is an empty list; an unconfigured or failed board source is `503`, and a missing or failed optional feed or level reader leaves those fields off without failing the rows |
| Maintenance windows | **Implemented:** operator-created windows with affected components and planned/completed states, declared through `POST /api/v1/maintenance` and shown on the incidents page as context rather than a detector verdict (migration `0026`). A window that covers the current time and is not completed is also listed on the board. A target page lists it only when a component token equals that target's id, host, sector, class, or CDN, either bare or as `field=value` |
| Maintenance iCalendar feed | **Implemented (PR #220):** `GET /maintenance.ics` is an RFC 5545 calendar of those operator-declared windows, linked from the incidents list beside the Atom feed and from the Atlas attention panel when a maintenance reader is configured, with the same session access as that list. It includes upcoming and active windows and those completed in the last 30 days, at most 100 events |
| Maintenance window CSV | **Implemented:** `GET /maintenance.csv` downloads the same bounded selection as the calendar, newest start first and at most 100 rows, as RFC 4180 CSV with `id`, `components`, `reason`, `starts_at`, `ends_at`, `completed_at`, and a derived `planned`, `active`, or `completed` state. It uses the incidents page's session access; an empty selection is the header alone, and a missing or failed reader is `503` |
| Target planned-maintenance CSV | **Implemented:** `GET /targets/{id}/maintenance.csv` downloads the same matching active windows the target page lists from the same bounded 50-row read, in reader order, as RFC 4180 CSV with `id`, `components`, `reason`, `starts_at`, `ends_at`, `completed_at`, and the derived `state`, linked beside the Planned maintenance section. It uses the target page's session access; no match is the header alone, an unknown target is `404`, and a missing or failed reader is `503` |
| Target planned-maintenance JSON API | **Implemented:** `GET /api/v1/targets/{id}/maintenance` returns the same matching active windows in reader order as bearer-authenticated JSON with the CSV's fields (`id`, `components`, `reason`, `starts_at`, `ends_at`, `completed_at`, `state`), from the same bounded 50-row `MaintenanceWindows` read and active/match filter. A known target with no match is an empty list; an unknown target is `404`, and an unconfigured or failed target or maintenance reader is `503` |
| Feed event log CSV | **Implemented:** `GET /feeds.csv` downloads the same bounded newest-first external events the feeds page reads, honouring the page's `limit` (default 50, cap 200), as RFC 4180 CSV with `feed`, `kind`, `severity`, `country`, `asn`, `external_id`, `started_at`, `observed_at`, and `ended_at`. It uses the feeds page's session access and is linked from the feeds page; an empty event list is the header alone, and a failed read is `503` |
| Feed status CSV | **Implemented (PR #271):** `GET /feeds/status.csv` downloads the same feed-health rows the feeds page renders, in the same order and from the same state read, as RFC 4180 CSV with `feed`, `last_ok_at`, `next_poll_at`, `consecutive_failures`, `status` (`stale`, `error`, or `ok`), and `last_error`. It uses the feeds page's session access and is linked from that page; no configured feed is the header alone, and a failed state read is `503` |
| Feed status JSON API | **Implemented:** `GET /api/v1/feeds/status` returns the same feed-health rows the feeds page and `feeds/status.csv` show, in the same order, from one `FeedStates` read, as bearer-authenticated JSON with `feed`, `last_ok_at`, `next_poll_at`, `consecutive_failures`, `status` (`stale`, `error`, or `ok`), and `last_error`. It does not read the event log; a missing feed reader or no state rows is an empty list, and a failed state read is `503` |
| Coverage blind-spot CSV | **Implemented:** `GET /coverage/blind-spots.csv` downloads the blind spots the coverage page renders from one `Coverage` read, in the page's order, as RFC 4180 CSV with `kind`, `value`, `total`, `measurable`, `unmeasurable`, and `coverage`, linked from the coverage page. It uses the coverage page's session access; no blind spots is the header alone, and a missing or failed reader is `503` |
| Coverage sector CSV | **Implemented (PR #272):** `GET /coverage/sectors.csv` downloads the sector table the coverage page renders from one `Coverage` read, in the page's order, as RFC 4180 CSV with `sector`, `total`, `measurable`, `unmeasurable`, and `coverage`, linked from the coverage page. It uses the coverage page's session access; no sector with a target is the header alone, and a missing or failed reader is `503` |
| Coverage stale-targets CSV | **Implemented:** `GET /coverage/stale-targets.csv` downloads the stale targets the coverage page renders from one `Coverage` read, in the page's order, as RFC 4180 CSV with `id`, `host`, `state`, `last_probe` (RFC 3339 UTC, empty when never probed), and `age_seconds` (empty when never probed), linked from the Stale targets section. It uses the coverage page's session access; no stale targets is the header alone, and a missing or failed reader is `503` |
| IHI component CSV | **Implemented (PR #274):** `GET /ihi.csv` downloads the components behind the health index from one `Build` call, scored components first in the page's order and then the dropped components in the page's order, as RFC 4180 CSV with `index_score`, `component`, `outcome` (`scored` or `dropped`), `score`, `weight`, `evidence_at`, and `reason`, linked from `/ihi`. It uses the IHI page's session access; an index with no components is the header alone, and an unconfigured health index is `503` |
| Hub endpoint CSV | **Implemented:** `GET /hubs.csv` downloads the placed `us/hub` endpoints in the hub view's city-worst and endpoint-severity order, as RFC 4180 CSV with `city`, `state`, `site`, `id`, `host`, `state_label`, `stage`, and `error_class`, linked from the hubs page. Malformed hub names stay unplaced instead of being guessed into a city/state. It uses the hubs page's session access; no placed endpoint is the header alone, and a missing source or failed snapshot is `503` |
| US hub endpoint JSON API | **Implemented:** `GET /api/v1/hubs` returns the same placed `us/hub` endpoints in the hub view's city-worst and endpoint-severity order as bearer-authenticated JSON with `city`, `state`, `site`, `id`, `host`, `state_label`, `stage`, and `error_class`, from the same shared builder and reading rules. Malformed hub names and non-`us/hub` targets are omitted; no placed endpoint is an empty list, and a missing source or failed snapshot is `503` |
| Corridor summary CSV | **Implemented (PR #270):** `GET /corridors.csv` downloads the corridor table in the page's order, as RFC 4180 CSV with `id`, `name`, `vantage`, `path`, `rtt`, `baseline`, `loss`, `sampled_at`, `state`, `kind`, `since`, and `detail`, linked from the corridors page. It uses that page's session access; no configured corridor is the header alone, and a missing reader or failed corridor read is `503` |
| Historical uptime | **Implemented:** bounded 24h/7d/30d percentages on the target drawer from retained rollups, plus a 30-cell daily strip from that same 30-day read. A cell is up when every judged observation was up or degraded, degraded when some were down but at least half were up or degraded, and down when fewer than half were. Missing, unknown, and blocked observations are excluded. A day with no judged observations, or outside the one-year daily retention, is no data and is never shown as up. `GET /targets/{id}/history.csv` downloads that strip (date, judged observations, up, degraded, down, state, with no data marked as such), linked from the target page, with the same session access as the page |
| Target 24-hour hourly history CSV | **Implemented:** `GET /targets/{id}/hourly.csv` downloads the same oldest-first hourly rollup buckets behind the target page's Last 24 hours strip from one bounded `1h` read over the trailing 24 hours, as RFC 4180 CSV with `time` (RFC 3339 UTC bucket start), `observations`, `up`, `degraded`, `down`, `blocked`, `unknown`, `healthy` (up + degraded), `ewma_50_ms`, and `ewma_95_ms` (0 means no latency sample). It uses the target page's session access and is linked beside the strip; no hourly rollup is the header alone, an unknown target is `404`, and a missing or failed series reader is `503` |
| Target 24-hour hourly history JSON API | **Implemented:** `GET /api/v1/targets/{id}/hourly` returns the same oldest-first bounded 24-hour `1h` buckets as bearer-authenticated JSON with the CSV's fields, from the same trailing-24h series read. A known target with no hourly rollup is an empty list; an unknown target is `404`, and an unconfigured or failed reader is `503` |
| Target state-change CSV | **Implemented (PR #275):** `GET /targets/{id}/changes.csv` downloads the same newest-first confirmed state changes the target page reads for the configured vantage, with the same 20-row cap, as RFC 4180 CSV with `changed_at` (RFC 3339 UTC), `from`, `to`, and `reason`, linked beside the State changes table. It uses the target page's session access; no transitions is the header alone, an unknown target is `404`, and a missing changes reader or failed read is `503` |
| Target state-change JSON API | **Implemented:** `GET /api/v1/targets/{id}/changes` returns the same newest-first confirmed transitions as bearer-authenticated JSON with the CSV's fields (`changed_at`, `from`, `to`, `reason`), from the same bounded `StateChanges` read and 20-row cap. A known target with no transitions is an empty list; an unknown target is `404`, and an unconfigured or failed reader is `503` |
| Target recent-probes CSV | **Implemented:** `GET /targets/{id}/probes.csv` downloads the same newest-first recent probes the target page reads for the configured vantage, with the same 20-row cap, as RFC 4180 CSV with `time` (RFC 3339 UTC), `state`, `stage`, `error_class`, `http_status`, `latency_ms`, `confidence`, and `detail`, linked beside the Recent probes table. It uses the target page's session access; no probes is the header alone, an unknown target is `404`, and a missing history reader or failed read is `503` |
| Target feed-corroboration CSV | **Implemented:** `GET /targets/{id}/corroboration.csv` downloads the same up-to-10 feed events the target page reads from `ScopeCorroboration` over the same 24-hour window, in the page's order, as RFC 4180 CSV with `feed`, `evidence`, `kind`, `place`, `severity` (the stored numeric value), `started_at` (RFC 3339 UTC), and `ended_at` (RFC 3339 UTC, empty while ongoing), linked beside the Feed corroboration table. It uses the target page's session access; no event (or no learned country or ASN) is the header alone, an unknown target is `404`, and a missing or failed corroboration reader is `503` |
| Target feed-corroboration JSON API | **Implemented:** `GET /api/v1/targets/{id}/corroboration` returns the same up-to-10 country- or ASN-matched events as bearer-authenticated JSON with the CSV's fields (`feed`, `evidence`, `kind`, `place`, `severity`, `started_at`, `ended_at`, the last omitted while ongoing), from the same `ScopeCorroboration` read, 24-hour lookback, and 10-event cap in reader order. A known target with no learned country or ASN, or no matching event, is an empty list; an unknown target is `404`, and an unconfigured or failed target or corroboration reader is `503` |
| Target provenance CSV | **Implemented:** `GET /targets/{id}/sources.csv` downloads the same provenance rows the target page reads from `TargetSources`, in reader order, as RFC 4180 CSV with `source`, `fetched_at` (RFC 3339 UTC, empty when unknown), and `sha256` (the full stored hash), linked beside the Source table. It uses the target page's session access; no source is the header alone, an unknown target is `404`, and a missing or failed provenance reader is `503` |
| Target provenance JSON API | **Implemented:** `GET /api/v1/targets/{id}/sources` returns the same provenance rows the target page reads from `TargetSources`, in reader order, as bearer-authenticated JSON with the CSV's fields (`source`, `fetched_at` RFC 3339 UTC and omitted when unknown, and `sha256` the full stored hash). A known target with no recorded source is an empty list; an unknown target is `404`, and an unconfigured or failed target or provenance reader is `503` |
| Target vantages CSV | **Implemented:** `GET /targets/{id}/vantages.csv` downloads the same vantage rows the target page reads from `TargetVantages`, in reader order, as RFC 4180 CSV with `vantage`, `kind`, `role`, `country`, `state`, `measurability`, `measurability_reason`, and `since` (RFC 3339 UTC), linked beside the Vantages table. It uses the target page's session access; no vantage is the header alone, an unknown target is `404`, and a missing or failed vantage reader is `503` |
| Target vantages JSON API | **Implemented:** `GET /api/v1/targets/{id}/vantages` returns the same vantage rows the target page reads from `TargetVantages`, in reader order, as bearer-authenticated JSON with the CSV's fields (`vantage`, `kind`, `role`, `country`, `state`, `measurability`, `measurability_reason`, and `since` RFC 3339 UTC; empty optional fields omitted). A known target with no vantage is an empty list; an unknown target is `404`, and an unconfigured or failed target or vantage reader is `503` |
| Target provider-status CSV | **Implemented:** `GET /targets/{id}/provider.csv` downloads the same up-to-10 events the target page reads from `ProviderCorroboration` for the target's declared status page over the same 24-hour window, in the page's order, as RFC 4180 CSV with `feed`, `evidence`, `kind`, `place`, `severity` (the stored numeric value), `started_at` (RFC 3339 UTC), and `ended_at` (RFC 3339 UTC, empty while ongoing), linked beside the Provider status table. It uses the target page's session access; no declared page or no event is the header alone, an unknown target is `404`, and a missing or failed provider reader is `503` |
| Target provider-status JSON API | **Implemented:** `GET /api/v1/targets/{id}/provider` returns the same up-to-10 events from the target's declared status page as bearer-authenticated JSON with the CSV's fields (`feed`, `evidence`, `kind`, `place`, `severity`, `started_at`, `ended_at`, the last omitted while ongoing), from the same `ProviderCorroboration` read, 24-hour lookback, and 10-event cap in reader order. A known target with no declared page or no event is an empty list; an unknown target is `404`, and an unconfigured or failed target or provider reader is `503` |
| Target Why CSV | **Implemented:** `GET /targets/{id}/logs.csv` downloads the same newest-first log-ring lines the target page's Why? panel reads for the target host, with the same 50-line cap, as RFC 4180 CSV with `time` (RFC 3339 UTC), `level`, `message`, and `attributes` in the page's sorted `key=value` form, linked beside the Why? table. It uses the target page's session access; no line is the header alone, an unknown target is `404`, and an unconfigured log ring or failed read is `503` |
| Target Why log-lines JSON API | **Implemented:** `GET /api/v1/targets/{id}/logs` returns the same newest-first log-ring lines the target page's Why? panel reads for the target host, with the same 50-line cap, as bearer-authenticated JSON with the CSV's fields (`time`, `level`, `message`, `attributes` in the page's sorted `key=value` form) from the same debug-and-above host query. A known target with no matching line is an empty list; an unknown target is `404`, and an unconfigured or failed log ring or target reader is `503` |
| Diagnostics log-ring CSV | **Implemented (PR #276):** `GET /diagnostics/logs.csv` downloads the same newest-first log-ring records the diagnostics page reads (debug or above, up to 100), as RFC 4180 CSV with `time` (RFC 3339 UTC), `level`, `message`, and `attributes` in the page's sorted `key=value` form, linked from `/diagnostics`. It uses the diagnostics page's session access; an empty ring is the header alone, and an unconfigured ring is `503` |
| Diagnostics active debug scopes CSV | **Implemented:** `GET /diagnostics/scopes.csv` downloads the same active debug scopes the diagnostics page reads from `ActiveScopes`, in the page's order, as RFC 4180 CSV with `id`, `selectors` (the page's comma-joined `key=value` list), `level`, and `expires` (RFC 3339 UTC), linked from the Active debug scopes section. It uses the diagnostics page's session access; no active scopes is the header alone, and an unconfigured log ring is `503` |
| Sector and country daily history | **Implemented:** sector and country group headers on the board and the Atlas group table show a compact 30-cell daily strip beside the current health percentage, summed over the group's judged members from one daily batch read per page. `GET /sectors/{id}/history.csv` and `GET /countries/{cc}/history.csv` download the same days in the target CSV shape, with `no data` for a day the group did not judge and for a group with no judged targets. Unmeasurable targets stay in their quiet bucket and out of the group history. Synthetic `other` and unknown-country buckets have no export |
| Sector and country daily history JSON API | **Implemented:** `GET /api/v1/sectors/{id}/history` and `GET /api/v1/countries/{cc}/history` return the same oldest-first 30 UTC days as bearer-authenticated JSON with `date`, `judged`, `up`, `degraded`, `down`, and `state` (`up`, `degraded`, `down`, or `no data`), from the same judged-member rule and one daily batch read. A known group with no rollups is 30 `no data` rows; an unknown or synthetic group is `404`, and an unconfigured or failed source or batch reader is `503` |
| Corridor 24-hour history | **Implemented:** `GET /corridors/{id}/history.csv` downloads the same bounded 24-hour samples and current-series filter behind the corridor sparkline as RFC 4180 CSV (timestamp, vantage, series, RTT, loss, ok), linked beside the shape. A known corridor with no samples is the header alone, an unknown corridor is `404`, and a missing or failed reader is `503` |
| Corridor 24-hour history JSON API | **Implemented:** `GET /api/v1/corridors/{id}/history` returns the same current-series-filtered 24-hour samples as bearer-authenticated JSON in oldest-first order with the CSV's fields (`timestamp` RFC 3339 UTC, `vantage`, `series`, `rtt_ms`, `loss`, `ok`). A known corridor with no samples is an empty list; an unknown corridor is `404`, and an unconfigured or failed corridor reader is `503` |
| Worst right now readability ([#157](https://github.com/Greg-2600/netweather/issues/157)) | **Implemented (PR #164):** semantic ordered rows with 1-based ranks, a severity status pill, and a flag beside each name; plain reason wording with the raw code in the tooltip, labelled durations, and a two-line mobile layout that stays aligned |
| US state and city flags for US hubs ([#158](https://github.com/Greg-2600/netweather/issues/158)) | **Implemented (PR #164):** 51 bundled US state and DC SVGs (sources and licences in `THIRD_PARTY_NOTICES.md`) shown for every US hub target on the board, target pages, and worst rows; no separate city flags were bundled, so hubs use their state flag |
| Plain language info tooltips ([#161](https://github.com/Greg-2600/netweather/issues/161)) | **Implemented (PR #165):** one 155-term glossary served from `/static/glossary.json` and a CSP-safe tooltip that works on hover, keyboard focus, tap, and screen readers across the Atlas, target, and incident pages |
| Sector health on group headers | **Implemented:** each board group header and the Atlas group table show the same judged health percentage as the overview line, plus down and blocked counts. Never-up, blocked, unknown, and unmeasurable targets stay out of the percentage, and a group with no judged targets omits it |

OIDC and subscriptions are not present merely because public incident detail
pages exist. Public incident timeline records, the Atom feed, the maintenance
iCalendar feed, bounded historical uptime (percentages, the 30-day daily strip,
and its CSV), and operator-declared maintenance windows are implemented. The
Atlas attention panel shows recently closed incidents and links both feeds,
because a browser does not stay on `/incidents`. Email and webhook
subscriptions remain later and need their own delivery boundary.

---

## 5. Formerly later (all implemented)

Everything in this table was once deferred and has since shipped. It stays as
the record of the decision and its resolution; no row here is open work.

| Item | Why it was later |
|---|---|
| IPv6 as a first-class probe family | **Implemented:** `family: 4\|6` on targets; DNS/DoH/DoT AAAA queries; IPv6 literals allowed for country/network classes; netx already blocks IPv6 special-use ranges |
| DoT (853) | **Implemented:** `internal/probe/dot.go` (DNS over TLS), port 853 allowlisted |
| `macvlan` profile | **Implemented:** `compose.macvlan.yaml` override profile |
| Helm chart / systemd unit | **Implemented:** `deploy/helm/netweather` and `deploy/systemd/netweather.service` |
| Opt-in alert webhooks | **Implemented:** `internal/webhook`, `NETWEATHER_WEBHOOK_URL`/`SECRET`; best-effort POST on incident open/close |
| mTLS and signed batches for remote agents | **Implemented:** signed batches (HMAC-SHA256, `NETWEATHER_VANTAGE_SIGNING_SECRET` / `NETWEATHER_AGENT_SIGNING_SECRET`); the agent loads a client certificate pair and the ingest path requires a presented client certificate when `NETWEATHER_VANTAGE_CLIENT_CA` is set and the request arrives over TLS. Offline tests cover both sides (`internal/api/vantage_report_test.go`, `cmd/netweather/agent_test.go`) |
| Accessibility rules pass | **Implemented:** an offline DOM rules test covers the Atlas, board, login, incidents list, incident detail, target detail, map, hubs, world, corridors, coverage, feeds, IHI, and diagnostics pages; skip links, one h1, scoped headers, labelled controls, and machine-readable times (`docs/QUALITY.md` §5.8) |

---

## 6. Not planned

| Item | Reason |
|---|---|
| WAF evasion, fingerprint spoofing | The tool classifies bot protection; it does not defeat it (`ACCEPTABLE_USE.md` §9) |
| Scraping, load testing, port scanning | Out of scope by design |
| Running an exit relay | The shipped `torrc` is client-only and a test pins it |
| Telemetry or analytics | No outbound call exists except probes, feeds, self-checks, opt-in enrichment |
| A generated `openapi.yaml` | A source parser would emit a partial spec; `API.md` plus `/api/v1/meta` is the contract |
| Multi-tenant SaaS | This is a single-team, self-hosted instance |
| Default corridor endpoints | No honest default path pair exists; corridors stay configuration-driven (an operator supplies pairs they can defend) |
| QUIC/UDP-443 full handshake | Only a UDP reachability probe ships; a full QUIC/TLS handshake requires a QUIC stack (quic-go) that is not vendored, and the UDP probe already detects middlebox blocking |
| DF-bit path-MTU probe on non-Linux | Linux-only (raw socket options); other platforms use the interface-MTU self-check, which covers the documented failure mode |

---

## 7. Monitor accuracy and Tor exits (2026-12-01 DOWN analysis)

On 2026-12-01 about 438 of 1000 targets showed DOWN for roughly 11 hours. The
direct vantage lost DNS (cluster DNS), while Tor kept resolving, and a bad
target list added false DOWNs. The entries below record what shipped and what
stays open, limited to what the evidence showed.

### 7.1 Tor exit rotation: **Implemented (PR #75)**

One Tor process cycles through real exit countries. `NETWEATHER_TOR_EXIT_COUNTRIES`
defaults to `US,DE,NL,JP,SG,AU,ZA`, and `NETWEATHER_TOR_EXIT_SLOT` defaults to
`5m`. Rotation is country level only, uses Tor's own GeoIP, stores no exit IPs,
and leaves memory unchanged.

### 7.2 Host header fix: **Implemented (PR #73)**

The default `:443` and `:80` are omitted from the request URL, which fixed seven
targets that mishandled `Host: name:443`: `www.usp.br`, `www.du.ae`,
`www.ethz.ch`, `www.tim.it`, `www.yna.co.kr`, `www.a1.at`, and
`www.australia.gov.au`.

### 7.3 Monitor outage guard and hostname resolve self check: **Implemented (PR #74)**

When the monitor path is failing, confirmations are `UNMEASURABLE` with reason
`monitor path`, not DOWN. A hostname resolve self check covers the same class of
failure.

### 7.4 List and classifier fixes: **Implemented (PR #76)**

The Houston airport target is now `www.fly2houston.com`. AWS WAF 202 and
CloudFront error pages are `BLOCKED`, `tls_cert_untrusted` is `DEGRADED`, false
`VANTAGE_CHANGED` events are fixed, and the HTTP header timeout is 14s for
Cathay Pacific and other slow first byte sites. Cathay Pacific is only partly
fixed: the longer header timeout helps, but first byte can still take 8 to 10
seconds from the Azure vantage.

### 7.5 Multi nameserver country anchors and IDN country labels: **Implemented (PR #77)**

Up to 3 nameservers are used per ccTLD, and a country anchor is DOWN only when
all fail. IDN ccTLD anchors now carry real country labels instead of `XN`. The
61 IDN country code TLDs got their real country while the 90 IDN generic TLDs
stay `XN` (not a country, Region unknown).

### 7.6 IODA feed header timeout: **Implemented (PR #72)**

The IODA feed header timeout was raised to 45s because the feed answers slowly.

### 7.7 Bundled SVG country flags: **Implemented (PR #80)**

flag-icons 7.6.0 (MIT) is embedded in the binary and served by the app at `/flag/{cc}.svg`. The flags are used on tiles, country groups, target detail, the atlas and the Tor exit footer. The licence is recorded in `THIRD_PARTY_NOTICES.md`, and a guardrail test covers every SVG.

### 7.8 Target logos: **Implemented (PR #81, migration 0028)**

Each http target gets one polite `GET /favicon.ico` from its own origin through the normal probe path. The fetch has a 64 KB cap and a 5 second timeout, uses the same origin only, accepts sniffed image types only, and caches for 30 days (7 days after a failure). Logos are served from `/logo/{id}` with the generated icon as the fallback. `NETWEATHER_LOGOS=false` disables the feature. `docs/ACCEPTABLE_USE.md` was updated with the owner's approval.

### 7.9 Quarantine of never-up targets: **Implemented**

A DOWN target with at least one probe but no up observation on record is shown
with a `NEVER UP` badge and counted as `Quarantined`, not `DOWN`, so a target
that has never worked cannot inflate the outage total. A target that has not
been probed yet stays `UNKNOWN`, and a target with an up observation keeps its
normal stage badge. The live count uses the same rule as the server-rendered
count. The quarantine is a presentation rule derived from the existing state
row; it does not change the stored state or the classifier.

### 7.10 Per feed overrides: **Implemented**

**Outcome:** an operator can tune one slow or chatty feed without changing the
compiled cadence for every feed.

- `NETWEATHER_FEED_INTERVALS` and `NETWEATHER_FEED_TIMEOUTS` accept a comma list
  of `feed=duration` entries, keyed by the `NETWEATHER_FEEDS` name (`ioda`,
  `ioda-level`, `radar`, `statuspage`, `aws-status`, `gcp-status`,
  `azure-status`, `atlas`, `ris-live`). The interval bounds are 1m–24h and the
  request deadline bounds are 5s–5m; an invalid or out-of-range entry is a
  startup warning and the compiled default stays in force.
- The timeout override rebuilds only that feed's client, so the guarded dialer,
  TLS floor, redirect policy, and body caps are unchanged. A header wait never
  exceeds the overall deadline.
- Acceptance: `TestBuildFeedPollersAppliesPerFeedOverrides` and the
  `ioda-level` override branch cover valid, malformed, and out-of-range entries
  offline.

### 7.11 Open items

| Item | Status | Reason |
|---|---|---|
| Stable egress through a NAT gateway | **Later** | Paid, and needs the owner's approval. The direct vantage egress IP changes, which also made vantage change noise |
| Move the pod off the 1 GB agent VM or resize it | **Later** | Paid, and needs approval |
| Fallback probe method (HEAD or GET `/robots.txt`) for the bot wall targets | **Implemented** | `svc-booking`, `svc-reddit`, `svc-wayfair`, `svc-microsoft`, `svc-airbnb`, and `svc-amazon` use `/robots.txt` directly. An `http` probe that a bot wall classifies `BLOCKED` now retries the same origin once with `GET /robots.txt`; a `200` or `404` there records `UP_REACHABILITY` with the fallback named, while any other answer keeps the original `BLOCKED` result. The fallback is same-origin, GET-only, skips a target already on `/robots.txt`, and never turns a challenge into a clean `UP`. |
| Hub city score excludes bot walls, unmeasurable paths, and never-up targets ([#115](https://github.com/Greg-2600/netweather/issues/115)) | **Implemented** | A city marker and city block use the worst endpoint that is a real measurement. A bot challenge, an unmeasurable path, or a never-up target keeps its own tile and does not paint the city while another endpoint can be judged. When every endpoint is in that set, the city keeps that state and says so. A plain `BLOCKED` result that is not a bot challenge still counts. A bot-challenge tile names the state and shows the date the block started. The label, tooltip, and target page also name the provider when the signature identifies one (for example AWS WAF), while an unrecognised challenge keeps the generic label. The San Francisco city portal `www.sf.gov`, which challenged every probe, was replaced by `www.sfmta.com` (`svc-sfmta`) |
| Optional feeds: Cloudflare Radar, RIPE Atlas, and `ris-live-ws` | **Later** | Each is optional, off by default, and needs the owner's decision on keys or volume |
| Deploy files PR for the feed environment variables | **Implemented** | The Helm values and raw Kubernetes manifest carry the feed list, cadence and timeout overrides, IODA lookback and level limit, provider endpoints, and the statuspage, Atlas, and RIS inputs. Empty defaults keep feeds opt-in; the manifest's Radar and Atlas credentials are optional secret references |
| Atlas sections header navigation | **Implemented** | The duplicate section jump list is removed from the Atlas header. The page keeps its section ids and the map, board, search, and detail panels as the primary path, and an offline page test pins the absence of the header nav |
| Static asset revalidation | **Implemented** | The global `no-store` policy made every page load fetch the embedded CSS, JavaScript, JSON, and SVG assets again. They now carry a weak `ETag` derived from the embedded bytes and `Cache-Control: public, max-age=0, must-revalidate`, so a repeat load revalidates with `If-None-Match` and gets `304`; an upgrade changes the tag. HTML, API responses, feeds, icons, and logos keep their existing cache rules |
| `serve_stale` through NodeLocal DNSCache (or the cluster DNS cache) | **Later** | So a short cluster DNS outage does not blank the direct vantage. This is infrastructure on the live cluster and needs the owner's approval |
| k3s upgrade persistence of CoreDNS patches | **Later** | A k3s upgrade can overwrite manual CoreDNS ConfigMap or Corefile patches, so the DNS fix must be made persistent, for example through a HelmChartConfig or the k3s manifests directory, and checked after every upgrade |

### 7.12 Faster IODA lookback tuning: **Implemented (PR #90)**

`NETWEATHER_IODA_LOOKBACK` bounds the events and summary window to 24h by
default (1h–24h). Operators can set a shorter window so the slow feed answers
faster, and invalid values warn and keep the default. PR #72 raised the timeout;
a shorter `from` window also keeps the response small. Offline tests cover the
query window and both pollers.

### 7.13 Target sanity check: **Implemented**

`netweather seed --check` probes new or changed targets before writing them. It
resolves and dials through the same guarded instruments as the monitor, verifies
the expected HTTP status, and refuses the whole seed when any target fails, so a
typo or a dead endpoint does not become a scheduled probe. Existing unchanged
targets are skipped, `--check --diff` is a check-only preview, and the default
seed path stays offline and unchanged.

Acceptance: offline tests use the fake internet for a healthy target, an
unexpected status, a transport failure, and a broken TLS handshake, plus
command-path tests that prove a failed check writes no targets and an unchanged
target is not re-probed.

### 7.14 Per vantage measurability: **Implemented, optional follow ups open**

Measurability moves from the single `target.measurability` column to
`target_state`, so each vantage carries its own calibration and one vantage's
bot wall cannot speak for another. The primary `local` vantage keeps writing
the transitional `target.measurability` alias, but readers use `target_state`.

1. Stale Tor vantage handling at startup: **done (PR #93)**.
2. Migration `0029` plus store write and read plumbing: **done (PR #96)**.
3. Refresh and classifier rules (corroboration and timeout): **done (PR #98)**. Maintenance refreshes every enabled vantage; the 80% BLOCKED rule is per vantage; a confirmed up/up_reachability corroborator marks a BLOCKED or timing-out vantage unmeasurable; and the primary flips only for a wall or a post-TLS stall, not a clean connect timeout.
4. Query cutover off the `target.measurability` alias: **done (PR #99)**.
   Health, coverage, verdict, scope sampling, the board snapshot, metrics, and
   the doctor read the query vantage's `target_state.measurability`; a missing
   per-vantage row reads as `ok`. The `local` alias is still written.
5. `skip_vantages` configuration: **Implemented (PR #97)**. A target can be
   omitted from listed vantage ids or kinds (`tor`, `local`) at load and on
   reload, including before the Tor selection cap. It is config-only and adds
   no database column.
6. UI and API exposure of per vantage measurability: **Implemented (PR #100)**.
   The store's vantage reader carries the calibration, reason, and change time.
   The drawer shows a measurability column and the escaped reason without
   replacing the primary state heading, and the quiet section names the rendered
   vantage, default `local`. Both target endpoints put `measurability`, and a
   non empty `measurability_reason`, on each vantage row, while the top level
   field follows the request vantage.
7. Optional follow ups: **Implemented**. The target level alias is dropped
   (migration `0030`); every reader and writer uses `target_state`. The footer
   now counts unmeasurable targets per Tor exit from that same row, without
   changing the target total or adding a schema change. The 25 target Tor
   budget is spent on measurable hosts first: a target the exit has calibrated
   as unmeasurable moves behind measurable and not-yet-calibrated hosts, with
   id order as the stable tie-break, so a wall cannot take a slot from a host
   the exit can actually see.

Acceptance so far: offline tests cover the migration backfill, a local
refresh, a non-primary refresh that leaves the alias and local row alone,
corroboration in both directions, a wall or timeout lifting at one vantage
without touching another, the conservative primary stall and connect-timeout
cases, the all-vantage wrapper, unknown `skip_vantages` ids rejected at load,
and skipped targets omitted from the matching work list. The query cutover is
covered by a Tor-only and a local-only wall fixture across the board, health,
coverage, verdict, scope, metrics, and doctor readers. UI and API exposure is
covered by store, web, and API tests for a target that is unmeasurable only on
Tor and ok on local, the escaped reason, the quiet section naming, the request
vantage alias, and the per exit footer count that stays quiet at zero. The Tor
selection order is covered offline for known unmeasurable hosts, a partially
filled cap, an empty calibration, and the per-vantage store read.

### 7.15 Corridors on real in-city endpoints and Tor exit use (Greg, Dec 7, 2026)

| Item | Status |
|---|---|
| Corridors on real in-city endpoints ([#159](https://github.com/Greg-2600/netweather/issues/159)) | **Implemented (PR #163):** field-trial corridors point at RIPE Atlas anchors that sit in the named cities on TCP/443, keep stable ids, and record the near/far path difference with a fresh baseline per endpoint and vantage series, plus the table explanation and per-row vantage column |
| Tor exit use in prod and corridors ([#160](https://github.com/Greg-2600/netweather/issues/160)) | **Implemented (PR #163):** corridors sample through a pinned Tor exit near the from city where the deployment runs one and otherwise fall back to direct with the label and log stating so, with the baseline bound to the same exit and path; the default rotation list moved from BR to ZA after Onionoo showed zero running BR exits |

---

## 8. How work is accepted

1. `go run ./internal/devtool verify` is green (format, vet, lint, tests,
   coverage gates, build).
2. A behaviour change has a test that fails without it, and the doc that
   describes it is updated in the same change.
3. Container-visible changes extend `devtool compose`; browser-visible changes
   extend the Playwright suite.
4. Every commit is signed off (`git commit -s`), and a user-visible change adds
   a `CHANGELOG.md` line.
5. Before picking work, read the queue above and run
   `gh pr list --state open` plus `gh pr list --state merged --limit 40`. A row
   covered by an open PR stays unclaimed, and a merged item moves into the
   shipped record instead of being implemented twice.
