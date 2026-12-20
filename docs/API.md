# HTTP API

> The UI is server-rendered HTML. The API exists for everything a browser page is bad at: scripts, exports, alerting glue, and debugging a remote instance that has no shell.

This document is **normative** for `/api/v1`. Where it and the code disagree, one of them is a bug.

---

## 1. What exists today

Honesty first, because a spec that implies more than the binary does is worse than no spec.

| Surface | Status |
|---|---|
| `GET /healthz` | **implemented** — liveness only, no auth, no data |
| `GET /api/v1/meta` | **implemented** — build, uptime, auth mode, capabilities |
| `GET /api/v1/logs` | **implemented** - reads the in-memory ring (`LOGGING.md` §9) |
| `GET /api/v1/board` | **implemented** - the grid's data from the store |
| `GET /api/v1/hubs` | **implemented** - the hub view's placed US hub endpoints as JSON in city-worst and endpoint-severity order (§6.10.9.1) |
| `GET /api/v1/world` | **implemented** - the world view's worst-first country rows with per-state counts and optional feed and level evidence (§6.10.37) |
| `GET /api/v1/targets` | **implemented** - the target list with class/sector/country/state filters |
| `POST /api/v1/targets/{id}/disable` | **implemented** - stops probing one target at runtime; the row and history stay |
| `GET /api/v1/targets/{id}` | **implemented** - one target with its current state |
| `GET /api/v1/targets/{id}/series` | **implemented** - rollup buckets at 5m/1h/1d |
| `GET /api/v1/targets/{id}/history` | **implemented** - the target page's 30-day daily uptime strip as JSON, oldest first (§6.10.2) |
| `GET /api/v1/targets/{id}/hourly` | **implemented** - the target page's 24-hour hourly rollup buckets as JSON, oldest first (§6.10.30) |
| `GET /api/v1/targets/{id}/changes` | **implemented** - the target page's newest-first confirmed state changes as JSON for the configured vantage, capped at 20 (§6.10.31) |
| `GET /api/v1/targets/{id}/maintenance` | **implemented** - the target page's matching active maintenance windows as JSON, in page order (§6.10.32) |
| `GET /api/v1/targets/{id}/corroboration` | **implemented** - the target page's country- or ASN-matched feed events from the last 24 hours as JSON, in page order, capped at 10 (§6.10.33) |
| `GET /api/v1/targets/{id}/provider` | **implemented** - the target page's declared provider-status events from the last 24 hours as JSON, in page order, capped at 10 (§6.10.34) |
| `GET /api/v1/targets/{id}/logs` | **implemented** - the target page's newest-first Why? log-ring lines for the target host as JSON, capped at 50 (§6.10.35) |
| `GET /api/v1/targets/{id}/sources` | **implemented** - the target page's provenance rows as JSON in reader order, with source, fetched_at (RFC 3339 UTC, omitted when unknown), and the full stored sha256 (§6.10.36) |
| `GET /api/v1/targets/{id}/vantages` | **implemented** - the target page's vantage comparison rows as JSON in reader order, with vantage, kind, role, country, state, measurability, measurability_reason, and since (§6.10.38) |
| `GET /targets/{id}/history.csv` | **implemented** - CSV of the target page's 30-day daily uptime strip; same session access as that page (§6.10.1) |
| `GET /targets/{id}/hourly.csv` | **implemented** - RFC 4180 CSV of the target page's 24-hour hourly rollup buckets behind its Last 24 hours strip, oldest first; same session access as that page (§6.10.28) |
| `GET /targets/{id}/changes.csv` | **implemented** - CSV of the target page's newest-first confirmed state changes for the configured vantage, capped at 20; same session access as that page (§6.10.13) |
| `GET /targets/{id}/probes.csv` | **implemented** - CSV of the target page's newest-first recent probes for the configured vantage, capped at 20; same session access as that page (§6.10.16) |
| `GET /targets/{id}/corroboration.csv` | **implemented** - RFC 4180 CSV of the target page's country- or ASN-matched feed events from the last 24 hours, in page order, capped at 10; same session access as that page (§6.10.22) |
| `GET /targets/{id}/sources.csv` | **implemented** - RFC 4180 CSV of the target page's provenance rows in reader order, with source, fetched_at (RFC 3339 UTC, empty when unknown), and the full stored sha256; same session access as that page (§6.10.23) |
| `GET /targets/{id}/vantages.csv` | **implemented** - RFC 4180 CSV of the target page's vantage comparison rows in reader order, with vantage, kind, role, country, state, measurability, measurability_reason, and since (RFC 3339 UTC); same session access as that page (§6.10.24) |
| `GET /targets/{id}/provider.csv` | **implemented** - RFC 4180 CSV of the target page's declared provider-status events from the last 24 hours, in page order, capped at 10; same session access as that page (§6.10.25) |
| `GET /targets/{id}/logs.csv` | **implemented** - RFC 4180 CSV of the target page's newest-first Why? log-ring lines for the target host, capped at 50; same session access as that page (§6.10.26) |
| `GET /sectors/{id}/history.csv`, `GET /countries/{cc}/history.csv` | **implemented** - CSV of a sector or country group's 30-day daily strip, summed over its judged members; same session access as the board (§6.10.3) |
| `GET /api/v1/sectors/{id}/history`, `GET /api/v1/countries/{cc}/history` | **implemented** - the same sector or country group 30-day daily strip summed over its judged members, as bearer-authenticated JSON, oldest first (§6.10.3.1) |
| `GET /corridors/{id}/history.csv` | **implemented** - CSV of one corridor's 24-hour samples, filtered to its current series; same session access as the corridor page (§6.10.4) |
| `GET /coverage/history.csv` | **implemented** - CSV of the daily coverage snapshots for one scope, with the same validation as `GET /api/v1/coverage/history`; same session access as the coverage page (§6.10.5) |
| `GET /board.csv` | **implemented** - CSV snapshot of the board's filtered fleet in source order; same session access as the board (§6.10.6) |
| `GET /world.csv` | **implemented** - CSV summary of the world view's country rows in worst-first order, including per-state counts and optional feed and level evidence; same session access as the world page (§6.10.7) |
| `GET /coverage/blind-spots.csv` | **implemented** - CSV of the current blind-spot buckets in the coverage page's order; same session access as the coverage page (§6.10.8) |
| `GET /hubs.csv` | **implemented** - CSV of the placed US hub endpoints in the hub view's city-worst and endpoint-severity order; same session access as the hubs page (§6.10.9) |
| `GET /corridors.csv` | **implemented** - CSV of the corridor table in the corridor page's order; same session access as the corridors page (§6.10.10) |
| `GET /coverage/sectors.csv` | **implemented** - CSV of the coverage page's sector table in page order; same session access as the coverage page (§6.10.11) |
| `GET /coverage/stale-targets.csv` | **implemented** - CSV of the coverage page's stale-target list in page order; same session access as the coverage page (§6.10.15) |
| `GET /ihi.csv` | **implemented** - CSV of the Internet Health Index components, scored first then dropped, in the IHI page's order; same session access as `/ihi` (§6.10.12) |
| `GET /diagnostics/logs.csv` | **implemented** - RFC 4180 CSV of the diagnostics page's newest-first log-ring records at debug or above, up to 100; same session access as `/diagnostics` (§6.10.14) |
| `GET /diagnostics/scopes.csv` | **implemented** - RFC 4180 CSV of the diagnostics page's active debug scopes in page order, with selectors, level, and RFC 3339 UTC expiry; same session access as `/diagnostics` (§6.10.17) |
| `GET /api/v1/scopes/{scope}` | **implemented** - health, coverage, and the UNKNOWN floors |
| `GET /api/v1/coverage` | **implemented** - the blind-spot panel |
| `GET /api/v1/anomalies` | **implemented** - baseline-relative detector output |
| `GET /api/v1/control`, `POST /api/v1/pause`, `POST /api/v1/resume` | **implemented** - the probe kill switch |
| `GET /api/v1/targets/{id}/probes` | **implemented** - recent raw observations for one target |
| `POST /api/v1/vantages/{id}/reports` | **implemented** - probe batch from a remote vantage agent (`netweather agent`, §9) |
| `GET /api/v1/incidents`, `GET /api/v1/incidents/{id}` | **implemented** - the incident log and ranked attribution |
| `GET /api/v1/incidents/{id}/timeline` | **implemented** - opened, closed, and annotation milestones in page order; same milestones as the incident page and timeline CSV (§6.8.5) |
| `GET /api/v1/incidents/{id}/attribution` | **implemented** - the incident's stored ranked attribution rows in rank order; same rows as the incident page and attribution CSV (§6.8.6) |
| `GET /api/v1/incidents/{id}/probes` | **implemented** - the incident's oldest-first archived probes, capped at 40; same rows as the incident page and probes CSV (§6.8.7) |
| `GET /api/v1/incidents/{id}/corroboration` | **implemented** - the incident's overlapping feed events in reader order, capped at 20; same rows as the incident page and corroboration CSV (§6.8.8) |
| `GET /api/v1/incidents/{id}/targets` | **implemented** - the incident's affected targets in reader order with the page's labels and last-up timer instant; same rows as the incident page and targets CSV (§6.8.9) |
| `GET /incidents.atom` | **implemented** - Atom 1.0 feed of the incident timeline the incidents pages show; same session access as `GET /incidents`; newest 50 (§6.7.1) |
| `GET /incidents.csv` | **implemented** - CSV of the bounded incident log the incidents page shows, including the operator annotation; same session access as `GET /incidents`; newest 100 (§6.7.2) |
| `GET /incidents/{id}/probes.csv` | **implemented** - RFC 4180 CSV of the incident page's oldest-first archived probes, capped at 40; same session access as `GET /incidents/{id}` (§6.10.18) |
| `GET /incidents/{id}/attribution.csv` | **implemented** - RFC 4180 CSV of the incident page's stored ranked attribution rows, in rank order; same session access as `GET /incidents/{id}` (§6.10.19) |
| `GET /incidents/{id}/corroboration.csv` | **implemented** - RFC 4180 CSV of the incident page's overlapping feed events, in page order, capped at 20; same session access as `GET /incidents/{id}` (§6.10.20) |
| `GET /incidents/{id}/targets.csv` | **implemented** - RFC 4180 CSV of the incident page's affected targets, in reader order, with the page's labels and last-up timer instant; same session access as `GET /incidents/{id}` (§6.10.21) |
| `GET /incidents/{id}/timeline.csv` | **implemented** - RFC 4180 CSV of the incident page's opened, closed, and annotation timeline milestones, in page order; same session access as `GET /incidents/{id}` (§6.10.27) |
| `GET /api/v1/maintenance`, `POST /api/v1/maintenance` | **implemented** - operator-declared maintenance windows (§6.8.2) |
| `POST /api/v1/maintenance/{id}/complete` | **implemented** - mark a declared window complete (§6.8.2) |
| `GET /api/v1/subscriptions`, `POST /api/v1/subscriptions` | **implemented** - opt-in incident webhook subscribers (§6.8.10) |
| `POST /api/v1/subscriptions/{token}/unsubscribe` | **implemented** - revoke one incident webhook subscriber (§6.8.10) |
| `GET /maintenance.ics` | **implemented** - RFC 5545 calendar of operator-declared maintenance windows; same session access as `GET /incidents`; upcoming, active, and completed in the last 30 days, at most 100 (§6.8.3) |
| `GET /maintenance.csv` | **implemented** - RFC 4180 CSV of the same bounded maintenance selection as `GET /maintenance.ics`, with a derived planned/active/completed state (§6.8.4) |
| `GET /targets/{id}/maintenance.csv` | **implemented** - RFC 4180 CSV of the target page's matching active maintenance windows in page order; same session access as that page (§6.10.29) |
| `GET /feeds.csv` | **implemented** - RFC 4180 CSV of the bounded newest-first feed events the feeds page shows, honouring the same `limit`; same session access as `GET /feeds` (§6.18.1) |
| `GET /feeds/status.csv` | **implemented** - RFC 4180 CSV of the feed-health rows the feeds page shows, in page order; same session access as `GET /feeds` (§6.18.2) |
| `GET /api/v1/corridors` | **implemented** - configured path pairs with their newest sample and open step change |
| `GET /api/v1/corridors/{id}/history` | **implemented** - one corridor's current-series-filtered 24-hour samples as JSON, oldest first (§6.22.1) |
| `GET /api/v1/ihi` | **implemented** - the Internet Health Index with its components and what was dropped (`DESIGN.md` §11) |
| `GET /api/v1/coverage/history` | **implemented** - daily coverage snapshots for one scope (§6.20) |
| `GET /api/v1/selfcheck` | **implemented** - the monitor's own health checks (§6.15) |
| `GET /api/v1/export` | **implemented** - CSV or JSONL observation export (§6.16) |
| `GET /api/v1/events` | **implemented** - bearer-authenticated SSE stream (§6.17) |
| `GET /api/v1/feeds` | **implemented** - feed health and external corroboration events (§6.18) |
| `GET /api/v1/feeds/status` | **implemented** - feed-health rows in page order, as bearer-authenticated JSON (§6.18.3) |
| `GET /api/v1/debug/scopes`, `POST /api/v1/debug/scopes`, `DELETE /api/v1/debug/scopes/{id}` | **implemented** - time-boxed verbose logging (§6.19) |
| `POST /api/v1/targets/{id}/trace` | **implemented** - on-demand traceroute when enabled (§6.21) |
| `GET /metrics` | **implemented** - aggregate Prometheus text; off unless `NETWEATHER_METRICS=true`; bearer auth when a token is set |
| `GET /events` | **implemented** - the UI's SSE stream; session cookie auth, not bearer. One `snapshot` on connect, then `state` deltas. The API-facing counterpart is `GET /api/v1/events` (§6.17) |
| `GET /flag/{cc}.svg` | **implemented**: public bundled country flag artwork, served like `/static` with its own sandboxed policy; not part of `/api/v1` |
| Everything else in §7 | **implemented** — the section is kept as the action/index surface, not a backlog |

`GET /api/v1/meta` returns the list of implemented capabilities, so a client can discover the truth at runtime instead of trusting this table.

---

## 2. Base contract

| Property | Value |
|---|---|
| Base path | `/api/v1` |
| Media type | `application/json; charset=utf-8` |
| Encoding | UTF-8, no BOM |
| Field naming | `snake_case` |
| Timestamps | RFC 3339, UTC, milliseconds (`2026-11-16T03:14:15.123Z`) |
| Booleans | JSON `true` / `false`, never `"yes"` |
| Null handling | Absent means "not applicable"; `null` means "known to be unset" |
| Trailing slashes | Not accepted |
| Unknown query parameters | Ignored (forward compatibility) |
| Repeated recognized query parameters | Rejected before reads with `400 invalid_argument` |
| Unknown body fields | Rejected on writes (`invalid_argument`) |

### Versioning

- `v1` is frozen once released. **Additive changes only**: new endpoints, new optional fields, new enum values that a client must tolerate.
- Removing a field, renaming one, changing a type, or changing a default is a breaking change → `/api/v2`.
- A deprecated endpoint carries `Deprecation: true` and `Sunset: <HTTP-date>` for at least 90 days.
- The server never negotiates versions by header. The path is the version.

### Stability tiers

Every endpoint is documented with one:

| Tier | Promise |
|---|---|
| `stable` | Covered by contract tests; breaking changes require `v2` |
| `experimental` | May change in a minor release; may disappear; no deprecation period |
| `internal` | Used by the UI; not for third parties; may change without notice |

---

## 3. Authentication

Two mechanisms, deliberately separate:

| Caller | Mechanism |
|---|---|
| API clients | `Authorization: Bearer <token>` |
| Browser (UI) | Session cookie from the login form, `HttpOnly` + `SameSite=Lax` |

Rules:

- The API never accepts a token in a query string. Tokens in URLs end up in logs, `Referer` headers, and shell history.
- Comparison is constant-time over SHA-256 digests, so token length does not leak.
- `401` responses include `WWW-Authenticate: Bearer realm="netweather"`.
- `403` is not used for missing credentials; that is `401`. `403` is for an authenticated caller without permission (reserved for future multi-user).
- `/healthz` is unauthenticated **by design** and must never disclose target data.
- The token comes from `NETWEATHER_UI_TOKEN_FILE` (preferred) or `NETWEATHER_UI_TOKEN`. Minimum 16 characters; the loader rejects shorter values.
- A non-loopback listen with no token **refuses to start** unless `NETWEATHER_UI_ALLOW_PUBLIC=true` (`NETWORKING.md` §7.1).

There is no API key rotation endpoint. Rotate by replacing the file and restarting; sessions are invalidated because they derive from the token.

---

## 4. Response envelope

Success:

```json
{
  "data": { "...": "..." },
  "meta": { "request_id": "9f2c1a7b4e8d0356" }
}
```

List responses include the applicable metadata fields. For example, `GET /api/v1/targets/{id}/probes` reports its count and effective limit:

```json
{
  "data": [ { "...": "..." } ],
  "meta": {
    "request_id": "9f2c1a7b4e8d0356",
    "count": 2,
    "limit": 20
  }
}
```

An invalid limit on `GET /api/v1/logs` returns `invalid_argument`:

```json
{
  "error": {
    "code": "invalid_argument",
    "message": "limit must be between 1 and 500",
    "request_id": "9f2c1a7b4e8d0356"
  }
}
```

`message` is for humans and may change. `code` is the stable contract. Clients branch on `code`, never on prose.

### Error codes

| Code | HTTP | Meaning |
|---|---|---|
| `invalid_argument` | 400 | Malformed parameter, body, or timestamp |
| `unauthorized` | 401 | Missing or wrong bearer token |
| `forbidden` | 403 | Authenticated but not allowed |
| `not_found` | 404 | No such endpoint or resource |
| `method_not_allowed` | 405 | Wrong method for a known path (`Allow` header is set) |
| `conflict` | 409 | State changed under the request; retry |
| `payload_too_large` | 413 | Body over the limit |
| `unprocessable` | 422 | Well-formed but semantically invalid |
| `rate_limited` | 429 | Too many requests (`Retry-After` is set) |
| `internal` | 500 | Bug; the request ID is the support handle |
| `not_implemented` | 501 | Endpoint reserved, not built |
| `unavailable` | 503 | Store or dependency not ready |

### The one exception

`GET /healthz` returns a bare object, not the envelope:

```json
{"status":"ok","version":"dev"}
```

Health probes should not have to unwrap an envelope, and orchestrators parse raw JSON.

---

## 5. Pagination, filtering, and limits

The `limit` parameter is endpoint-specific. Values must be between 1 and the endpoint's maximum; invalid values return `400 invalid_argument` rather than being silently clamped.

| Endpoint | Default `limit` | Maximum `limit` | Pagination behavior |
|---|---:|---:|---|
| `GET /api/v1/targets/{id}/probes` | 20 | 200 | Returns the newest N; no cursor pagination |
| `GET /api/v1/incidents` | 50 | 200 | Cursor-paginated; accepts `cursor` from the previous response's `next_cursor` |
| `GET /api/v1/anomalies` | 50 | 200 | Returns the newest N; no cursor pagination |
| `GET /api/v1/feeds` | 50 | 200 | Limits the returned event list; no cursor pagination |
| `GET /api/v1/maintenance` | 50 | 200 | Returns the newest N; no cursor pagination |
| `GET /api/v1/logs` | 100 | 500 | Returns the newest N after filtering; no cursor pagination |

Only `GET /api/v1/incidents` supports `cursor` and returns `next_cursor`. The cursor is opaque; pass it back unchanged, and do not parse or construct it. `next_cursor` is absent when there is no next page. There is no generic `offset` or `sort` parameter; ordering and any other filters are endpoint-specific and described with the endpoint.

---

## 6. Implemented endpoints

### 6.1 `GET /healthz` — stable

No auth. Intended for Docker `HEALTHCHECK` and orchestrators.

```json
{"status":"ok","version":"dev","commit":"none","uptime_s":812}
```

- `200` whenever the process is alive and can answer. It is a liveness check: it does not read the store.
- A store failure does not turn the liveness probe red; store-backed endpoints answer `503` for that.
- Never includes targets, counts, vantages, or egress identity.
- `Cache-Control: no-store`.

### 6.2 `GET /api/v1/meta` — stable

Auth: bearer.

```json
{
  "data": {
    "version": "dev",
    "commit": "none",
    "api": "v1",
    "started_at": "2026-11-16T03:00:00.000Z",
    "uptime_s": 812,
    "auth": "bearer",
    "schema_version": 32,
    "egress": {"used_bytes": 1048576, "limit_bytes": 2147483648, "exhausted": false},
    "capabilities": ["health", "meta", "logs", "board", "targets", "control", "probes", "series", "target_history", "incidents", "annotations", "maintenance_windows", "subscriptions", "scopes", "anomalies", "coverage", "selfcheck", "export", "events", "feeds", "debug", "coverage_history", "trace", "corridors", "ihi", "target_control"],
    "ring": {"records": 128, "capacity": 2000}
  },
  "meta": {"request_id": "9f2c1a7b4e8d0356"}
}
```

`capabilities` is the runtime truth: a client should feature-detect here rather than assume an endpoint exists. A surface is listed only when its reader is wired, so `trace` appears only with `NETWEATHER_TRACE_ENABLED=true` and a tracer, and `target_control` only when the runtime target control is configured. `auth` is `bearer` or `none` (loopback development only). `schema_version` is the applied migration number, absent when it cannot be read; it is what a support bundle needs and cannot get from a remote CLI otherwise. `egress` is the direct vantage's daily byte budget (`ACCEPTABLE_USE.md` §4): `used_bytes`, `limit_bytes`, and `exhausted`; it is absent when the budget is disabled, and `exhausted: true` means probing has stopped until 00:00 UTC, so an empty board is a budget stop rather than silence.

No target data appears here. That is deliberate: `/meta` is the one endpoint a monitoring system may poll, and it must not become a target-list leak.

### 6.3 `GET /api/v1/logs` — experimental

Auth: bearer. Reads the in-memory ring, not the file sink. Redaction already happened at write time, so responses are safe to paste.

| Parameter | Type | Default | Notes |
|---|---|---|---|
| `level` | enum `trace\|debug\|info\|warn\|error` | `trace` | Minimum level |
| `target` | string | — | Case-insensitive match on the record's target attribute |
| `since` | RFC 3339 | — | Records strictly after this instant |
| `limit` | 1–500 | 100 | Newest N after filtering |

```json
{
  "data": [
    {
      "ts": "2026-11-16T03:14:15.123Z",
      "level": "INFO",
      "message": "state change",
      "attrs": {
        "event": "state_change",
        "target": "chase.com",
        "vantage": "local",
        "state_from": "UP",
        "state_to": "DOWN",
        "stage": "tls",
        "error_class": "tls_expired",
        "reason": "certificate expired 2h ago",
        "trace_id": "9f2c1a7b4e8d0356"
      }
    }
  ],
  "meta": {"request_id": "…", "count": 1, "limit": 100}
}
```

Sorted oldest → newest. The ring holds minutes, not days; for a longer window use `GET /api/v1/targets/{id}/probes` (§6.6) or `/series` (§6.10).

### 6.4 `GET /api/v1/board` — stable

Auth: bearer. The grid's data, straight from the store, in source order.

```json
{
  "data": [
    {
      "id": "svc-chase",
      "name": "Chase",
      "host": "www.chase.com",
      "sector": "financial/banking",
      "country": "US",
      "state": "up",
      "since": "2026-11-16T03:14:15Z",
      "measurability": "ok"
    }
  ],
  "meta": {"request_id": "…", "count": 1,
           "verdict": {"value": "OK", "detail": "within the baseline band"}}
}
```

- `state` is one of the eight target states, lower-cased (`DESIGN.md` §3.2).
- `since` is the start of the current state. It is absent for a target that has never been probed, which is different from "up since the epoch".
- `measurability` is the rolling calibration from `DESIGN.md` §3.2: `ok`, or `unmeasurable` when more than 80% of the last seven days' probes were `BLOCKED`. `unmeasurable` targets keep their state but are excluded from health and coverage, so a client should not read a `blocked` state alone as a service outage.
- `meta.verdict` is the one global verdict from `DESIGN.md` §3.3, with its sentence. `value` is one of `OK`, `INCIDENT`, `LOCAL`, `REGIONAL`, `TAMPER`, `STALE`, `STARTING`, or `LEARNING`. It is omitted when no verdict source is configured, and `STALE` means probing has stopped rather than that the internet is quiet.
- No server-side filtering in v1: the list is capped at 2000, and a client that wants only failures can filter locally. The separate `/api/v1/targets` endpoint (§6.9) carries the `class`, `sector`, `country`, and `state` filters.
- `503 unavailable` when the store is not readable. An empty `data` means "no targets", not "cannot answer".

### 6.5 `POST /api/v1/pause`, `POST /api/v1/resume`, `GET /api/v1/control` — stable

The kill switch. Pausing stops outbound probing immediately; the UI, API, and stored data stay available. Resuming re-arms on the next scheduler tick. `control` reports the current state.

```json
{"data": {"paused": true}, "meta": {"request_id": "…"}}
```

- Both POST routes are idempotent: pausing twice is not an error.
- Bearer auth only. There is no CSRF token because the route is not reachable with a browser session cookie.
- The action is logged at `INFO` with the request id, so "who paused it" is answerable.
- **Pause is not persisted across a restart.** A crash must not leave a kill switch on forever, and a restart must not silently silence monitoring.

### 6.6 `GET /api/v1/targets/{id}/probes` — stable

Auth: bearer. The newest observations for one target, newest first. This is the drawer's data.

| Parameter | Default | Notes |
|---|---|---|
| `limit` | 20 | 1–200 |

```json
{
  "data": [
    {
      "ts": "2026-11-17T12:01:00Z",
      "state": "down",
      "stage": "tls",
      "error_class": "tls_cert_expired",
      "latency_ms": 41,
      "confidence": "high",
      "detail": "certificate expired"
    }
  ],
  "meta": {"request_id": "…", "count": 1, "limit": 20}
}
```

- `404` for an unknown target. A target that exists but has never been probed is `200` with an empty list — those mean different things.
- Raw probes are retained for 72h (`SCHEMA.md` §11); for a longer window use `/series` (`API.md` §6.10) or the export route (§6.16).
- `since` is not a parameter here: this endpoint is "the last N", not a range scan.

### 6.7 `GET /api/v1/incidents` — stable

Auth: bearer. Newest first.

| Parameter | Default | Notes |
|---|---|---|
| `open` | `false` | `true` returns only unclosed incidents |
| `limit` | 50 | 1-200 |
| `cursor` | - | Opaque `next_cursor` from the previous page |

```json
{
  "data": [
    {
      "id": "inc-9f2c1a7b4e8d0356",
      "opened_at": "2026-11-17T12:00:00Z",
      "verdict": "INCIDENT",
      "scope": "sector",
      "scope_value": "airline",
      "headline": "5 of 6 targets failing on sector=airline",
      "confidence": "high"
    }
  ],
  "meta": {"request_id": "…", "count": 1, "limit": 50, "next_cursor": "eyJ0cyI6MTc2MzI2…"}
}
```

- An empty list means "no incidents", not "cannot answer"; the latter is `503`.
- `closed_at` is absent while the incident is open.
- This is the first cursor-paginated list (§5). The cursor encodes the last `(opened_at, id)` a page returned, so an incident opening between two requests cannot shift a later page. `next_cursor` is absent on the last page.
- A malformed cursor is `400 invalid_argument`. A reader that cannot page answers `501 not_implemented` rather than silently repeating the first page; the shipped store always pages.

### 6.7.1 `GET /incidents.atom` — stable

Auth: the session cookie used by `GET /incidents`, not a bearer token. When the instance has no UI token, the incidents pages are already open and this feed is open with them. It is not a separate anonymous mode.

Atom 1.0 (`Content-Type: application/atom+xml; charset=utf-8`) of the timeline those pages already render. The list is newest first and capped at 50 incidents. `GET` and `HEAD` only; anything else is `405` with `Allow: GET, HEAD`.

Each entry is one incident:

| Element | Value |
|---|---|
| `id` | Stable tag URI `tag:netweather,2026:incident:{id}`. `2026` names the tag namespace, not the incident's date, so the id does not change when the incident is updated |
| `title` | The headline shown on the incident page |
| `updated` | Latest timeline milestone (opened, closed, or the time an annotation was recorded), RFC 3339 UTC |
| `published` | Opened time, RFC 3339 UTC |
| `link` | Absolute URL of the existing `/incidents/{id}` page |
| `summary` | Plain text (`type="text"`) of the state and the affected components |

The state is `open`, or `closed` with the close reason when the page shows one. Affected components are the target display names from the incident page, in the page's order. A target with no display name is named by its id, which is the page's own fallback. The summary does not include the target host, address, prefix, probe detail, status URL, certificate, vantage id, verdict, attribution, archived probes, or maintenance windows.

An annotation moves `updated` when that milestone is the latest. The note itself stays on the incident page and is not copied into the feed.

The feed's own `updated` is the newest entry `updated`. An empty log is a valid feed with that element set to the request time and with no `entry` elements. A missing incident reader or a failed read is `503`, with the same text as the incidents list.

Response headers match the incidents pages: `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `Cache-Control: no-store`, `X-Robots-Tag: noindex, nofollow`, and the page content security policy. Those pages have no conditional-GET helper, so this feed does not add an `ETag` or `Last-Modified`.

The incidents list document points here with `<link rel="alternate" type="application/atom+xml" href="/incidents.atom">`, and the page shows the same URL as a visible link. The Atlas page, which a browser renders instead of that list, does both as well.

This is not an email or webhook subscription. Those remain later (`ROADMAP.md` §4).

### 6.7.2 `GET /incidents.csv` — stable

Auth: the session cookie used by `GET /incidents`, not a bearer token. It uses the same read, newest-first order, and bound as that page: at most 100 incidents from one `Incidents` call, not a raw database dump. The incidents page links the export beside its list.

RFC 4180 CSV (`Content-Type: text/csv; charset=utf-8`, `Content-Disposition: attachment; filename="incidents.csv"`, CRLF records). `GET` and `HEAD` only; anything else is `405` with `Allow: GET, HEAD`.

| Column | Value |
|---|---|
| `id` | Incident id |
| `opened_at` | Opened time, RFC 3339 UTC |
| `closed_at` | Closed time, RFC 3339 UTC; empty while the incident is open |
| `verdict` | Stored verdict |
| `scope` | The page's scope text: `scope` or `scope=value` |
| `headline` | Stored headline |
| `annotation` | The operator's ground-truth note; empty when none is recorded |

A field containing a comma, a quote, or a line break is quoted the RFC 4180 way. An empty log is the header alone. A missing reader or a failed read is `503`, with the same text as the incidents list. The annotation is part of the export and still stays out of `GET /incidents.atom` (§6.7.1).

### 6.8 `GET /api/v1/incidents/{id}` — stable

The incident plus every ranked attribution candidate, not only the winner — when the winner is later shown to be wrong, the second-best explanation is already on disk.

```json
{
  "data": {
    "incident": {"id": "inc-…", "verdict": "INCIDENT", "scope": "sector", "…": "…"},
    "attribution": [
      {"rank": 1, "kind": "sector", "value": "airline", "failing": 5, "total": 6,
       "share": 0.833, "score": 1.5}
    ],
    "targets": ["svc-united", "svc-delta"],
    "corroboration": [
      {"feed": "ioda", "external_id": "1001", "kind": "outage", "severity": 0.87,
       "country": "IR", "asn": 197207, "started_at": "2026-11-17T10:00:00Z",
       "ended_at": "2026-11-17T11:05:00Z"}
    ],
    "probes": [
      {"ts": "2026-11-17T11:30:00Z", "state": "down", "stage": "http",
       "error_class": "tcp_refused", "confidence": "high", "detail": "refused"},
      {"ts": "2026-11-17T11:35:00Z", "state": "up", "stage": "http",
       "http_status": 200, "latency_ms": 42, "confidence": "high"}
    ]
  },
  "meta": {"request_id": "…"}
}
```

`404` for an unknown id. Attribution is stored at open time and is not recomputed on read, so the incident keeps the evidence that produced it.

`probes` is the ±1 hour window of observations pinned into `probe_archive` when the incident opened (`SCHEMA.md` §5), oldest first, up to 20 rows. It is what makes an incident readable after the raw probe stream is pruned at 72 hours. The array is always present: a failed archive read is logged and leaves it empty rather than hiding the incident, and an incident opened before the archive existed simply has none.

`corroboration` lists external feed events that overlap the incident's window (two hours before it opened through its close or now) and match its country or ASN when the scope names one. It is evidence, never a verdict: a matching outage makes the incident more believable, and a matching statuspage incident points at the provider rather than at your path. A sector or global incident has no place to match, so the list is everything in the window, highest severity first. An event's `asn` and `ended_at` are present only when the feed supplies them; `ended_at` is absent for an ongoing event. The array is always present; a failed corroboration query is logged and leaves it empty rather than hiding the incident.

The incident object carries `annotation` and `annotated_at` when the operator has recorded ground truth (see §6.8.1).

### 6.8.1 `POST /api/v1/incidents/{id}/annotation` — stable

Auth: bearer. `Content-Type: application/json`. Records what actually happened. It is the hook that turns a stored incident into a labelled example for the backtest corpus.

```json
{"annotation": "AWS us-east-1, confirmed on the status page"}
```

- `annotation` is required and trimmed; 1-500 characters.
- A second call replaces the previous annotation: the incident keeps the latest ground truth, not a history.
- The response carries the incident `id`, the stored `annotation`, and `annotated_at`.
- `404` for an unknown id. The write is never silently discarded.
- `415 invalid_argument` unless `Content-Type` is exactly `application/json`. A parameter such as `charset` is accepted. A missing type, another type, or a prefix such as `application/jsonp` is rejected before the body is read. `400` on unknown fields or malformed JSON.
- The UI's incident page posts the same value through a CSRF-checked form.

### 6.8.2 Maintenance windows — stable

Auth: bearer. An operator declares planned work so a quiet or failing component
can be read in context, not as a surprise outage. A window is evidence for the
reader, never a second detector and never a suppression of incidents.

`GET /api/v1/maintenance?limit=50` (1-200) returns newest-first windows,
planned and completed together. An empty list means "none declared"; `503`
means the store is not wired or cannot answer.

```json
{
  "data": [
    {"id": 1, "components": "dns, cdn=akamai", "reason": "core switch upgrade",
     "starts_at": "2026-11-28T10:00:00Z", "ends_at": "2026-11-28T12:00:00Z",
     "state": "planned"}
  ],
  "meta": {"request_id": "…", "count": 1, "limit": 50}
}
```

`POST /api/v1/maintenance` takes the same fields as a JSON body with RFC3339
timestamps. `components` and `reason` are required after trimming, at most 200
and 500 characters; `ends_at` must be after `starts_at` and within 30 days.
`Content-Type` must be exactly `application/json` (a charset parameter is accepted); any other media type is `415` before the body is read. Unknown fields, a non-JSON body, and an out-of-range window are rejected.
Creation answers with the stored `id` and the submitted fields, `state: "planned"`.

`POST /api/v1/maintenance/{id}/complete` marks the window complete with the
server's current UTC time. Completion is idempotent; an unknown id is `404`.
The response carries the window `id`, `state: "completed"`, and `completed_at`,
and a completed row in the list carries the same `completed_at` field.
Both actions are logged with `maintenance_window_created` /
`maintenance_window_completed` events. The incidents page shows the same rows
with their derived `planned`/`completed` state. `GET /maintenance.ics`
(§6.8.3) publishes the same declarations as a calendar.

### 6.8.3 `GET /maintenance.ics` — stable

Auth: the session cookie used by `GET /incidents` and `GET /incidents.atom`, not a bearer token. When the instance has no UI token, the incidents pages are already open and this feed is open with them.

RFC 5545 (`Content-Type: text/calendar; charset=utf-8`) of the operator-declared maintenance windows from §6.8.2. `GET` and `HEAD` only; anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the calendar. The route is not one of the legacy HTML pages that redirect to `/`.

The calendar lists a window when it is upcoming or active, or when it was completed in the last 30 days. Upcoming or active means the window is not completed and its end is still after the request time. The end instant is exclusive, the same rule the board uses for a window that covers now. A planned window whose end has passed, and that nobody marked complete, is left out. A completed window stays for 30 days from `completed_at`, compared at Unix-second resolution, which is the precision the table stores. Completion exactly 30 days ago is included.

At most 100 events. Newest start first, then the higher id. An empty selection is a valid calendar with no `VEVENT`. A missing maintenance reader is `503` with `maintenance windows are not configured`. A failed read is `503` with `maintenance windows unavailable`, and the error text stays in the log.

Each window is one `VEVENT`:

| Property | Value |
|---|---|
| `UID` | Stable tag URI `tag:netweather,2026:maintenance:{id}`. `2026` names the tag namespace, not the window's date, so the id does not change when the window is completed |
| `DTSTAMP` | The time the document was built, UTC, `YYYYMMDDTHHMMSSZ` |
| `DTSTART` | `starts_at`, UTC, `YYYYMMDDTHHMMSSZ` |
| `DTEND` | `ends_at`, UTC, `YYYYMMDDTHHMMSSZ`. This is the non-inclusive end, matching the window the operator declared |
| `SUMMARY` | The declared reason. A blank reason is `Maintenance` |
| `DESCRIPTION` | The prefix `Affected:` and the declared components. A blank component list is `none recorded` |
| `STATUS` | `CONFIRMED` while the window is planned or active. `COMPLETED` once the operator has marked it complete |

`COMPLETED` is the status value that means the declared work is finished. RFC 5545 §3.8.1.11 defines that token for `VTODO` and limits a `VEVENT` to `TENTATIVE`, `CONFIRMED`, and `CANCELLED`. `CANCELLED` would mean the work was called off, and `TENTATIVE` would mean it was never declared, so this feed uses `COMPLETED` on the `VEVENT` anyway.

`TEXT` values (`UID`, `SUMMARY`, `DESCRIPTION`) escape `\`, `;`, `,`, and newlines as `\\`, `\;`, `\,`, and `\n`. Other control characters are dropped. Lines are folded at 75 octets with CRLF and a leading space on the continuation, and a fold never splits a UTF-8 sequence. The document uses CRLF.

The calendar object is `VERSION:2.0` with `PRODID:-//netweather//maintenance//EN`, `CALSCALE:GREGORIAN`, and `METHOD:PUBLISH`.

Response headers match the incidents pages: `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `Cache-Control: no-store`, `X-Robots-Tag: noindex, nofollow`, and the page content security policy. Those pages have no conditional-GET helper, so this feed does not add an `ETag` or `Last-Modified`.

The incidents list document points here, next to the Atom link, with `<link rel="alternate" type="text/calendar" href="/maintenance.ics">`. The list shows a visible link, and the Atlas page adds both the alternate link and a visible link, when a maintenance reader is configured.

This is not an email or webhook subscription. Those remain later (`ROADMAP.md` §4).

### 6.8.4 `GET /maintenance.csv` — stable

Auth: the same session cookie as `GET /incidents` and `GET /maintenance.ics`. When the instance has no UI token, the incidents pages are already open and this file is open with them.

The body is the same bounded selection as the calendar feed (§6.8.3), as a plain table: upcoming and active windows, plus those completed in the last 30 days, newest start first, then the higher id, at most 100 rows. `GET` and `HEAD` only; anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment; filename="maintenance.csv"`. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, double quote, or line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `id` | Maintenance window id |
| `components` | The declared affected components, unchanged |
| `reason` | The declared reason, unchanged |
| `starts_at` | Planned start, RFC 3339 UTC |
| `ends_at` | Planned end, RFC 3339 UTC. This is the non-inclusive end, matching the board and the calendar |
| `completed_at` | Completion time, RFC 3339 UTC; empty while the window is not completed |
| `state` | `completed` once the operator has marked it complete; otherwise `active` while the request time is in `[starts_at, ends_at)` and `planned` before it starts |

Completion wins over the clock, because the operator's mark is the ground truth. An uncompleted window whose end has passed is not part of the selection and does not appear. An empty selection is the header alone. A missing maintenance reader is `503` with `maintenance windows are not configured`. A failed read is `503` with `maintenance windows unavailable`, and the error text stays in the log.

This is an export of the declarations, not a second detector and not a subscription.

### 6.8.5 `GET /api/v1/incidents/{id}/timeline` — stable

Auth: bearer. The ordered milestones the incident page renders and the timeline CSV exports (§6.10.27), from the same stored incident row and shared builder, so the page, export, and API cannot disagree on order or wording. `GET` and `HEAD` only; anything else is `405` with `Allow: GET, HEAD`.

```json
{
  "data": [
    {"time": "2026-11-17T12:00:00Z", "state": "open", "text": "Incident opened"},
    {"time": "2026-11-17T12:30:00Z", "state": "closed", "text": "Incident closed"},
    {"time": "2026-11-17T13:00:00Z", "state": "annotation", "text": "Operator annotation recorded"}
  ],
  "meta": {"request_id": "…", "count": 3}
}
```

Milestones are in page order: opening first, closing when present, then the annotation milestone when an annotation time is recorded. `state` is `open`, `closed`, or `annotation`; `time` is RFC 3339 UTC. The annotation's text stays on the incident object (`annotation`, §6.8), not in the timeline, and no milestone is invented for an unset field.

`404` with `no such incident` for an unknown id, a blank id, or an extra path segment. `503` with `incidents are not configured` when no incident reader is configured, or `incident unavailable` when the incident cannot be read; the internal error stays in the log.

### 6.8.6 `GET /api/v1/incidents/{id}/attribution` — stable

Auth: bearer. The stored ranked attribution rows the incident page renders and the attribution CSV exports (§6.10.19), read through the same `IncidentByID` call, ordered by rank with equal ranks kept in the reader's order. It does not recompute attribution or read another incident. `GET` and `HEAD` only; anything else is `405` with `Allow: GET, HEAD`.

```json
{
  "data": [
    {"rank": 1, "kind": "sector", "value": "airline", "failing": 5,
     "total": 6, "share": 0.8333333333333334, "score": 1.5}
  ],
  "meta": {"request_id": "…", "count": 1}
}
```

| Field | Value |
|---|---|
| `rank` | Stored rank, ascending so rank 1 is first |
| `kind` | Attribution candidate kind, for example `sector`, `asn`, or `country` |
| `value` | Candidate value |
| `failing` | Failing target count |
| `total` | Target count in the candidate scope |
| `share` | Stored share ratio as a raw number (`0`–`1`), not the page's percentage label |
| `score` | Stored score as a raw number, not the page's three-decimal label |

An incident with no attribution is an empty list, not an error. `404` with `no such incident` for an unknown id, a blank id, or an extra path segment. `503` with `incidents are not configured` when no incident reader is configured, or `incident unavailable` when the incident cannot be read; the internal error stays in the log.

### 6.8.7 `GET /api/v1/incidents/{id}/probes` — stable

Auth: bearer. The oldest-first archived probes the incident page's Probes around the event table renders and the incident probes CSV exports (§6.10.18), read through the same `IncidentProbes` call with the same 40-row cap. It does not re-sort, read another incident, or scan past the cap. `GET` and `HEAD` only; anything else is `405` with `Allow: GET, HEAD`.

```json
{
  "data": [
    {"time": "2026-11-17T11:30:00Z", "state": "down", "stage": "http",
     "error_class": "tcp_refused", "http_status": 0, "latency_ms": 41,
     "confidence": "high", "detail": "refused"}
  ],
  "meta": {"request_id": "…", "count": 1}
}
```

| Field | Value |
|---|---|
| `time` | Probe time as RFC 3339 UTC |
| `state` | Stored state token, the same list as §6.10.16 |
| `stage` | Probe stage that produced the observation |
| `error_class` | Failure class; empty when the observation has none |
| `http_status` | Stored HTTP status; `0` when none was recorded |
| `latency_ms` | Stored latency in milliseconds; `0` when none was recorded |
| `confidence` | Classifier confidence label |
| `detail` | One-line detail sentence; empty when the observation has none |

An incident with no archived probes is an empty list, not an error. `404` with `no such incident` for an unknown id, a blank id, or an extra path segment. `503` with `incidents are not configured` when no incident reader is configured, `incident unavailable` when the incident cannot be read, `The probe archive is not configured on this instance.` when the archive reader is missing, or `Archived probes are temporarily unavailable.` when the archive read fails; the internal error stays in the log.

### 6.8.8 `GET /api/v1/incidents/{id}/corroboration` — stable

Auth: bearer. The up-to-20 overlapping external feed events the incident page's Feed corroboration table renders and `corroboration.csv` exports (§6.10.20), read through the same `Corroboration` call with the same 20-event cap, in the reader's order. It does not sort the events, widen the incident's overlap window, or read another incident. `GET` and `HEAD` only; anything else is `405` with `Allow: GET, HEAD`.

```json
{
  "data": [
    {"feed": "statuspage", "evidence": "provider-reported", "kind": "outage",
     "place": "IR", "severity": 1,
     "started_at": "2026-11-17T10:00:00Z", "ended_at": "2026-11-17T11:05:00Z"}
  ],
  "meta": {"request_id": "…", "count": 1}
}
```

| Field | Value |
|---|---|
| `feed` | External feed name, for example `ioda`, `statuspage`, or `ris-live` |
| `evidence` | The page's evidence label: `provider-reported` for `statuspage`, `IP-routing corroboration` for `ris`, `ris-live`, and `ris-live-ws`, and `external corroboration` otherwise |
| `kind` | Event kind, for example `outage` or `bgp_withdrawal` |
| `place` | Country code or `AS{asn}` the event names, or `-` when it names neither |
| `severity` | Stored numeric severity, not the page's two-decimal label |
| `started_at` | Event start as RFC 3339 UTC |
| `ended_at` | Event end as RFC 3339 UTC; omitted while the event is ongoing, never the page's `ongoing` word |

An incident with no overlapping event is an empty list, not an error. `404` with `no such incident` for an unknown id, a blank id, or an extra path segment. `503` with `incidents are not configured` when no incident reader is configured, `incident unavailable` when the incident cannot be read, `Feed corroboration is not configured on this instance.` when the corroboration reader is missing, or `Feed corroboration is temporarily unavailable.` when the corroboration read fails; the internal error stays in the log.

### 6.8.9 `GET /api/v1/incidents/{id}/targets` — stable

Auth: bearer. The affected targets the incident page lists and `targets.csv` exports (§6.10.21), read through the same `IncidentByID` call and resolved through the same shared point-lookup builder, in the reader's order. A target is labelled `Name (host)` when its board row can be read; a missing or failed lookup keeps the raw id and omits `last_up`. It does not reorder the list or read another incident. `GET` and `HEAD` only; anything else is `405` with `Allow: GET, HEAD`.

```json
{
  "data": [
    {"id": "t-down", "label": "Airlines, \"Intl\" (air.example)",
     "last_up": "2026-11-17T11:00:00Z"},
    {"id": "missing", "label": "missing"}
  ],
  "meta": {"request_id": "…", "count": 2}
}
```

| Field | Value |
|---|---|
| `id` | Target id |
| `label` | The page's label: `Name (host)` when the target is readable, otherwise the raw id |
| `last_up` | RFC 3339 UTC instant behind the page's last-seen-up timer; omitted when the page shows no timer (a target that is not down, or a down target with no up observation on record) |

An incident with no affected target is an empty list, not an error. `404` with `no such incident` for an unknown id, a blank id, or an extra path segment. `503` with `incidents are not configured` when no incident reader is configured, or `incident unavailable` when the incident cannot be read; the internal error stays in the log.

### 6.8.10 Incident subscriptions — stable

Auth: bearer. An operator can register a webhook that receives incident
open/close events, list subscribers, and revoke one with its token. Delivery is
best-effort like the single-URL `NETWEATHER_WEBHOOK_URL`: a failed or slow POST
is logged and never blocks detection. The subscriber list is capped at 200.

`POST /api/v1/subscriptions` takes a JSON body with an absolute `url`:

```json
{"url": "https://ops.example.com/netweather"}
```

`url` must be `http` or `https`, without userinfo or a fragment, and at most
2048 characters. The response carries the generated unsubscribe token:

```json
{
  "data": {
    "id": 1,
    "token": "…64 hex characters…",
    "url": "https://ops.example.com/netweather",
    "created_at": "2026-11-28T12:00:00Z",
    "state": "active"
  }
}
```

`GET /api/v1/subscriptions?limit=50` (1-200) returns newest-first subscribers,
active and unsubscribed together. `POST /api/v1/subscriptions/{token}/unsubscribe`
marks one unsubscribed with the server's current UTC time. Unsubscribing is
idempotent; an unknown token is `404`.

Each delivery uses the same payload as the single-URL webhook plus
`unsubscribe_token`. A repeated event for the same incident to the same
subscriber is suppressed by the store, so a retry does not deliver it twice.
The receiver can revoke itself by posting that token to the unsubscribe route.

### 6.9 `GET /api/v1/targets` — stable

Auth: bearer. The same rows as the board, with filters. All filters combine with AND.

| Parameter | Notes |
|---|---|
| `class` | `service`, `country`, `network`, `reference` |
| `sector` | exact match, e.g. `financial/banking` |
| `country` | ISO-3166-1 alpha-2, e.g. `US` |
| `state` | one of the eight states |

```json
{
  "data": [
    {"id": "svc-delta", "name": "Delta", "host": "www.delta.com", "class": "service",
     "sector": "airline", "country": "US", "state": "down", "since": "2026-11-17T12:01:00Z",
     "measurability": "ok",
     "vantages": [
       {"id": "local", "role": "primary", "continent": "Unknown", "state": "down",
        "measurability": "ok", "since": "2026-11-17T12:01:00Z"},
       {"id": "tor-us", "role": "corroboration", "country": "US",
        "continent": "North America", "state": "blocked",
        "measurability": "unmeasurable",
        "measurability_reason": "blocked share 0.96 from tor-us over 7d",
        "since": "2026-11-17T11:58:00Z"}
     ]}
  ],
  "meta": {"request_id": "…", "count": 1}
}
```

- An unknown `state` is `400 invalid_argument`: it is an enum.
- Unknown `class`, `sector`, or `country` values are data and simply match nothing.
- No pagination in v1. The list is capped at 2000 targets and returned whole; the board has the same bound.
- Each `vantages` row carries `measurability`, and `measurability_reason` when it is not empty. A missing row or an empty flag reads as `ok`. A pinned `tor-CC` row also carries `country` (the verified egress code) and `continent` (derived from that code); `country` is absent for an unpinned vantage, and `continent` is `Unknown` when no country can be verified.
- The top level `measurability` is the query vantage's value, which is the server's configured view and defaults to `local`. It is not a global flag; it comes from that vantage's `target_state` row, which is the only stored copy since migration `0030`.

### 6.9.1 `POST /api/v1/targets/{id}/disable` - stable

Auth: bearer. Stops probing one target without a restart. It is the abuse-response path from `ACCEPTABLE_USE.md` §7: the target row and its history stay, the live scheduler drops the target on the next tick, and a later config reload can bring it back. It is not a delete.

```json
{"data": {"target": "svc-chase", "state": "disabled"}, "meta": {"request_id": "…"}}
```

- The path id is the target id, not the host. `netweather disable <host-or-id>` resolves a host through `GET /api/v1/targets` first, so an operator does not have to know the derived id.
- `404` for an unknown id. `405` with `Allow: POST` for any other method. `503` when runtime target control is not configured, rather than a silent success.
- The action is logged at `WARN` with the request id and whether the live agent actually removed the target.
- Disabling is idempotent in effect: a second call on an already-disabled target returns `404`, because the target is no longer in the enabled set.

### 6.10 `GET /api/v1/targets/{id}/series` - stable

Auth: bearer. Rollup buckets over a window.

| Parameter | Default | Notes |
|---|---|---|
| `resolution` | `5m` | `5m`, `1h`, or `1d` |
| `from` | 24h ago | RFC 3339, inclusive |
| `to` | now | RFC 3339, exclusive |

```json
{
  "data": [
    {"bucket": "2026-11-17T10:00:00Z", "n": 12, "up": 10, "degraded": 0,
     "down": 2, "blocked": 0, "unknown": 0}
  ],
  "meta": {"request_id": "…", "count": 1}
}
```

- Buckets are UTC-aligned to the resolution.
- A bucket with no observations is absent, not zero-filled; a client that needs a continuous series must fill gaps itself.
- `resolution=1h` requires the hourly fold to have run (it runs every ten minutes); `1d` likewise.
- Unknown resolution, an unparseable timestamp, or `from >= to` is `400`.

### 6.10.1 `GET /targets/{id}/history.csv` — stable

Auth: the session cookie used by `GET /targets/{id}`, not a bearer token. When the instance has no UI token, the target page is already open and this file is open with it. It is not a separate anonymous mode. The route is the target page's own subtree, so it does not have a second session check.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.

The body is the 30 UTC days behind that page's daily strip, oldest first, from the same daily rollup read (`resolution=1d` over the trailing 30 days). The current UTC day is excluded, matching the closed days the strip draws. The read is that one window: it does not scan the raw probe table, and it does not issue a query per day. The file has a header and at most those 30 rows.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment`, with a filename taken from the target id. Characters outside letters, digits, `.`, `_`, and `-` are replaced, so the header stays a single quoted parameter. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, a double quote, or a line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Meaning |
|---|---|
| `date` | UTC day, `YYYY-MM-DD` |
| `judged observations` | `up + degraded + down`. Unknown, blocked, and missing observations are excluded, as they are on the strip |
| `up` | Up observations that day |
| `degraded` | Degraded observations that day |
| `down` | Down observations that day |
| `state` | `up`, `degraded`, `down`, or `no data` |

`state` is the strip's own rule. Up means every judged observation was up or degraded. Degraded means some were down and at least half were up or degraded. Down means fewer than half were up or degraded. A day with no judged observations, or outside the one-year daily retention, is `no data` and is never written as up. An empty history is still those 30 days, each `no data`, not an empty file and not an error.

`404` with `no such target` for an unknown id, a blank id, or an extra path segment. `503` when historical uptime is not configured, the target cannot be read, or the daily read fails. Those failures use the same sentences as the target page and do not return a CSV of zeros. The target page links here, next to the daily strip, as `Download the 30-day daily history (CSV)`.

### 6.10.2 `GET /api/v1/targets/{id}/history` — stable

Auth: bearer. The same 30 UTC days behind the target page's daily strip and the CSV export above, as JSON, oldest first. It is a script-friendly form of the strip, not a replacement for the raw `/series` buckets.

```json
{
  "data": [
    {"date": "2026-11-13", "judged": 0, "up": 0, "degraded": 0, "down": 0,
     "state": "no data"},
    {"date": "2026-12-12", "judged": 5, "up": 4, "degraded": 1, "down": 0,
     "state": "up"}
  ],
  "meta": {"request_id": "…", "count": 30}
}
```

| Field | Meaning |
|---|---|
| `date` | UTC day, `YYYY-MM-DD` |
| `judged` | `up + degraded + down`. Unknown, blocked, and missing observations are excluded |
| `up`, `degraded`, `down` | Judged observations in each state that day |
| `state` | `up`, `degraded`, `down`, or `no data`, using the strip's own rule |

- The response always has 30 rows, including days the daily rollup did not return. A known target with no history is 30 `no data` rows, not an empty list.
- The current UTC day is excluded, matching the closed days the strip draws. The read is one daily series query over the trailing 30 days; it does not scan the raw probe table or issue a query per day.
- `GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.
- `404` for an unknown target. `503` when the probe history reader is not configured, the target cannot be read, or the daily read fails.
- `/api/v1/meta` advertises `target_history` when this reader is wired.

### 6.10.3 `GET /sectors/{id}/history.csv` and `GET /countries/{cc}/history.csv` — stable

Auth: the session cookie used by the board, not a bearer token. The board's group headers carry the same 30-day strip. A sector id may contain slashes, because the directory loader makes the folder path the sector (`financial/banking`); a country id is matched case-insensitively.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.

The body is the 30 UTC days behind that group's strip, oldest first, from one daily rollup batch read for every member of the group. Each day is the sum of the group's member rollups, classified by the same up/degraded/down rule as `GET /targets/{id}/history.csv`. The columns, CRLF records, RFC 4180 quoting, `Content-Type`, and `Content-Disposition` follow §6.10.1. The filename is `sector-{id}-history.csv` or `country-{cc}-history.csv`, with the same character replacement.

Unknown, blocked, and missing observations are excluded. A day with no judged observations, or outside the one-year daily retention, is `no data`; a group with no judged targets is 30 `no data` rows, not an empty file. A target the calibration marks unmeasurable is in the board's quiet bucket rather than its old group, so it is not part of that group's history. The synthetic `other` sector and unknown-country bucket have no export.

`404` with `no such group` for an unknown id or an extra path segment. `503` when group history is not configured, the target list cannot be read, or the daily read fails. A failed read never writes a CSV of zeros.

### 6.10.3.1 `GET /api/v1/sectors/{id}/history` and `GET /api/v1/countries/{cc}/history` — stable

Auth: bearer. The same 30 UTC days behind a sector or country group's strip and CSV export above, as JSON, oldest first. A sector id may contain slashes (`financial/banking`), and a country id is matched case-insensitively.

```json
{
  "data": [
    {"date": "2026-11-13", "judged": 0, "up": 0, "degraded": 0, "down": 0,
     "state": "no data"},
    {"date": "2026-12-12", "judged": 6, "up": 4, "degraded": 0, "down": 2,
     "state": "degraded"}
  ],
  "meta": {"request_id": "…", "count": 30}
}
```

- The fields and classification rule are the same as `GET /api/v1/targets/{id}/history` (§6.10.2): `date`, `judged`, `up`, `degraded`, `down`, and `state` (`up`, `degraded`, `down`, or `no data`), always 30 rows oldest first. A known group with no rollups is 30 `no data` rows, not an empty list.
- The read is one daily batch query over the trailing 30 days for every judged member of the group, summed by day. Unmeasurable targets stay in the board's quiet bucket and are excluded, matching the board and CSV. The synthetic `other` sector and unknown-country bucket have no endpoint.
- `GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.
- `404` for an unknown or synthetic group. `503` when historical uptime or the batch reader is not configured, the target list cannot be read, or the daily read fails.

### 6.10.4 `GET /corridors/{id}/history.csv` — stable

Auth: the session cookie used by `GET /corridors`, not a bearer token. When the instance has no UI token, the corridor page is already open and this file is open with it. The corridor page links this file beside the 24-hour shape.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.

The body is the samples behind that corridor's 24-hour sparkline: one read over the trailing 24 hours, filtered to the corridor's current series key exactly as the page filters it. The read is bounded and oldest first; it does not scan the raw corridor table or issue a query per sample. The file has a header and the samples in that window. A known corridor with no samples is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment`, with the filename `{id}-history.csv` under the same character replacement as §6.10.1. Records use CRLF. Quoting is RFC 4180.

| Column | Meaning |
|---|---|
| `timestamp` | Sample time, RFC 3339 in UTC |
| `vantage` | Effective sampler, `direct` or `tor:CC` |
| `series` | Like-with-like key: vantage plus both endpoints |
| `rtt_ms` | Path estimate in milliseconds: the absolute difference between the two endpoint medians |
| `loss` | Percentage of far attempts that failed |
| `ok` | `true` when the sample produced a path estimate, `false` for a no-reply sample |

`404` with `no such corridor` for an unknown id, a blank id, or an extra path segment. `503` when no corridor reader is configured, the corridor list cannot be read, or the 24-hour read fails. A failed read never writes a CSV.

### 6.10.5 `GET /coverage/history.csv` — stable

Auth: the session cookie used by `GET /coverage`, not a bearer token. The coverage page links its global 14-day trend here.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.

The query and validation are the same as `GET /api/v1/coverage/history` (§6.20): `scope` defaults to `global`; `sector`, `country`, and `asn` require a non-empty `value`; `asn` must be a positive integer; `days` defaults to 30 and must be 1–365. The handler makes one bounded read over that scope and window, the same read the API and the panel use. A valid scope with no snapshots is the header alone, never an error. The export also applies an allowlist to `value` (letters, digits, space, `. , _ / & ( ) + -`); anything else is `400` rather than being echoed into the file or its download name.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment`, with the filename `coverage-{scope}[-{value}]-history.csv` under the same character replacement as §6.10.1. Records use CRLF. Quoting is RFC 4180.

| Column | Meaning |
|---|---|
| `date` | UTC day, `YYYY-MM-DD` |
| `scope` | `global`, `sector`, `country`, or `asn` |
| `value` | Scope value, empty for `global` |
| `total` | Targets in the snapshot, including permanently unmeasurable ones |
| `measurable` | Targets the monitor can measure |
| `blocked` | Targets a bot wall blocked |
| `unmeasurable` | Targets the calibration marked unmeasurable |
| `coverage` | `measurable / total`, `0` when the total is zero |

`400` for an unknown scope, a missing value, an unsafe value outside the export allowlist, a non-positive or non-numeric ASN, or a day count outside 1–365. `503` when coverage history is not configured or the read fails. A failed read never writes a CSV of zeros.

### 6.10.6 `GET /board.csv` — stable

Auth: the session cookie used by the board, not a bearer token. When the instance has no UI token, the board is already open and this file is open with it. The board page links the export.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.

The body is one row per target in the board source's order, after the board's `focus`, `country`, and `region` filters. `focus=problems` (or `problem`) keeps only `down` and `degraded` targets. `country` is matched case-insensitively. `region` accepts a region name or its compact form (`north-america`); an unknown value is ignored, like it is on the board. `group`, `density`, and `show` are layout only: they do not change the file's rows or order, and the file is the whole filtered fleet rather than one rendered page. Source order, not severity order, is deliberate: two snapshots of an unchanged fleet diff cleanly even when a state changes.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment; filename="board.csv"`. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, double quote, or line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Meaning |
|---|---|
| `id` | Target id |
| `name` | Display name |
| `host` | Probe host |
| `class` | Configured target class |
| `country` | Learned ISO country code, uppercased; empty when not learned |
| `sector` | Configured sector |
| `state` | The tile's state label. A bot challenge reads `Bot challenge`; the stored state remains `blocked` |
| `stage` | Stage of the newest observation |
| `error_class` | Error class of the newest observation; empty on a clean result |
| `detail` | Newest probe sentence; empty when there is none |

`country` stays the learned country code even for a US hub target, whose tile shows its state flag and state code as presentation. An empty filtered fleet is the header alone, never an error. `503` when the board snapshot cannot be read, with the same plain failure as the board page and without leaking the internal error.

### 6.10.7 `GET /world.csv` — stable

Auth: the session cookie used by the world view, not a bearer token. When the instance has no UI token, the world view is already open and this file is open with it. The world page links the export.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.

The body is one row per learned country in the same worst-first order as `/world`: severity rank, then country code. A target with no learned country is counted separately on the page and has no row here. The feed and level fields come from the same per-country overlay and bounded level snapshot the page reads; they are empty when no evidence applies to that country.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment; filename="world.csv"`. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, double quote, or line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Meaning |
|---|---|
| `code` | Learned ISO country code, uppercased |
| `targets` | Number of targets in this country |
| `worst` | Worst state label in this country, matching the tile |
| `down` | Targets in `down` |
| `degraded` | Targets in `degraded` |
| `blocked` | Targets in `blocked` |
| `unknown` | Targets in `unknown` |
| `config_error` | Targets in `config_error` |
| `unmeasurable` | Targets in `unmeasurable` |
| `up_reachability` | Targets in `up_reachability` |
| `up` | Targets in `up` |
| `feed` | Highest-severity feed event for the country in the last 24 hours, as the tile shows it; empty when none |
| `feed_severity` | That event's severity; empty when none |
| `level` | Relative bounded country level; empty when none |
| `level_source` | Source of the bounded level; empty when none |
| `level_raw` | Raw upstream score for the bounded level; empty when none |

Every country row carries the same per-state count columns, with `0` where no target has that state. A fleet with no learned country is the header alone, never an error. `503` when the world snapshot cannot be read, with the same plain failure as the world page and without leaking the internal error.

### 6.10.8 `GET /coverage/blind-spots.csv` — stable

Auth: the session cookie used by `GET /coverage`, not a bearer token. When the instance has no UI token, the coverage page is already open and this file is open with it. The coverage page links the export beside its blind-spot table.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same `blind_spots` list the coverage page renders, from one `Coverage` read for the configured vantage: one row per country or ASN with at least five targets and under 50% measurable, in the page's order. It does not sort again or read the trend. An empty blind-spot list is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment; filename="coverage-blind-spots.csv"`. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, double quote, or line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `kind` | `country` or `asn` |
| `value` | Country code or ASN |
| `total` | Targets in the bucket |
| `measurable` | Targets the monitor can measure |
| `unmeasurable` | Targets marked unmeasurable |
| `coverage` | `measurable / total`, as the shortest decimal form (`0.2`); `0` when the total is zero |

`503` with `coverage is not configured` when no coverage reader is configured, or `coverage unavailable` when the read fails; the internal error stays in the log and a failed read never writes a CSV.

### 6.10.9 `GET /hubs.csv` — stable

Auth: the session cookie used by `GET /hubs`, not a bearer token. When the instance has no UI token, the hubs page is already open and this file is open with it. The hubs page links the export.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is one row per placed `us/hub` endpoint in the same order as the hub view: city blocks worst-first (severity rank, then block area and city label), and endpoints within each city worst-first (severity rank, then name). Malformed names that do not follow the `City, ST hub — site` convention and targets outside the `us/hub` sector are omitted rather than guessed into a city/state; the page reports malformed hub names as unplaced. A fleet with no placed hub endpoint is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment; filename="hubs.csv"`. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, double quote, or line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Meaning |
|---|---|
| `city` | City parsed from the name convention |
| `state` | Two-letter US state code parsed from the name convention |
| `site` | Site identity inside the city |
| `id` | Target id |
| `host` | Probe host |
| `state_label` | The hub tile's state label (`UP`, `DOWN`, `BOT CHALLENGE`, and so on) |
| `stage` | Stage of the newest observation |
| `error_class` | Error class of the newest observation; empty on a clean result |

`503` with `hubs are not configured` when no board source is configured, or `hubs unavailable` when the snapshot cannot be read; the internal error stays in the log and a failed snapshot never writes a CSV.

### 6.10.9.1 `GET /api/v1/hubs` — stable

Auth: bearer. The placed `us/hub` endpoints behind the hub view and `hubs.csv` export (§6.10.9), as JSON, from the same shared builder in city-worst (severity rank, block area, city label) and endpoint-severity (severity rank, name) order. Malformed names that do not follow the `City, ST hub — site` convention and targets outside the `us/hub` sector are omitted rather than guessed into a city or state. A fleet with no placed hub endpoint is an empty list, never an error.

```json
{
  "data": [
    {"city": "Boston", "state": "MA", "site": "city portal",
     "id": "bos-portal", "host": "bos-portal.example",
     "state_label": "BOT CHALLENGE", "stage": "http",
     "error_class": "challenge: header:x-amzn-waf-action"}
  ],
  "meta": {"request_id": "…", "count": 1}
}
```

- `GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.
- `503` with `hubs are not configured` when no board source is configured, or `hubs unavailable` when the snapshot cannot be read; the internal error stays in the log.

### 6.10.10 `GET /corridors.csv` — stable

Auth: the session cookie used by `GET /corridors`, not a bearer token. When the instance has no UI token, the corridors page is already open and this file is open with it. The corridors page links the export.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is one row per configured corridor in the same order and with the same displayed values as the corridor table: the readable name, effective vantage, configured path, newest sample's RTT, loss and sample time, the 24-hour baseline, the current state, and the open step change's kind, start time, and detail. The corridor history read is still filtered to each corridor's current series key. A configured instance with no corridor is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment; filename="corridors.csv"`. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, double quote, or line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Meaning |
|---|---|
| `id` | Configured corridor id |
| `name` | Readable `from → to` label pair |
| `vantage` | Effective sampler (`Direct from monitor` or `Tor exit CC`) |
| `path` | Endpoint host pair, or the label pair when endpoints are unavailable |
| `rtt` | Current path estimate as shown on the page (`120 ms`), or `-` |
| `baseline` | Median successful RTT over the 24-hour window as shown (`120 ms`), or `-` |
| `loss` | Current loss percentage as shown (`0%`), or `-` |
| `sampled_at` | Newest sample time in UTC as shown, empty when waiting for a sample |
| `state` | Page state: `normal`, `collecting baseline`, `no reply`, `step change`, or `waiting for a sample` |
| `kind` | Open step-change kind, empty when none is open |
| `since` | Open step-change start time in UTC as shown, empty when none is open |
| `detail` | Open step-change detail, empty when none is open |

`503` with `corridors are not configured` when no corridor reader is configured, or `corridors unavailable` when the corridor status or history read fails; the internal error stays in the log and a failed read never writes a CSV.

### 6.10.11 `GET /coverage/sectors.csv` — stable

Auth: the session cookie used by `GET /coverage`, not a bearer token. When the instance has no UI token, the coverage page is already open and this file is open with it. The coverage page links the export beside its sector table.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same `sectors` list the coverage page renders, from one `Coverage` read for the configured vantage: one row per sector with at least one enabled target, in the page's order. It does not sort again or read the trend. A fleet with no sector targets is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment; filename="coverage-sectors.csv"`. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, double quote, or line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `sector` | Sector value from the coverage bucket |
| `total` | Targets in the sector |
| `measurable` | Targets the monitor can measure |
| `unmeasurable` | Targets marked unmeasurable |
| `coverage` | `measurable / total`, as the shortest decimal form (`0.2`); `0` when the total is zero |

`503` with `coverage is not configured` when no coverage reader is configured, or `coverage unavailable` when the read fails; the internal error stays in the log and a failed read never writes a CSV.

### 6.10.12 `GET /ihi.csv` — stable

Auth: the session cookie used by `GET /ihi`, not a bearer token. When the instance has no UI token, the IHI page is already open and this file is open with it. The IHI page links the export.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is one row per component from the same index `Build` the `/ihi` page renders: the scored components first in the page's order, then the dropped components in the page's order. It does not recompute the index or read it twice. An index with no scored or dropped components is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment; filename="ihi.csv"`. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, double quote, or line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `index_score` | The overall index score, repeated on every row |
| `component` | Component name |
| `outcome` | `scored` for a part that contributed to the index, or `dropped` for one that was left out |
| `score` | Component score for a scored row; empty for a dropped row |
| `weight` | Effective weight after coverage weighting and renormalisation for a scored row; empty for a dropped row |
| `evidence_at` | Evidence time in RFC 3339 UTC for a scored row; empty for a dropped row |
| `reason` | Why a dropped row was left out; empty for a scored row |

`503` with `the health index is not configured` when no health-index builder is configured; a failed response never writes a CSV.

### 6.10.13 `GET /targets/{id}/changes.csv` — stable

Auth: the session cookie used by `GET /targets/{id}`, not a bearer token. When the instance has no UI token, the target page is already open and this file is open with it. It is not a separate anonymous mode. The route is the target page's own subtree, so it does not have a second session check. The target page links the export beside its State changes table.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same newest-first transition list the target page reads for the configured vantage, through the same `StateChanges` call and the same 20-row cap. It does not re-sort, read another vantage, or scan the probe table. No transitions is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment`, with the filename `{id}-changes.csv` under the same character replacement as §6.10.1. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, a double quote, or a line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `changed_at` | Transition time as RFC 3339 UTC |
| `from` | Previous state label, the same text the target page's From cell shows |
| `to` | New state label, the same text the target page's To cell shows |
| `reason` | Stored transition reason |

`404` with `no such target` for an unknown id, a blank id, or an extra path segment. `503` when the target cannot be read, state history is not configured, or the transitions read fails; those failures use the same sentences as the target page and never write a CSV.

### 6.10.14 `GET /diagnostics/logs.csv` — stable

Auth: the session cookie used by `GET /diagnostics`, not a bearer token. When the instance has no UI token, the diagnostics page is already open and this file is open with it. The diagnostics page links the export.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same newest-first log-ring slice the diagnostics page renders: records at debug or above, capped at 100, read through the same `LogRecords` call with no substring filter. The ring query is oldest-first and the export reverses it, without re-reading the ring. A ring with no records is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment; filename="diagnostics-logs.csv"`. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, double quote, or line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `time` | Record time as RFC 3339 UTC |
| `level` | Level label (`DEBUG`, `INFO`, `WARN`, `ERROR`) |
| `message` | Log message, redacted by construction like the ring |
| `attributes` | Sorted `key=value` pairs joined by one space, the same text the diagnostics page's Attributes cell shows; empty when the record has no attributes |

`503` with `The log ring is not wired on this instance.` when no log ring is configured; a failed response never writes a CSV.

### 6.10.15 `GET /coverage/stale-targets.csv` — stable

Auth: the session cookie used by `GET /coverage`, not a bearer token. When the instance has no UI token, the coverage page is already open and this file is open with it. The coverage page links the export from the Stale targets section.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same `stale` list the coverage page renders, from one `Coverage` read for the configured vantage: one row per enabled target the scheduler has not reached within three of its own intervals (minimum 15 minutes), in the page's order. It does not sort again or read the trend. A fleet with no stale targets is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment; filename="coverage-stale-targets.csv"`. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, double quote, or line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `id` | Target id |
| `host` | Probe host |
| `state` | Target state at this vantage |
| `last_probe` | Newest probe time as RFC 3339 UTC; empty when never probed |
| `age_seconds` | Whole seconds between `last_probe` and the export read; empty when never probed |

`503` with `coverage is not configured` when no coverage reader is configured, or `coverage unavailable` when the read fails; the internal error stays in the log and a failed read never writes a CSV.

### 6.10.16 `GET /targets/{id}/probes.csv` — stable

Auth: the session cookie used by `GET /targets/{id}`, not a bearer token. When the instance has no UI token, the target page is already open and this file is open with it. It is not a separate anonymous mode. The route is the target page's own subtree, so it does not have a second session check. The target page links the export beside its Recent probes table.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same newest-first recent probes the target page reads for the configured vantage, through the same `RecentProbes` call and the same 20-row cap. It does not re-sort, read another vantage, or scan past the cap. No probes is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment`, with the filename `{id}-probes.csv` under the same character replacement as §6.10.1. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, a double quote, or a line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `time` | Probe time as RFC 3339 UTC |
| `state` | Stored state token (`up`, `up_reachability`, `degraded`, `down`, `blocked`, `unknown`, `config_error`, or `unmeasurable`), the same token `/api/v1/targets/{id}/probes` uses |
| `stage` | Probe stage that produced the observation |
| `error_class` | Failure class; empty when the observation has none |
| `http_status` | Stored HTTP status; `0` when none was recorded |
| `latency_ms` | Stored latency in milliseconds; `0` when none was recorded |
| `confidence` | Classifier confidence label |
| `detail` | One-line detail sentence; empty when the observation has none |

`404` with `no such target` for an unknown id, a blank id, or an extra path segment. `503` when the target cannot be read, probe history is not configured, or the probes read fails; the unconfigured sentence matches the target page, and none of those failures writes a CSV.

### 6.10.17 `GET /diagnostics/scopes.csv` — stable

Auth: the session cookie used by `GET /diagnostics`, not a bearer token. When the instance has no UI token, the diagnostics page is already open and this file is open with it. The diagnostics page links the export from the Active debug scopes section.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same active debug scopes the diagnostics page reads from `ActiveScopes`, in the page's order, without re-sorting or pruning on its own. No active scopes is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment; filename="diagnostics-scopes.csv"`. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, double quote, or line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `id` | Debug scope id |
| `selectors` | The page's comma-joined `key=value` selector list (`target`, `vantage`, `component`, `error_class`) |
| `level` | Scope level (`debug` or `trace`) |
| `expires` | Expiry time as RFC 3339 UTC |

`503` with `The log ring is not wired on this instance.` when no log ring is configured; a failed response never writes a CSV.

### 6.10.18 `GET /incidents/{id}/probes.csv` — stable

Auth: the session cookie used by `GET /incidents/{id}`, not a bearer token. When the instance has no UI token, the incident page is already open and this file is open with it. The route is the incident page's own subtree, so it does not have a second session check. The incident page links the export beside its Probes around the event table.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same oldest-first archived probes the incident page reads through the same `IncidentProbes` call with the same 40-row cap. It does not re-sort, read another incident, or scan past the cap. An incident with no archived probes is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment`, with the filename `{id}-probes.csv` under the same character replacement as §6.10.1, falling back to `incident-probes.csv` when the id has no safe characters. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, a double quote, or a line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `time` | Probe time as RFC 3339 UTC |
| `state` | Stored state token, the same list as §6.10.16 |
| `stage` | Probe stage that produced the observation |
| `error_class` | Failure class; empty when the observation has none |
| `http_status` | Stored HTTP status; `0` when none was recorded |
| `latency_ms` | Stored latency in milliseconds; `0` when none was recorded |
| `confidence` | Classifier confidence label |
| `detail` | One-line detail sentence; empty when the observation has none |

`404` with `no such incident` for an unknown id, a blank id, or an extra path segment. `503` with `incident log is not configured` when no incident reader is configured, `incident unavailable` when the incident cannot be read, the incident page's unconfigured archive sentence when the archive reader is missing, or `Archived probes are temporarily unavailable.` when the archive read fails; the internal error stays in the log and none of those failures writes a CSV.

### 6.10.19 `GET /incidents/{id}/attribution.csv` — stable

Auth: the session cookie used by `GET /incidents/{id}`, not a bearer token. When the instance has no UI token, the incident page is already open and this file is open with it. The route is the incident page's own subtree, so it does not have a second session check. The incident page links the export beside its Attribution table.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same stored ranked attribution rows the incident page reads through `IncidentByID`, ordered by rank with equal ranks kept in the reader's order. It does not recompute attribution or read another incident. An incident with no attribution is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment`, with the filename `{id}-attribution.csv` under the same character replacement as §6.10.1, falling back to `incident-attribution.csv` when the id has no safe characters. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, a double quote, or a line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `rank` | Stored rank, ascending so rank 1 is first |
| `kind` | Attribution candidate kind, for example `sector`, `asn`, or `country` |
| `value` | Candidate value |
| `failing` | Failing target count |
| `total` | Target count in the candidate scope |
| `share` | Stored share ratio as a raw number (`0`–`1`), not the page's percentage label |
| `score` | Stored score as a raw number, not the page's three-decimal label |

`404` with `no such incident` for an unknown id, a blank id, or an extra path segment. `503` with `incident log is not configured` when no incident reader is configured, or `incident unavailable` when the incident cannot be read; the internal error stays in the log and neither failure writes a CSV.

### 6.10.20 `GET /incidents/{id}/corroboration.csv` — stable

Auth: the session cookie used by `GET /incidents/{id}`, not a bearer token. When the instance has no UI token, the incident page is already open and this file is open with it. The route is the incident page's own subtree, so it does not have a second session check. The incident page links the export beside its Feed corroboration table.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same up-to-20 external feed events the incident page reads through `Corroboration` with the same 20-event cap, in the reader's order. It does not sort the events or read another incident. An incident with no overlapping event is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment`, with the filename `{id}-corroboration.csv` under the same character replacement as §6.10.1, falling back to `incident-corroboration.csv` when the id has no safe characters. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, a double quote, or a line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `feed` | External feed name, for example `ioda`, `statuspage`, or `ris-live` |
| `evidence` | The page's evidence label: `provider-reported` for `statuspage`, `IP-routing corroboration` for `ris`, `ris-live`, and `ris-live-ws`, and `external corroboration` otherwise |
| `kind` | Event kind, for example `outage` or `bgp_withdrawal` |
| `place` | Country code or `AS{asn}` the event names, or `-` when it names neither |
| `severity` | Stored numeric severity, not the page's two-decimal label |
| `started_at` | Event start as RFC 3339 UTC |
| `ended_at` | Event end as RFC 3339 UTC; empty while the event is ongoing, never the page's `ongoing` word |

`404` with `no such incident` for an unknown id, a blank id, or an extra path segment. `503` with `incident log is not configured` when no incident reader is configured, `incident unavailable` when the incident cannot be read, `Feed corroboration is not configured on this instance.` when the corroboration reader is missing, or `Feed corroboration is temporarily unavailable.` when the corroboration read fails; the internal error stays in the log and none of those failures writes a CSV.

### 6.10.21 `GET /incidents/{id}/targets.csv` — stable

Auth: the session cookie used by `GET /incidents/{id}`, not a bearer token. When the instance has no UI token, the incident page is already open and this file is open with it. The route is the incident page's own subtree, so it does not have a second session check. The incident page links the export beside its Affected targets list.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same affected-target list the incident page reads through `IncidentByID`, in the reader's order. It labels each target through the same point lookup as the page, so a target whose board row cannot be read keeps its raw id. An incident with no recorded target is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment`, with the filename `{id}-targets.csv` under the same character replacement as §6.10.1, falling back to `incident-targets.csv` when the id has no safe characters. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, a double quote, or a line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `id` | Target id |
| `label` | The page's label: `Name (host)` when the target is readable, otherwise the raw id |
| `last_up` | RFC 3339 UTC instant behind the page's last-seen-up timer; empty when the page shows no timer |

`404` with `no such incident` for an unknown id, a blank id, or an extra path segment. `503` with `incident log is not configured` when no incident reader is configured, or `incident unavailable` when the incident cannot be read; the internal error stays in the log and neither failure writes a CSV.

### 6.10.22 `GET /targets/{id}/corroboration.csv` — stable

Auth: the session cookie used by `GET /targets/{id}`, not a bearer token. When the instance has no UI token, the target page is already open and this file is open with it. The route is the target page's own subtree, so it does not have a second session check. The target page links the export beside its Feed corroboration table.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same up-to-10 external feed events the target page reads through `ScopeCorroboration` with the same 24-hour lookback and same 10-event cap, in the reader's order. It does not sort the events or widen the scope. A target with no learned country or ASN, or no matching event, is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment`, with the filename `{id}-corroboration.csv` under the same character replacement as §6.10.1, falling back to `target-corroboration.csv` when the id has no safe characters. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, a double quote, or a line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `feed` | External feed name, for example `ioda`, `statuspage`, or `ris-live` |
| `evidence` | The page's evidence label: `provider-reported` for `statuspage`, `IP-routing corroboration` for `ris`, `ris-live`, and `ris-live-ws`, and `external corroboration` otherwise |
| `kind` | Event kind, for example `outage` or `bgp_withdrawal` |
| `place` | Country code or `AS{asn}` the event names, or `-` when it names neither |
| `severity` | Stored numeric severity, not the page's two-decimal label |
| `started_at` | Event start as RFC 3339 UTC |
| `ended_at` | Event end as RFC 3339 UTC; empty while the event is ongoing, never the page's `ongoing` word |

`404` with `no such target` for an unknown id, a blank id, or an extra path segment. `503` when the target cannot be read, `Feed corroboration is not configured on this instance.` when the corroboration reader is missing, or `Feed corroboration is temporarily unavailable.` when the corroboration read fails; the internal error stays in the log and none of those failures writes a CSV.

### 6.10.23 `GET /targets/{id}/sources.csv` — stable

Auth: the session cookie used by `GET /targets/{id}`, not a bearer token. When the instance has no UI token, the target page is already open and this file is open with it. The route is the target page's own subtree, so it does not have a second session check. The target page links the export beside its Source table.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same provenance rows the target page reads through `TargetSources`, in the reader's order. It does not sort the rows or abbreviate the hash. A target with no recorded source is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment`, with the filename `{id}-sources.csv` under the same character replacement as §6.10.1, falling back to `target-sources.csv` when the id has no safe characters. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, a double quote, or a line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `source` | Where the target row came from, for example `seed:builtin` |
| `fetched_at` | When that payload was loaded, as RFC 3339 UTC; empty when unknown, never the page's `unknown` word |
| `sha256` | The full stored payload hash, not the page's 12-character abbreviation |

`404` with `no such target` for an unknown id, a blank id, or an extra path segment. `503` when the target cannot be read, `Provenance is not configured on this instance.` when the provenance reader is missing, or `Provenance is temporarily unavailable.` when the provenance read fails; the internal error stays in the log and none of those failures writes a CSV.

### 6.10.24 `GET /targets/{id}/vantages.csv` — stable

Auth: the session cookie used by `GET /targets/{id}`, not a bearer token. When the instance has no UI token, the target page is already open and this file is open with it. The route is the target page's own subtree, so it does not have a second session check. The target page links the export beside its Vantages table.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same vantage rows the target page reads through `TargetVantages`, in the reader's order. It does not sort or filter the rows. A target with no vantage row is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment`, with the filename `{id}-vantages.csv` under the same character replacement as §6.10.1, falling back to `target-vantages.csv` when the id has no safe characters. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, a double quote, or a line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `vantage` | Vantage id, for example `local` or `tor-de` |
| `kind` | Stored vantage kind, for example `direct` or `socks5` |
| `role` | Stored vantage role, for example `primary` or `corroboration` |
| `country` | Verified egress country code carried by a `tor-CC` id; empty for an unpinned vantage |
| `state` | Stored state token, for example `up`, `down`, `blocked`, or `up_reachability`, not the page label |
| `measurability` | The vantage's calibration; empty in the store reads as `ok` |
| `measurability_reason` | Stored reason for a calibration, empty when there is none |
| `since` | When the stored state began, as RFC 3339 UTC; empty when unknown |

`404` with `no such target` for an unknown id, a blank id, or an extra path segment. `503` when the target cannot be read, `Vantage comparison is not configured on this instance.` when the vantage reader is missing, or `Vantage comparison is temporarily unavailable.` when the vantage read fails; the internal error stays in the log and none of those failures writes a CSV.

### 6.10.25 `GET /targets/{id}/provider.csv` — stable

Auth: the session cookie used by `GET /targets/{id}`, not a bearer token. When the instance has no UI token, the target page is already open and this file is open with it. The route is the target page's own subtree, so it does not have a second session check. The target page links the export beside its Provider status table, only for a target that declares a status page.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same up-to-10 events the target page reads through `ProviderCorroboration` for the target's declared `status_url` with the same 24-hour lookback and same 10-event cap, in the reader's order. It does not sort the events or widen the window. A target with no declared status page, or one with no matching event, is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment`, with the filename `{id}-provider.csv` under the same character replacement as §6.10.1, falling back to `target-provider.csv` when the id has no safe characters. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, a double quote, or a line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `feed` | Event feed name, normally `statuspage` |
| `evidence` | The page's evidence label: `provider-reported` for `statuspage`, `IP-routing corroboration` for `ris`, `ris-live`, and `ris-live-ws`, and `external corroboration` otherwise |
| `kind` | Event kind, for example `outage` |
| `place` | Country code or `AS{asn}` the event names, or `-` when it names neither |
| `severity` | Stored numeric severity, not the page's two-decimal label |
| `started_at` | Event start as RFC 3339 UTC |
| `ended_at` | Event end as RFC 3339 UTC; empty while the event is ongoing, never the page's `ongoing` word |

`404` with `no such target` for an unknown id, a blank id, or an extra path segment. `503` when the target cannot be read, `Provider status is not configured on this instance.` when the provider reader is missing, or `Provider status is temporarily unavailable.` when the provider read fails; the internal error stays in the log and none of those failures writes a CSV.

### 6.10.26 `GET /targets/{id}/logs.csv` — stable

Auth: the session cookie used by `GET /targets/{id}`, not a bearer token. When the instance has no UI token, the target page is already open and this file is open with it. The route is the target page's own subtree, so it does not have a second session check. The target page links the export beside its Why? table when the log ring is configured.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same newest-first log-ring slice the target page's Why? panel renders: records at debug or above that name the target host, capped at 50, read through the same `LogRecords` call. The ring query is oldest-first and the export reverses it, without re-reading the ring. A target with no matching line is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment`, with the filename `{id}-logs.csv` under the same character replacement as §6.10.1, falling back to `target-logs.csv` when the id has no safe characters. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, double quote, or line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `time` | Record time as RFC 3339 UTC |
| `level` | Level label (`DEBUG`, `INFO`, `WARN`, `ERROR`) |
| `message` | Log message, redacted by construction like the ring |
| `attributes` | Sorted `key=value` pairs joined by one space, the same text the target page's Attributes cell shows; empty when the record has no attributes |

`404` with `no such target` for an unknown id, a blank id, or an extra path segment. `503` when the target cannot be read, `The log ring is not wired on this instance.` when no log ring is configured, or `The log ring is temporarily unavailable.` when the read fails; the internal error stays in the log and none of those failures writes a CSV.

### 6.10.27 `GET /incidents/{id}/timeline.csv` — stable

Auth: the session cookie used by `GET /incidents/{id}`, not a bearer token. When the instance has no UI token, the incident page is already open and this file is open with it. The route is the incident page's own subtree, so it does not have a second session check. The incident page links the export beside its Timeline.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same opened, closed, and operator-annotation milestones the incident page renders from the incident row, in page order: opening first, then closing when present, then the annotation milestone when an annotation time is recorded. It does not include the annotation's text or invent milestones. An incident with no milestone is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment`, with the filename `{id}-timeline.csv` under the same character replacement as §6.10.1, falling back to `incident-timeline.csv` when the id has no safe characters. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, a double quote, or a line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `time` | Milestone time as RFC 3339 UTC, the same instant the page puts in the `<time datetime>` attribute |
| `state` | Milestone token: `open`, `closed`, or `annotation` |
| `text` | The same sentence the page shows for the milestone |

`404` with `no such incident` for an unknown id, a blank id, or an extra path segment. `503` with `incident log is not configured` when no incident reader is configured, or `incident unavailable` when the incident cannot be read; the internal error stays in the log and neither failure writes a CSV.

### 6.10.28 `GET /targets/{id}/hourly.csv` — stable

Auth: the session cookie used by `GET /targets/{id}`, not a bearer token. When the instance has no UI token, the target page is already open and this file is open with it. The route is the target page's own subtree, so it does not have a second session check. The target page links the export beside its Last 24 hours strip.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the oldest-first `1h` rollup buckets behind the target page's Last 24 hours strip: one bounded series read over the trailing 24 hours (`[now-24h, now)`) for the configured vantage. It does not scan the raw probe table, issue a query per hour, or zero-fill missing buckets. A target with no hourly rollups yet is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment`, with the filename `{id}-hourly.csv` under the same character replacement as §6.10.1, falling back to `target-hourly.csv` when the id has no safe characters. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, a double quote, or a line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Meaning |
|---|---|
| `time` | Hourly bucket start as RFC 3339 UTC |
| `observations` | Total observations in the bucket (`up + degraded + down + blocked + unknown`) |
| `up`, `degraded`, `down` | Judged observations in each state |
| `blocked`, `unknown` | Quiet observations that are excluded from the strip's healthy share |
| `healthy` | `up + degraded`, the count behind the strip bar's healthy share |
| `ewma_50_ms`, `ewma_95_ms` | Smoothed latency in milliseconds; `0` means no latency sample, not a percentile |

`404` with `no such target` for an unknown id, a blank id, or an extra path segment. `503` when the target cannot be read, `24-hour history is not configured on this instance.` when the series reader is missing, or `24-hour history is temporarily unavailable.` when the series read fails; the internal error stays in the log and none of those failures writes a CSV.

### 6.10.29 `GET /targets/{id}/maintenance.csv` — stable

Auth: the session cookie used by `GET /targets/{id}`, not a bearer token. When the instance has no UI token, the target page is already open and this file is open with it. The route is the target page's own subtree, so it does not have a second session check. The target page links the export beside its Planned maintenance section.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same matching active windows the target page lists: one bounded 50-row `MaintenanceWindows` read, filtered by the same rule that a window covers the request time, has not been completed, and has a component token naming the target's id, host, sector, class, or CDN (bare or `field=value`). Reader order is kept. A target with no matching active window is the header alone, never an error.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment`, with the filename `{id}-maintenance.csv` under the same character replacement as §6.10.1, falling back to `target-maintenance.csv` when the id has no safe characters. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, a double quote, or a line break is enclosed in double quotes, and an embedded quote is doubled.

The columns are the same as §6.8.4:

| Column | Meaning |
|---|---|
| `id` | Maintenance window id |
| `components` | The declared affected components, unchanged |
| `reason` | The declared reason, unchanged |
| `starts_at` | Planned start, RFC 3339 UTC |
| `ends_at` | Planned end, RFC 3339 UTC; the non-inclusive end |
| `completed_at` | Completion time, RFC 3339 UTC; empty for the selected active windows |
| `state` | The derived phase, `active` for every selected window |

`404` with `no such target` for an unknown id, a blank id, or an extra path segment. `503` when the target cannot be read, `Maintenance windows are not configured on this instance.` when the maintenance reader is missing, or `Maintenance windows are temporarily unavailable.` when the maintenance read fails; the internal error stays in the log and none of those failures writes a CSV.

### 6.10.30 `GET /api/v1/targets/{id}/hourly` — stable

Auth: bearer. The oldest-first `1h` rollup buckets behind the target page's Last 24 hours strip and `hourly.csv` export (§6.10.28), as JSON, from the same one bounded read over the trailing 24 hours for the configured vantage. The JSON field names match the CSV columns; `healthy` is `up + degraded`, and the EWMA fields are smoothed milliseconds where `0` means no latency sample, not a percentile. A known target with no hourly rollups yet is an empty list, never an error.

```json
{
  "data": [
    {"time": "2026-12-16T10:00:00Z", "observations": 12, "up": 3,
     "degraded": 1, "down": 8, "blocked": 0, "unknown": 0,
     "healthy": 4, "ewma_50_ms": 900, "ewma_95_ms": 1500}
  ],
  "meta": {"request_id": "…", "count": 1}
}
```

- `GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.
- `404` with `no such target` for an unknown id, a blank id, or an extra path segment. `503` when the probe history reader is not configured (`24-hour history is not configured on this instance.`), the target cannot be read, or the hourly read fails (`24-hour history is temporarily unavailable.`). The internal error stays in the log.

### 6.10.31 `GET /api/v1/targets/{id}/changes` — stable

Auth: bearer. The newest-first confirmed state transitions behind the target page's State changes table and `changes.csv` export (§6.10.13), as JSON, from the same bounded `StateChanges` read for the configured vantage and the same 20-row cap. The JSON field names match the CSV columns: `changed_at` is RFC 3339 UTC, and `from` and `to` are the state labels the page shows. A known target with no transitions is an empty list, never an error.

```json
{
  "data": [
    {"changed_at": "2026-12-15T12:01:00Z", "from": "Up", "to": "Down",
     "reason": "certificate expired"}
  ],
  "meta": {"request_id": "…", "count": 1}
}
```

- `GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.
- `404` with `no such target` for an unknown id, a blank id, or an extra path segment. `503` when state history is not configured (`State history is not configured on this instance.`), the target cannot be read, or the transitions read fails (`State history is temporarily unavailable.`). The internal error stays in the log.

### 6.10.32 `GET /api/v1/targets/{id}/maintenance` — stable

Auth: bearer. The matching active maintenance windows behind the target page's Planned maintenance section and `maintenance.csv` export (§6.10.29), as JSON, from the same one bounded 50-row `MaintenanceWindows` read in reader order. A window is selected when it covers the request time, has not been completed, and a component token names the target's id, host, sector, class, or CDN (bare or `field=value`, whole tokens only). The JSON field names match the CSV columns: `id`, `components`, `reason`, `starts_at` and `ends_at` (RFC 3339 UTC), `completed_at` (present only when set, so absent for active windows), and `state` (`active` for every selected window). A known target with no matching active window is an empty list, never an error.

```json
{
  "data": [
    {"id": 3, "components": "cdn=akamai", "reason": "edge maintenance",
     "starts_at": "2026-12-16T11:00:00Z", "ends_at": "2026-12-16T14:00:00Z",
     "state": "active"}
  ],
  "meta": {"request_id": "…", "count": 1}
}
```

- `GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.
- `404` with `no such target` for an unknown id, a blank id, or an extra path segment.
- `503` when maintenance windows are not configured (`Maintenance windows are not configured on this instance.`), the target reader is not configured (`Targets are not configured on this instance.`), the target cannot be read (`Targets are temporarily unavailable.`), or the maintenance read fails (`Maintenance windows are temporarily unavailable.`). The internal error stays in the log.

### 6.10.33 `GET /api/v1/targets/{id}/corroboration` — stable

Auth: bearer. The up-to-10 external feed events behind the target page's Feed corroboration table and `corroboration.csv` export (§6.10.22), as JSON, from the same `ScopeCorroboration` read over the same 24-hour lookback and 10-event cap, in reader order. The scope is the target's learned country or ASN; a target with no learned country or ASN has no scope to match and returns an empty list without querying the reader. The JSON field names match the CSV columns: `feed`, `evidence` (`provider-reported` for `statuspage`, `IP-routing corroboration` for `ris`, `ris-live`, and `ris-live-ws`, and `external corroboration` otherwise), `kind`, `place` (country code or `AS{asn}`, or `-` when neither), `severity` (the stored numeric value), `started_at` (RFC 3339 UTC), and `ended_at` (RFC 3339 UTC, present only when the event has ended).

```json
{
  "data": [
    {"feed": "statuspage", "evidence": "provider-reported", "kind": "outage",
     "place": "US", "severity": 1,
     "started_at": "2026-12-15T11:00:00Z", "ended_at": "2026-12-15T12:00:00Z"}
  ],
  "meta": {"request_id": "…", "count": 1}
}
```

- `GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.
- `404` with `no such target` for an unknown id, a blank id, or an extra path segment.
- `503` when feed corroboration is not configured (`Feed corroboration is not configured on this instance.`), the target reader is not configured (`Targets are not configured on this instance.`), the target cannot be read (`Targets are temporarily unavailable.`), or the corroboration read fails (`Feed corroboration is temporarily unavailable.`). The internal error stays in the log.

### 6.10.34 `GET /api/v1/targets/{id}/provider` — stable

Auth: bearer. The up-to-10 events from a target's declared status page behind the target page's Provider status table and `provider.csv` export (§6.10.25), as JSON, from the same `ProviderCorroboration` read for the target's declared `status_url` over the same 24-hour lookback and 10-event cap, in reader order. A target with no declared status page has no provider claim and returns an empty list without querying the reader. The JSON field names match the CSV columns: `feed`, `evidence` (`provider-reported` for `statuspage`, `IP-routing corroboration` for `ris`, `ris-live`, and `ris-live-ws`, and `external corroboration` otherwise), `kind`, `place` (country code or `AS{asn}`, or `-` when neither), `severity` (the stored numeric value), `started_at` (RFC 3339 UTC), and `ended_at` (RFC 3339 UTC, present only when the event has ended).

```json
{
  "data": [
    {"feed": "statuspage", "evidence": "provider-reported", "kind": "outage",
     "place": "US", "severity": 1,
     "started_at": "2026-12-15T11:00:00Z", "ended_at": "2026-12-15T12:00:00Z"}
  ],
  "meta": {"request_id": "…", "count": 1}
}
```

- `GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.
- `404` with `no such target` for an unknown id, a blank id, or an extra path segment.
- `503` when provider status is not configured (`Provider status is not configured on this instance.`), the target reader is not configured (`Targets are not configured on this instance.`), the target cannot be read (`Targets are temporarily unavailable.`), or the provider read fails (`Provider status is temporarily unavailable.`). The internal error stays in the log.

### 6.10.35 `GET /api/v1/targets/{id}/logs` — stable

Auth: bearer. The newest-first log-ring lines behind the target page's Why? panel and `logs.csv` export (§6.10.26), as JSON, from the same debug-and-above, host-filtered query and 50-line cap. The ring query is oldest-first and the endpoint reverses it once without re-reading the ring. The JSON field names match the CSV columns: `time` (RFC 3339 UTC), `level`, `message`, and `attributes` in the page's sorted `key=value` form, empty when the record has no attributes. A known target with no matching line is an empty list, never an error.

```json
{
  "data": [
    {"time": "2026-12-15T10:01:00Z", "level": "WARN",
     "message": "state change", "attributes": "error=timeout target=chase.com"}
  ],
  "meta": {"request_id": "…", "count": 1}
}
```

- `GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.
- `404` with `no such target` for an unknown id, a blank id, or an extra path segment.
- `503` when the target reader is not configured (`Targets are not configured on this instance.`), the target cannot be read (`Targets are temporarily unavailable.`), the log ring is not configured (`The log ring is not wired on this instance.`), or the log ring read fails (`The log ring is temporarily unavailable.`). The internal error stays in the log.

### 6.10.36 `GET /api/v1/targets/{id}/sources` — stable

Auth: bearer. The provenance rows behind the target page's Source table and `sources.csv` export (§6.10.23), as JSON, from the same `TargetSources` read in reader order. The JSON field names match the CSV columns: `source`, `fetched_at` (RFC 3339 UTC, omitted when unknown), and `sha256` (the full stored hash, not the page's abbreviated form). A known target with no recorded source is an empty list, never an error.

```json
{
  "data": [
    {"source": "seed:builtin", "fetched_at": "2026-12-15T10:01:00Z",
     "sha256": "9f2c1a7b4e8d03569f2c1a7b4e8d03569f2c1a7b4e8d03569f2c1a7b4e8d0356"}
  ],
  "meta": {"request_id": "…", "count": 1}
}
```

- `GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.
- `404` with `no such target` for an unknown id, a blank id, or an extra path segment.
- `503` when the target reader is not configured (`Targets are not configured on this instance.`), the target cannot be read (`Targets are temporarily unavailable.`), provenance is not configured (`Provenance is not configured on this instance.`), or the provenance read fails (`Provenance is temporarily unavailable.`). The internal error stays in the log.

### 6.10.37 `GET /api/v1/world` — stable

Auth: bearer. The country rows behind the world view and `world.csv` export (§6.10.7), as JSON, in the same worst-first order and from the same `board.SummarizeCountries` builder. The feed overlay is read once for the last 24 hours and the bounded level snapshot once from stored rows; neither calls the upstream feed. `GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.

```json
{
  "data": [
    {
      "code": "US", "targets": 3, "worst": "Down",
      "down": 1, "degraded": 1, "blocked": 0, "unknown": 0,
      "config_error": 0, "unmeasurable": 0, "up_reachability": 0, "up": 1,
      "feed": "ioda outage", "feed_severity": "0.87",
      "level": "0.92", "level_source": "ioda-summary", "level_raw": "56.4M"
    }
  ],
  "meta": {"request_id": "…", "count": 1}
}
```

| Field | Meaning |
|---|---|
| `code` | Learned country code, upper-cased; a target with no learned country is not folded into any row |
| `targets` | Number of enabled targets in that country |
| `worst` | Worst state label (`Down`, `Degraded`, `Blocked`, `Unknown`, `Config error`, `Unmeasurable`, `Up (reachability)`, or `Up`), the same text the page and CSV show |
| `down`, `degraded`, `blocked`, `unknown`, `config_error`, `unmeasurable`, `up_reachability`, `up` | Per-state target counts; zero when a state is absent |
| `feed`, `feed_severity` | Optional highest-severity country-scoped feed event in the last 24 hours, `feed` as `<feed> <kind>` and severity formatted to two decimals; both omitted when no event applies |
| `level`, `level_source`, `level_raw` | Optional bounded relative level from the stored ioda-level snapshot, source, and magnitude-formatted raw score; omitted when no level applies |

Rows are ordered by severity rank first, then country code. A fleet with no learned country is an empty list, never an error. A missing or failed feed-overlay or level reader leaves those optional fields off rather than failing the country rows. `503` with `World is not configured on this instance.` when the board source is missing, or `World is temporarily unavailable.` when the snapshot fails; the internal error stays in the log.

### 6.10.38 `GET /api/v1/targets/{id}/vantages` — stable

Auth: bearer. The vantage comparison rows behind the target page's Vantages table and `vantages.csv` export (§6.10.24), as JSON, from the same `TargetVantages` read in reader order. The JSON field names match the CSV columns: `vantage` is the row id, `country` is derived from a pinned vantage id and omitted when no country applies (such as `local`), `measurability` reads as `ok` when the store row has no calibration, `measurability_reason` is omitted when measurable, and `since` is RFC 3339 UTC and omitted when unknown. A known target with no vantage row is an empty list, never an error.

```json
{
  "data": [
    {"vantage": "tor-de", "kind": "socks5", "role": "corroboration", "country": "DE",
     "state": "blocked", "measurability": "unmeasurable",
     "measurability_reason": "bot wall", "since": "2026-11-17T12:30:00Z"}
  ],
  "meta": {"request_id": "…", "count": 1}
}
```

- `GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.
- `404` with `no such target` for an unknown id, a blank id, or an extra path segment.
- `503` when the target reader is not configured (`Targets are not configured on this instance.`), the target cannot be read (`Targets are temporarily unavailable.`), the vantage reader is not configured (`Vantage comparison is not configured on this instance.`), or the vantage read fails (`Vantage comparison is temporarily unavailable.`). The internal error stays in the log.

### 6.11 `GET /api/v1/scopes/{scope}` — stable

Auth: bearer. `scope` is `global`, `sector`, `country`, or `asn`; `value` selects the member for the non-global scopes.

```json
{
  "data": {
    "scope": "sector",
    "value": "airline",
    "status": "ok",
    "mode": "learning",
    "health": 0.93,
    "coverage": 0.88,
    "measurable": 44,
    "judgeable": 50,
    "states": {"up": 40, "degraded": 1, "down": 3, "blocked": 6, "unknown": 0,
               "up_reachability": 0, "config_error": 0, "unmeasurable": 0},
    "baseline": {"n": 24, "median": 0.94, "mad": 0.01, "sigma": 0.0148, "usable": true}
  },
  "meta": {"request_id": "…"}
}
```

- `status` is `ok`, `low_coverage`, or `unknown`. The floors: `coverage >= 0.80` and `measurable >= 20` for `ok`; `coverage >= 0.50` and `measurable >= 8` to compute health at all.
- `health` is `null` when the scope is `unknown`. A client must not render null as zero.
- `judgeable` excludes targets marked permanently unmeasurable. Unprobed targets still count toward it, so a stalled scheduler lowers coverage instead of looking healthy.
- `mode` is `learning` until 21 of 28 hour-of-week samples exist; `baseline.usable` is false until then. The baseline always reports `n`, `median`, `mad`, and `sigma`, so a client can show how far along learning is.

### 6.12 `GET /api/v1/anomalies` — stable

Auth: bearer. Detector output, newest first. An anomaly is an observation relative to a baseline, not a verdict; an incident may or may not follow.

| Parameter | Default | Notes |
|---|---|---|
| `limit` | 50 | 1–200 |

```json
{
  "data": [
    {
      "id": 41,
      "ts": "2026-11-17T12:05:00Z",
      "scope": "sector",
      "scope_value": "airline",
      "kind": "health_drop",
      "observed": 0.62,
      "baseline": 0.94,
      "mad": 0.01,
      "sigma": 0.0148,
      "buckets": 2
    }
  ],
  "meta": {"request_id": "…", "count": 1, "limit": 50}
}
```

- `kind` is one of three, and each names the evidence rather than guessing at a cause:
  - `health_drop` — two consecutive evaluations below `baseline - 3σ`, with at least a two-point drop (`DESIGN.md` §7.2).
  - `coverage_drop` — two consecutive evaluations of the scope's *coverage* below its own baseline. It is advisory: a mass bot-wall rollout and a mass outage look identical in health, and only the coverage line tells them apart.
  - `health_floor` — two consecutive evaluations below the learning floor for a scope that has no usable baseline yet, so a brand-new deployment is not blind during its first weeks.

- `buckets` is how many consecutive low evaluations produced the event.
- `incident_id` is absent until an incident links to the anomaly.
- The detector only evaluates scopes that clear the coverage floors, because running it on an `UNKNOWN` scope would turn a visibility failure into a false incident.
- Repeated detections for the same scope are suppressed for 30 minutes after one fires.

### 6.13 `GET /api/v1/targets/{id}` — stable

Auth: bearer. One target with its current state and metadata.

```json
{
  "data": {
    "id": "svc-chase",
    "name": "Chase",
    "host": "www.chase.com",
    "class": "service",
    "sector": "financial/banking",
    "country": "US",
    "state": "down",
    "since": "2026-11-17T12:00:00Z",
    "measurability": "ok",
    "cert_issuer": "CN=R11,O=Let's Encrypt,C=US",
    "cert_not_after": "2027-01-16T12:00:00Z",
    "cert_chain_len": 2,
    "cert_intermediate_spki": "aabbccddeeff00112233445566778899",
    "cert_leaf_fingerprint": "aabbccddeeff00112233445566778899",
    "dns_verdict": "DNS_ANOMALY",
    "dns_confidence": "medium",
    "dns_detail": "one resolver disagrees with its own baseline (1.1.1.1:53: NXDOMAIN where this resolver answered before)",
    "dns_at": "2026-11-17T12:00:00Z",
    "ix_names": "AMS-IX, DE-CIX Frankfurt",
    "status_url": "https://status.chase.com/",
    "vantages": [
      {"id": "local", "kind": "direct", "role": "primary", "continent": "Unknown",
       "state": "down", "measurability": "ok",
       "since": "2026-11-17T12:00:00Z", "last_probe": "2026-11-17T12:04:00Z"},
      {"id": "tor-us", "kind": "socks5", "role": "corroboration", "country": "US",
       "continent": "North America", "state": "up",
       "measurability": "unmeasurable",
       "measurability_reason": "blocked share 0.96 from tor-us over 7d",
       "since": "2026-11-17T11:58:00Z", "last_probe": "2026-11-17T12:03:00Z"}
    ],
    "sources": [
      {"source": "seed:builtin", "fetched_at": "2026-11-17T12:00:00Z",
       "sha256": "9f2c1a7b4e8d03569f2c1a7b4e8d03569f2c1a7b4e8d03569f2c1a7b4e8d0356"}
    ]
  },
  "meta": {"request_id": "…"}
}
```

- `404` for an unknown or disabled target.
- `since` is absent for a target that has never been probed; the state is then `unknown`.
- `measurability` is the query vantage's value: `ok`, or `unmeasurable` when the target has been `BLOCKED` more than 80% of the time over the last seven days (`DESIGN.md` §3.2). The query vantage is the server's configured view and defaults to `local`, so this is not a global flag. An `unmeasurable` target keeps its last state but is excluded from health and coverage. It comes from that vantage's `target_state` row, which is the only stored copy since migration `0030`.
- `vantages` is every vantage's confirmed state for this target, primary first. It is how a client sees a regional split: one vantage `down` and another `up` means the path, not the service (`DESIGN.md` §7.1). Each row carries `measurability`, and `measurability_reason` when it is not empty; a missing row or an empty flag reads as `ok`. A pinned `tor-CC` row also carries `country` (the verified egress code) and `continent` (derived from that code); `country` is absent for an unpinned vantage, and `continent` is `Unknown` when no country can be verified. The block is absent when no vantage reader is configured.
- Certificate fields come from the last TLS observation and are absent when the last probe was not TLS. They describe the leaf certificate.
- `cert_chain_len` and `cert_intermediate_spki` are the *learned* chain shape from the pin baseline (migration `0015`), not the last observation. A chain-shape change is informational and never changes `state`.
- `cert_leaf_fingerprint` is the learned leaf fingerprint (migration `0016`). It is absent until a TLS probe has been seen; a rotation is informational.
- `dns_verdict`, `dns_confidence`, `dns_detail`, and `dns_at` are the newest per-resolver divergence advisory (migration `0017`, §3.2 of `CLASSIFIER.md`). They are absent until one has been observed, and they never change `state`: `DNS_ANOMALY` is advisory and `TAMPER` is a ladder verdict that still leaves the recorded probe as its own measurement.
- `ix_names` is PeeringDB exchange membership for the target's ASN: enrichment only, never a signal. It is absent until enrichment has learned it.
- `status_url` is the operator's declared status page for this target: config data, not an observation. When present, the drawer's **Provider status** panel lists that page's incidents from the last 24 hours, matched by the page's host (`DESIGN.md` §10.5). It is absent when the target declares no page.
- `sources` is the target's provenance: the seed or config that produced the row and the SHA-256 of that payload (migration `0022`, `THREAT_MODEL.md` T35). `netweather seed` records `seed:builtin` or `seed:root-zone`, and a config load records `config:<path>`. The block is absent when no provenance reader is configured; a failed read is logged and leaves it absent rather than failing the target, and an empty list means the row predates the table.

### 6.14 `GET /api/v1/coverage` — stable

Auth: bearer. The blind-spot panel. It reports **measurement**, not health: a down target is still measured, and this endpoint exists to catch the targets that are not.

```json
{
  "data": {
    "total": 120,
    "measurable": 96,
    "coverage": 0.8,
    "concentration": {
      "asn_count": 42, "country_count": 18,
      "top_asn": 13335, "top_asn_name": "Cloudflare",
      "top_asn_share": 0.183, "top10_share": 0.55,
      "single_anchor_countries": 3, "thin_sectors": 2
    },
    "classes": [
      {"kind": "class", "value": "service", "total": 90, "measurable": 84, "unmeasurable": 2, "coverage": 0.933}
    ],
    "sectors": [
      {"kind": "sector", "value": "airline", "total": 12, "measurable": 11, "unmeasurable": 0, "coverage": 0.917}
    ],
    "blind_spots": [
      {"kind": "country", "value": "NL", "total": 10, "measurable": 2, "unmeasurable": 8, "coverage": 0.2}
    ],
    "stale": [
      {"id": "svc-delta", "host": "www.delta.com", "state": "unknown",
       "interval_s": 300, "age_seconds": 5400, "last_probe": "2026-11-17T07:30:00Z"}
    ]
  },
  "meta": {"request_id": "…"}
}
```

- `measurable` counts states that carry a usable signal: `up`, `up_reachability`, `degraded`, `down`. Everything else is a blind spot.
- `blind_spots` is every ASN or country with at least five targets and less than 50% measurable, biggest first. `kind` is `country` or `asn`, because both are in the same list and "NL" and "1103" would otherwise be indistinguishable. `GET /coverage/blind-spots.csv` writes the same list as RFC 4180 CSV with the coverage page's session (§6.10.8). `sectors` is the per-sector table the page renders, and `GET /coverage/sectors.csv` writes that list as RFC 4180 CSV with the same session (§6.10.11).
- `stale` lists enabled targets the scheduler has not reached within three of their own intervals (minimum 15 minutes), including targets that have never been probed. A never-probed target has no `last_probe` and no `age_seconds`. `GET /coverage/stale-targets.csv` writes that same list as RFC 4180 CSV with the coverage page's session (§6.10.15).
- `concentration` is the network spread from `DESIGN.md` §10.6: distinct learned ASNs and countries, the largest ASN and its share of enabled targets, the share behind the ten largest ASNs, countries with exactly one country anchor (no redundancy), and sectors below 50% measurable. Shares are over enabled targets, the same denominator the overview line uses.
- The panel is per-vantage: it says "this vantage cannot see these", not "these are broken".

### 6.15 `GET /api/v1/selfcheck` — internal

Auth: bearer. The newest result for each self-health check. This answers "can the monitor see at all?", which is a different question from "is the internet up?".

When `NETWEATHER_REDACT_EGRESS=true`, the `egress-ip` value's literal address is replaced with `[redacted]` and the ASN and country are kept. The stored value is unchanged, so `VANTAGE_CHANGED` still compares the real tuple.

```json
{
  "data": [
    {"check": "clock", "ok": true, "value": "2026-11-17T12:00:00Z", "detail": "1s skew",
     "ts": "2026-11-17T12:00:05Z"},
    {"check": "disk", "ok": false, "detail": "read-only file system",
     "ts": "2026-11-17T12:00:05Z"}
  ],
  "meta": {"request_id": "…", "count": 2}
}
```

- Checks are `disk`, `resolver`, `resolver-identity`, `egress`, `egress-ip`, `port53`, `mtu`, `clock`, and `clock-sync`. `resolver-identity` records the `/etc/resolv.conf` nameserver set and resets the DNS baselines on a change. `clock` warns above 2s skew; `clock-sync` is the 10s threshold that gates incident correlation. `port53` proves both UDP/53 and TCP/53 to a public resolver, because a blocked egress port would turn every DNS anchor red while the internet is fine. `mtu` reports the smallest MTU among up, non-loopback interfaces and warns below a 1400-byte floor; it measures the local interface, not the path, because a path measurement needs a DF-bit probe and raw sockets. `egress-ip` records the public address as `ip,AS<n>,<country>` when enrichment succeeds and the bare address when it does not. Maintenance compares the address always and the ASN and country only when both observations carry them, so the same address in the two forms is not a change and a missing enrichment does not reset baselines.
- `ok: false` means the monitor's own path failed, which is why this endpoint is separate from the board: a broken monitor must not look like a broken internet.
- One row per check; the endpoint reports the latest run, not a history.
- Self-checks run at startup and with maintenance every ten minutes, so a failed check is already in the logs before anyone opens this page.

### 6.16 `GET /api/v1/export` — stable

Auth: bearer. Streams observations for a time range. Nothing is buffered: the store calls back one row at a time, so a 31-day export does not become a 500 MB slice.

| Parameter | Default | Notes |
|---|---|---|
| `format` | `csv` | `csv` or `jsonl` |
| `from` | 24h ago | RFC 3339, inclusive |
| `to` | now | RFC 3339, exclusive |

- `Content-Disposition` is set so a browser downloads rather than renders.
- A window longer than 31 days is `400`. The CLI has no such cap because an operator can wait; a client cannot.
- CSV columns are stable: `target_id, host, vantage, ts, state, stage, error_class, http_status, latency_ms, confidence, detail`.
- The JSONL form carries the same fields with those names as object keys, one object per line.
- If the stream fails mid-way the status is already `200`, so completion is reported in the HTTP trailer `X-Netweather-Export-Status`: `complete` when every row was produced and flushed, or `incomplete` when the exporter, writer, or request fails or is canceled. A reader failure, writer error, or client disconnect stops further row production immediately. The failure is logged with `event=export_failed` and the request's `request_id`. A client must treat `incomplete`, and a missing trailer (a stream cut off before the handler finished), as a truncated file rather than a complete export. The trailer is declared before the body and sent after it, so the export is still streamed without buffering; clients that read to EOF see it in `resp.Trailer`.
- Raw probes are retained for 72h, so a longer window returns what exists, not an error.

### 6.17 `GET /api/v1/events` — stable

Auth: bearer. Server-sent events. One `snapshot` on connect, then only changes.

```text
event: snapshot
data: {"targets":[{"target":"chase.com","name":"Chase","state":"up","state_text":"Up",
                   "glyph":"●","class":"state-up","since":"2026-11-17T12:00:00Z",
                   "vantage":"local"}]}

event: state
data: {"target":"united.com","name":"United","state":"down","state_text":"Down",
       "glyph":"✕","class":"state-down","since":"2026-11-17T12:00:00Z","vantage":"local"}

event: incident
data: {"id":"inc-9f2c","verdict":"INCIDENT","scope":"sector","scope_value":"airline",
       "headline":"5 of 6 targets failing on sector=airline","confidence":"high",
       "opened_at":"2026-11-17T12:05:00Z"}

event: log
data: {"ts":"2026-11-17T12:05:03.000Z","level":"WARN","message":"self-check failed"}

: heartbeat
```

- Heartbeat comment every 15 seconds so proxies do not idle-close.
- The write deadline is cleared for this route only; normal requests keep the 30-second timeout.
- `Last-Event-ID` **is** implemented. Every event carries an `id` of the form `<epoch>:<sequence>`; a reconnecting client sends the last id it saw and receives only the events it missed, then continues live. A bounded ring (256 events) is the window: a client away longer than that, or reconnecting after a restart (the epoch changes), gets a fresh `snapshot` instead of a partial history.
- The `snapshot` sent on connect also carries an id, so a client that disconnects immediately after reading it can still resume.
- A client that cannot keep up with the live stream is disconnected rather than silently skipped; it reconnects and resumes from the ring, which still holds the events.
- The initial `snapshot` is an addition to the original delta-only sketch; it removes the connect-then-fetch race without sending a full page twice.
- `incident` events carry **open** incidents, re-sent whole when the incident log changes; a client upserts by `id`. A close is not pushed as a diff - refetch `/api/v1/incidents` to see closures. This is a stated limit, not an omission.
- `log` events carry `WARN` and above from the in-memory ring, with `ts`, `level`, `message`, and `attrs` (LOGGING.md §9). They are best-effort: a slow client drops log lines before it drops state, and the ring still holds them for `/api/v1/logs`. An `INFO` line is never pushed, because a stream of them would bury the deltas.
- The UI's `/events` stream emits the same `incident` event; the incident pages listen for it and reload, because a reload cannot show a stale attribution or close reason. The UI stream refetches on reconnect instead of resuming, which is why its `Last-Event-ID` is not offered.
- `503` when no board source is configured, rather than a connection that can only heartbeat.

For browser `EventSource`, which cannot set an `Authorization` header, use the UI's cookie-authenticated `/events`; an API client should use a `fetch`-based SSE reader instead.

### 6.18 `GET /api/v1/feeds` — stable

Auth: bearer. Feed health and recent external events. Feeds are opt-in (`NETWEATHER_FEEDS=ioda`, `ioda-level`, `radar`, `statuspage`, `aws-status`, `gcp-status`, `azure-status`, `atlas`, `ris-live`, or `ris-live-ws`; `ris` is an alias for `ris-live`), because they are outbound calls to someone else's API. The Radar feed also needs `NETWEATHER_RADAR_TOKEN`; the statuspage feed needs `NETWEATHER_STATUSPAGE_URLS` (comma-separated); the Atlas feed needs `NETWEATHER_ATLAS_MEASUREMENTS` (comma-separated measurement ids, with optional `NETWEATHER_ATLAS_KEY`); the RIPEstat BGP poller needs `NETWEATHER_RIS_ASNS` (comma-separated public ASNs), and `ris-live-ws` or `NETWEATHER_RIS_STREAM=true` adds the real-time stream from the same ASN list. A feed without its configuration is skipped with a startup warning rather than polling unauthenticated.

| Parameter | Default | Notes |
|---|---|---|
| `limit` | 50 | 1–200, applies to events |

```json
{
  "data": {
    "feeds": [
      {"feed": "ioda", "last_ok_at": "2026-11-17T11:58:00Z", "consecutive_failures": 0,
       "next_poll_at": "2026-11-17T12:08:00Z", "stale": false},
      {"feed": "radar", "last_ok_at": "2026-11-17T09:58:00Z", "last_err": "503 from upstream",
       "consecutive_failures": 3, "stale": true}
    ],
    "events": [
      {"feed": "ioda", "external_id": "1001", "kind": "outage", "severity": 0.87,
       "country": "IR", "asn": 197207, "started_at": "2026-11-17T10:00:00Z",
       "ended_at": "2026-11-17T11:05:00Z", "observed_at": "2026-11-17T12:00:00Z"}
    ]
  },
  "meta": {"request_id": "…", "count": 1, "limit": 50}
}
```

- `stale` is true when the last success is older than 30 minutes, or when the feed has never succeeded. Staleness is computed on read, not stored, so a clock change cannot freeze it.
- `last_ok_at` is preserved across failures: "stale since 09:58" is the useful fact.
- `severity` is the feed's own score. It is evidence, not a verdict, and it never changes a target's state on its own.
- `asn` and `ended_at` are present only when the feed supplies them; `ended_at` is absent for an ongoing event, and an event with only a country match omits `asn`.
- Statuspage event payloads carry `"evidence": "provider-reported"` and the page's own `provider` name. RIS event payloads carry `"evidence": "ip-routing-corroboration"`. The UI renders the same labels. Neither kind measures SMS or PSTN health.
- An unknown feed name in `NETWEATHER_FEEDS` is ignored rather than fatal; the list is operator input, not a security boundary.

### 6.18.1 `GET /feeds.csv` — stable

Auth: the session cookie used by `GET /feeds`, not a bearer token. When the instance has no UI token, the feeds page is already open and this file is open with it. The feeds page links the export.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same bounded newest-first external event list as `GET /feeds` (§6.18): `limit` defaults to 50 and is capped at 200; a non-numeric, zero, or negative value is `400`. The reader receives the same limit, and the rows are not re-sorted. The feed state read is the same one the page performs, so a missing feed reader yields the header alone (matching the page's empty state), while a failed state or event read is `503` with `feeds unavailable` and the internal error stays in the log.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment; filename="feeds.csv"`. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, double quote, or line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `feed` | Feed name |
| `kind` | Event kind, unchanged |
| `severity` | The feed's own score, as its shortest decimal form (`0.87`, `1`) |
| `country` | ISO country code; empty when the feed did not supply one |
| `asn` | ASN; empty when the feed did not supply one |
| `external_id` | The feed's own event id, unchanged |
| `started_at` | Event start, RFC 3339 UTC |
| `observed_at` | Time the feed observed the event, RFC 3339 UTC |
| `ended_at` | Event end, RFC 3339 UTC; empty while the event is ongoing |

An empty event list is the header alone, never an error.

### 6.18.2 `GET /feeds/status.csv` — stable

Auth: the session cookie used by `GET /feeds`, not a bearer token. When the instance has no UI token, the feeds page is already open and this file is open with it. The feeds page links the export.

`GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`. A browser `Accept: text/html` still receives the file, because this is not one of the legacy HTML pages that redirect to `/`.

The body is the same feed-health table the feeds page renders, from the same `FeedStates` read, in the same order. It does not read the event log. A missing feed reader or a feed with no state rows is the header alone, never an error. A failed state read is `503` with `feeds unavailable`; the internal error stays in the log and a failed read never writes a CSV.

`Content-Type` is `text/csv; charset=utf-8`. `Content-Disposition` is `attachment; filename="feeds-status.csv"`. Records use CRLF. Quoting is RFC 4180, via `encoding/csv`: a field that contains a comma, double quote, or line break is enclosed in double quotes, and an embedded quote is doubled.

| Column | Value |
|---|---|
| `feed` | Feed name |
| `last_ok_at` | Last success, RFC 3339 UTC; empty when the feed has never succeeded |
| `next_poll_at` | Next scheduled poll, RFC 3339 UTC; empty when none is recorded |
| `consecutive_failures` | Consecutive failure count |
| `status` | `stale` when the last success is older than 30 minutes or missing, otherwise `error` when `last_error` is non-empty, otherwise `ok` |
| `last_error` | Last recorded error; empty when none |

### 6.18.3 `GET /api/v1/feeds/status` — stable

Auth: bearer. The same feed-health rows the feeds page renders and `GET /feeds/status.csv` (§6.18.2) exports, from the same `FeedStates` read, in the same order. It does not read the event log. A missing feed reader, or a feed with no state rows, is an empty list rather than an error. A failed state read is `503` with the `unavailable` error code and `feeds unavailable`; the internal error stays in the log.

The JSON field names match the CSV columns. Every row carries all six fields, with `last_ok_at`, `next_poll_at`, and `last_error` as empty strings when unrecorded.

```json
{
  "data": [
    {"feed": "ioda", "last_ok_at": "2026-11-17T11:58:00Z",
     "next_poll_at": "2026-11-17T12:08:00Z", "consecutive_failures": 0,
     "status": "ok", "last_error": ""},
    {"feed": "radar", "last_ok_at": "2026-11-17T09:58:00Z",
     "next_poll_at": "", "consecutive_failures": 3,
     "status": "stale", "last_error": "503 from upstream"}
  ],
  "meta": {"request_id": "…", "count": 2}
}
```

- `status` is `stale` when `last_ok_at` is missing or older than 30 minutes, otherwise `error` when `last_error` is non-empty, otherwise `ok`.
- `GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.

### 6.19 `GET /api/v1/debug/scopes`, `POST /api/v1/debug/scopes`, `DELETE /api/v1/debug/scopes/{id}` — experimental

Auth: bearer. Time-boxed verbose logging for one target, component, vantage, or error class. Global `trace` is deliberately not expressible.

`POST` body:

```json
{"target": "chase.com", "component": "agent", "error_class": "tls_timeout",
 "level": "trace", "ttl": "10m"}
```

- `Content-Type` must be exactly `application/json`. A parameter such as `charset` is accepted. Anything else is `415` before the body is read.
- At least one of `target`, `vantage`, `component`, or `error_class` is required.
- `level` is `debug` (default) or `trace`. A `debug` scope admits `DEBUG` and more severe records; a `trace` scope additionally admits `TRACE`.
- `ttl` is required and capped at 1 hour. There is no "forever".
- The response is `201` with the created scope, including `id`, `created_at`, and `expires_at`.

`GET` lists active scopes (newest first). `DELETE /{id}` ends one early and returns `204`; an unknown id is `404`.

Scopes persist in `/data/debug.json`, so a restart does not silently keep one enabled; scopes that expired while the process was down are dropped at startup with one `INFO` line each. Expiry is logged as `debug scope expired`. Enable/disable actions are logged at `INFO` with the request id.

The scope handler is the only level decision: sinks are built at `TRACE`, so enabling a scope works even when `NETWEATHER_LOG_LEVEL=info`. Records matching an active scope enter the ring and the file sink; the ring is bounded (2,000 records / 4 MB) and evicts oldest first, so the durable evidence is the file sink rather than a pin in memory.

### 6.20 `GET /api/v1/coverage/history` — stable

Auth: bearer. Daily coverage snapshots for one scope, oldest first.

| Parameter | Default | Notes |
|---|---|---|
| `scope` | `global` | `global`, `sector`, `country`, `asn` |
| `value` | — | Required for non-global scopes |
| `days` | 30 | 1–365 |

```json
{
  "data": [
    {"bucket": "2026-11-16", "scope": "sector", "scope_value": "airline",
     "total": 100, "measurable": 90, "blocked": 5, "unmeasurable": 5, "coverage": 0.9}
  ],
  "meta": {"request_id": "…", "count": 1, "limit": 30}
}
```

- One point per UTC day. Snapshots are written by maintenance, once per day, and re-running within a day updates the row rather than duplicating it.
- `scope` and `scope_value` identify the snapshot; `scope_value` is absent for `global`.
- `coverage` is `measurable / total`; `total` includes permanently unmeasurable targets, which `measurable` does not.
- Oldest first so a client can draw a line without reversing it.
- A scope with no snapshots returns `200` and an empty list; history starts on the first day the process ran.
- `GET /coverage/history.csv` writes the same points as RFC 4180 CSV with the coverage page's session, using the same scope, value, and day validation (§6.10.5).

### 6.21 `POST /api/v1/targets/{id}/trace` — experimental

Auth: bearer. One on-demand IPv4 ICMP traceroute. The result is a hint about where a path bends; it never changes a target's state.

```json
{
  "data": {
    "target": "Chase",
    "host": "www.chase.com",
    "destination": "203.0.113.10",
    "reached": true,
    "hops": [
      {"ttl": 1, "addr": "10.0.0.1", "rtt_ms": 4, "timeout": false},
      {"ttl": 2, "timeout": true},
      {"ttl": 3, "addr": "203.0.113.10", "rtt_ms": 11, "timeout": false}
    ],
    "note": "hop 1 is a private address, likely the local gateway rather than a wide-area hop"
  },
  "meta": {"request_id": "…"}
}
```

- `POST` only. A trace is an action, not a read.
- Global budget: **10 runs per hour**, shared by every client, because a target's abuse desk sees the operator's egress address rather than a user. Exhaustion is `429` with `Retry-After`.
- `timeout` is always present: `false` on an answered hop and `true` on one that never answered. Routers rate-limit TTL-exceeded, so a star is not loss. Three consecutive silent hops end the walk early.
- `note` states the container caveats from `NETWORKING.md` §8 when they apply: a private first hop is likely the local gateway rather than a wide-area hop, and a walk that stops after that hop is a NAT/conntrack artifact rather than a path failure. It is absent when neither applies.
- The destination not answering is `200` with `reached: false`, not an error.
- Traceroute needs `CAP_NET_RAW`. Without it the endpoint is `503` with the socket error in the message, and the rest of the monitor is unaffected (`compose.trace.yaml` grants the capability). The dashboard's target drawer offers the same action through a CSRF-checked form and its own result page; both surfaces spend from one ten-per-hour governor, so the ceiling above is per instance, not per surface.
- The capability is not consent: the endpoint is also `503` unless `NETWEATHER_TRACE_ENABLED=true`, with that variable named in the refusal. The documented override sets both, so enabling raw sockets is a visible second file rather than a line someone uncomments.
- Every run logs `event=traceroute` with the request id, destination, hop count, and whether the destination answered.

### 6.22 `GET /api/v1/corridors` - stable

Auth: bearer. The configured corridors (DESIGN.md §9) with each one's newest sample and any open step change.

```json
{
  "data": [
    {
      "id": "nyc-lon",
      "from": "NYC",
      "to": "LON",
      "vantage": "tor:US",
      "near": "us-nyc-as397143.anchors.atlas.ripe.net:443",
      "far": "uk-lon-as20473.anchors.atlas.ripe.net:443",
      "near_ms": 21,
      "far_ms": 104,
      "latest": {"ts": "2026-11-17T11:00:00Z", "rtt_ms": 83, "loss": 0, "ok": true,
                 "series": "tor:US|us-nyc-as397143.anchors.atlas.ripe.net:443,uk-lon-as20473.anchors.atlas.ripe.net:443"},
      "open_event": {"kind": "rtt_step", "started_at": "2026-11-17T10:00:00Z",
                     "detail": "rtt 190ms for two samples against a 82ms baseline (±3ms)",
                     "trace": " 1  192.0.2.1      4ms\ndestination 198.51.100.9 reached=true\n"}
    },
    {"id": "lon-sin", "from": "LON", "to": "SIN", "vantage": "tor:NL",
     "near": "uk-lon-as20473.anchors.atlas.ripe.net:443",
     "far": "sg-sin-as20473.anchors.atlas.ripe.net:443", "near_ms": 0, "far_ms": 0}
  ],
  "meta": {"request_id": "…", "count": 2}
}
```

- `vantage` is the effective sampler: `direct` or `tor:CC`. It is resolved once at process start; a `tor:CC` this deployment does not run falls back to `direct`.
- `near` and `far` are the two configured endpoints in order: `near` sits in the `from` city, `far` in the `to` city.
- `near_ms` and `far_ms` are the medians of the successful connects at each endpoint. `rtt_ms` is the path estimate `|far_ms - near_ms|`: through a Tor exit near the from city the circuit overhead cancels; directly it is the extra time to reach the far city beyond the near city.
- `loss` is the percentage of far attempts that failed, counted only when the near vantage produced at least one success. If every near attempt fails, no sample is recorded at all (the vantage is down), so a Tor circuit failure never appears as corridor loss.
- `latest` is absent until the first sample in the corridor's current series lands. Old rows from a previous endpoint or vantage have a different `series` and are not reported here.
- `open_event` is absent while the corridor is normal.
- `trace` is the one traceroute captured when the event opened: the `corridor step change` trigger from DESIGN.md §9.1, captured once rather than scheduled. It is absent when the walk could not start (no `CAP_NET_RAW`, an unresolvable endpoint), when the instance has no tracer, or when the corridor is sampled through Tor (a walk cannot run through SOCKS); the step change is still the fact and the event still opens.
- `ok: false` means at least one near attempt succeeded but no far attempt did; it is not a verdict about a target.
- This is evidence about a path. It never changes a target's state and never opens a target incident.
- `503` when no corridor reader is configured, rather than an empty list that reads as "all normal". A configured instance with no corridors returns `200` and an empty list.

### 6.22.1 `GET /api/v1/corridors/{id}/history` — stable

Auth: bearer. The samples behind one corridor's 24-hour sparkline, from the same bounded trailing-24-hour read and current-series filter as the corridor page and `GET /corridors/{id}/history.csv` (§6.10.4), oldest first. The JSON field names match the CSV columns: `timestamp` (RFC 3339 UTC), `vantage` (`direct` or `tor:CC`), `series`, `rtt_ms`, `loss` (percentage), and `ok`. A known corridor with no samples is an empty list, never an error.

```json
{
  "data": [
    {"timestamp": "2026-12-13T10:00:00Z", "vantage": "tor:US",
     "series": "tor:US|us-nyc.example:443,uk-lon.example:443",
     "rtt_ms": 120.5, "loss": 0, "ok": true}
  ],
  "meta": {"request_id": "…", "count": 1}
}
```

- `GET` and `HEAD` only. Anything else is `405` with `Allow: GET, HEAD`.
- `404` with `no such corridor` for an unknown id, a blank id, or an extra path segment.
- `503` when the corridor reader is not configured (`corridors are not configured`), the corridor list cannot be read, or the 24-hour history read fails (`corridors unavailable`); the internal error stays in the log.

### 6.23 `GET /api/v1/ihi` - stable

Auth: bearer. The Internet Health Index (`DESIGN.md` §11): one 0-100 number with every component that produced it, and every component that was left out and why.

```json
{
  "data": {
    "score": 82.4,
    "parts": [
      {"name": "Own health", "score": 90, "weight": 0.7, "at": "2026-11-17T12:00:00Z"},
      {"name": "External outage severity", "score": 60, "weight": 0.3, "at": "2026-11-17T12:00:00Z"}
    ],
    "dropped": [
      {"name": "BGP stability", "reason": "stale"},
      {"name": "Corridor stability", "reason": "no corridors configured"}
    ]
  },
  "meta": {"request_id": "…"}
}
```

- `weight` is the effective share after coverage weighting and renormalisation, so `parts[].weight` sums to 1 whenever `parts` is non-empty.
- `score: 0` with an empty `parts` means "nothing could be scored", not "the internet is down". A client must check `parts` before rendering the number as health.
- A dropped component is always named with its reason: `stale`, `not available`, `no weight`, `no timestamp`, `no score`, `coverage below 50%`, `no corridors configured`, `no judgeable targets`, or `unavailable: <error>`.
- `503` when the index is not configured. The index changes nothing: it is a summary, never a detector.

---

## 7. Implementation status

This section used to list promises. Every read endpoint, both event streams, and every action endpoint in this document is now implemented, so it is kept as a status record rather than a gap list; the subsection numbers are stable because other documents cross-reference them.

### 7.1 Read surface

Nothing remains on the read surface. Every read endpoint in this document is implemented; the section is kept so cross-references do not silently break.

The server-rendered UI also serves two session-cookie asset routes. They are not part of `/api/v1` and are not available with a bearer token:

| Path | Response |
|---|---|
| `GET /icon/{id}.svg` | **implemented**: generated fallback icon for one target; `image/svg+xml`, `Cache-Control: private, max-age=86400`, `X-Content-Type-Options: nosniff`, and `Content-Security-Policy: default-src 'none'` |
| `GET /logo/{id}` | **implemented**: cached favicon for one target; verified image type, `Cache-Control: private, max-age=86400`, `X-Content-Type-Options: nosniff`, and `Content-Security-Policy: default-src 'none'`. Without a cached image it answers with the generated icon SVG. An unknown id or a traversal attempt is `404` |

`/logo/{id}` returns only bytes this instance fetched and verified from the target's own origin. It never proxies a live request, never sends the viewer's cookies to the target, and falls back to the generated icon rather than an error when the cache is empty.

### 7.2 Live updates

`GET /api/v1/events` is **implemented**; the contract is in 6.17. The UI path `/events` uses the same event shape with a session cookie instead of a bearer token.

| Path | Auth | Audience | Status |
|---|---|---|---|
| `/events` | session cookie | the browser UI | **implemented** |
| `/api/v1/events` | bearer | API clients | **implemented** |

One limitation is stated rather than hidden: a closed incident is not pushed as a diff. The API stream resumes from a bounded `Last-Event-ID` ring (§6.17); the UI stream refetches on reconnect instead. Both streams emit `incident` events; the UI reloads the incident pages, and an API client upserts open incidents by id or refetches for closures.

Concurrent streams are capped at 64 total and 8 per peer address (`THREAT_MODEL.md` T10). Exceeding either returns `429` with `Retry-After: 60`. A per-peer cap uses `X-Forwarded-For` only when the immediate peer is inside `NETWEATHER_TRUSTED_PROXIES` and the walk finds an untrusted address (`NETWORKING.md` §7.3); otherwise it uses the peer, because an untrusted header would let one client multiply its stream budget.

### 7.3 Actions (POST)

All action endpoints are **implemented**: the debug scopes in §6.19, the traceroute in §6.21, the incident annotation in §6.8.1, the maintenance-window actions in §6.8.2, and the subscription create/unsubscribe actions in §6.8.10.

`Idempotency-Key` is honored on every mutating request: a repeated key with the same method and path replays the original response (status, headers, body) with `Idempotent-Replayed: true`, instead of acting twice. This matters for `pause` behind a retrying proxy and for a client that retries a scope creation after a timeout.

- Scoped by `METHOD path key`, so one key reused across different actions is not a cross-action cache.
- Optional: a request without a key acts normally. The header is a retry contract, not a second authentication factor.
- Cached outcomes are `< 500` only. A 5xx is transient and a retry may succeed, so it is never replayed.
- The window is 24 hours, in memory, capped at 4096 entries. A restart forgets keys; the docs say so rather than implying durability.
- Keys over 128 characters are `400`. Action handlers that read a JSON body require `Content-Type` to be exactly `application/json`. A parameter such as `charset` is accepted. A missing type, another type, or a prefix such as `application/jsonp` is `415 invalid_argument` before the body is read.

### 7.4 `/metrics`

**Implemented.** Prometheus text exposition lives at `/metrics`, **not** under `/api/v1`:

- It is a different contract with its own versioning conventions.
- It is scraped by machines that do not speak JSON.
- It carries aggregates only — `netweather_targets{state="down"}` and `netweather_incidents_open` — never per-target labels, or cardinality explodes at 1000 targets.

Off by default: set `NETWEATHER_METRICS=true` to mount it. When a UI token is configured the route requires the same bearer token, because the aggregates still describe the operator's fleet.

---

## 8. Cross-cutting behaviour

| Concern | Behaviour |
|---|---|
| Request ID | `X-Request-Id` honoured if 1–64 `[A-Za-z0-9_-]`; otherwise generated. Always echoed and always present in logs |
| Security headers | `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `X-Robots-Tag: noindex, nofollow`, `Cache-Control: no-store` |
| Compression | gzip for JSON and static text assets over 1 KB when the client offers it. HTML is never compressed: every application page and the login form embed a CSRF token (login also embeds the access token), and gzipping a body that mixes the response with a secret is the BREACH attack. SSE, CSV, Range/partial responses, `/metrics`, and already-encoded bodies stay identity |
| CORS | None. Same-origin only. No `Access-Control-Allow-*` headers are emitted |
| Rate limit | 60 requests/minute per token, burst 20; `429` with `Retry-After` |
| Body limit | 8 KiB for JSON actions (`/api/v1/debug/scopes`); unknown fields are rejected |
| Timeouts | Header 5 s, read 15 s, write 30 s (SSE excepted), idle 60 s |
| Panics | Recovered, logged with stack, returned as `500 internal` with the request ID |
| Method handling | Wrong method on a known path → JSON `405` + `Allow` |

---

## 9. CLI as an API

The binary is also scriptable, and its contract matters as much as HTTP:

| Command | Exit code | Output |
|---|---|---|
| `netweather version` | 0 | one line |
| `netweather healthcheck` | 0 healthy, 1 unhealthy | silent |
| `netweather serve` | 0 clean shutdown, 1 startup or runtime failure | logs to stdout |
| `netweather seed [--country-anchors] [--diff] [--check]` | 0 applied, 1 rejected | summary; `--country-anchors` fetches the IANA root zone and adds one DNS target per ccTLD; `--diff` prints additions and changes and writes no targets; `--check` probes new or changed targets and refuses the seed if one fails |
| `netweather export` | 0 success, 1 error | data to stdout, logs to stderr |
| `netweather disable <host-or-id>` | 0 success, 1 error | one line, or an envelope with `-json` |
| `netweather debug enable\|status\|disable` | 0 success, 1 error | one line per scope |
| `netweather debug bundle -o FILE` | 0 success, 1 error | one summary line, or an envelope with `-json` |
| `netweather doctor` | 0 all fatal checks pass, 1 a fatal check failed | capability table |
| `netweather backup -o FILE` | 0 success, 1 error | one line with the destination and size; refuses an existing file and writes the copy 0600 |
| `netweather agent [flags]` | 0 after `--once`, otherwise runs until stopped; 1 flag or config error | no stdout; step errors on stderr |

Commands that exist in the binary today: `serve`, `version`, `healthcheck`, `seed`, `export`, `debug`, `disable`, `doctor`, `backup`, `agent`. Pause/resume remain HTTP-only (`POST /api/v1/pause`, `POST /api/v1/resume`).

`netweather doctor` reports which instruments work on this host: data-directory writability, resolver, TCP egress, TLS, HTTP, NTP offset, and whether raw ICMP/traceroute sockets can be opened. Missing optional capabilities are a warning, not a startup failure (`DESIGN.md` §5.5).

### Remote vantage agents

`netweather agent` runs the same instruments and classifier as the server from a second location and posts each pass to the primary's `POST /api/v1/vantages/{id}/reports`. The reports are corroboration: only the primary vantage may declare `DOWN` (`DESIGN.md` §7.1).

On the primary, list each agent id in `NETWEATHER_REMOTE_VANTAGES` (comma-separated). The primary registers those ids at startup; a report under an unregistered id is rejected rather than creating a vantage. On the agent host, the flags and their environment fallbacks are:

| Flag | Environment variable | Meaning |
|---|---|---|
| `--server` | `NETWEATHER_SERVER_URL` | primary base URL (required) |
| `--vantage` | `NETWEATHER_VANTAGE` | id to report under; must be registered on the primary (required) |
| `--token` | `NETWEATHER_AGENT_TOKEN` | bearer token accepted by the primary's auth |
| `--signing-secret` | `NETWEATHER_AGENT_SIGNING_SECRET` | HMAC-SHA256 secret for the batch signature |
| `--client-cert`, `--client-key` | `NETWEATHER_AGENT_CLIENT_CERT`, `NETWEATHER_AGENT_CLIENT_KEY` | optional client certificate pair for the agent's HTTPS requests |
| `--config` | `NETWEATHER_CONFIG` | target file; without one the agent has no targets |
| `--interval` | — | reporting cadence, default `30s` |
| `--once` | — | probe every target once, then exit |

The agent POSTs `{"probes":[…]}` to `<server>/api/v1/vantages/<vantage>/reports` on each tick with `Content-Type: application/json`. A charset or other media-type parameter is accepted; a missing or different media type is `415`. The body must be a single JSON object: unknown fields and trailing data are `400`, and neither is recorded. The batch must be non-empty and at most 4 MiB; a probe's `vantage_id` must be empty or equal to the id in the path, and every probe needs a `target_id`. A successful POST answers `200` with `data.vantage` and `data.recorded`. A step error is written to stderr and the loop continues, so a bad target does not stop the agent.

When `--signing-secret` is set, the agent signs the raw request body as hex HMAC-SHA256 in `X-Netweather-Signature`; the primary must set `NETWEATHER_VANTAGE_SIGNING_SECRET` to the same value or it rejects the batch. `--client-cert`/`--client-key` load the pair for the agent's HTTPS client; on the primary, `NETWEATHER_VANTAGE_CLIENT_CA` makes the ingest handler require a presented client certificate when the request arrives over TLS. `--once` skips cold-start jitter so every configured target is due on the first pass; use it for a smoke test before leaving the agent running.

Rules:

- **stdout is data, stderr is diagnostics.** A pipeline must never receive a log line.
- `--json` is available on `version`, `healthcheck`, `doctor`, and `debug status`. It emits the same envelope as the HTTP API (`data` on success, `error` on failure), so a script can parse either surface with one decoder. A failed command still returns a non-zero exit code and still writes its human line to stderr. `netweather doctor --json` writes only the error envelope when a fatal check fails; the check table is the human-mode output and is not mixed into the JSON failure.
- Exit codes are stable and documented; unknown command is `2`.

---

## 10. OpenAPI and contract tests

- **Deliberately not shipped: `docs/openapi.yaml`.** The earlier plan was to generate it from the handlers, but Go's `net/http` mux has no handler introspection, and two of these routes are subtree handlers (`/api/v1/targets/`, `/api/v1/incidents/`) whose real paths live inside the handler. A source-parsing generator would therefore emit a partial spec, and a partial spec is worse than none: a client would trust the absence of a path. Shipping a hand-written file instead is exactly the rot this document warns about. The contract is this document plus `GET /api/v1/meta` for runtime feature detection, and the shapes below are pinned by tests rather than by a generated file.
- This document is the contract, and the implemented slice is covered by `internal/api/api_test.go`:
  - envelope shape on success and failure
  - `code` values and status mapping
  - auth required on `/api/*`, absent on `/healthz`
  - `healthz` contains no target data
  - `logs` filtering by level, target, `since`, and `limit`
  - `405` carries `Allow` and a JSON body
  - request ID echoed and logged
  - non-loopback bind without a token refuses to start
- Every registered `/api/v1` route must appear in this document, and every documented `/api/v1` path must be registered; `cmd/netweather/api_docs_test.go` scans the registrations in `internal/api` and `internal/web` and fails on either drift, including a subtree whose concrete child is undocumented. Subtree suffixes are read from the handlers, so a new action inside `/api/v1/targets/` or `/api/v1/incidents/` needs its own path here.
- A JSON Schema per response type lives beside the handlers once there is more than one consumer.

---

## 11. Non-goals

- **No GraphQL.** The queries are fixed and few; a schema layer would be cost without a payoff.
- **No write API for targets.** Targets are config-as-code (`DESIGN.md` §13); the API reads them. Editing via HTTP would fork the source of truth.
- **No webhooks.** Notifications are explicitly out of scope; polling `/api/v1/incidents?open=true` is the supported machine integration. `GET /incidents.atom` (§6.7.1) is a read-only Atom document of the same timeline for a feed reader, and `GET /maintenance.ics` (§6.8.3) is a read-only calendar of declared maintenance windows. Neither is a subscription and neither pushes.
- **No CORS and no browser tokens.** The UI is same-origin; third-party browser apps are not a use case.
- **No public/anonymous mode.** Every data endpoint requires the token. A read-only public board was considered and rejected: the board *is* the disclosure.
