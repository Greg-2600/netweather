# Changelog

Behaviour changes are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses
`<major>.<minor>.<patch>` tags from the release job. The detailed record of
every commit is the git history; this file exists so an operator can read what
changed between two images without it.

## [Unreleased]

### Added

- Direct-vantage probing can now spread instrument calls across up to `NETWEATHER_WORKERS` goroutines (default `4`, capped by `GOMAXPROCS`) so CPU-heavy DNS steps use more cores without changing what leaves the container. Due order, per-host serialization, the global rate ceiling, and recorded result order are unchanged; malformed or out-of-range worker counts refuse startup. Tests cover parallel execution, out-of-order completion, and ordered recording.
- An incident's affected targets can now be read as JSON at
  `GET /api/v1/incidents/{id}/targets`. It returns the same targets behind the
  incident page's Affected targets list and
  `/incidents/{id}/targets.csv` from the same `IncidentByID` read and
  point-lookup builder, in reader order, with `id`, `label` (the page's
  `Name (host)` label or raw id fallback), and `last_up` (RFC 3339 UTC,
  omitted when no last-seen-up timer is shown). The additive
  bearer-authenticated endpoint is `GET` and `HEAD` only; an incident with no
  affected targets is an empty list, an unknown incident is `404`, and an
  unconfigured or failed incident reader is `503`.
- An incident's overlapping feed events can now be read as JSON at
  `GET /api/v1/incidents/{id}/corroboration`. It returns the same up-to-20
  events behind the incident page's Feed corroboration table and
  `/incidents/{id}/corroboration.csv` from the same `Corroboration` read, in
  reader order, with the CSV's fields: `feed`, `evidence`, `kind`, `place`,
  `severity` (the stored numeric value), `started_at` (RFC 3339 UTC), and
  `ended_at` (RFC 3339 UTC, omitted while ongoing). The additive
  bearer-authenticated endpoint is `GET` and `HEAD` only; an incident with no
  overlapping event is an empty list, an unknown incident is `404`, and an
  unconfigured or failed incident or corroboration reader is `503`.
- An incident's archived probes can now be read as JSON at
  `GET /api/v1/incidents/{id}/probes`. It returns the same oldest-first probes
  behind the incident page's Probes around the event table and
  `/incidents/{id}/probes.csv` from the same `IncidentProbes` read with the same
  40-row cap, with the CSV's fields: `time` (RFC 3339 UTC), `state`, `stage`,
  `error_class`, `http_status`, `latency_ms`, `confidence`, and `detail`. The
  additive bearer-authenticated endpoint is `GET` and `HEAD` only; an incident
  with no archived probes is an empty list, an unknown incident is `404`, and an
  unconfigured or failed incident or archive reader is `503`.
- An incident's stored ranked attribution rows can now be read as JSON at
  `GET /api/v1/incidents/{id}/attribution`. It returns the same rows behind the
  incident page and `/incidents/{id}/attribution.csv` from the same
  `IncidentByID` read, ordered by rank with equal ranks kept in the reader's
  order, with the CSV's fields: `rank`, `kind`, `value`, `failing`, `total`,
  `share`, and `score` (the raw stored numbers, not the page labels). The
  additive bearer-authenticated endpoint is `GET` and `HEAD` only; an incident
  with no attribution is an empty list, an unknown incident is `404`, and an
  unconfigured or failed incident reader is `503`.
- Feed health can now be read as JSON at `GET /api/v1/feeds/status`. It
  returns the same feed-health rows behind the feeds page and
  `/feeds/status.csv` from the same `FeedStates` read, in the same order,
  without reading the event log, with the CSV's fields: `feed`, `last_ok_at`
  and `next_poll_at` (RFC 3339 UTC, empty when unrecorded),
  `consecutive_failures`, `status` (`stale`, `error`, or `ok`), and
  `last_error` (empty when none). The additive bearer-authenticated endpoint is
  `GET` and `HEAD` only; a missing feed reader or no state rows is an empty
  list, and a failed state read is `503`.
- A corridor's 24-hour sample history can now be read as JSON at
  `GET /api/v1/corridors/{id}/history`. It returns the same
  current-series-filtered samples behind the corridor page sparkline and
  `/corridors/{id}/history.csv` from the same bounded trailing-24-hour read, in
  oldest-first order, with the CSV's fields: `timestamp` (RFC 3339 UTC),
  `vantage`, `series`, `rtt_ms`, `loss`, and `ok`. The additive
  bearer-authenticated endpoint is `GET` and `HEAD` only; a known corridor with
  no samples is an empty list, an unknown corridor is `404`, and an
  unconfigured or failed corridor reader is `503`.
- A target's vantage comparison can now be read as JSON at
  `GET /api/v1/targets/{id}/vantages`. It returns the same rows behind the
  target page's Vantages table and `vantages.csv` from the same `TargetVantages`
  read, in reader order, with the CSV's fields: `vantage`, `kind`, `role`,
  `country` (omitted when no pinned country applies), `state`, `measurability`
  (defaulting to `ok`), `measurability_reason` (omitted when measurable), and
  `since` (RFC 3339 UTC, omitted when unknown). The additive
  bearer-authenticated endpoint is `GET` and `HEAD` only; a known target with
  no vantage row is an empty list, an unknown target is `404`, and an
  unconfigured or failed target or vantage reader is `503`.
- The world view's country summary can now be read as JSON at
  `GET /api/v1/world`. It returns the same worst-first country rows behind the
  world page and `/world.csv` from a shared `board.SummarizeCountries` builder:
  `code`, target count, worst state label, per-state counts, and the optional
  feed event and bounded level fields (`feed`, `feed_severity`, `level`,
  `level_source`, `level_raw`, omitted when no evidence applies). The additive
  bearer-authenticated endpoint is `GET` and `HEAD` only; a fleet with no
  learned country is an empty list, an unconfigured or failed board snapshot is
  `503`, and a missing or failed optional evidence reader leaves those fields
  off rather than failing the rows.
- The placed US hub endpoints behind the hub view and `hubs.csv` can now be
  read as JSON at `GET /api/v1/hubs`. It returns the same rows from the shared
  hub builder in city-worst and endpoint-severity order, with `city`, `state`,
  `site`, `id`, `host`, `state_label`, `stage`, and `error_class`; malformed
  names and non-`us/hub` targets are omitted. The additive
  bearer-authenticated endpoint is `GET` and `HEAD` only; no placed endpoint
  is an empty list, an unconfigured source or failed snapshot is `503`, and
  the internal error stays in the log.
- A sector or country group's 30-day daily uptime strip can now be read as
  JSON at `GET /api/v1/sectors/{id}/history` and
  `GET /api/v1/countries/{cc}/history`. It returns the same oldest-first 30
  UTC days the board header strip and `/sectors/{id}/history.csv` /
  `/countries/{cc}/history.csv` show, summed over the group's judged members
  from one daily batch read, with `date`, `judged`, `up`, `degraded`, `down`,
  and `state` (`up`, `degraded`, `down`, or `no data`). Unmeasurable targets
  stay in the quiet bucket and are excluded, and a sector id may contain
  slashes while a country code is matched case-insensitively. The additive
  bearer-authenticated endpoints are `GET` and `HEAD` only; a known group
  with no rollups is 30 `no data` rows, an unknown or synthetic group is
  `404`, and an unconfigured or failed source or batch reader is `503`.
- A target's provenance rows can now be read as JSON at
  `GET /api/v1/targets/{id}/sources`. It returns the same rows behind the
  target page's Source table and `sources.csv` from the same `TargetSources`
  read, in reader order, with the CSV's fields: `source`, `fetched_at`
  (RFC 3339 UTC, omitted when unknown), and the full stored `sha256`. The
  additive bearer-authenticated endpoint is `GET` and `HEAD` only; a known
  target with no recorded source is an empty list, an unknown target is `404`,
  and an unconfigured or failed target or provenance reader is `503`.
- A target's Why? log-ring lines can now be read as JSON at
  `GET /api/v1/targets/{id}/logs`. It returns the same newest-first lines
  behind the target page's Why? panel and `logs.csv` for the target host
  (debug or above, up to 50, reversed from the ring's oldest-first query),
  with the CSV's fields: `time` (RFC 3339 UTC), `level`, `message`, and
  `attributes` in the page's sorted `key=value` form. The additive
  bearer-authenticated endpoint is `GET` and `HEAD` only; a known target with
  no matching line is an empty list, an unknown target is `404`, and an
  unconfigured or failed log ring or target reader is `503`.
- A target's declared provider-status events can now be read as JSON at
  `GET /api/v1/targets/{id}/provider`. It returns the same up-to-10 events
  behind the target page's Provider status table and `provider.csv` from the
  same `ProviderCorroboration` read for the target's declared `status_url` over
  the same 24-hour lookback and 10-event cap, in reader order, with the CSV's
  fields: `feed`, `evidence`, `kind`, `place`, `severity` (the stored numeric
  value), `started_at` (RFC 3339 UTC), and `ended_at` (RFC 3339 UTC, omitted
  while ongoing). The additive bearer-authenticated endpoint is `GET` and
  `HEAD` only; a target with no declared status page or no event is an empty
  list, an unknown target is `404`, and an unconfigured or failed target or
  provider reader is `503`.
- A target's matching feed corroboration can now be read as JSON at
  `GET /api/v1/targets/{id}/corroboration`. It returns the same up-to-10
  external events behind the target page's Feed corroboration table and
  `corroboration.csv` from the same `ScopeCorroboration` read over the same
  24-hour lookback and 10-event cap, in reader order, with the CSV's fields:
  `feed`, `evidence`, `kind`, `place`, `severity` (the stored numeric value),
  `started_at` (RFC 3339 UTC), and `ended_at` (RFC 3339 UTC, omitted while
  ongoing). The additive bearer-authenticated endpoint is `GET` and `HEAD`
  only; a target with no learned country or ASN, or no matching event, is an
  empty list, an unknown target is `404`, and an unconfigured or failed target
  or corroboration reader is `503`.
- A target's matching active maintenance windows can now be read as JSON at
  `GET /api/v1/targets/{id}/maintenance`. It returns the same windows behind
  the target page's Planned maintenance section and `maintenance.csv` in reader
  order from one bounded 50-row `MaintenanceWindows` read, using the same
  active and component-token matching rules, with the CSV's fields: id,
  components, reason, starts_at and ends_at (RFC 3339 UTC), completed_at
  (omitted for active windows), and state (`active`). The additive
  bearer-authenticated endpoint is `GET` and `HEAD` only; a known target with
  no matching active window is an empty list, an unknown target is `404`, and
  an unconfigured or failed target or maintenance reader is `503`.
- A target's confirmed state transitions can now be read as JSON at
  `GET /api/v1/targets/{id}/changes`. It returns the same newest-first
  transitions behind the target page's State changes table and `changes.csv`
  for the configured vantage, with the same 20-row cap, from one bounded
  `StateChanges` read, with the CSV's fields: changed_at (RFC 3339 UTC), from,
  to, and reason. The additive bearer-authenticated endpoint is `GET` and
  `HEAD` only; an unknown target is `404`, a known target with no transitions
  is an empty list, and an unconfigured or failed reader is `503`.
- A target's 24-hour hourly rollup buckets can now be read as JSON at
  `GET /api/v1/targets/{id}/hourly`. It returns the same oldest-first `1h`
  buckets behind the target page's Last 24 hours strip and `hourly.csv`, from
  one bounded trailing-24h series read, with the CSV's fields: time (RFC 3339
  UTC bucket start), observations, up, degraded, down, blocked, unknown,
  healthy (up + degraded), ewma_50_ms, and ewma_95_ms. The additive
  bearer-authenticated endpoint is `GET` and `HEAD` only; an unknown target is
  `404`, a known target with no rollups is an empty list, and an unconfigured
  or failed reader is `503`.
- An incident's public timeline can now be read as JSON at
  `GET /api/v1/incidents/{id}/timeline`. It returns the same opened, closed,
  and operator-annotation milestones the incident page renders and
  `timeline.csv` exports, in page order, using one shared builder. The
  annotation's text stays on the incident object rather than being copied into
  a milestone sentence. The additive bearer-authenticated endpoint is `GET` and
  `HEAD` only; an unknown id is `404`, and an unconfigured or failed incident
  reader is `503`.
- The board, world, incidents, and feeds pages now link their existing CSV
  exports beside the relevant tables: `/board.csv`, `/world.csv`,
  `/incidents.csv`, and `/feeds.csv`, each with a stable `data-testid`. The
  feeds page keeps its existing feed-status link and adds the event-log link.
  No route or schema change; offline page tests pin each href and label.
- A target's matching active maintenance windows can be downloaded at
  `GET /targets/{id}/maintenance.csv`. It reads the same bounded 50-row window
  list as the target page and selects the same active, uncompleted windows that
  name the target in reader order, as RFC 4180 CSV with CRLF records and the
  columns id, components, reason, starts_at, ends_at, completed_at, and the
  derived state. The route uses the target page's session access and is linked
  beside the Planned maintenance section; no match is the header alone, an
  unknown target is `404`, and an unconfigured or failed maintenance reader is
  `503`.
- A target's 24-hour hourly history can be downloaded at
  `GET /targets/{id}/hourly.csv`. It reads the same oldest-first `1h` rollup
  buckets behind the target page's Last 24 hours strip from one bounded
  trailing-24h series call, as RFC 4180 CSV with CRLF records and the columns
  time (RFC 3339 UTC bucket start), observations, up, degraded, down, blocked,
  unknown, healthy (up + degraded), ewma_50_ms, and ewma_95_ms. The route uses
  the target page's session access and is linked beside the strip; no rollup is
  the header alone, an unknown target is `404`, and an unconfigured or failed
  series reader is `503`.
- An incident's timeline can be downloaded at `GET /incidents/{id}/timeline.csv`.
  It reads the incident row through the same `IncidentByID` lookup and renders
  the same opened, closed, and operator-annotation milestones the incident page
  shows, in page order. The RFC 4180 CSV has CRLF records and the columns time
  (RFC 3339 UTC), state, and text. The route uses the incident page's session
  access and is linked beside the Timeline; an empty timeline is the header
  alone, an unknown incident is `404`, and an unconfigured or failed incident
  reader is `503`.
- A target's Why? log lines can be downloaded at `GET /targets/{id}/logs.csv`.
  It reads the same newest-first log-ring lines the target page reads for the
  target host (debug or above, up to 50), with time (RFC 3339 UTC), level,
  message, and attributes in the page's sorted `key=value` form, quoted as RFC
  4180 CSV with CRLF records. The route uses the target page's session access
  and is linked beside the Why? table; no line is the header alone, an unknown
  target is `404`, and an unconfigured log ring or failed read is `503`.
- A target's declared provider-status events can be downloaded at
  `GET /targets/{id}/provider.csv`. It reads the same up-to-10 events the
  target page reads from `ProviderCorroboration` for the target's declared
  status page over the same 24-hour window, in the page's order, as RFC 4180
  CSV with CRLF records and the columns feed, evidence, kind, place, severity,
  started_at (RFC 3339 UTC), and ended_at (RFC 3339 UTC, empty while ongoing).
  The route uses the target page's session access and is linked beside the
  Provider status table; a target with no declared page or no event is the
  header alone, an unknown target is `404`, and an unconfigured or failed
  provider reader is `503`.
- A target's vantage comparison can be downloaded at `GET /targets/{id}/vantages.csv`.
  It reads the same rows the target page reads from `TargetVantages`, in reader
  order, as RFC 4180 CSV with CRLF records and the columns vantage, kind, role,
  country, state, measurability, measurability_reason, and since (RFC 3339
  UTC). The route uses the target page's session access and is linked beside
  the Vantages table; no vantage is the header alone, an unknown target is
  `404`, and an unconfigured or failed vantage reader is `503`.
- A target's provenance can be downloaded at `GET /targets/{id}/sources.csv`.
  It reads the same rows the target page reads from `TargetSources`, in reader
  order, as RFC 4180 CSV with CRLF records and the columns source, fetched_at
  (RFC 3339 UTC, empty when unknown), and sha256 (the full stored payload
  hash). The route uses the target page's session access and is linked beside
  the Source table; no source is the header alone, an unknown target is `404`,
  and an unconfigured or failed provenance reader is `503`.
- A target's country- or ASN-matched feed corroboration can be downloaded at
  `GET /targets/{id}/corroboration.csv`. It reads the same up-to-10 feed events
  the target page reads from `ScopeCorroboration` over the same 24-hour window,
  in the page's order, as RFC 4180 CSV with CRLF records and the columns feed,
  evidence, kind, place, severity, started_at (RFC 3339 UTC), and ended_at
  (RFC 3339 UTC, empty while ongoing). The route uses the target page's session
  access and is linked beside the Feed corroboration table; no event is the
  header alone, an unknown target is `404`, and an unconfigured or failed
  corroboration reader is `503`.
- An incident's affected targets can be downloaded at
  `GET /incidents/{id}/targets.csv`. It reads the same target list the incident
  page gets from `IncidentByID`, in the reader's order, and labels each target
  through the same point lookup (falling back to the raw id when the board row
  cannot be read). The RFC 4180 CSV has CRLF records and the columns id, label,
  and last_up (RFC 3339 UTC, empty when the page shows no last-seen-up timer).
  The route uses the incident page's session access and is linked beside the
  Affected targets list; no targets is the header alone, an unknown incident is
  `404`, and an unconfigured or failed incident reader is `503`.
- An incident's overlapping feed corroboration can be downloaded at
  `GET /incidents/{id}/corroboration.csv`. It reads the same up-to-20 feed
  events the incident page reads from `Corroboration`, in the page's order, as
  RFC 4180 CSV with CRLF records and the columns feed, evidence, kind, place,
  severity, started_at (RFC 3339 UTC), and ended_at (RFC 3339 UTC, empty while
  ongoing). The route uses the incident page's session access and is linked
  beside the Feed corroboration table; no overlapping event is the header
  alone, an unknown incident is `404`, and an unconfigured or failed incident
  or corroboration reader is `503`.
- An incident's ranked attribution candidates can be downloaded at
  `GET /incidents/{id}/attribution.csv`. It reads the same stored attribution
  rows the incident page's Attribution table shows, in rank order, as RFC 4180
  CSV with CRLF records and the columns rank, kind, value, failing, total,
  share (the stored ratio), and score. The route uses the incident page's
  session access and is linked beside the table; no attribution is the header
  alone, an unknown incident is `404`, and a missing or failed incident reader
  is `503`.
- An incident's archived probes can be downloaded at
  `GET /incidents/{id}/probes.csv`. It reads the same oldest-first probes the
  incident page's "Probes around the event" table shows, with the same 40-row
  cap, as RFC 4180 CSV with CRLF records and the columns time (RFC 3339 UTC),
  state, stage, error_class, http_status, latency_ms, confidence, and detail.
  The route uses the incident page's session access and is linked beside the
  table; no archived probes is the header alone, an unknown incident is `404`,
  and a missing or failed incident or archive reader is `503`.
- The diagnostics page's active debug scopes can be downloaded at
  `GET /diagnostics/scopes.csv`. It writes the same time-boxed scopes the page
  reads from `ActiveScopes`, in the page's order, with id, selectors (the
  page's comma-joined key=value list), level, and expires (RFC 3339 UTC),
  quoted as RFC 4180 CSV with CRLF records. The route uses the diagnostics
  page's session access and is linked from the Active debug scopes section; no
  active scopes is the header alone, and an unconfigured log ring is `503`.
- A target's recent probes can be downloaded at
  `GET /targets/{id}/probes.csv`. It reads the same newest-first observations
  the target page shows for the configured vantage with the same 20-row cap,
  with time (RFC 3339 UTC), state, stage, error_class, http_status, latency_ms,
  confidence, and detail, quoted as RFC 4180 CSV with CRLF records. The route
  uses the target page's session access and is linked beside the Recent probes
  table; no probes is the header alone, an unknown target is `404`, and a
  missing reader or failed read is `503`.
- The coverage page's stale-target list can be downloaded at
  `GET /coverage/stale-targets.csv`. It reads the coverage panel once and
  writes the same rows the page renders in the page's order, with id, host,
  state, last_probe (RFC 3339 UTC), and age_seconds, quoted as RFC 4180 CSV
  with CRLF records. A never-probed target leaves last_probe and age_seconds
  empty. The route uses the coverage page's session access; no stale targets
  is the header alone, and a missing or failed reader is `503`. The coverage
  page links the export beside the Stale targets section.
- The diagnostics log ring can be downloaded at `GET /diagnostics/logs.csv`.
  It writes the same newest-first records the diagnostics page reads (debug or
  above, up to 100), with time (RFC 3339 UTC), level, message, and attributes
  in the page's sorted `key=value` form, quoted as RFC 4180 CSV with CRLF
  records. The route uses the diagnostics page's session access and is linked
  from that page; an empty ring is the header alone, and an unconfigured ring
  is `503`.
- A target's confirmed state changes can be downloaded at
  `GET /targets/{id}/changes.csv`. It reads the same newest-first transitions
  the target page shows for the configured vantage with the same 20-row cap,
  with changed_at (RFC 3339 UTC), from, to, and reason, quoted as RFC 4180 CSV
  with CRLF records. The route uses the target page's session access and is
  linked beside the State changes table; no transitions is the header alone,
  an unknown target is `404`, and a missing reader or failed read is `503`.
- The Internet Health Index components can be downloaded at `GET /ihi.csv`.
  It writes the components from one index build, scored first in the page's
  order and then the dropped components in the page's order, with index_score,
  component, outcome, score, weight, evidence_at, and reason, quoted as RFC 4180
  CSV with CRLF records. The route uses the IHI page's session access and is
  linked from that page; an index with no components is the header alone, and
  an unconfigured health index is `503`.
- The coverage sector table can be downloaded at `GET /coverage/sectors.csv`.
  It reads the coverage panel once and writes the same sector rows the page
  renders in the page's order, with sector, total, measurable, unmeasurable,
  and coverage, quoted as RFC 4180 CSV with CRLF records. The route uses the
  coverage page's session access; no sector with a target is the header alone,
  and a missing or failed reader is `503`. The coverage page links the export
  beside its sector table.
- The feed-health table can be downloaded at `GET /feeds/status.csv`. It writes
  the same rows the feeds page renders, in the same order, with feed, last OK
  time, next poll time, consecutive failures, the `stale`, `error`, or `ok`
  status label, and the last error, quoted as RFC 4180 CSV with CRLF records.
  The route uses the feeds page's session access and is linked from that page;
  no configured feed is the header alone, and a failed state read is `503`.
- The corridor table can be downloaded at `GET /corridors.csv`. It writes one
  row per configured corridor in the corridor page's order, with id, readable
  name, vantage, path, RTT, baseline, loss, sampled_at, state, event kind,
  since, and detail, quoted as RFC 4180 CSV with CRLF records. The route uses
  the corridors page's session access and is linked from that page; no
  configured corridor is the header alone, and a missing reader or failed
  corridor read is `503`.
- The placed US hub endpoints can be downloaded at `GET /hubs.csv`. It writes
  one row per `us/hub` endpoint in the hub view's city-worst and
  endpoint-severity order, with city, state, site, id, host, the tile's state
  label, stage, and error class, quoted as RFC 4180 CSV with CRLF records.
  Malformed hub names stay unplaced instead of being guessed into a city/state.
  The route uses the hubs page's session access and is linked from that page; a
  fleet with no placed hub endpoint is the header alone, and a failed snapshot
  is `503`.
- The world view's country summary can be downloaded at `GET /world.csv`. It
  writes the same country rows the world view renders, in the same worst-first
  order, with code, target count, worst state, the per-state counts, and the
  optional feed event and bounded level fields, quoted as RFC 4180 CSV with CRLF
  records. The route uses the world page's session access; a fleet with no
  learned country is the header alone, and a failed snapshot is `503`.
- The current coverage blind spots can be downloaded at
  `GET /coverage/blind-spots.csv`. It reads the same blind-spot panel once and
  writes the page's buckets in the page's order, with kind, value, total,
  measurable, unmeasurable, and coverage, quoted as RFC 4180 CSV with CRLF
  records. The route uses the coverage page's session access; no blind spots is
  the header alone, and a missing or failed reader is `503`. The coverage page
  links the export beside its blind-spot table.
- Feed events can be downloaded at `GET /feeds.csv`. It writes the same bounded
  newest-first external events the feeds page reads, honouring the page's
  `limit` (default 50, cap 200), with feed, kind, severity, country, ASN,
  external id, started, observed, and ended times, quoted as RFC 4180 CSV with
  CRLF records. The route uses the feeds page's session access; an empty event
  list is the header alone, and a failed read is `503`.
- The declared maintenance windows can be downloaded at `GET /maintenance.csv`.
  It is the same bounded selection as `GET /maintenance.ics` (upcoming and
  active, plus those completed in the last 30 days, at most 100), with id,
  components, reason, starts and ends times, completion time, and a derived
  `planned`, `active`, or `completed` state, quoted as RFC 4180 CSV with CRLF
  records. The route uses the incidents page's session access; an empty
  selection is the header alone, and a missing or failed reader is `503`.
- The board snapshot can be downloaded at `GET /board.csv`. It writes the same
  targets the board renders, in source order, after the same `focus`, `country`,
  and `region` selection; `group` and `density` are layout only and do not
  change the rows or their order. The columns are id, name, host, class,
  country, sector, state label, stage, error class, and the newest detail
  sentence, quoted as RFC 4180 CSV with CRLF records. The route uses the board's
  session access; an empty filtered fleet is the header alone, and a failed
  snapshot is `503`.
- The incident log can be downloaded at `GET /incidents.csv`. It is the same
  bounded newest-first list the incidents page reads (at most 100), with id,
  opened and closed times, verdict, scope, headline, and the operator
  annotation, quoted as RFC 4180 CSV with CRLF records. The route uses the
  incidents page's session access; an empty log is the header alone, and a
  missing or failed reader is `503`. The annotation is in the export and still
  stays out of the Atom feed.
- The coverage page's daily trend can be downloaded at
  `GET /coverage/history.csv?scope=…&value=…&days=…`. It applies the same
  scope, value, and 1–365 day validation as `GET /api/v1/coverage/history` and
  reads the same bounded daily snapshots, writing date, scope, value, total,
  measurable, blocked, unmeasurable, and coverage as RFC 4180 CSV with CRLF
  records. The coverage trend links the global 14-day file.
- A corridor's 24-hour samples can be downloaded at
  `GET /corridors/{id}/history.csv`. The file is the same bounded read and the
  same current-series filter behind the corridor sparkline: timestamp, vantage,
  series, RTT, loss, and ok, quoted as RFC 4180 CSV with CRLF records. A known
  corridor with no samples is the header alone, an unknown corridor is `404`,
  and a missing or failed reader is `503`. The corridor row links the export
  beside the 24-hour shape.
- Sector and country group headers on the board and in the Atlas group table
  now show a compact 30-day daily strip beside the current health percentage.
  Each day is summed over the group's judged members from one daily batch read
  for the page, using the same up/degraded/down rule and the same "no data"
  cell as the target strip. `GET /sectors/{id}/history.csv` and
  `GET /countries/{cc}/history.csv` download those days in the target CSV shape;
  a group with no judged targets is 30 `no data` rows, and unmeasurable targets
  stay out of the group history. Synthetic `other` and unknown-country buckets
  have no export.
- A target's 30-day daily uptime strip is now available as JSON at
  `GET /api/v1/targets/{id}/history`. It returns the same 30 UTC days as the
  target page and its CSV export, oldest first, from one daily rollup read:
  date, judged observations, up, degraded, down, and the cell state. A known
  target with no history is 30 `no data` rows, an unknown target is `404`, and
  `/api/v1/meta` advertises `target_history` when the reader is wired.
- `/metrics` now exports feed freshness as
  `netweather_feed_last_success_timestamp_seconds{feed}` and
  `netweather_feed_consecutive_failures{feed}`, from the same feed-state read
  that backs `/feeds` and the API. A feed that has only ever failed reports a
  last-success timestamp of `0`, so Prometheus can alert on a silent feed
  without opening the page. The labels carry the feed name only, never an event
  payload.
- A bot challenge now names the wall's provider when the classifier's
  signature identifies one (for example `Bot challenge (AWS WAF)`), and the
  target page repeats the plain-language explanation and the first blocked
  date below the state. The stored state stays `BLOCKED`; an unrecognised
  challenge keeps the generic label, and a plain blocked result is unchanged.
- The Atlas page, which is what a browser shows in place of `/incidents`,
  lists the five most recently closed incidents next to the open ones and
  links the incident Atom feed. When maintenance windows are configured it
  also links the maintenance calendar. A resolved outage stays on the
  timeline instead of disappearing from the only page a browser renders.
  The incidents list shows the same links in the page.
- A target's 30-day daily uptime strip can be downloaded at
  `GET /targets/{id}/history.csv`. The file is the same daily rollup the strip
  draws: date, judged observations, up, degraded, and down counts, and the
  cell state, with a day that has no judged observations marked `no data`.
  It uses the target page's session, is linked beside the strip, and is quoted
  as CSV (RFC 4180) with `Content-Disposition: attachment`. The read is the
  strip's single 30-day daily query.
- The target page now draws a 30-day daily uptime strip next to the existing
  24h, 7d, and 30d percentages. Each cell is one UTC day from the same daily
  rollups. A day is up when every judged observation was up or degraded,
  degraded when some were down but at least half were up or degraded, and down
  when fewer than half were. Unknown, blocked, and missing observations stay
  out of the percentage. A day with no judged observations, or outside the
  one-year daily retention, is no data and is never shown as up. The three
  percentages are unchanged.
- The incidents list now has an Atom 1.0 feed at `GET /incidents.atom` for the
  newest 50 incidents. Each entry links to the incident page and summarizes
  the open or closed state and the affected component names. The feed uses the
  same session access as the incidents page. It does not include annotation
  text, target addresses, probe detail, or vantage data. Email and webhook
  subscriptions remain later.
- A sector or country group says `learning n/28` on the board header and in the
  Atlas group table when that group's own hour-of-week baseline is still below
  21 of 28 samples. The health percentage stays the current judged share. A
  mature group omits the note, so a new sector does not look as settled as the
  rest of the fleet. CDN, state, region, stage, and ASN lenses are not given a
  count: the first four are not baselines, and ASN rows are not sampled.
- An active maintenance window is now listed on the board, not only on the
  incidents page. A target page lists it when a component token equals that
  target's id, host, sector, class, or CDN, either as a bare token or as
  `field=value`. Future and completed windows stay on the incidents page. A
  window remains context: it does not change a verdict or suppress detection.
- Board group headers and the Atlas group table now show each group's judged
  health percentage, using the same definition as the overview line, plus the
  down and blocked counts. A target that has never been up is left out of both
  the percentage and the down count. A group with no judged targets omits the
  percentage instead of showing 0% or 100%.
- A US hub city's marker and block colour now follow the worst endpoint that
  is a real measurement. A bot challenge, an unmeasurable path, or a target
  that has never been up keeps its own tile and does not paint the city while
  another endpoint can be judged. When every endpoint is in that set, the city
  keeps that state and says so. A plain blocked result that is not a bot
  challenge still counts. The stored state and the target list are unchanged.
- A board tile for a bot challenge now shows the date the block started, not
  only in the hover title. It is still stored as `BLOCKED` and is still not an
  outage; the date simply says how long this vantage has been challenged. A
  plain blocked tile is unchanged.
- Corridors now measure the path they name. The field-trial endpoints are RIPE
  Atlas anchors physically in each city (near first, far second), not CDN
  fronted websites, and an optional `via: tor:CC` times the pair through a Tor
  exit near the from city so the shared circuit overhead cancels. The sample is
  the median far connect minus the median near connect; loss counts only failed
  far attempts and a dead near vantage records nothing, so a Tor circuit failure
  cannot open a loss step. Samples carry `vantage` and a `series` key
  (`vantage|near,far`), and the page, API, and detector read only the current
  series, so an endpoint or vantage change starts a fresh baseline. Migration
  `0032` adds the four columns additively. `/api/v1/corridors` gains `vantage`,
  `near`, `far`, `near_ms`, and `far_ms`, and the Atlas table gains a Vantage
  column, a plain-language sentence, and `collecting baseline` for a series with
  fewer than eight samples.
- The default Tor rotation list is now `US,DE,NL,JP,SG,AU,ZA`. Brazil had zero
  running Tor exits on 2026-12-07 and produced zero probes for three days; South
  Africa had ten running exits. The total Tor volume is unchanged because the
  country count is the same, and `NETWEATHER_TOR_DAILY_MB` is untouched.
- Corridor samples through Tor share that vantage's existing daily byte budget.
  A pinned sidecar samples its corridors every five minutes; in rotation mode
  the rotor samples a country's corridors after verification and before the
  agent steps, bounded by 90 seconds, so one sample lands about every 35 minutes
  and two consecutive samples about every 70 minutes.
- The raw Kubernetes manifest now sets `NETWEATHER_METRICS=true`, and
  `deploy/k8s/monitoring` adds a ServiceMonitor that scrapes `/metrics` with the
  existing `netweather-auth` token by Secret reference, plus a PrometheusRule
  with three alerts (target down, `/healthz` not ready, rising open incidents)
  and promtool tests. A scheduled `uptime` workflow checks the public `/healthz`
  every 15 minutes with no credentials, and `docs/MONITORING.md` documents
  enabling metrics, token rotation, and a PromQL query set. Applying the
  monitoring objects in the live cluster is a maintainer step.
- The Atlas, target pages and incident pages now show plain language info tips on
  technical labels, section headings and table columns. Every term comes from
  one same origin glossary, `internal/web/static/glossary.json`, so the wording
  stays consistent and a new term is one JSON entry (#161).
- US hub targets now show their state flag from the bundled Wikimedia Commons
  set (`us-ca` through `us-wy`, plus `us-dc`). The flag appears beside the name
  in Worst right now, on board target tiles, on target pages, and in the Atlas
  and Hubs city block headers. Hub tiles also show the state code such as `CA`
  instead of `unknown` or nothing.
- An `http` target that a bot wall classifies `BLOCKED` now retries the same
  origin once with `GET /robots.txt` (the reachability recipe in `DESIGN.md`
  §5.3). A `200` or `404` there records `UP_REACHABILITY` with the fallback
  named in the reason; any other answer keeps the original `BLOCKED` result.
  The retry is same-origin GET, adds no port, and is skipped when the target
  already probes `/robots.txt`, so a challenge never becomes a clean `UP`.
- The reference Helm chart now matches the canonical `deploy/k8s` manifests:
  named `http` port, the same startup/readiness/liveness probes and security
  contexts, and a Secret-backed `NETWEATHER_UI_TOKEN`, with CI lint/render
  checks and tests (#9).
- The Helm chart and the raw Kubernetes manifest now carry the feed environment
  variables: `NETWEATHER_FEEDS`, the per-feed interval and timeout overrides,
  the IODA lookback and level limit, provider endpoint overrides, and the
  statuspage, Atlas, and RIS inputs. Empty defaults keep feeds opt-in, so an
  operator who sets none polls nothing new. In the raw manifest the Radar token
  and Atlas key are optional references to `netweather-feed-secrets`, and a
  missing secret only leaves that feed credential unset.
- Measurability is stored per vantage on `target_state` (migration `0029`),
  with a nullable reason and the time the flag last changed. The migration
  copies the existing `target.measurability` onto the primary `local` rows and
  leaves other vantages at `ok`. `RefreshMeasurability` writes the per-vantage
  row and still updates `target.measurability` only for `local`, so health,
  coverage, verdicts, and the UI keep their current behaviour during the
  transition.
- Maintenance refreshes measurability for every enabled vantage, not only
  `local`. The 80% BLOCKED rule stays per vantage, and a corroborating vantage
  that is `UP` or `UP_REACHABILITY` now marks a BLOCKED or timing-out vantage
  unmeasurable on that path alone. Timeout share is the seven-day `rollup_5m`
  `down` share qualified by the latest timeout error class, so no migration or
  new rollup column was added. The primary stays conservative: a clean connect
  timeout does not make `local` unmeasurable, only a wall or a post-TLS stall
  that meets the seven-day, ten-sample bar. Only `local` still updates the
  `target.measurability` alias, and probing continues at the configured
  interval.
- The target drawer's vantages table now has a measurability column and shows
  that vantage's reason, escaped and short, without touching the primary state
  heading. The board's quiet section names the rendered vantage (for example,
  "Unmeasurable on local") so a filtered view is not read as a global give up.
- `GET /api/v1/targets` and `GET /api/v1/targets/{id}` now include
  `measurability` on each vantage row, plus `measurability_reason` when it is
  set. The top level `measurability` matches the request vantage (default
  `local`), which keeps the old field during the alias period.
- Targets accept `skip_vantages:`, a list of vantage ids or kinds that must
  not probe them. The kind `tor` covers every `tor`/`tor-*` exit and `local`
  covers the direct vantage; a target skipped for Tor is removed before the
  25-slot selection cap, so another eligible host takes the slot. The target
  row stays enabled and no timeouts accrue on the skipped vantage. Unknown,
  empty, or duplicate entries are a startup error, and an explicit id that is
  not running is refused at serve and on reload. There is no migration or
  database column.
- `netweather seed --check` probes new or changed targets before writing them.
  It resolves and dials through the same guarded instruments as the monitor,
  verifies the expected HTTP status, and refuses the whole seed when a target
  fails, so a typo or a dead endpoint does not become a scheduled probe.
  Unchanged targets are skipped, `--check --diff` is a check-only preview, and
  the default seed path is unchanged and needs no network.
- IODA's query window is tunable with `NETWEATHER_IODA_LOOKBACK` (default 24h,
  bounded 1h–24h). Operators can set a shorter window to make the slow events
  and summary endpoints answer faster, and one setting applies to both `ioda`
  and `ioda-level`. An invalid value warns and keeps the compiled 24h default.
  No new dependency or outbound call was added.
- Feed polling cadence and request deadlines can be tuned per feed with
  `NETWEATHER_FEED_INTERVALS` and `NETWEATHER_FEED_TIMEOUTS` (`feed=duration`
  entries keyed by the `NETWEATHER_FEEDS` name, bounded to 1m–24h and 5s–5m).
  An invalid entry warns and leaves the compiled default, and the guarded
  dialer, TLS floor, redirect policy, and body caps are unchanged.
- DOWN targets that have been probed but have never been observed up are
  quarantined: the board shows a `NEVER UP` badge and counts them as
  `Quarantined` instead of `DOWN`, so a permanently broken target cannot
  inflate the outage total. The rule is derived from the existing state row on
  read, and a target that has not been probed yet stays `UNKNOWN`.
- Target logos are fetched in the background and cached locally. Each enabled
  `http` target is asked once for `/favicon.ico` on its own origin, through the
  same guarded dialer and User-Agent as a probe, with a 5s deadline, 64 KB cap,
  two same-origin redirects, an allowed declared image type, and matching
  image magic-byte verification; the stored type is the sniffed format's
  canonical media type. The cache is a new `target_logo` table; the board uses
  `/logo/{id}` when a verified image is
  cached and the generated `/icon/{id}.svg` otherwise. `NETWEATHER_LOGOS`
  (default `true`) controls the loop and `NETWEATHER_LOGO_REFRESH_DAYS`
  (default 30, clamped 7–90) controls the success refresh; a failure is
  negative-cached for 7 days. The loop makes at most one request every 20
  seconds, pauses with the monitor path gate, and never uses Tor. The only new
  stored body is that bounded image. No new dependency was added.
- Country DNS anchors can list up to two fallback nameservers with
  `nameservers:`. The agent asks them only after the primary fails at the
  transport, records the answering server in the probe detail, and treats the
  anchor as down only when every server fails. `netweather seed
  --country-anchors` fills the list from the delegation and the generator emits
  it. The 61 IDN country code TLDs now carry their real IANA country code
  instead of the `XN` placeholder, so region views place them on the map. The
  90 IDN generic TLDs keep `XN` because they are not tied to a country, and
  their anchors are named generic TLD rather than ccTLD. No schema, dependency,
  or outbound call was added.
- A `resolve` self-check asks the same system resolver path the hostname probes
  use for several well known names and fails only when none resolve. The names
  are configurable with `NETWEATHER_RESOLVE_CHECK_HOSTS`. A new monitor path
  gate combines that check with a reference guard: at least three direct
  reference targets, at least two thirds failing, and at least five fresh Tor
  rows with at least half up. The store read is cached for 30 seconds and fails
  open. A missing Tor vantage cannot trigger the guard. On the 2026-12-01
  incident the direct path lost DNS for about eleven hours while Tor kept
  resolving names; 438 targets were confirmed `DOWN` in one hour because the
  monitor could not see. This gate makes that condition visible instead of
  turning the board red.
- The agent logs `event=monitor_path_blocked` and
  `event=monitor_path_recovered` once per transition, with the resolve check or
  reference guard as the reason.
- Tor exit rotation lets one Tor process present several real exit countries
  without starting more sidecars. When `NETWEATHER_TOR=true` and neither
  `NETWEATHER_TOR_VANTAGES` nor `NETWEATHER_TOR_EXIT_COUNTRY` is set, the
  monitor switches the exit over the control port one country at a time and
  probes during each turn. `NETWEATHER_TOR_EXIT_COUNTRIES` sets the list
  (default `US,DE,NL,JP,SG,AU,BR`) and `NETWEATHER_TOR_EXIT_SLOT` sets the turn
  length (default `5m`, minimum `30s`, maximum `1h`). The footer then lists
  several real exit countries with their last seen times. A country that cannot
  be pinned or verified is skipped and never listed. Memory is unchanged
  because there is still one Tor process.
- Country flags are now bundled SVG images served by the app at `/flag/{cc}.svg`
  instead of regional indicator emoji, so they render on Windows. The flag is
  decorative and the country code stays as text. The artwork is flag-icons
  7.6.0 (MIT), credited in `THIRD_PARTY_NOTICES.md`, and a guardrail test checks
  every embedded file for active content or external references.

- An offline accessibility rules pass covers the Atlas, board, login, incidents
  list, incident detail, target detail, map, hubs, world, corridors, coverage,
  feeds, IHI, and diagnostics pages on every change: one heading, a skip link
  to the main landmark, a scope on every table header, labelled controls, and
  machine-readable timeline times. The legacy pages gained the same skip link
  and `main` landmark id as the primary views, and their column and row headers
  now declare `scope`. No dependency or browser requirement was added.
- Operators can declare maintenance windows through `POST /api/v1/maintenance`
  and see them, with affected components and planned/completed state, on the
  incidents page alongside real incidents. A window is context only: it never
  suppresses detection or changes a verdict. The API also lists windows
  (`GET /api/v1/maintenance`) and marks them complete
  (`POST /api/v1/maintenance/{id}/complete`). Migration `0026` adds one small
  table; no dependency, secret, or outbound call was added.
- Atlas is now the single application page at `/` (and `/atlas`): a redesigned
  map-first command view with a live SSE pulse, a global filter, click-to-pin
  markers, richer state cards, and in-page target and incident detail panels.
  Browsers requesting the old tab URLs are redirected to `/`; non-browser
  clients keep those routes for compatibility.
- GitHub Actions can deploy a released image tag to the Azure k3s VM through
  OIDC and `az vm run-command`, with no long-lived Azure credential or Actions
  secret. The workflow runs on demand with a version input or after a successful
  `release` workflow, and the `azure-production` environment requires Greg's
  review. See `docs/SECRETS.md`.
- CI publishes a multi-arch container image (`linux/amd64` and `linux/arm64`)
  to GHCR on every push to `main`, tagged `sha-<commit>` (immutable) and `main`
  (moving), after every blocking gate passes. Pull requests build the image
  without pushing. The publish job alone gets `packages: write` and uses only
  `GITHUB_TOKEN`; tagged releases stay on the signed `release.yml` path. Tag
  rules are in `docs/IMAGE.md` §6.1 (#8).
- Added `devtool lint-all` for local Go, Dockerfile, and full-history secret linting.
- Incident detail pages now show a chronological timeline with open, closed,
  and operator-annotation milestones. The timeline uses existing incident
  records and adds no storage or dependency.
- The target drawer now shows bounded historical uptime for 24 hours, 7 days,
  and 30 days from the retained rollups. Missing, unknown, and blocked
  observations are excluded from the percentage, and a window with no judged
  observations says so rather than inventing a number.
- The UI font now uses a larger native sans-serif stack with improved
  text rendering; no font download or runtime asset is added.
- Startup logs include the build date, and HTTP access logs record a default
  `200` status for handlers that return without an explicit write or status.
- RIS Live shutdown and EOF paths now drain queued frames before flushing,
  preventing a disconnect from dropping the last BGP events.
- The field-trial fleet grows from 749 to 1000 quality-gated real targets while
  preserving every existing id. The 251 additions are 60 second ccTLD NS
  anchors from the IANA root zone, 25 distinct root-zone glue IPs, and 166
  egress-verified public service endpoints. Service additions deepen telecom,
  government, health, and education while adding breadth across banking, cloud,
  developer, news, retail, airline, and social sectors. Bot-challenged hosts were
  excluded rather than approached with a new identity. Schema stays at 25, with
  no status URLs, city/state fields, or runtime fetches added;
  `scripts/check_fieldtrial.sh` now expects 1000 targets.
- Zero-infrastructure telephony-adjacent evidence feeds: the field trial now
  polls verified public Statuspage JSON from Twilio, Telnyx, and Verizon plus
  RIPEstat BGP updates for nine verified public operator ASNs. Statuspage rows
  are labelled provider-reported; RIS rows are labelled IP-routing
  corroboration. Both stay in `external_event`/`feed_state`, never declare a
  target `DOWN`, and are explicitly not SMS or PSTN health measurements.
- The board gains a **Region** grouping lens and `?region=` filter. Continents
  are derived from each target's existing country code by a checked-in map
  generated from public-domain Natural Earth 10m data; there is no schema change,
  no config field, and no runtime fetch. Unmapped and non-geographic codes get
  an explicit "Region unknown" bucket. The label is a grouping fact, not a
  measured hosting location.
- `/hubs` adds a contiguous-US Albers equal-area projection above the treemap.
  The 34 city aggregates reuse their published approximate city-centre anchors,
  now projected through the same frame as the same-origin Natural Earth 110m
  state-outline SVG. Markers carry worst-state colour, endpoint count, and an
  explicit "approximate city centre, not measured hosting location" hover title;
  clicking one jumps to its city block. An unanchored label stays in the treemap
  and is counted in a note. No scripts, third-party assets, or runtime fetches.
- `/corridors` adds a self-contained equirectangular projection above the table.
  It places only the configured operator `from`/`to` labels at approximate
  city-centre anchors and draws a straight line between known pairs, split at
  the antimeridian for Pacific corridors. Hover or focus text repeats that the
  labels are not measured locations and the line is not a physical or undersea
  cable route. No scripts, third-party assets, or runtime map fetches are added.
- `/world` keeps its country-tile grid and adds a self-contained equirectangular
  projection above it. Country circles are placed at public geographic centres
  from `mledoze/countries`; diamonds are approximate city-centre anchors for the
  existing `City, ST hub — site` labels. Markers reuse the board's state classes
  and glyphs, and each has an accessible hover/focus label with its identity,
  target count, worst state, and feed reason where one exists; every marker links
  back to the matching board or hub view. Hub titles say plainly that an anchor
  is not a verified hosting location. The base map is a simplified public-domain
  Natural Earth silhouette served from `/static`, so no third-party script, map
  service, or data fetch is needed.
- `/atlas` adds a map-first "Everything, all tabs" page. Its hero combines the
  country, US-hub-label, and corridor projections on the same self-origin world
  silhouette; below it are the board, treemap, countries, hubs, corridors,
  coverage, incidents, feeds, IHI, and diagnostics data. The page consumes the
  same extracted server-side builders as the individual routes, so a number on
  the atlas cannot drift from its source page. Server-rendered hover text and a
  small same-origin `/static/atlas.js` provide CSS hover cards and click-to-pin
  detail; optional readers say when they are unavailable. No external scripts,
  inline scripts, third-party map services, or runtime data fetches are added.
- `/hubs` maps real US airport and city-portal targets with the same health
  treemap as `/map`: one city block per `City, ST hub — site` group on sector
  `us/hub`, one box per endpoint, worst cities and sites first. The 42 targets
  that stayed blocked from every vantage were replaced with egress-verified
  public endpoints under their original ids; that replacement pass kept the
  fleet at 749 and the schema at 25. `scripts/check_fieldtrial.sh` now checks
  the hub blocks.
- One bounded DNS timeout retry: a lost UDP datagram gets a second attempt
  inside the existing 5s budget, while negative answers, policy blocks, and
  malformed replies remain final. `NETWEATHER_DNS_RETRIES` (0–2) and
  `NETWEATHER_DNS_RETRY_DELAY_MS` (0–200) are the opt-out/tuning knobs.
- Multi-continent Tor corroboration: `NETWEATHER_TOR_VANTAGES` runs several
  client-only Tor sidecars with pinned exits (DE, JP, AU, SG, CL, MX in the
  field trial). Each exit's real country is verified through its own SOCKS hop,
  each has an independent probe subset, pace, and byte budget, and one failed
  exit no longer stops the others. Target drawers and the API show each
  vantage's verified country and continent.
- A bounded live IODA overlay: the opt-in `ioda-level` feed polls IODA's ranked
  `/v2/outages/summary` every five minutes and stores at most 25 countries
  (`country_level`, migration `0025`). `/world` shows a clearly labelled
  relative level beside IODA's raw score and event count; it never calls IODA
  from a page view and never invents an absolute probability.
- An opt-in real-time RIS Live WebSocket stream (`ris-live-ws`) alongside the
  RIPEstat poller, with per-ASN `UPDATE` subscriptions, batched events,
  ping/pong, bounded reconnect backoff, and egress-policy dialing.
- `scripts/deploy_fieldtrial.sh` (POSIX deploy) and `scripts/check_fieldtrial.sh`
  (health, fleet, auth, /map, /world, /atlas, /hubs, /corridors, feed, and Tor
  verification plus soak) for the field trial, mirroring the Windows deploy script.
- Ten operator-supplied corridors in the field-trial config (and its generator):
  real public TCP:443 endpoint pairs for the design's path pairs, each verified
  to connect before inclusion. `/corridors` now shows live RTT and loss samples.
  The project still ships no default endpoint list; these belong to this trial.
- `state_change` at `INFO`: one line per confirmed transition, written after the
  batch commits, with the same reason string the drawer reads.
- Per-stage `TRACE` records (`event=probe_stage`) from the guarded dialer
  (`dns`, `tcp`) and the HTTP instrument (`http`), selected by a time-boxed
  debug scope; nothing is emitted at the normal level.
- `netweather debug enable --until <RFC 3339>`, alongside `--for`.
- A recorded-response classifier fixture set and its parser, covering the
  challenge, block, rate-limit, legal, origin-error, configuration-error,
  reachability, semantic-pass, semantic-mismatch, and JS-shell branches.
- The Feeds status page now lists recent external events, not only feed
  health, matching /api/v1/feeds.
- A stock-market style cluster map at /map that answers "how healthy is the
  internet?" at a glance. It defaults to health clustering (long-running
  outages → recent outages → blocked → degraded → no data → healthy), packed
  most-urgent first; sector/country/ASN clustering remain available. Tile and
  cluster area grow with severity and time in state, so a long outage is large
  and a healthy target is a compact heat-map cell. A front panel leads with the
  reachable percentage, per-state counts, the longest outage, and the eight
  worst targets ranked by severity × duration; each row links to the detail.
  Tile colour is a diverging green→amber→red scale, labels are gated on box
  size (compact ticker / full name / colour-only with a full tooltip) so names
  are never cut off, and clicking a tile opens its target detail. ccTLD anchors
  now carry expanded names from CLDR and IANA ("NP ccTLD" is "Nepal ccTLD",
  "UZ ccTLD" is "Uzbekistan ccTLD"; IDN labels show their English country name
  and Unicode form), so codes are understandable at a glance on every page.
  Every tile now has a styled hover card (and an equivalent accessible label)
  naming what the target is — root server, ccTLD, resolver, network anchor or
  public service — with its endpoint, raw signal, time in state and a plain
  English explanation of why the classifier gave it that status. Root servers
  keep their letter on small tiles (`ROOT A`, not four identical `ROOT` labels).
- An early field-trial deployment: `scripts/gen_fieldtrial_targets.py` builds a
  749-target config from the IANA root zone (399 ccTLD anchors, 100 network
  anchors, 240 real public services, 10 references); `compose.fieldtrial.yaml`
  and `scripts/deploy_fieldtrial.ps1` deploy it with the local + Tor vantages.
  The deploy script supports `-DryRun`, `-NoBuild`, and image-tag rollback; the
  two-hour scheduler now calls it instead of the legacy standalone deploy.
- Opt-in alert webhooks: `NETWEATHER_WEBHOOK_URL` (and optional
  `NETWEATHER_WEBHOOK_SECRET`) POSTs on incident open and close. Best-effort;
  delivery failures are logged and never block detection.
- DNS-over-TLS (`dot`) instrument on port 853, reusing the DNS wire format
  over a TLS connection, with the same RCODE handling as `dns`.
- Signed batches for remote vantage agents: HMAC-SHA256 over the body,
  verified by the primary when `NETWEATHER_VANTAGE_SIGNING_SECRET` is set;
  optional client-certificate (mTLS) loading on the agent.
- QUIC/UDP-443 middlebox probe: `internal/probe/quic.go` sends a UDP
  datagram to port 443 and reports whether the path is blocked.
- DF-bit path-MTU probe: `internal/probe/pmtu_linux.go` (Linux; stub elsewhere).
- Target provenance in the API detail and the drawer: the seed or config that
  produced a row and the SHA-256 of that payload.
- A config-reload banner that names a rejected edit and the reason; the previous
  target set stays live.
- The optional RIPE Atlas software-probe profile and its README; netweather
  never reads from it.

### Changed

- The Azure k3s deploy path now runs `scripts/deploy_azure_k3s.sh`, which
  records the current Deployment revision and images and rolls back to that
  revision if the image update, rollout, or public `/healthz` check fails,
  confirming the restored images and health before exiting non-zero. The script
  supports `--dry-run`, and offline Go tests with fake `sudo` and `curl` cover
  the success, failure, and rollback paths (issue #11). `docs/SECRETS.md`
  documents rollback for both deploy targets, local verification, and the
  maintainer approval gate.
- The Azure Terraform module now validates variable formats, such as CIDR
  blocks, ports, the SSH public key, the image tag, and the auto shutdown time,
  without changing any default. `deploy/azure/REVIEW.md` records the review of
  the live module for issue #10, and `deploy/azure/README.md` adds the review
  outcome, a review checklist, a link to `docs/SECRETS.md`, and a warning that
  `terraform destroy` would delete the production VM `netweather-agent-1`.

- Startup UI configuration errors now name the `NETWEATHER_UI_*` setting that
  was rejected, never echo a token value, and fail early on a malformed
  `NETWEATHER_UI_ALLOW_PUBLIC` boolean or out-of-range listener port. Offline
  table-driven tests pin the messages and offline helper tests check the Tor
  limit errors name their settings.
- API endpoints with recognized query parameters now reject repeated values
  (`limit`, `cursor`, `open`, `format`, `from`, `to`, `days`, `value`, and the
  other documented filters and selectors) with `400 invalid_argument` before a
  reader or exporter runs, instead of `url.Values.Get` quietly picking the first
  value. Unknown query parameters are still ignored, including when repeated.
  Offline table-driven tests cover every recognized endpoint parameter and pin
  unknown-parameter compatibility.
- The UI event stream's watcher-less heartbeat interval is injectable and still
  defaults to 15 seconds, so a deployment that leaves it unset keeps the same
  proxy keepalive. With no board watcher, `GET /events` sends `retry: 3000`
  and then only `: heartbeat` comments, with no state or data frames, and
  returns when the request is cancelled. An offline test drives that path
  with a short ticker. Streams that have a watcher, including their incident
  and log frames, are unchanged.
- Embedded static CSS, JavaScript, JSON, and SVG assets now carry a weak
  `ETag` computed from the embedded bytes and a
  `Cache-Control: public, max-age=0, must-revalidate` policy. A repeat page
  load revalidates with `If-None-Match` and gets `304 Not Modified` instead of
  downloading the asset again; an upgrade changes the tag. HTML, API
  responses, feeds, icons, and logos keep their existing cache rules.
- The field-trial fleet replaces 27 targets that Tor exits or datacenter IPs
  could not reach with equivalents verified both directly and over Tor:
  `svc-akasa`→`svc-allianceair`, `svc-npm`→`svc-npmregistry`,
  `svc-oxford`→`svc-edinburgh`, `svc-unimelb`→`svc-uwa`,
  `svc-acer`→`svc-uwaterloo`, `svc-govza`→`svc-gcis`, `svc-oecd`→`svc-wto`,
  `svc-ecosia`→`svc-qwant`, `svc-a1austria`→`svc-magenta`,
  `svc-a1bulgaria`→`svc-a1group`, `svc-vodafone`→`svc-o2uk`,
  `svc-vodafoneau`→`svc-amaysim`, `svc-airtelin`→`svc-free`,
  `svc-americamovil`→`svc-claro`, `svc-att`→`svc-iinet`,
  `svc-ally`→`svc-halifax`, `svc-amex`→`svc-rbc`,
  `svc-bbva`→`svc-virginmoney`, `svc-barclays`→`svc-natwest`,
  `svc-atlassian`→`svc-postman`, `svc-aldi`→`svc-otto`,
  `svc-asus`→`svc-unc`, `svc-anthropic`→`svc-uchicagomed`,
  `svc-ap`→`svc-sfmta`, `svc-adidas`→`svc-epb`, `svc-akamai`→`svc-mdmta`,
  and `svc-anz`→`svc-soundtransit`. The total stays at 1002, and the
  US-hub names keep the `City, ST hub — site` form the UI parses. Microsoft,
  Airbnb, and Amazon now probe `/robots.txt`, which answers where the root is
  challenged, and `cctld-tn` uses `ns2.nic.fr` instead of the lame
  `ns-tn.afrinic.net`.
- Serve startup now disables targets that are absent from the loaded config,
  matching the reload path, so a renamed target cannot keep an enabled row and
  a frozen state. History is retained.
- Board and Atlas tiles now carry only the fields their templates read. The
  per-tile view no longer copies certificate issuer, expiry, pin and chain
  details, DNS divergence, ASN, prefix, CDN, probe, port, tier, or interval;
  the target drawer already reads those from the full target row. The tile
  shrinks from 640 to 336 bytes, so on the 1,000-target hermetic Atlas
  benchmark one render falls from 3.72 MB to 3.37 MB per op (about 9% less) and
  grouping the same fleet falls from 1.09 MB to 0.75 MB per op (about 32%
  less), with allocation count unchanged and no response shape change.
- The board render now orders and partitions the fleet through index slices
  instead of copying every `board.Target` twice. The one Atlas snapshot is
  shared and never mutated, and only the small int slice moves during the
  severity sort. On the 1,000-target hermetic Atlas benchmark one render falls
  from 4.81 MB to 3.72 MB per op (about 23% less), and ordering the same fleet
  falls from 549 KB and roughly 0.8–1.5 ms to an 8 KB index slice and about
  0.25 ms. Allocation count is unchanged, so the saving is bytes and copy cost
  rather than a new cache or dependency.
- The write path now reads the five newest observations for a target through
  `probe_target_ts` and orders them by probe time instead of insertion id.
  SQLite previously chose the vantage-first index for the `vantage_id`
  predicate and then scanned and sorted the target's whole 72-hour history on
  every probe. On the hermetic record benchmark a single reference target with
  72 hours of history falls from 4.97 ms to 0.25 ms per record, and a sixteen
  target batch from 100 ms to 2.44 ms, with allocations unchanged. Ordering by
  probe time also judges a late backfill against the day its timestamps belong
  to.
- The ten-minute retention pass now deletes old rows through indexes on the
  age-out columns instead of scanning every retained row. Migration `0031`
  adds indexes to the three rollup tiers, `probe_archive`, `scope_sample`,
  `external_event`, `self_check`, and `dns_observation`. On a 125,000-row
  hermetic fixture the steady-state prune falls from about 4.6 ms to 0.11 ms
  (≈40×); the cost is about 20–25 bytes per retained rollup/scope row, roughly
  75 MB at the field-trial fleet.
- The bounded Tor target selection now spends each exit's 25 slots on hosts
  that exit has not calibrated as unmeasurable first, using id order as the
  stable tie-break. A target still fills a free slot, but a known wall no longer
  takes a slot ahead of a host the exit can actually see. The read uses the
  existing per-vantage `target_state.measurability` row; an empty or failed
  calibration read keeps the previous id order, and there is no migration or
  new network call.
- The Tor exits footer now counts how many of an exit's probed targets are
  `unmeasurable` on that exit, shown in parentheses only when non zero. The
  target total still counts every probed target, so an exit that cannot see a
  host is visible without pretending the host was not probed. The count comes
  from the existing per-vantage `target_state.measurability` column, so there is
  no migration and no new network call.
- The reference Helm chart now keeps the data PVC on `helm uninstall` with
  `helm.sh/resource-policy: keep` and rejects the reserved
  `NETWEATHER_UI_TOKEN`, `NETWEATHER_TOR`, and `NETWEATHER_TOR_SOCKS` keys under
  `env`, because the chart sets them itself (#9).
- Health, coverage, verdict, scope sampling, the board snapshot, `/metrics`,
  and `netweather doctor` now read measurability from the query vantage's
  `target_state` row instead of the global `target.measurability` alias. A
  target blocked only on Tor therefore no longer disappears from the default
  local health and quiet accounting, and one vantage's wall cannot leak into
  another. A vantage that has not yet probed a target has no row and reads as
  `ok`, not as the primary alias. The `target.measurability` alias is still
  written for `local`, and there is no migration or UI/API shape change.
- A Tor vantage left enabled by an earlier rotation or pinned deployment is
  now disabled when the live configuration no longer includes it. Its row and
  probe history are kept, so returning to that mode re-enables the same id. The
  board footer therefore stops showing a stale unpinned `tor` row beside the
  pinned exit countries. No database migration was added.
- The field-trial fleet now probes `/robots.txt` for `svc-booking`,
  `svc-reddit`, `svc-wayfair`, `svc-ap`, `svc-vodafone`, and `svc-acer`, and
  adds `svc-sars` (`www.sars.gov.za`, government) and `svc-ku`
  (`www.ku.ac.ke`, education) for 1002 targets (408 services). `svc-uonbi`
  stays as a certificate canary because the host presents an incomplete chain
  (`tls_cert_untrusted`). The IODA lookback item is renumbered ROADMAP 7.12 so
  the still-open 7.11 remains free for the Atlas header navigation work.
- The Atlas header no longer carries a duplicate section navigation; the page
  keeps its in-page section ids and the board, map, and detail panels as the
  primary way to move around. This removes the last jump list left after the
  intro text and footer links were removed in #66.
- While the monitor path gate is on, `http_timeout`, `http_reset`,
  `dns_timeout`, `dns_error`, `tcp_timeout`, `tls_handshake`, and DoH timeouts
  classify `UNMEASURABLE` with high confidence rather than `DOWN`. Answers such
  as NXDOMAIN, certificate errors, received HTTP statuses, and `tcp_refused`
  are unchanged, and the port 53 and MTU reasons keep precedence.
- Atlas live updates no longer reload the whole page: state and snapshot events
  patch tiles and counts in place, so filters, dialogs, and scroll position stay
  put. Corridors now include a 24-hour RTT history graph with baseline markers.
- The unauthenticated login page now displays the configured access token in the
  page body instead of the `NETWEATHER_UI_TOKEN_FILE` hint. Anyone who can load
  the page can read the token, so treat it as a public value.
- `/corridors` now shows the operator's readable path label as the corridor
  name, keeps the stable id underneath, and shows the real configured endpoint
  pair in the Path column. Both cells have hover text that separates the
  measured hosts from the approximate CDN labels; when no endpoints are
  configured the page says so instead of inventing a host.
  `scripts/check_fieldtrial.sh` now checks those names and endpoint hovers too.
- The coverage page no longer calls a 100%-measured five-target sector `low`.
  `low` now means under 80% measurable; `small` means an adequately measured
  sector with fewer than 20 measurable targets, so a thin but fully measured
  sector is not described as weak.
- The target drawer is no longer capped at the login card's 26rem width. Its
  metadata and evidence tables now use the page width, with slightly larger
  text so probe details are readable without zooming.
- Service targets were rebalanced into the thin airline, education, health, and
  social sectors using real public endpoints under their existing ids. The fleet
  stays at 749 targets and schema 25; no per-target city or state fields were
  added.
- `/api/v1/meta` capabilities are computed from the wired dependencies, so a
  disabled action (trace, target control, a reader) is not advertised.
- The dashboard's pause and annotation audit lines carry the request id, like
  the API's.
- The compose Tor client points at the sidecar service (`tor:9050`); the
  binary's own default remains `127.0.0.1:9050`.
- An HTTP target may name a request `path`, which is how the robots.txt recipe is
  configured rather than silently rewritten.
- A DNS target's identity now includes its `qname` (migration 0024), so one
  authoritative nameserver can serve many country anchors without collapsing
  them into a single target.
- The Atlas page no longer shows its intro text ("Everything, all tabs", the
  explanatory paragraph, and the "One map, every view" heading). The page
  heading stays in the document as visually hidden text for screen readers.
- The "Pause probing" and "Resume probing" button is removed from the browser
  UI, together with the browser only `/pause` and `/resume` routes. The probe
  kill switch stays available through `POST /api/v1/pause` and
  `POST /api/v1/resume`, and the "Probing is paused" banner still shows when
  the API has paused probing.
- Large groups of up targets collapse to save screen space. On the board, a
  group that has a problem and more than 5 up targets keeps every down,
  degraded, blocked or otherwise non up tile visible and puts the up tiles in a
  closed "N up" disclosure; every group header shows its up count. On the
  Atlas and `/world` country grids, more than 5 countries that are entirely up
  collapse into a "N countries up" disclosure. A live update that turns an up
  tile into a problem opens the disclosure, and a search hit opens the
  enclosing groups.
- The footer has a "Tor exits" disclosure. It lists the Tor exit countries this
  instance actually uses, with how many targets were probed through each and the
  last probe time (a `<time>` element with the absolute time in its title), read
  from the existing `vantage` and `target_state` tables. It says "Tor probing is
  not active." when Tor is off and "No Tor exit has been used yet." before the
  first probe. Country level only: no exit address or relay fingerprint is read,
  stored or shown. No schema change and no new network call.
- Country flags are shown consistently: on board tiles beside the host, in the
  header of a group built by country, and on the target detail page, as well as
  on the country grids. They are the same decorative flag on every surface and
  now use the bundled SVG set served by the app, so they render on Windows as
  well. The country code stays as text and in the tile's `aria-label`
  (", country DE"), so a flag is never the only carrier, and a target without a
  learned country or with an invalid code gets no flag.
- Down items show when they were last seen up ("last seen up 3h 12m ago", the
  absolute time in the title and in a `<time datetime>`) on board tiles, the
  target detail panel and the incident's affected targets, and group headers
  show the longest down time. The timer ticks in the browser from a server
  rendered age with no per second request. **Database migration `0027`** adds
  the nullable `target_state.last_up_at` and backfills it from retained probes;
  a pre-migration backup is taken first. A target with no up observation on
  record says so instead of showing a time.

### Removed

- The transitional `target.measurability` alias is gone. Migration `0030` drops
  the column after every reader and writer moved to the per-vantage
  `target_state` value, so one vantage's calibration cannot disagree with a
  derived copy. The pre-migration backup remains the rollback point.

### Fixed

- `GET /api/v1/export` now rejects a repeated `format` parameter with `400`
  instead of silently taking the first value, so an ambiguous `csv`/`jsonl`
  request cannot produce a misleading file. Boundary contract tests also pin
  the format allowlist, RFC 3339 parsing, `from < to`, the exact 31-day cap,
  default bounds, and that invalid requests never call the exporter.
- Interrupted `GET /api/v1/export` streams no longer look like complete files.
  CSV and JSONL exports stop producing rows on a reader error, writer error, or
  client disconnect, log `event=export_failed` with the request's `request_id`,
  and end with the HTTP trailer `X-Netweather-Export-Status` set to `complete`
  or `incomplete`; a missing trailer also means the stream was cut off. The
  trailer is declared before the body and sent after it, so the export is still
  streamed without buffering. Offline tests cover failures before and after the
  first row, client disconnects, writer errors, and the trailer on the wire.
- On-demand traceroute no longer spends one of the instance's ten hourly runs
  when the request fails before a walk starts. A bad target id, a missing
  target, a target-lookup error, or a host that does not resolve leaves the
  shared budget untouched on both the API and the dashboard, so ten real walks
  are still available afterwards. The API still answers those preflight
  failures with the existing 404 or 503, and the eleventh real run is still
  `429` with `Retry-After`. The dashboard still states an unresolvable host
  and an exhausted budget on the trace page. Method, authentication, and CSRF
  checks are unchanged. Offline tests cover both surfaces.
- Generated target icons now send `Content-Security-Policy: default-src 'none'`.
  `GET /icon/{id}.svg` and a `/logo/{id}` response that falls back to the
  generated SVG use the same inert policy as a cached logo, so opening the
  image directly cannot load script or other network resources. The SVG markup
  is unchanged. Offline handler tests assert the header on the direct icon,
  the logo fallback, and a cached logo.
- Incident annotation, maintenance-window create, and debug-scope create now
  accept only the media type `application/json`. A parameter such as
  `charset=utf-8` is still accepted. A missing type, another type, or a
  prefix such as `application/jsonp` is `415 invalid_argument` before the
  body is read. Vantage reports use the same check.
- `POST /api/v1/vantages/{id}/reports` now accepts only one JSON object and
  requires `Content-Type: application/json` (a charset parameter is still
  accepted). A missing or other media type is `415`; unknown fields or
  trailing data are `400`. Both are rejected before any probe is recorded.
  HMAC-SHA256 still covers the raw body bytes, and `netweather agent` already
  sends `application/json`.
- The board's CSV download link now carries the active `focus`, `country`,
  and `region` filters, so the downloaded snapshot matches the filtered board
  view. An unfiltered board still links to plain `/board.csv`.
- `netweather doctor --json` now writes the documented error envelope when a
  fatal check fails, instead of a success envelope beside exit code 1. The
  human table is unchanged, and a warning still returns the data envelope.
- A long probe step no longer reads as `STALE` while it is still running. Probes
  are now written to the store in small batches (25 probes or 5 seconds) with
  each probe's real timestamp, so `last_probe_at`, the board's "last cycle"
  line and the live stream advance throughout the step. Reference targets are
  probed first, and a cancelled or budget-stopped step still saves the probes
  it already measured.
- `scripts/gen_fieldtrial_targets.py` now emits the same 408 service targets
  and `GET /robots.txt` paths as `config/fieldtrial-targets.yaml`, so
  regenerating the field-trial fleet no longer restores the Tor-hostile
  targets retired in #199 or the `www.sf.gov` hub target from #115.
- Tapping an info tip label on a phone no longer closes the tip about 0.2 s
  after it opens. The compatibility mouse events that follow a touch are
  ignored for a short window, while a real mouse hover still opens and closes
  the tip as before.
- Worst right now is now a readable compact list. Ranks start at 1, the row
  uses fixed named grid areas so the flag cannot shift the other fields, the
  name gets the flexible column and ellipsizes with a full-name tooltip, and
  narrow screens use two tidy lines. Status is a coloured pill that still names
  the state. Raw reason codes such as `http_timeout` are replaced with plain
  wording such as "Request timed out", with the raw code in the tooltip, and
  the duration is labelled such as "down for 10d 20h".
- Atlas section links now resolve. Each section carries an `id` matching its
  name, so the in-page heading links, the diagnostics footer link, and the
  Internet Health Index chips scroll to a real target instead of doing nothing.
  A test checks every in-page link on the page.
- Atlas hero stat boxes size to their labels. Long states such as
  "Up (reachability only)", "Unmeasurable", and "Quarantined" wrap inside the
  border instead of painting past it, and the row stays aligned at 375px and
  1280px.
- The Atlas header chips (live pill, verdict, health index, and version) and
  the board state chips wrap long text inside their borders instead of
  spilling past them at phone and desktop widths.
- The Atlas header filter is removed. It did not change the map, and the
  markup, script, and style that only served it are gone.
- The pin panel no longer offers "Open the full view". A browser has no
  separate map page; that link only reloaded Atlas.
- Tor exit rotation now sends the country inside braces,
  `SETCONF ExitNodes={DE} StrictNodes=1`, instead of a bare `DE`. Tor reads a
  bare value as a relay nickname, so no circuit could be built in 1.0.7, every
  country waited for a circuit and was reported unavailable, and no Tor exit was
  ever pinned. A controller that refuses the connection while Tor starts is now
  retried for the same country, up to five attempts five seconds apart, before
  that country is skipped.
- HTTP and DoH target URLs now omit the port when it is the scheme default
  (`443` for HTTPS, `80` for HTTP), so the request Host header is
  `www.example.com` rather than `www.example.com:443`. An explicit non default
  port is still kept in both the URL and the Host header, IPv6 literals stay
  bracketed, and the probe still dials the target's port. The old form made
  several sites reject an otherwise healthy target with 503, 404, 400, 403, or
  a redirect to an invalid port: `www.usp.br`, `www.du.ae`, `www.ethz.ch`,
  `www.tim.it`, `www.yna.co.kr`, `www.a1.at`, and `www.australia.gov.au`.
- The Houston airport target `svc-american` now uses `www.fly2houston.com`,
  replacing a host that fails the TLS handshake for everyone. The id, name,
  sector, and fleet size are unchanged, and both
  `scripts/gen_fieldtrial_targets.py` and `config/fieldtrial-targets.yaml` were
  updated so a regeneration reproduces the same file.
- Egress vantage changes no longer fire when the same address is recorded as a
  bare IP on one run and `ip,AS<n>,<CC>` on another. The comparison now parses
  the tuple, compares the address always and the ASN and country only when both
  sides carry them, and keeps the fullest known tuple for the same address.
  This prevents the repeated false vantage change rows, 44 for one unchanged
  address in the live database, which also reset baselines.
- `tls_cert_untrusted` is now `DEGRADED` with medium confidence and the reason
  "tls_cert_untrusted: the site answered but its certificate chain is not
  trusted from here". Expired, mismatched, and otherwise invalid certificates
  keep their existing `DOWN` classification.
- AWS WAF challenges on a 202 or 405, and CloudFront generated error pages on a
  403, 502, 503, or 504, now classify `BLOCKED` instead of `DEGRADED` or
  `DOWN`. This includes the Booking.com 202 case, the vodafone.com.au CloudFront
  503 case, and the uonbi.ac.ke case. A 503 without the CloudFront error header
  stays `DOWN`.
- The HTTP response header timeout is now 14 seconds, still below the 15 second
  overall deadline, so a site whose first byte takes 8 to 10 seconds, such as
  Cathay Pacific's `/cx/en_US.html`, gets the full overall bound instead of
  failing on the shorter header timeout.
- External feeds now wait up to 45 seconds for response headers, with a 60
  second deadline per request, instead of the probe transport's 10 seconds. The
  IODA events endpoint answers in 13 to 15 seconds from the Azure VM, so the
  `ioda` feed timed out on every poll even though IODA was healthy. The change
  applies to a copy of the transport, so the validated dialer, HTTPS only
  redirects, TLS floor, connection limits and body size limits are unchanged,
  and target probes keep their 14 second header timeout. No configuration,
  dependency or secret was added.
- The shared "latest probe at this vantage" join now pins `probe_target_ts`, so
  the 1000-target fleet's `/api/v1/targets`, `/map`, `/atlas`, and field-trial
  checker stay fast as probe history grows. SQLite was choosing the
  vantage-first index and rescanning each busy vantage's entire history once per
  target, turning board reads into multi-minute queries at this fleet size. No
  schema migration or version bump is involved.
- Six field-trial service endpoints that were unjudgeable from the local egress
  (Turkish Airlines, HPE, Facebook, Best Buy, Uniqlo, and The Washington Post)
  now point at real public pages that answer with assessable HTML from the local
  egress and all six pinned Tor exits with the production User-Agent and URL
  shape: Finnair, Oracle Cloud, Flickr, Dollarama, Barnes & Noble, and CBS News
  respectively. Stable ids, sectors, and the 749-target fleet are unchanged.
  Sam's Club and Walmart Canada were rejected after Akamai returned 418 when
  the Host header carried the explicit `:443` that netweather probes use.
- `REGIONAL` now requires the **primary** vantage to be down while a
  corroborating vantage is up, matching the target drawer and `DESIGN.md`.
  Previously any down/up split across two vantages lit the top-bar badge, so a
  healthy primary with a down corroborator could show `REGIONAL` with no drawer
  explanation. Stale schema/quality doc references to REGIONAL as an incident
  verdict or a correlate test were corrected.
- A bare Imperva `x-iinfo` response header no longer marks a healthy page as
  `BLOCKED`. Imperva stamps that header on every reply, including a 200/206 with
  assessable content; the classifier now treats it as a challenge signature only
  on a non-2xx status. Real challenge bodies, redirects and statuses still win.
  The US hub portals behind `svc-nytimes` and `svc-tesco` can now reach
  `up_reachability` instead of being permanently unmeasurable.
- `svc-britishairways` now points at Ethiopian Airlines' public page under the
  same stable id. British Airways' apex times out awaiting HTTP/2 response
  headers from three of the six Tor exits on both `/` and `/robots.txt`, so no
  path override could make it measurable. Ethiopian Airlines returned assessable
  HTML from all six exits; the fleet stays at 749.
- `/incidents/{id}` uses the wide target-detail card instead of the narrow login
  card, so attribution, corroboration and archived-probe tables are readable.
- Service slots that consistently produced stream errors, `202`, bot challenges,
  or configuration errors were replaced with assessable public pages under the
  same ids: airline/travel, ITU, Telstra, diabetes, hospital and university
  sites, and two social platforms. No retry used a different identity and no
  failed endpoint was relabelled as healthy.
- `svc-cathay` probes the canonical `/cx/en_US.html` page directly. The apex
  redirect alone takes ~10 s, which pushed the full chain past the 15 s timeout
  even though the service is healthy.
- `svc-spirit` now points at Sunwing's live public `/en/` page under the same
  stable id. `www.spirit.com` is NXDOMAIN because Spirit Airlines ceased
  operations in 2026; Sun Country and Air Transat return Incapsula challenges,
  so none of those could be measured as a healthy public service.
- Authoritative DNS anchors (ccTLD, network/glue and root references) no longer
  render as `DOWN` when their apex has NS/SOA records but no A/AAAA. The wire
  client now requires the AA bit and a delegation record, records such an answer
  as `UP_REACHABILITY` ("authoritative answer (zone served)"), and keeps genuine
  `dns_nodata`, NXDOMAIN, SERVFAIL, REFUSED and timeouts as failures.
- The session and CSRF cookies are `Secure` whenever the browser's effective
  scheme is HTTPS, including a trusted proxy's `X-Forwarded-For`/`Proto`
  (`NETWEATHER_UI_SECURE_COOKIES` remains an override).
- The Feeds nav link renders on its own line instead of a literal backtick-n
  on the board, world, corridors, coverage, incidents, IHI, and diagnostics
  pages.
- The content-security policy is sent by the shared middleware, so a static
  asset, icon, or method refusal cannot miss it.
- A CSRF failure returns `403`, matching the documented invariant.
- The Tor vantage bounds each probe at 30s, so a silent circuit cannot stall the
  sequential probe step.
- The shipped `torrc` enables `IsolateSOCKSAuth` and keeps a circuit for an hour.
- A disabled target returns when its config loads again.
- `seed --country-anchors` no longer fails on ccTLDs that share an
  authoritative nameserver; the DNS question is part of the natural key.
- The browser surface renders one generic error page with a request id; internal
  detail stays in the log line that carries the same id.

## Classifier

- `tls_cert_untrusted` is `DEGRADED` with medium confidence, because the server
  answered and only the chain failed to validate from this vantage. Expired,
  mismatched, and otherwise invalid certificates remain `DOWN`.
- AWS WAF is recognised from an `x-amzn-waf-action` header with any non-empty
  value on a 202, and from the `awswafintegration`, `aws-waf`, or `challenge.js`
  body markers on a 202 or 405. These are `BLOCKED` signatures like the existing
  challenge headers and bodies.
- A CloudFront generated error page on a 403, 502, 503, or 504 with `x-cache:
  Error from cloudfront` is `BLOCKED` with medium confidence and the reason
  "cloudfront error page (edge refused this client)". The same status without
  that header keeps its normal mapping, so a genuine origin 503 is still `DOWN`.
- The recorded fixtures still pin the existing table: a challenge signature
  outranks status, a plain 403/429/451 is `BLOCKED`, an origin 5xx is `DOWN`, a
  404/405/407/410 is `CONFIG_ERROR`, and a status the contract admits with a
  missing body marker is `DEGRADED` rather than `DOWN`.
