# netweather — Storage schema

> SQLite, WAL, `modernc.org/sqlite` (pure Go). One writer, many readers, append-only raw probes, incremental rollups. Sized for the 1002-target field-trial fleet; §16 estimates ~640 MB steady state.

---

## 1. Principles

1. **Config is authoritative; the database is a projection.** Targets live in `config/` files. The `target` table is a materialized copy so SQL can group and join without re-reading YAML. A reload reconciles it; it never deletes.
2. **Raw probes are the only append-only truth.** Every other table is derived and can be rebuilt from raw probes plus archives. This is what makes a rollup bug recoverable instead of permanent.
3. **One writer.** A single dedicated connection owns every write. Readers are separate connections with `query_only=1`, so a slow dashboard query cannot block an insert.
4. **UTC everywhere, milliseconds, integer.** No `TEXT` timestamps, no local time in storage. Local time exists only at render.
5. **Rollups are incremented, never recomputed.** Scanning raw probes to rebuild a 5-minute bucket is the one query that would make this design slow at this fleet size.
6. **Stable identity.** A target's ID is a ULID keyed on `(host, port, probe)`. If that triple changes, it is a new target; the old row is disabled, never deleted, so history survives a config edit.
7. **Bodies are never stored.** `probe.detail` holds one human-readable line, capped at 200 bytes. Recorded responses live in `testdata/`, not in the database.

---

## 2. Pragmas and connections

```sql
-- bootstrap, once, on an empty database — before any CREATE TABLE
PRAGMA auto_vacuum = INCREMENTAL;

-- every connection
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA busy_timeout = 5000;
PRAGMA foreign_keys = ON;
PRAGMA temp_store = MEMORY;
PRAGMA cache_size = -16000;      -- 16 MB
PRAGMA mmap_size = 268435456;    -- 256 MB
PRAGMA wal_autocheckpoint = 1000;
```

`auto_vacuum` can only be set on an empty database without a full `VACUUM`. Set it in the bootstrap path, before migrations run, and assert it afterwards.

Two `database/sql` pools, two DSNs:

| Pool | DSN suffix | Max open | Purpose |
|---|---|---|---|
| writer | `_pragma=busy_timeout(5000)` | **1** | All inserts, upserts, deletes |
| reader | `_pragma=query_only(1)` | 4 | UI, API, SSE snapshot, exports |

`query_only=1` is not decoration: it turns a bug that writes from a handler into an immediate error rather than a lock contention mystery.

### 2.1 Why not `database/sql` defaults

The default pool will happily open the same file read-write from several connections, which is how SQLite deployments get `SQLITE_BUSY` under load. One writer plus N `query_only` readers is the only arrangement that stays predictable.

### 2.2 Checkpointing

WAL grows until checkpointed. `wal_autocheckpoint=1000` pages (~4 MB) is the default and is fine here; the risk is a long read transaction pinning an old snapshot during a large prune. Prune in batches of ≤5000 rows and commit between batches.

---

## 3. Entity map

```text
target ──┬── probe ────────────── probe_archive (incident-pinned)
         ├── target_state         (latest per target+vantage)
         ├── state_change
         ├── rollup_5m ── rollup_1h ── rollup_1d
         ├── dns_baseline / dns_observation
         ├── cert_pin
         ├── target_logo          (cached, verified favicon)
         └── target_source        (seed or config provenance)

incident ── incident_target ── target
         ├── attribution
         └── anomaly (nullable link)

vantage ── probe / target_state / rollup_*

scope_sample ── atypical_day   (the hour-of-week baseline and its exclusions)
vantage_change                 (detected egress moves)

self_check, external_event, feed_state, coverage_snapshot   (standalone)
```

---

## 4. Reference tables

```sql
CREATE TABLE schema_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE vantage (
    id         TEXT PRIMARY KEY,              -- 'local', 'tor-de'
    kind       TEXT NOT NULL CHECK (kind IN ('direct', 'socks5')),
    role       TEXT NOT NULL CHECK (role IN ('primary', 'corroboration')),
    enabled    INTEGER NOT NULL DEFAULT 1,
    created_at INTEGER NOT NULL
);

CREATE TABLE target (
    id           TEXT PRIMARY KEY,            -- ULID, stable across reloads
    host         TEXT NOT NULL,               -- registrable domain, or literal IP for anchors
    port         INTEGER NOT NULL,
    probe        TEXT NOT NULL,               -- 'http','tls','dns','tcp','icmp','ntp','tcpping'
    name         TEXT NOT NULL,
    class        TEXT NOT NULL CHECK (class IN ('service','country','network','reference')),
    sector       TEXT,                        -- 'financial/banking'
    country      TEXT,                        -- ISO-3166-1 alpha-2
    tier         INTEGER NOT NULL CHECK (tier BETWEEN 0 AND 3),
    interval_s   INTEGER NOT NULL,
    family       TEXT NOT NULL DEFAULT 'auto' CHECK (family IN ('auto','4','6')),

    -- learned, refreshed by enrichment jobs
    asn          INTEGER,
    prefix       TEXT,                        -- '203.0.113.0/24'
    cdn          TEXT,
    as_country   TEXT,                        -- ISO-3166-1 alpha-2 from asn.cymru.com
    as_name      TEXT,                        -- registered organisation name
    ix_names     TEXT,                        -- PeeringDB exchanges, comma-separated, capped
    last_validated_at INTEGER,

    enabled      INTEGER NOT NULL DEFAULT 1,
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL
);

CREATE UNIQUE INDEX target_natural_key
    ON target(host, port, probe) WHERE enabled = 1;

CREATE INDEX target_scope
    ON target(class, sector, country, asn);

CREATE TABLE target_source (
    target_id  TEXT NOT NULL REFERENCES target(id) ON DELETE CASCADE,
    source     TEXT NOT NULL,                 -- 'seed:builtin', 'seed:url:https://…', 'config:overrides/chase.yaml'
    fetched_at INTEGER,
    sha256     TEXT,                          -- of the seed payload, for provenance
    PRIMARY KEY (target_id, source)
) WITHOUT ROWID;
```

`target_source` exists because a seeded target is **untrusted input** (`DESIGN.md` §4). Every seeded row carries where it came from and a hash of the payload, so a poisoned list can be traced and rolled back.

**Implemented in migration `0022`:** `netweather seed` records `seed:builtin` with a SHA-256 of the shipped entry list, `seed --country-anchors` records `seed:root-zone` with a SHA-256 of the fetched zone, and a config load records `config:<path>` with a SHA-256 of the file or, for a directory, every file in a stable order with its relative path. The upsert updates `fetched_at` and `sha256` in place, so a reload shows a changed payload without adding a second row for the same source. The row is written in the same load that upserts the target, and a failed write fails the load rather than leaving a target with no provenance.

### 4.1 Reconciliation on config load

```text
for each target in config:
    key = (host, port, probe)
    if row exists with key:  UPDATE name/class/sector/tier/interval; keep id, asn, cdn, as_country, as_name
    else:                    INSERT with new ULID
for each enabled row not in config:
    UPDATE enabled = 0        -- never DELETE; history must survive
```

A changed `(host, port, probe)` produces a new row by construction. That is intentional: repointing a target is not the same target.

**Migration `0010`** added `as_country` and `as_name` to `target`. They are written only by `store.UpdateEnrichment`, never by `UpsertTarget`, so a config reconciliation pass and an enrichment pass cannot erase each other's work.

**Migration `0012`** added `ix_names`, the PeeringDB exchange membership for the target's ASN, joined with `,` and capped by the client. It follows the same ownership rule as the other enrichment columns.

**Migration `0019`** added `status_url`, the operator's status page for a target (DESIGN.md §10.5). It is config-owned like the name, so `UpsertTarget` writes it; its host is the match key against stored statuspage events.

`skip_vantages` is deliberately **not** a target column: it is a per-vantage work-list rule from the config file (DESIGN.md §13.2), so it needs no migration. The target row stays enabled and its history unchanged; only the named vantage stops scheduling it.

---

## 5. Probes and state

```sql
CREATE TABLE probe (
    id          INTEGER PRIMARY KEY,          -- rowid; monotonic, usable as a cursor
    target_id   TEXT NOT NULL REFERENCES target(id),
    vantage_id  TEXT NOT NULL REFERENCES vantage(id),
    ts          INTEGER NOT NULL,             -- unix ms, UTC
    bucket_30s  INTEGER NOT NULL,             -- ts / 30000, computed at write
    state       TEXT NOT NULL,                -- UP..CONFIG_ERROR
    stage       TEXT NOT NULL,                -- 'dns','tcp','tls','http','icmp','ntp'
    error_class TEXT,                         -- 'tcp_refused','tls_expired','dns_nxdomain',…
    http_status INTEGER,
    latency_ms  INTEGER,
    family      TEXT,                         -- '4' | '6' — which stack was actually used
    cdn         TEXT,
    asn         INTEGER,
    confidence  TEXT NOT NULL,                -- 'high','medium','low' (CLASSIFIER.md §9)
    detail      TEXT CHECK (length(detail) <= 200)
);

CREATE INDEX probe_target_ts   ON probe(target_id, ts DESC);
CREATE INDEX probe_vantage_ts  ON probe(vantage_id, ts);
CREATE INDEX probe_ts          ON probe(ts);
```

**Migration `0011`** added `cert_issuer` and `cert_not_after` (unix ms, NULL when the observation was not TLS). They are per-observation facts from the TLS instrument, not target configuration, so they live on `probe` rather than `target`. The `cert_pin` table below is separate and is implemented in migration `0013`.

`probe_archive` is the same shape plus `pinned_at` and `incident_id`, with no `ts` index (it is always queried by target or incident). **Migration `0020`** adds it:

```sql
CREATE TABLE probe_archive (
    probe_id    INTEGER NOT NULL,
    target_id   TEXT NOT NULL,
    vantage_id  TEXT NOT NULL,
    ts          INTEGER NOT NULL,
    state       TEXT NOT NULL,
    stage       TEXT NOT NULL,
    error_class TEXT,
    http_status INTEGER,
    latency_ms  INTEGER,
    family      TEXT,
    cdn         TEXT,
    asn         INTEGER,
    confidence  TEXT NOT NULL,
    detail      TEXT,
    pinned_at   INTEGER NOT NULL,
    incident_id TEXT,
    PRIMARY KEY (target_id, vantage_id, ts)
) WITHOUT ROWID;

CREATE INDEX probe_archive_incident ON probe_archive(incident_id, ts);
```

**How rows get there.** `OpenIncident` copies every `probe` row within ±1 hour of `opened_at` into the archive in the same transaction that writes the incident, using `INSERT OR IGNORE`. The `(target_id, vantage_id, ts)` primary key is what makes that idempotent: a retried open, or a second incident over the same window, cannot duplicate rows or steal them from the incident that pinned them first. `RecentProbes` unions `probe` with `probe_archive`, so a drawer keeps working after the raw rows are pruned, and `UNION` (not `UNION ALL`) collapses a probe that is still in both. `Prune` deletes archive rows older than one year, after the 72-hour raw delete.

`target_state` is the **confirmed** state per `(target, vantage)` — the state the board, the incident detector, and the metrics read. Each `probe` row keeps the candidate the classifier returned, so a single observation that did not change the state is still visible in history; `fail_streak` and `ok_streak` are the counters the confirmation rules in `DESIGN.md` §7.4 consume. The table is authoritative rather than a cache rebuilt from `state_change`: a held observation advances a streak without writing a transition, so a rebuild from history would lose it. It is reset only by a schema migration or a `VANTAGE_CHANGED` baseline reset.

```sql
CREATE TABLE target_state (
    target_id     TEXT NOT NULL REFERENCES target(id),
    vantage_id    TEXT NOT NULL REFERENCES vantage(id),
    state         TEXT NOT NULL,
    since         INTEGER NOT NULL,
    prev_state    TEXT,
    fail_streak   INTEGER NOT NULL DEFAULT 0,
    ok_streak     INTEGER NOT NULL DEFAULT 0,
    last_probe_at INTEGER NOT NULL,
    last_error    TEXT,
    attributed_to TEXT,                       -- reserved: NULL; LOCAL is presentation (DESIGN.md 3.3)
    last_up_at    INTEGER,                    -- migration 0027: newest probe that observed the target up (ms); NULL = none on record
    measurability TEXT NOT NULL DEFAULT 'ok'  -- migration 0029: this vantage's rolling calibration
                  CHECK (measurability IN ('ok','mostly_blocked','unmeasurable')),
    measurability_reason TEXT,                -- migration 0029: short plain language, never a probe body
    measurability_at     INTEGER,             -- migration 0029: ms the flag last changed; NULL = never changed by a refresh
    PRIMARY KEY (target_id, vantage_id)
) WITHOUT ROWID;

CREATE TABLE state_change (
    id          INTEGER PRIMARY KEY,
    target_id   TEXT NOT NULL REFERENCES target(id),
    vantage_id  TEXT NOT NULL REFERENCES vantage(id),
    ts          INTEGER NOT NULL,
    from_state  TEXT NOT NULL,
    to_state    TEXT NOT NULL,
    reason      TEXT NOT NULL,                -- the plain-English line shown in the drawer
    incident_id TEXT
);

CREATE INDEX state_change_target_ts ON state_change(target_id, ts DESC);
```

State changes are written only on an actual transition, after debounce (`DESIGN.md` §7.4). A flapping target that alternates every probe produces one row per accepted transition, not one per probe — that is the point of the debounce.

---

## 6. Rollups

```sql
CREATE TABLE rollup_5m (
    target_id  TEXT NOT NULL,
    vantage_id TEXT NOT NULL,
    bucket     INTEGER NOT NULL,              -- ts / 300000, UTC
    n          INTEGER NOT NULL,              -- observations in bucket
    up         INTEGER NOT NULL,
    degraded   INTEGER NOT NULL,
    down       INTEGER NOT NULL,
    blocked    INTEGER NOT NULL,
    unknown    INTEGER NOT NULL,
    ewma50_ms  INTEGER,                 -- EWMA, not a percentile
    ewma95_ms  INTEGER,                 -- EWMA, not a percentile
    PRIMARY KEY (target_id, vantage_id, bucket)
) WITHOUT ROWID;

CREATE TABLE rollup_1h (
    target_id  TEXT NOT NULL,
    vantage_id TEXT NOT NULL,
    bucket     INTEGER NOT NULL,              -- ts / 3600000
    n          INTEGER NOT NULL,
    up         INTEGER NOT NULL,
    degraded   INTEGER NOT NULL,
    down       INTEGER NOT NULL,
    blocked    INTEGER NOT NULL,
    unknown    INTEGER NOT NULL,
    ewma50_ms  INTEGER,                 -- EWMA, not a percentile
    ewma95_ms  INTEGER,                 -- EWMA, not a percentile
    PRIMARY KEY (target_id, vantage_id, bucket)
) WITHOUT ROWID;

CREATE TABLE rollup_1d (
    target_id  TEXT NOT NULL,
    vantage_id TEXT NOT NULL,
    bucket     INTEGER NOT NULL,              -- ts / 86400000
    n          INTEGER NOT NULL,
    up         INTEGER NOT NULL,
    degraded   INTEGER NOT NULL,
    down       INTEGER NOT NULL,
    blocked    INTEGER NOT NULL,
    unknown    INTEGER NOT NULL,
    ewma50_ms  INTEGER,                 -- EWMA, not a percentile
    ewma95_ms  INTEGER,                 -- EWMA, not a percentile
    PRIMARY KEY (target_id, vantage_id, bucket)
) WITHOUT ROWID;
```

### 6.1 Increment, don't recompute

Per dispatcher tick:

```sql
INSERT INTO rollup_5m (target_id, vantage_id, bucket, n, up, degraded, down, blocked, unknown, ewma50_ms, ewma95_ms)
VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (target_id, vantage_id, bucket) DO UPDATE SET
    n        = n + 1,
    up       = up + excluded.up,
    degraded = degraded + excluded.degraded,
    down     = down + excluded.down,
    blocked  = blocked + excluded.blocked,
    unknown  = unknown + excluded.unknown,
    ewma50_ms = CASE WHEN ewma50_ms IS NULL THEN excluded.ewma50_ms
                     ELSE CAST(0.3*excluded.ewma50_ms + 0.7*ewma50_ms AS INTEGER) END,
    ewma95_ms = CASE WHEN ewma95_ms IS NULL THEN excluded.ewma95_ms
                     ELSE CAST(0.3*excluded.ewma95_ms + 0.7*ewma95_ms AS INTEGER) END;
```

Hourly is folded from 5-minute rows at bucket close; daily from hourly. Neither ever reads `probe`.

### 6.2 Latency percentiles in a rollup

A rollup cannot hold a true p50/p95 without keeping every sample. Two honest options:

- **Store a smoothed latency** (what the SQL above does). Cheap, and correct as a trend, wrong as a percentile.
- **Store a t-digest or a fixed histogram** (16 log-spaced buckets) in a `BLOB`. Correct, ~128 bytes per row.

Decision: the columns are **EWMA of the bucket's samples**, not percentiles, named `ewma50_ms`/`ewma95_ms`. Migration `0009` renamed them and the write path now updates the value with `0.3*new + 0.7*old`, so one slow probe cannot rewrite a bucket and a sustained shift is visible within a few probes. Folding averages the EWMAs weighted by `n`. Calling an EWMA a p95 is the kind of quiet lie this project is supposed to avoid. If true percentiles are needed for `DEGRADED`, add the histogram in phase 2.

---

## 7. Correlation

```sql
CREATE TABLE anomaly (
    id          INTEGER PRIMARY KEY,
    ts          INTEGER NOT NULL,
    scope       TEXT NOT NULL,                -- 'global','sector','country','asn'
    scope_value TEXT,
    kind        TEXT NOT NULL,                -- 'health_drop','coverage_drop'
    observed    REAL NOT NULL,
    baseline    REAL NOT NULL,
    mad         REAL NOT NULL,
    sigma       REAL NOT NULL,
    buckets     INTEGER NOT NULL,
    incident_id TEXT                          -- NULL for advisory events
);

CREATE INDEX anomaly_ts ON anomaly(ts DESC);
CREATE INDEX anomaly_scope ON anomaly(scope, scope_value, ts DESC);

CREATE TABLE incident (
    id            TEXT PRIMARY KEY,           -- ULID
    opened_at     INTEGER NOT NULL,
    closed_at     INTEGER,
    verdict       TEXT NOT NULL,              -- 'INCIDENT'; REGIONAL is a board verdict, not an incident
    scope         TEXT NOT NULL,
    scope_value   TEXT,
    headline      TEXT NOT NULL,
    confidence    TEXT NOT NULL,              -- 'high','medium','low'
    closed_reason TEXT,
    annotation    TEXT,                       -- operator ground truth, free text
    annotated_at  INTEGER
);

CREATE INDEX incident_open ON incident(closed_at, opened_at DESC);

CREATE TABLE incident_target (
    incident_id TEXT NOT NULL REFERENCES incident(id) ON DELETE CASCADE,
    target_id   TEXT NOT NULL REFERENCES target(id),
    first_seen  INTEGER NOT NULL,
    last_seen   INTEGER NOT NULL,
    PRIMARY KEY (incident_id, target_id)
) WITHOUT ROWID;

CREATE TABLE attribution (
    incident_id TEXT NOT NULL REFERENCES incident(id) ON DELETE CASCADE,
    rank        INTEGER NOT NULL,             -- 1 = winner
    kind        TEXT NOT NULL,                -- 'cdn','asn','prefix_24','country','sector','stage'
    value       TEXT NOT NULL,
    failing     INTEGER NOT NULL,
    total       INTEGER NOT NULL,
    share       REAL NOT NULL,
    score       REAL NOT NULL,
    PRIMARY KEY (incident_id, rank)
) WITHOUT ROWID;
```

`attribution` stores **all** candidates with their rank, not just the winner. When the winner is later shown to be wrong, the second-best explanation is already on disk — and that is exactly the data needed to improve the scorer (`DESIGN.md` §7.3).

`annotation` is the ground-truth hook. One line from the operator ("AWS us-east-1, confirmed on status page") turns a stored incident into a labelled example for the backtest corpus.

`anomaly` is written by `internal/anomaly` (migration `0005`), not by the probe path. One row is a detector event: the observed health, the baseline median, the MAD and derived sigma, and how many consecutive evaluations were below the band. It is deliberately separate from `incident`: most anomalies are advisory, and an incident is a later, stronger claim. `incident_id` stays null until something links the two.

Corridors are their own small family (migration `0014`): configuration-driven path pairs, the five-minute samples the step rule reads, and the events a step opens.

```sql
CREATE TABLE corridor (
    id          TEXT PRIMARY KEY,
    from_label  TEXT NOT NULL,
    to_label    TEXT NOT NULL,
    enabled     INTEGER NOT NULL DEFAULT 1,
    updated_at  INTEGER NOT NULL
);

CREATE TABLE corridor_sample (
    id           INTEGER PRIMARY KEY,
    corridor_id  TEXT NOT NULL REFERENCES corridor(id),
    ts           INTEGER NOT NULL,
    rtt_ms       REAL,
    loss         REAL NOT NULL,
    ok           INTEGER NOT NULL,
    vantage      TEXT NOT NULL DEFAULT 'direct', -- migration 0032: direct or tor:CC
    series       TEXT NOT NULL DEFAULT '',       -- migration 0032: vantage|near,far
    near_ms      REAL,                           -- migration 0032: near anchor median
    far_ms       REAL                            -- migration 0032: far anchor median
);

CREATE INDEX corridor_sample_recent ON corridor_sample(corridor_id, ts DESC);

CREATE TABLE corridor_event (
    id           TEXT PRIMARY KEY,
    corridor_id  TEXT NOT NULL REFERENCES corridor(id),
    kind         TEXT NOT NULL,               -- 'rtt_step' or 'loss_step'
    started_at   INTEGER NOT NULL,
    ended_at     INTEGER,
    detail       TEXT NOT NULL DEFAULT '',
    trace        TEXT NOT NULL DEFAULT ''     -- migration 0018: one captured walk
);

CREATE INDEX corridor_event_recent ON corridor_event(corridor_id, started_at DESC);
```

A corridor removed from the config is disabled, never deleted: its samples and events are history, and a later re-add should not start from nothing. **Migration `0018`** added `corridor_event.trace`, the one traceroute captured when the event opened; it is empty when the walk could not start, never "the path was short". **Migration `0032`** added `corridor_sample.vantage` (default `direct`), `series` (default `''`), `near_ms`, and `far_ms`. It is additive with no data rewrite and no index change: old rows keep the empty series so they never mix with a new anchor/vantage baseline. The series key is `vantage + "|" + endpoints[0] + "," + endpoints[1]`; readers filter history and the newest sample by the corridor's current series.

**Migration `0026` — operator maintenance windows:**

```sql
CREATE TABLE maintenance_window (
    id           INTEGER PRIMARY KEY,
    components   TEXT NOT NULL,               -- comma-separated names, operator-supplied
    reason       TEXT NOT NULL,
    starts_at    INTEGER NOT NULL,            -- Unix seconds, UTC
    ends_at      INTEGER NOT NULL,
    completed_at INTEGER                      -- NULL while planned
);
```

A row is a declaration, never a detector verdict: the incidents page shows the window as context so planned work is not read as an outage. State is derived from `completed_at` rather than a separate column that could disagree with it. Completing an already-completed window is a no-op; an unknown id is an error, never a silent discard. The API caps components at 200 characters, reason at 500, the window at 30 days, and any list at 200 rows; the store enforces the list cap independently. These rows stay with the incident log and are not pruned.

**Migration `0027` — `target_state.last_up_at`:** one nullable column, added with `ALTER TABLE ... ADD COLUMN` and backfilled once from the retained `probe` rows (`MAX(ts)` of `up` or `up_reachability` observations per target and vantage, through `probe_target_ts`). It is written by the same transaction that writes `target_state` and only ever moves forward: an `up` or `up_reachability` observation sets it to `MAX(last_up_at, ts)`, any other observation leaves it alone. It is the raw observation, not the confirmed state, so one good probe during an outage counts as "seen up". `NULL` means no up observation is on record (the raw probes are kept for 72 hours, so the backfill cannot see further back), and the UI says "no up observation on record" rather than "never". The migrator takes a pre-migration backup first (section 15), the migration runs in one transaction, and rolling back is restoring that copy.

**Migration `0028` — `target_logo`:** a cache of verified target favicons, one row per target:

```sql
CREATE TABLE target_logo (
    target_id     TEXT PRIMARY KEY REFERENCES target(id) ON DELETE CASCADE,
    status        TEXT NOT NULL,              -- ok, no_icon, too_large, bad_type, blocked, timeout, redirect, error
    content_type  TEXT,                       -- verified image type only when status = 'ok'
    bytes         BLOB,                       -- verified image, at most 64 KB; NULL for a failure
    fetched_at    INTEGER NOT NULL,           -- Unix milliseconds, UTC
    next_fetch_at INTEGER NOT NULL            -- Unix milliseconds, UTC
);
CREATE INDEX target_logo_next_fetch ON target_logo(next_fetch_at);
```

The row is replaced on every attempt and never stores a request body other than the verified image. `status` is a short enum so a failure can be explained without retaining the response. `next_fetch_at` is the success refresh (default 30 days) or the 7-day failure backoff. A disabled target is not selected, and deleting a target removes its cache row through the foreign key. The loop fetches at most one target every 20 seconds through the guarded dialer, only for enabled `http` targets, and stores no cookies or credentials. The table is a cache, not history: it is not part of the generic retention prune and holds at most one row per target.

**Migration `0029` — per vantage measurability:** three columns on `target_state`, added with `ALTER TABLE ... ADD COLUMN`: `measurability` (the same `ok` / `mostly_blocked` / `unmeasurable` enum as the old `target` column, default `ok`), `measurability_reason` (nullable short plain language, never a probe body, exit IP, or relay fingerprint), and `measurability_at` (nullable Unix milliseconds, set only when the flag changes). One bounded `UPDATE` copies the existing `target.measurability` onto the `vantage_id = 'local'` rows; every other vantage row starts at `ok`. `RefreshMeasurability` writes the flag, reason, and change time on the `(target, vantage)` row. The migrator takes a pre-migration backup first (section 15), the migration runs in one transaction, and a later operator deploy runs it on start. Rolling back is restoring that copy.

**Migration `0030` — drop the target measurability alias:** `ALTER TABLE target DROP COLUMN measurability`. After migration `0029` copied the old value onto the `local` `target_state` row and every reader and writer moved to `target_state`, the target-level column was only a derived copy that could disagree with the source. No other table, index, or view references it. The pre-migration backup is again the rollback point.

**Migration `0031` — retention indexes:** eight indexes on the columns the retention pass deletes by: `probe_archive(ts)`, `rollup_5m(bucket)`, `rollup_1h(bucket)`, `rollup_1d(bucket)`, `external_event(observed_at)`, `self_check(ts)`, `scope_sample(bucket)`, and `dns_observation(last_seen)`. The rollup tables and `scope_sample` are keyed by target/scope before the bucket, so `WHERE bucket < ?` could not use their primary key and scanned the whole retained window every ten minutes. The other three tables had indexes that led with a different column. The indexes make age-out work proportional to the rows deleted rather than the rows retained; the trade-off is a small per-row storage cost, included in the sizing table in §16. The pre-migration backup is the rollback point.

**Migration `0032` — corridor vantages and series:** four additive columns on `corridor_sample`: `vantage TEXT NOT NULL DEFAULT 'direct'`, `series TEXT NOT NULL DEFAULT ''`, and nullable `near_ms` and `far_ms`. No row is rewritten and no index changes. Existing rows keep `series = ''`, so the first anchor/Tor sample starts a new series instead of joining the old CDN-era line; the detector needs `MinSamples + 2` samples in the new series before a step can fire. The pre-migration backup is the rollback point.

**Migration `0033` — incident webhook subscriptions:**

```sql
CREATE TABLE incident_subscription (
    id          INTEGER PRIMARY KEY,
    token       TEXT NOT NULL UNIQUE,         -- unsubscribe capability, never reused
    url         TEXT NOT NULL,                -- operator-supplied http(s) endpoint
    created_at  INTEGER NOT NULL,             -- Unix seconds, UTC
    disabled_at INTEGER,                      -- NULL while active
    last_event  TEXT NOT NULL DEFAULT ''      -- most recent delivered event key
);
```

A row is an opt-in subscriber, not a second detector. `token` is generated by the API and is the only value the unsubscribe route accepts; revoking sets `disabled_at` and keeps the row so the token cannot be silently reused. `last_event` is the most recent `event:incident_id` delivered, so a retried open or close is suppressed without an unbounded delivery log. Delivery is best-effort and never blocks detection. The API caps the URL at 2048 characters and any list at 200 rows; the store enforces the list cap independently. Disabled rows are retained with the incident log and are not pruned.

---

## 8. DNS and certificates

```sql
CREATE TABLE dns_baseline (
    resolver     TEXT NOT NULL,               -- 'local', 'doh:1.1.1.1', 'doh:9.9.9.9'
    target_id    TEXT NOT NULL REFERENCES target(id),
    answer_set   TEXT NOT NULL,               -- JSON array, capped at 32
    asn_set      TEXT NOT NULL,               -- JSON array
    cname_suffix TEXT,
    delegation   TEXT,                        -- JSON NS set from the parent
    updated_at   INTEGER NOT NULL,
    PRIMARY KEY (resolver, target_id)
) WITHOUT ROWID;

CREATE TABLE dns_observation (
    id         INTEGER PRIMARY KEY,
    ts         INTEGER NOT NULL,
    target_id  TEXT NOT NULL REFERENCES target(id),
    resolver   TEXT NOT NULL,
    rcode      INTEGER NOT NULL,
    answers    TEXT,
    signal     TEXT,                          -- NULL, 'new_asn','nxdomain_regression','delegation_change'
    strength   TEXT,                          -- 'weak','medium','strong'
    evidence   TEXT
);

CREATE INDEX dns_observation_ts ON dns_observation(ts DESC);
CREATE INDEX dns_observation_target ON dns_observation(target_id, ts DESC);

CREATE TABLE cert_pin (
    target_id  TEXT NOT NULL REFERENCES target(id),
    issuer_set TEXT NOT NULL,                 -- SHA-256 hex of the issuer DN - never leaf SPKI
    first_seen INTEGER NOT NULL,
    last_seen  INTEGER NOT NULL,
    chain_len  INTEGER NOT NULL DEFAULT 0,    -- certificates sent, 0 = not observed
    intermediate_spki TEXT,                   -- SHA-256 hex of the signing intermediate's SPKI
    PRIMARY KEY (target_id, issuer_set)
) WITHOUT ROWID;
```

Per-resolver baselines are the fix for `CLASSIFIER.md` §3.2. A resolver's own history is the only comparison that survives GeoDNS.

`cert_pin` keeps a **set** of accepted issuer sets, with a grace rule in code: a new issuer is accepted on first sight and flagged once, never treated as `TAMPER` on arrival. CDN-fronted sites rotate CAs legitimately.

**Implemented in migration `0013`:** `store.ObserveCertIssuer` records one row per target and issuer hash (SHA-256 of the issuer DN; the leaf SPKI is never stored). The first issuer for a target is a baseline and is not flagged. A new issuer after a baseline is inserted and reported as a one-time change, which the agent turns into `tls_issuer_unexpected`. A repeat of an accepted issuer only refreshes `last_seen`. The drawer's "Certificate pin" row shows whether a baseline exists, not that the certificate is trusted.

**Migration `0015`** added `chain_len` and `intermediate_spki`. `store.ObserveCert` fills them from the handshake; a chain-shape change under a known issuer returns an advisory string and updates the recorded shape, and it is never a verdict. A repeat with no chain information leaves the stored columns alone.

**Migration `0016`** added `cert_leaf`, one row per target holding the leaf certificate's SHA-256 fingerprint. `store.ObserveLeaf` treats the first fingerprint as a baseline; a later rotation updates it and is reported as informational only, because leaves rotate on a schedule.

```sql
CREATE TABLE cert_leaf (
    target_id   TEXT PRIMARY KEY REFERENCES target(id),
    fingerprint TEXT NOT NULL,              -- SHA-256 hex of the leaf DER
    first_seen  INTEGER NOT NULL,
    last_seen   INTEGER NOT NULL
);
```

**Migration `0017`** added the per-resolver DNS baselines and their verdicts (`CLASSIFIER.md` §3.2). Each resolver is compared only against its own history:

```sql
CREATE TABLE dns_observation (
    id         INTEGER PRIMARY KEY,
    target_id  TEXT NOT NULL REFERENCES target(id),
    resolver   TEXT NOT NULL,
    kind       TEXT NOT NULL,               -- 'address','asn','cname_suffix','delegation'
    value      TEXT NOT NULL,
    first_seen INTEGER NOT NULL,
    last_seen  INTEGER NOT NULL
);

CREATE UNIQUE INDEX dns_observation_key ON dns_observation(target_id, resolver, kind, value);
CREATE INDEX dns_observation_recent ON dns_observation(target_id, resolver, last_seen DESC);

CREATE TABLE dns_divergence (
    id         INTEGER PRIMARY KEY,
    target_id  TEXT NOT NULL REFERENCES target(id),
    ts         INTEGER NOT NULL,
    verdict    TEXT NOT NULL,               -- 'DNS_ANOMALY' or 'TAMPER'
    confidence TEXT NOT NULL,
    detail     TEXT NOT NULL DEFAULT '',
    resolvers  TEXT NOT NULL DEFAULT ''     -- comma-separated, for the drawer
);

CREATE INDEX dns_divergence_recent ON dns_divergence(target_id, ts DESC);
```

`dns_observation` is the seven-day baseline: rows older than the window are pruned with the rest of retention, so an ancient answer is never treated as current. `dns_divergence` is the newest verdict the drawer and the target API read; it never changes `target_state`.

---

## 9. Self-health and external data

```sql
CREATE TABLE self_check (
    id     INTEGER PRIMARY KEY,
    ts     INTEGER NOT NULL,
    "check" TEXT NOT NULL,                    -- 'clock','egress','egress-ip','resolver','disk','mtu','port53','heartbeat'
    ok     INTEGER NOT NULL,
    value  TEXT,                              -- e.g. '203.0.113.9,AS7922,US'
    detail TEXT
);

CREATE INDEX self_check_name_ts ON self_check("check", ts DESC);
```

`check` is a reserved word in SQLite, so it is quoted in the migration and in every query. The column keeps the name because "check" is what it holds.

**Implemented in migration `0006`:** `disk`, `resolver`, `egress`, `clock`, `mtu`, and `port53` are recorded by `internal/selfcheck`. `mtu` reports the smallest local interface MTU (a path MTU needs a DF-bit probe and raw sockets); `port53` proves both UDP/53 and TCP/53 through the guarded dialer.

**Migration `0023`** adds the egress-move record (`DESIGN.md` §7.5):

```sql
CREATE TABLE vantage_change (
    id         INTEGER PRIMARY KEY,
    changed_at INTEGER NOT NULL,
    previous   TEXT NOT NULL,   -- ip,AS...,CC
    current    TEXT NOT NULL
);
```

Maintenance compares consecutive successful `egress-ip` observations and appends one row only when the identity moves. The address is always compared. The ASN and country are compared only when both observations carry them, because a failed enrichment records the bare `ip` while a successful one records `ip,AS<n>,<CC>`; missing information is not a move. For the same address the fullest known tuple is kept, so a later failed lookup cannot downgrade the stored value. A failed or missing observation is never recorded as a move. The board reads the newest row, and within 24 hours renders "Your egress changed (AS7922 → AS9009, US → NL). Baselines reset; expect about 24h of reduced anomaly sensitivity." It shows the ASN and country, never the literal address.

```sql
CREATE TABLE external_event (
    id          INTEGER PRIMARY KEY,
    feed        TEXT NOT NULL,                -- 'ioda','radar'
    external_id TEXT NOT NULL,
    kind        TEXT NOT NULL,                -- 'outage','hijack','leak','traffic_anomaly'
    severity    REAL,
    country     TEXT,
    asn         INTEGER,
    started_at  INTEGER NOT NULL,
    ended_at    INTEGER,
    observed_at INTEGER NOT NULL,
    payload     TEXT NOT NULL,                -- raw JSON, capped at 8 KB
    UNIQUE (feed, external_id)
);

CREATE INDEX external_event_time ON external_event(started_at DESC);

CREATE TABLE feed_state (
    feed                 TEXT PRIMARY KEY,
    last_ok_at           INTEGER,
    last_err             TEXT,
    consecutive_failures INTEGER NOT NULL DEFAULT 0,
    next_poll_at         INTEGER
);

```

`feed_state` is what makes `Radar: stale (2h)` possible instead of a silent blank (`DESIGN.md` §8.7).

**Implemented in migration `0007`:** `external_event` and `feed_state` are written by `internal/feeds`, with IODA as the first source (`NETWEATHER_FEEDS=ioda`). Events are deduplicated on `(feed, external_id)`, so a re-poll updates rather than duplicates. `feed_state.last_ok_at` is preserved across failures, because "stale since 09:58" is the fact worth keeping; the stale flag itself is computed on read so a clock change cannot freeze it.

---

## 10. Coverage

```sql
CREATE TABLE coverage_snapshot (
    bucket       INTEGER NOT NULL,            -- day bucket
    scope        TEXT NOT NULL,
    scope_value  TEXT NOT NULL,
    total        INTEGER NOT NULL,
    measurable   INTEGER NOT NULL,
    blocked      INTEGER NOT NULL,
    unmeasurable INTEGER NOT NULL,
    asn_count    INTEGER,
    country_count INTEGER,
    PRIMARY KEY (bucket, scope, scope_value)
) WITHOUT ROWID;
```

One row per scope per day. This is what makes "coverage is decaying over three weeks" visible; a point-in-time panel cannot show a trend.

**Implemented in migration `0008`:** `SnapshotCoverage` writes one row per scope for the UTC day, and re-running within the day updates that row instead of duplicating it, so a restart cannot invent a second snapshot. `CoverageHistory` reads oldest-first for `GET /api/v1/coverage/history`. `total` includes permanently unmeasurable targets, which `measurable` excludes, so the two numbers are not derived from each other by accident.

### 10.1 Hourly scope samples

```sql
CREATE TABLE scope_sample (
    scope        TEXT NOT NULL,               -- 'global','sector','country','asn'
    scope_value  TEXT NOT NULL,
    bucket       INTEGER NOT NULL,            -- unix hour
    health       REAL NOT NULL,
    coverage     REAL NOT NULL,
    measurable   INTEGER NOT NULL,
    judgeable    INTEGER NOT NULL,
    PRIMARY KEY (scope, scope_value, bucket)
) WITHOUT ROWID;
```

One snapshot per scope per hour, written by maintenance. Sampling the same hour twice replaces the snapshot rather than accumulating, so a restart cannot double-count.

The baseline reads the last 28 samples whose **hour-of-week** matches the evaluation instant (`internal/baseline`). That is why this table stores the raw hourly value rather than a pre-aggregated median: the window and the bucket key are detection policy, and policy changes should not require re-sampling history.

**Migration `0021`** adds the atypical-day exclusion (`DESIGN.md` §7.2):

```sql
CREATE TABLE atypical_day (
    day         TEXT NOT NULL,              -- YYYY-MM-DD, UTC
    scope       TEXT NOT NULL DEFAULT '',   -- '' = all scopes
    scope_value TEXT NOT NULL DEFAULT '',
    marked_at   INTEGER NOT NULL,
    source      TEXT NOT NULL,              -- 'calendar' or 'detector'
    PRIMARY KEY (day, scope, scope_value)
) WITHOUT ROWID;
```

A day listed in the operator's calendar, or one the both-direction rule marks while it is happening, must not become an hour-of-week sample: otherwise the band learns the anomaly it exists to catch. `MarkAtypicalDay` records the row and deletes that day's `scope_sample` rows in one transaction, and `SampleScopes` skips the day from then on. A calendar entry with regions records `scope='country'` for each region, so a US holiday narrows to the US baseline; an entry without regions records the empty scope and applies to every scope.

---

## 11. Retention

| Table | Keep | Job cadence | Notes |
|---|---|---|---|
| `probe` | 72h | 10 min, batches of 5000 | Pin ±1h around incidents first |
| `probe_archive` | 1y | 10 min | Bounded by incident count |
| `rollup_5m` | 7d | 10 min | |
| `rollup_1h` | 30d | 10 min | |
| `rollup_1d` | 1y | 10 min | |
| `scope_sample` | 28 weeks | 10 min | Exactly the hour-of-week baseline window; older rows cannot be read again |
| `anomaly` | 90d | 10 min | Evidence around incidents, not the permanent record |
| `incident`, `attribution`, `incident_target` | forever | — | Small |
| `dns_observation` | 7d | 10 min | |
| `dns_baseline` | forever | — | One row per resolver per target |
| `cert_pin` | forever | — | |
| `target_logo` | replaced in place | logo loop | One row per target; cascade-deleted with the target |
| `self_check` | 30d | 10 min | |
| `external_event` | 90d | 10 min | |
| `vantage_change` | 90d | 10 min | The board reads the newest row and shows it for 24h |
| `atypical_day` | forever | - | One row per day per excluded scope; the baseline calendar |
| `coverage_snapshot` | forever | - | 1002 rows/day worst case |

Deletion is batched and never a single unbounded `DELETE`:

```sql
DELETE FROM probe WHERE id IN (
    SELECT id FROM probe WHERE ts < ? LIMIT 5000
);
```

Then, after the batch commits:

```sql
PRAGMA incremental_vacuum(1000);
```

Pinning runs **before** pruning, in the same job, so an incident opened at 03:58 cannot lose its 03:00–04:00 raw probes to a prune at 04:00.

---

## 12. Write path

One transaction per dispatcher tick, not one per probe:

```text
BEGIN IMMEDIATE
  INSERT INTO probe ...            -- batch of rows completed this tick
  UPSERT target_state ...          -- only if state changed or streak advanced
  INSERT INTO state_change ...     -- only on an accepted transition
  UPSERT rollup_5m ...             -- increment the current bucket
COMMIT
```

At 1000 targets the tick completes ~6.8 rows/s. That is trivial for SQLite; the failure mode to avoid is per-probe commits, which turn ~6.8 fsyncs/s into ~6.8 fsyncs *per probe* under load.

`BEGIN IMMEDIATE` takes the write lock up front, which avoids the deferred-transaction upgrade deadlock that produces `SQLITE_BUSY` under concurrent readers.

---

## 13. Query shapes

These are the five queries that decide whether the schema is right.

### 13.1 Board (latest state, primary vantage)

```sql
SELECT t.id, t.name, t.sector, t.country, t.cdn,
       s.state, s.since, s.last_error, s.attributed_to  -- reserved; NULL today
FROM target t
JOIN target_state s
  ON s.target_id = t.id AND s.vantage_id = ?
WHERE t.enabled = 1
ORDER BY t.class, t.sector, t.name;
```

### 13.2 Scope health and coverage for an evaluation instant

Correlation reads `target_state` with a freshness filter, not `rollup_5m` counts — see `DESIGN.md` §7.2 ("Resolution and cadence"). A tier-2 target probed every 10 minutes is still an observation; it is just a low-resolution one.

```sql
WITH scope AS (
    SELECT t.id
    FROM target t
    JOIN target_state ts
      ON ts.target_id = t.id AND ts.vantage_id = ?
    WHERE t.enabled = 1
      AND t.class = 'service'
      AND t.sector = ?
      AND COALESCE(ts.measurability, 'ok') <> 'unmeasurable'
),
fresh AS (
    SELECT s.target_id, s.state
    FROM target_state s
    JOIN scope ON scope.id = s.target_id
    WHERE s.vantage_id = ?
      AND s.last_probe_at >= ?          -- now - freshness(tier)
),
counts AS (
    SELECT
        COALESCE(SUM(state IN ('UP','DEGRADED')), 0)        AS healthy,
        COALESCE(SUM(state IN ('UP','DEGRADED','DOWN')), 0) AS measurable
    FROM fresh
)
SELECT healthy, measurable,
       (SELECT COUNT(*) FROM scope) AS judgeable,
       CASE WHEN measurable = 0 THEN NULL
            ELSE 1.0 * healthy / measurable END AS health,
       CASE WHEN (SELECT COUNT(*) FROM scope) = 0 THEN NULL
            ELSE 1.0 * measurable / (SELECT COUNT(*) FROM scope) END AS coverage
FROM counts;
```

`health`, `coverage`, and `judgeable` come from one row so the `UNKNOWN` rule (`DESIGN.md` §7.2) is applied without a second round trip. The `measurable < 20` / `measurable < 8` floors are applied in code, not in SQL, because they are policy.

The same query with the `scope` CTE swapped is the sector, country, and ASN path; `global` drops the `sector = ?` predicate.

### 13.3 Drawer: last 20 probes

```sql
SELECT ts, state, stage, error_class, http_status, latency_ms, detail
FROM probe
WHERE target_id = ? AND vantage_id = ?
ORDER BY ts DESC
LIMIT 20;
```

### 13.4 Attribution candidates for an incident

```sql
SELECT kind, value, failing, total, share
FROM attribution
WHERE incident_id = ?
ORDER BY rank;
```

### 13.5 Coverage panel

```sql
SELECT
    COUNT(DISTINCT t.asn)      AS asn_count,
    COUNT(DISTINCT t.country)  AS country_count,
    SUM(COALESCE(s.measurability, 'ok') = 'unmeasurable') AS unmeasurable,
    SUM(CASE WHEN s.state IN ('UP','DEGRADED','DOWN') THEN 1 ELSE 0 END) AS measurable,
    COUNT(*) AS total
FROM target t
LEFT JOIN target_state s
  ON s.target_id = t.id AND s.vantage_id = ?
WHERE t.enabled = 1;
```

---

## 14. Backup and export

**Backup:** `netweather backup -o /data/backup-2026-11-16.db`, which runs `VACUUM INTO` against the live database. It is consistent while the app is running, produces a compact file with no WAL, and needs no lock choreography. The command refuses to overwrite an existing file, creates the parent directory, and writes the copy 0600 on POSIX. It exists because the release image has no shell and no `sqlite3` binary: the documented procedure has to be executable from the binary itself. Copying `netweather.db` directly while WAL is active is the standard way to produce a corrupt backup.

**Export:** `netweather export --from … --to … --format csv|jsonl`, streaming from `rollup_5m` or `rollup_1h`, never loading a result set into memory. The API takes the same two format names (`API.md` §6.16); `json` is not an alias, so a script that guesses it fails loudly rather than silently getting CSV.

**Restore:** stop the container, replace `/data/netweather.db`, delete any `-wal`/`-shm` siblings, start. Document the sibling deletion — leaving a stale `-wal` next to a restored database is a silent corruption.

---

## 15. Migrations

- Forward-only, numbered (`0001_init.sql`, `0002_…`), embedded in the binary.
- `schema_meta.schema_version` records the applied version.
- Run at startup, inside a transaction, with a pre-migration `VACUUM INTO` backup. The copy is written beside the database as `netweather.db.pre-migration-v<from>-<UTC timestamp>.db` and kept; a database at v0 (fresh) has nothing to copy, and a failed copy refuses the migration instead of changing the schema without a rollback point.
- **Refuse to start if the database version is newer than the binary.** A downgrade silently dropping columns is worse than a refusal to boot.
- Every migration must be tested against a database populated by the previous release, not only against an empty one. The `internal/store` tests (`QUALITY.md` §5.1) own this.

---

## 16. Sizing

At the 1002-target field-trial fleet, ~6.8 probes/s, ~586k probes/day:

| Table | Rows/day | Bytes/row | Steady size |
|---|---|---|---|
| `probe` | 586,000 | ~55 + ~75 across indexes | ~230 MB at 72h |
| `rollup_5m` | ~260,000 | ~60 | ~110 MB at 7d |
| `rollup_1h` | ~24,000 | ~60 | ~44 MB at 30d |
| `rollup_1d` | 1002 | ~60 | ~21 MB at 1y |
| `state_change` | ~270 | ~80 | ~7 MB at 1y |
| `scope_sample` | ~2,500 | ~70 | ~190 MB at 28 weeks (the hour-of-week window) |
| `self_check` | ~1,700 | ~60 | ~3 MB at 30d |
| `external_event` | < 200 | ~1 KB | ~18 MB at 90d |
| `coverage_snapshot` | 1002 | ~60 | ~21 MB at 1y |

Steady state ≈ **640 MB**, with a hard ceiling well under 1 GB. If a deployment exceeds that, the first suspect is a rollup job recomputing instead of incrementing (§6.1). The scope samples are the largest single addition over the raw-probe estimate: 28 weeks of hourly health per scope is what the baseline reads, so the window is policy rather than an accident.

Migration `0031` adds the bucket, timestamp, and `last_seen` indexes the retention pass deletes by. They cost roughly 20–25 bytes per retained rollup and scope row (about 75 MB at this fleet size), so the indexed steady state is ≈715 MB, still below the same 1 GB ceiling. The measured prune cost falls by over 30×, which is the trade this table is making.

The row counts follow from `DESIGN.md` §6.1: references at 600s, tiers 1 and 3 at 120s, tier 2 at 300s. If an operator shortens intervals, storage scales linearly and the ceiling arrives sooner — which is why the interval floor is enforced in code rather than trusted to config.

---

## 17. What is deliberately not stored

- **Response bodies.** Never. One line in `detail`, capped at 200 bytes, stripped of control characters.
- **Full header sets.** Only the fields the classifier used (`cdn`, `http_status`, `error_class`).
- **Every probe from a Tor vantage.** The volume cap makes it small, but the point is that a Tor vantage is corroboration; its failures are expected and not worth a time series.
- **Per-hop traceroute history.** Traces attach to an incident as a blob, never a series (`DESIGN.md` §9.1).
- **Anything derived that can be recomputed** — except rollups, which are derived but too expensive to recompute.

---

## 18. Decisions and open questions

### 18.1 Resolved: resolution vs. cadence

**Decided, before phase 0:** detection cadence is decoupled from probe cadence.

| Concern | Cadence | Input |
|---|---|---|
| Probe | per tier, 30s–600s | scheduler |
| Scope health evaluation | fixed 5 min, UTC-aligned | `target_state` + freshness filter |
| Baseline sample | 1 per hour-of-week slot | latest evaluation inside the hour (upsert); the 28-sample median/MAD is the robust layer |
| Detection | 2 consecutive 5-min evaluations | `DESIGN.md` §7.2 trigger |

Scope health is `SELECT … FROM target_state WHERE last_probe_at >= now - freshness`, where `freshness = min(2 × interval + 30s, 15 min)`. It is **not** `SUM` over `rollup_5m` rows for the bucket. A 600s target therefore contributes a constant one observation per evaluation instead of flickering between one and zero, which is the entire source of the sawtooth.

Stale targets leave numerator and denominator and reduce `coverage`, which is correct: a stalled scheduler is a visibility failure, not an outage.

`probe.bucket_30s` stays. It is not a correlation input; it is attribution evidence ("these two fast-tier failures shared a 30-second window"). Slow-tier targets are attributed by state, never by bucket.

"Simultaneous" is now defined precisely as *current within the freshness window at the evaluation instant*.

### 18.2 Open

1. **Latency percentiles.** §6.2 chose EWMA over true percentiles and renamed the columns. If `DEGRADED` needs real p95s, add a 16-bucket histogram BLOB.
2. **Partition raw probes by day** into attached databases. Unnecessary at ~640 MB; would make 72h retention a file drop. Revisit only above ~5 GB.
3. **`WITHOUT ROWID` on `probe`.** Rejected: rowid is the cursor for pagination and gives free insert ordering.
4. **Should `target_state` be rebuilt on startup** from `state_change`, or trusted as authoritative with a repair job? Currently trusted, rebuilt only on `VANTAGE_CHANGED` or a schema migration.
5. **Dual-stack rows.** `probe.family` exists so a v6-only failure can be represented without a migration, but the state semantics are still open (`DESIGN.md` §16 item 7).
