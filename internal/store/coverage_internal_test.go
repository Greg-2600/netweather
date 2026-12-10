package store //nolint:testpackage // exercises unexported helpers and their error paths

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/dnsdiv"
	"github.com/Greg-2600/netweather/internal/state"
)

func brokenStore(t *testing.T, statements ...string) *Store {
	t.Helper()

	path := filepath.Join(t.TempDir(), "broken.db")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("setup %q: %v", statement, err)
		}
	}
	return &Store{path: path, reader: db, writer: db}
}

func openInternalTest(t *testing.T) (*Store, string) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "store.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

func TestCoverageSharesAndUnmeasurableScopes(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	if got := share(1, 0); got != 0 {
		t.Fatalf("share with no total = %v, want 0", got)
	}
	if got := share(1, 4); got != 0.25 {
		t.Fatalf("share(1, 4) = %v, want 0.25", got)
	}

	s, _ := openInternalTest(t)
	if _, err := s.scopeUnmeasurable(ctx, "local", "planet", ""); err == nil {
		t.Fatal("an unknown scope was accepted")
	}
	broken := brokenStore(t)
	if _, err := broken.scopeUnmeasurable(ctx, "local", "global", ""); err == nil {
		t.Fatal("a query error was hidden")
	}
}

func TestScopeStatesWithAValidASN(t *testing.T) {
	t.Parallel()

	s := brokenStore(t,
		`CREATE TABLE target (id TEXT, enabled INTEGER, sector TEXT, country TEXT, asn INTEGER)`,
		`CREATE TABLE target_state (target_id TEXT, vantage_id TEXT, state TEXT, measurability TEXT, last_probe_at INTEGER)`,
		`INSERT INTO target VALUES ('t1', 1, 'airline', 'US', 64500)`,
		`INSERT INTO target_state VALUES ('t1', 'local', 'up', 'ok', 1)`,
	)

	counts, judgeable, err := s.ScopeStates(context.Background(), "local", "asn", "64500")
	if err != nil {
		t.Fatalf("ScopeStates(asn): %v", err)
	}
	if judgeable != 1 || counts[state.Up] != 1 {
		t.Fatalf("counts = %v, judgeable = %d", counts, judgeable)
	}
}

func TestMeasurabilitySampleRules(t *testing.T) {
	t.Parallel()

	if got := (measurabilitySample{}).blockedShare(); got != 0 {
		t.Fatalf("empty blocked share = %v", got)
	}
	if got := (measurabilitySample{}).downShare(); got != 0 {
		t.Fatalf("empty down share = %v", got)
	}
	if !isTimeoutClass("dns_timeout") || isTimeoutClass("tls_cert_expired") {
		t.Fatal("timeout class membership is wrong")
	}
	for _, tc := range []struct {
		name string
		s    measurabilitySample
		want bool
	}{
		{"error class", measurabilitySample{errorClass: "http_timeout"}, true},
		{"last error", measurabilitySample{lastError: "failed: tcp_timeout after connect"}, true},
		{"neither", measurabilitySample{lastError: "tls_cert_expired"}, false},
	} {
		if got := tc.s.hasTimeout(); got != tc.want {
			t.Errorf("%s: hasTimeout = %v, want %v", tc.name, got, tc.want)
		}
	}

	for _, tc := range []struct {
		name string
		s    measurabilitySample
		want bool
	}{
		{"aged out stage", measurabilitySample{lastError: "http_timeout"}, true},
		{"http stage", measurabilitySample{errorClass: "http_timeout", stage: "http"}, true},
		{"tls stage", measurabilitySample{errorClass: "http_timeout", stage: "tls"}, false},
		{"other class", measurabilitySample{errorClass: "tcp_timeout", stage: "http"}, false},
	} {
		if got := tc.s.stall(); got != tc.want {
			t.Errorf("%s: stall = %v, want %v", tc.name, got, tc.want)
		}
	}

	up := measurabilitySample{vantageID: "local", confirmedState: "up"}
	wall := measurabilitySample{
		vantageID: "tor-us", targetID: "t1", current: "ok",
		n: 10, blocked: 9,
	}
	group := &measurabilityGroup{rows: []measurabilitySample{up, wall}}
	if got, reason := group.desired(wall); got != "unmeasurable" || !strings.Contains(reason, "while local is up") {
		t.Errorf("non-primary wall = (%q, %q)", got, reason)
	}
	if got := group.upVantage("local"); got != "" {
		t.Errorf("upVantage(local) = %q, want empty", got)
	}

	timeout := measurabilitySample{
		vantageID: "tor-us", targetID: "t1", current: "ok",
		n: 10, down: 9, errorClass: "http_timeout", stage: "http",
	}
	group = &measurabilityGroup{rows: []measurabilitySample{up, timeout}}
	if got, reason := group.desired(timeout); got != "unmeasurable" || !strings.Contains(reason, "timeout share") {
		t.Errorf("corroborated timeout = (%q, %q)", got, reason)
	}

	primaryStall := measurabilitySample{
		vantageID: "local", targetID: "t1", current: "ok",
		n: 10, down: 9, errorClass: "http_timeout", stage: "http",
	}
	group = &measurabilityGroup{rows: []measurabilitySample{primaryStall, {vantageID: "tor-us", confirmedState: "up"}}}
	if got, _ := group.desired(primaryStall); got != "unmeasurable" {
		t.Errorf("primary stall = %q, want unmeasurable", got)
	}

	primaryNoStall := primaryStall
	primaryNoStall.stage = "tls"
	if got, _ := group.desired(primaryNoStall); got != "ok" {
		t.Errorf("primary non-stall timeout = %q, want ok", got)
	}

	recovering := timeout
	recovering.vantageID = "local"
	recovering.current = "unmeasurable"
	recovering.stage = "tls"
	group = &measurabilityGroup{rows: []measurabilitySample{recovering}}
	if got, reason := group.desired(recovering); got != "ok" || !strings.Contains(reason, "timeout share") {
		t.Errorf("recovering timeout = (%q, %q)", got, reason)
	}

	recovering.stage = "http"
	recovering.errorClass = ""
	recovering.down = 0
	recovering.blocked = 0
	if got, reason := group.desired(recovering); got != "ok" || !strings.Contains(reason, "blocked share") {
		t.Errorf("recovering wall = (%q, %q)", got, reason)
	}

	steady := measurabilitySample{vantageID: "local", current: "ok", n: 1}
	if got, reason := (&measurabilityGroup{rows: []measurabilitySample{steady}}).desired(steady); got != "ok" || !strings.Contains(reason, "blocked share") {
		t.Errorf("steady sample = (%q, %q)", got, reason)
	}
}

func TestCorroborationDefaultsAndASNScope(t *testing.T) {
	t.Parallel()

	s, _ := openInternalTest(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	if _, err := s.Corroboration(ctx, Incident{OpenedAt: now, Scope: "asn", ScopeValue: "not-a-number"}, now, 0); err != nil {
		t.Fatalf("Corroboration with default limit: %v", err)
	}
}

func TestReadMethodsReportMalformedRows(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	// Scope history is filtered to the hour-of-week buckets in SQL, so the
	// malformed row must sit in a bucket that the read actually selects.
	scopeBucket := now.UTC().Truncate(time.Hour).UnixMilli() / 3600000

	cases := []struct {
		name  string
		setup []string
		call  func(*Store) error
	}{
		{
			name: "anomalies",
			setup: []string{
				`CREATE TABLE anomaly (id TEXT, ts TEXT, scope TEXT, scope_value TEXT, kind TEXT, observed TEXT, baseline TEXT, mad TEXT, sigma TEXT, buckets TEXT, incident_id TEXT)`,
				`INSERT INTO anomaly VALUES ('bad', '1', '', '', '', 0, 0, 0, 0, 0, '')`,
			},
			call: func(s *Store) error { _, err := s.Anomalies(ctx, 10); return err },
		},
		{
			name: "maintenance windows",
			setup: []string{
				`CREATE TABLE maintenance_window (id TEXT, components TEXT, reason TEXT, starts_at TEXT, ends_at TEXT, completed_at TEXT)`,
				`INSERT INTO maintenance_window VALUES ('bad', '', '', 0, 0, NULL)`,
			},
			call: func(s *Store) error { _, err := s.MaintenanceWindows(ctx, 10); return err },
		},
		{
			name: "country levels",
			setup: []string{
				`CREATE TABLE country_level (country TEXT, level TEXT, score TEXT, event_count TEXT, rank TEXT, observed_at TEXT, source TEXT)`,
				`INSERT INTO country_level VALUES ('US', 1, 1, 'bad', 1, 0, '')`,
			},
			call: func(s *Store) error { _, err := s.CountryLevels(ctx); return err },
		},
		{
			name: "targets needing refresh",
			setup: []string{
				`CREATE TABLE target (id TEXT, host TEXT, prefix TEXT, asn TEXT, updated_at INTEGER, enabled INTEGER)`,
				`INSERT INTO target VALUES ('t1', 'example.test', '', 'bad', 1, 1)`,
			},
			call: func(s *Store) error { _, err := s.TargetsNeedingRefresh(ctx, now.Add(time.Hour), 10); return err },
		},
		{
			name: "targets needing logo",
			setup: []string{
				`CREATE TABLE target (id TEXT, host TEXT, port TEXT, enabled INTEGER, probe TEXT, class TEXT)`,
				`CREATE TABLE target_logo (target_id TEXT, next_fetch_at INTEGER)`,
				`INSERT INTO target VALUES ('t1', 'example.test', 'bad', 1, 'http', 'service')`,
			},
			call: func(s *Store) error { _, err := s.TargetsNeedingLogo(ctx, now, 10); return err },
		},
		{
			name: "target logo",
			setup: []string{
				`CREATE TABLE target_logo (target_id TEXT, status TEXT, content_type TEXT, bytes BLOB, fetched_at TEXT, next_fetch_at INTEGER)`,
				`INSERT INTO target_logo VALUES ('t1', 'ok', 'image/png', NULL, 'bad', 0)`,
			},
			call: func(s *Store) error { _, _, err := s.TargetLogo(ctx, "t1"); return err },
		},
		{
			name: "latest self checks",
			setup: []string{
				`CREATE TABLE self_check (id TEXT, ts TEXT, "check" TEXT, ok TEXT, value TEXT, detail TEXT)`,
				`INSERT INTO self_check VALUES ('bad', '1', 'disk', '1', '', '')`,
			},
			call: func(s *Store) error { _, err := s.LatestSelfChecks(ctx); return err },
		},
		{
			name: "target sources",
			setup: []string{
				`CREATE TABLE target_source (target_id TEXT, source TEXT, fetched_at TEXT, sha256 TEXT)`,
				`INSERT INTO target_source VALUES ('t1', 'config', 'bad', '')`,
			},
			call: func(s *Store) error { _, err := s.TargetSources(ctx, "t1"); return err },
		},
		{
			name: "tor exits",
			setup: []string{
				`CREATE TABLE vantage (id TEXT, kind TEXT, enabled INTEGER)`,
				`CREATE TABLE target_state (vantage_id TEXT, target_id TEXT, last_probe_at TEXT)`,
				`INSERT INTO vantage VALUES ('tor-us', 'socks5', 1)`,
				`INSERT INTO target_state VALUES ('tor-us', 't1', 'bad')`,
			},
			call: func(s *Store) error { _, err := s.TorExits(ctx); return err },
		},
		{
			name: "vantage measurability",
			setup: []string{
				`CREATE TABLE vantage (id TEXT, role TEXT)`,
				`CREATE TABLE target_state (vantage_id TEXT, target_id TEXT, measurability TEXT, measurability_reason TEXT, measurability_at TEXT)`,
				`INSERT INTO vantage VALUES ('local', 'primary')`,
				`INSERT INTO target_state VALUES ('local', 't1', 'ok', '', 'bad')`,
			},
			call: func(s *Store) error { _, err := s.VantageMeasurability(ctx, "t1"); return err },
		},
		{
			name: "target vantages",
			setup: []string{
				`CREATE TABLE vantage (id TEXT, kind TEXT, role TEXT)`,
				`CREATE TABLE target_state (vantage_id TEXT, target_id TEXT, state TEXT, since TEXT, last_probe_at INTEGER, measurability TEXT, measurability_reason TEXT, measurability_at INTEGER)`,
				`INSERT INTO vantage VALUES ('local', 'direct', 'primary')`,
				`INSERT INTO target_state VALUES ('local', 't1', 'up', 'bad', 0, 'ok', '', 0)`,
			},
			call: func(s *Store) error { _, err := s.TargetVantages(ctx, "t1"); return err },
		},
		{
			name: "coverage history",
			setup: []string{
				`CREATE TABLE coverage_snapshot (bucket TEXT, total TEXT, measurable TEXT, blocked TEXT, unmeasurable TEXT, scope TEXT, scope_value TEXT)`,
				`INSERT INTO coverage_snapshot VALUES ('bad', 1, 1, 0, 0, 'global', '')`,
			},
			call: func(s *Store) error { _, err := s.CoverageHistory(ctx, "global", "", 30); return err },
		},
		{
			name: "scope history",
			setup: []string{
				`CREATE TABLE scope_sample (scope TEXT, scope_value TEXT, bucket INTEGER, health TEXT, coverage INTEGER)`,
				fmt.Sprintf(`INSERT INTO scope_sample VALUES ('global', '', %d, 'bad', 1)`, scopeBucket),
			},
			call: func(s *Store) error { _, err := s.ScopeHistory(ctx, "global", "", now); return err },
		},
		{
			name: "scope coverage history",
			setup: []string{
				`CREATE TABLE scope_sample (scope TEXT, scope_value TEXT, bucket INTEGER, health INTEGER, coverage TEXT)`,
				fmt.Sprintf(`INSERT INTO scope_sample VALUES ('global', '', %d, 1, 'bad')`, scopeBucket),
			},
			call: func(s *Store) error { _, err := s.ScopeCoverageHistory(ctx, "global", "", now); return err },
		},
		{
			name: "export probes",
			setup: []string{
				`CREATE TABLE target (id TEXT, host TEXT)`,
				`CREATE TABLE probe (id INTEGER, target_id TEXT, vantage_id TEXT, ts INTEGER, state TEXT, stage TEXT, error_class TEXT, http_status TEXT, latency_ms INTEGER, confidence TEXT, detail TEXT)`,
				`INSERT INTO target VALUES ('t1', 'example.test')`,
				`INSERT INTO probe VALUES (1, 't1', 'local', 1000, 'up', 'http', '', 'bad', 10, 'high', '')`,
			},
			call: func(s *Store) error {
				return s.ExportProbes(ctx, time.Unix(0, 0), time.Unix(3600, 0), func(ExportRow) error { return nil })
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := brokenStore(t, tc.setup...)
			if err := tc.call(s); err == nil {
				t.Fatalf("%s returned nil for a malformed row", tc.name)
			}
		})
	}
}

func TestCoverageHelpersReportDatabaseErrors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	missing := brokenStore(t)
	if _, err := missing.coverageGrouped(ctx, "class", `SELECT * FROM absent`, "local"); err == nil {
		t.Fatal("coverageGrouped hid a query error")
	}
	if _, err := missing.staleTargets(ctx, "local", now); err == nil {
		t.Fatal("staleTargets hid a query error")
	}

	badRow := brokenStore(t,
		`CREATE TABLE target (id TEXT, host TEXT, interval_s TEXT, enabled INTEGER)`,
		`CREATE TABLE target_state (target_id TEXT, vantage_id TEXT, last_probe_at INTEGER, state TEXT)`,
		`INSERT INTO target VALUES ('t1', 'example.test', 'bad', 1)`,
	)
	if _, err := badRow.staleTargets(ctx, "local", now); err == nil {
		t.Fatal("staleTargets hid a malformed row")
	}

	badBuckets := brokenStore(t)
	if _, err := badBuckets.coverageGrouped(ctx, "class", `SELECT 'x', 'bad', 0, 0, ?`, "local"); err == nil {
		t.Fatal("coverageGrouped hid a malformed row")
	}

	badTarget := brokenStore(t,
		`CREATE TABLE target (id TEXT, enabled INTEGER)`,
		`CREATE TABLE target_state (target_id TEXT, vantage_id TEXT, state TEXT, measurability TEXT)`,
		`INSERT INTO target VALUES ('t1', 1)`,
		`INSERT INTO target_state VALUES ('t1', 'local', 'up', 'ok')`,
	)
	if _, err := badTarget.coverageConcentration(ctx, "local", 1); err == nil {
		t.Fatal("coverageConcentration hid a query error")
	}
}

func TestListLimitDefaults(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	s := brokenStore(t)

	_, _ = s.Anomalies(ctx, 0)
	_, _ = s.MaintenanceWindows(ctx, 0)
	_, _ = s.TargetsNeedingLogo(ctx, now, 0)
	_, _ = s.TargetsNeedingEnrichment(ctx, 0)
	_, _ = s.TargetsNeedingRefresh(ctx, now, 0)
	_, _ = s.CorridorEvents(ctx, 0)
	_, _ = s.RecentProbes(ctx, "t1", "local", 0)
	_, _ = s.StateChanges(ctx, "t1", "local", 0)
	_, _ = s.Incidents(ctx, false, 0)
	_, _ = s.IncidentsPage(ctx, false, time.Time{}, "", 0)
	_, _ = s.IncidentProbes(ctx, "i1", 0)
	_, _ = s.ExternalEvents(ctx, 0)
	_, _ = s.RecentDNSDivergences(ctx, 0)
	_, _ = s.ProviderCorroboration(ctx, "https://status.example", now, 0)
	_, _ = s.ScopeCorroboration(ctx, "US", 0, now, 0)
}

func TestReadMethodsReportMalformedRowsExtended(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name  string
		setup []string
		call  func(*Store) error
	}{
		{
			name: "states",
			setup: []string{
				`CREATE TABLE target_state (target_id TEXT, vantage_id TEXT, state TEXT, since TEXT, prev_state TEXT, fail_streak INTEGER, ok_streak INTEGER, last_probe_at INTEGER, last_error TEXT)`,
				`INSERT INTO target_state VALUES ('t1', 'local', 'up', 'bad', NULL, 0, 1, 1, '')`,
			},
			call: func(s *Store) error { _, err := s.States(ctx, "local"); return err },
		},
		{
			name: "recent probes",
			setup: []string{
				`CREATE TABLE probe (target_id TEXT, vantage_id TEXT, ts TEXT, state TEXT, stage TEXT, error_class TEXT, http_status INTEGER, latency_ms INTEGER, confidence TEXT, detail TEXT)`,
				`CREATE TABLE probe_archive (target_id TEXT, vantage_id TEXT, ts INTEGER, state TEXT, stage TEXT, error_class TEXT, http_status INTEGER, latency_ms INTEGER, confidence TEXT, detail TEXT)`,
				`INSERT INTO probe VALUES ('t1', 'local', 'bad', 'up', 'http', '', 200, 1, 'high', '')`,
			},
			call: func(s *Store) error { _, err := s.RecentProbes(ctx, "t1", "local", 10); return err },
		},
		{
			name: "series",
			setup: []string{
				`CREATE TABLE rollup_5m (target_id TEXT, vantage_id TEXT, bucket TEXT, n TEXT, up INTEGER, degraded INTEGER, down INTEGER, blocked INTEGER, unknown INTEGER, ewma50_ms INTEGER, ewma95_ms INTEGER)`,
				`INSERT INTO rollup_5m VALUES ('t1', 'local', 1, 'bad', 1, 0, 0, 0, 0, 1, 1)`,
			},
			call: func(s *Store) error {
				_, err := s.Series(ctx, "t1", "local", "5m", time.Unix(0, 0), time.Unix(3600, 0))
				return err
			},
		},
		{
			name: "series for targets",
			setup: []string{
				`CREATE TABLE rollup_5m (target_id TEXT, vantage_id TEXT, bucket TEXT, n TEXT, up INTEGER, degraded INTEGER, down INTEGER, blocked INTEGER, unknown INTEGER, ewma50_ms INTEGER, ewma95_ms INTEGER)`,
				`INSERT INTO rollup_5m VALUES ('t1', 'local', 1, 'bad', 1, 0, 0, 0, 0, 1, 1)`,
			},
			call: func(s *Store) error {
				_, err := s.SeriesForTargets(ctx, []string{"t1"}, "local", "5m", time.Unix(0, 0), time.Unix(3600, 0))
				return err
			},
		},
		{
			name: "state changes",
			setup: []string{
				`CREATE TABLE state_change (id INTEGER, target_id TEXT, vantage_id TEXT, ts TEXT, from_state TEXT, to_state TEXT, reason TEXT)`,
				`INSERT INTO state_change VALUES (1, 't1', 'local', 'bad', 'up', 'down', '')`,
			},
			call: func(s *Store) error { _, err := s.StateChanges(ctx, "t1", "local", 10); return err },
		},
		{
			name: "corridor series",
			setup: []string{
				`CREATE TABLE corridor_sample (id INTEGER, corridor_id TEXT, ts TEXT, rtt_ms INTEGER, loss INTEGER, ok INTEGER)`,
				`INSERT INTO corridor_sample VALUES (1, 'c1', 'bad', 1, 0, 1)`,
			},
			call: func(s *Store) error { _, err := s.CorridorSeries(ctx, now.Add(-time.Hour)); return err },
		},
		{
			name: "corridor samples",
			setup: []string{
				`CREATE TABLE corridor_sample (id INTEGER, corridor_id TEXT, ts TEXT, rtt_ms INTEGER, loss INTEGER, ok INTEGER)`,
				`INSERT INTO corridor_sample VALUES (1, 'c1', 'bad', 1, 0, 1)`,
			},
			call: func(s *Store) error { _, err := s.CorridorSamples(ctx, "c1", now.Add(-time.Hour)); return err },
		},
		{
			name: "corridor events",
			setup: []string{
				`CREATE TABLE corridor_event (id TEXT, corridor_id TEXT, kind TEXT, started_at TEXT, ended_at INTEGER, detail TEXT, trace TEXT)`,
				`INSERT INTO corridor_event VALUES ('e1', 'c1', 'rtt_step', 'bad', 0, '', '')`,
			},
			call: func(s *Store) error { _, err := s.CorridorEvents(ctx, 10); return err },
		},
		{
			name: "corridor status latest",
			setup: []string{
				`CREATE TABLE corridor (id TEXT, from_label TEXT, to_label TEXT, enabled INTEGER)`,
				`CREATE TABLE corridor_sample (id INTEGER, corridor_id TEXT, ts TEXT, rtt_ms INTEGER, loss INTEGER, ok INTEGER)`,
				`INSERT INTO corridor VALUES ('c1', 'a', 'b', 1)`,
				`INSERT INTO corridor_sample VALUES (1, 'c1', 'bad', 1, 0, 1)`,
			},
			call: func(s *Store) error { _, err := s.CorridorStatus(ctx); return err },
		},
		{
			name: "corridor status event",
			setup: []string{
				`CREATE TABLE corridor (id TEXT, from_label TEXT, to_label TEXT, enabled INTEGER)`,
				`CREATE TABLE corridor_sample (id INTEGER, corridor_id TEXT, ts INTEGER, rtt_ms INTEGER, loss INTEGER, ok INTEGER)`,
				`CREATE TABLE corridor_event (id TEXT, corridor_id TEXT, kind TEXT, started_at TEXT, ended_at INTEGER, detail TEXT, trace TEXT)`,
				`INSERT INTO corridor VALUES ('c1', 'a', 'b', 1)`,
				`INSERT INTO corridor_event VALUES ('e1', 'c1', 'rtt_step', 'bad', NULL, '', '')`,
			},
			call: func(s *Store) error { _, err := s.CorridorStatus(ctx); return err },
		},
		{
			name: "observations",
			setup: []string{
				`CREATE TABLE target (id TEXT, name TEXT, host TEXT, cdn TEXT, asn INTEGER, prefix TEXT, country TEXT, sector TEXT, interval_s TEXT, enabled INTEGER)`,
				`CREATE TABLE target_state (target_id TEXT, vantage_id TEXT, last_probe_at INTEGER, state TEXT)`,
				`CREATE TABLE probe (id INTEGER, target_id TEXT, vantage_id TEXT, ts INTEGER, stage TEXT)`,
				`INSERT INTO target VALUES ('t1', 'T', 'example.test', '', 1, '', '', '', 'bad', 1)`,
				`INSERT INTO target_state VALUES ('t1', 'local', 1, 'up')`,
			},
			call: func(s *Store) error { _, err := s.Observations(ctx, "local"); return err },
		},
		{
			name: "incident probes",
			setup: []string{
				`CREATE TABLE probe_archive (ts TEXT, state TEXT, stage TEXT, error_class TEXT, http_status INTEGER, latency_ms INTEGER, confidence TEXT, detail TEXT, incident_id TEXT)`,
				`INSERT INTO probe_archive VALUES ('bad', 'down', 'http', '', 503, 1, 'high', '', 'i1')`,
			},
			call: func(s *Store) error { _, err := s.IncidentProbes(ctx, "i1", 10); return err },
		},
		{
			name: "incidents",
			setup: []string{
				`CREATE TABLE incident (id TEXT, opened_at TEXT, closed_at INTEGER, verdict TEXT, scope TEXT, scope_value TEXT, headline TEXT, confidence TEXT, closed_reason TEXT, annotation TEXT, annotated_at INTEGER)`,
				`INSERT INTO incident VALUES ('i1', 'bad', 0, 'INCIDENT', 'global', '', 'h', 'high', '', '', 0)`,
			},
			call: func(s *Store) error { _, err := s.Incidents(ctx, false, 10); return err },
		},
		{
			name: "incidents page",
			setup: []string{
				`CREATE TABLE incident (id TEXT, opened_at TEXT, closed_at INTEGER, verdict TEXT, scope TEXT, scope_value TEXT, headline TEXT, confidence TEXT, closed_reason TEXT, annotation TEXT, annotated_at INTEGER)`,
				`INSERT INTO incident VALUES ('i1', 'bad', 0, 'INCIDENT', 'global', '', 'h', 'high', '', '', 0)`,
			},
			call: func(s *Store) error {
				_, err := s.IncidentsPage(ctx, false, time.Time{}, "", 10)
				return err
			},
		},
		{
			name: "incident attribution",
			setup: []string{
				`CREATE TABLE incident (id TEXT, opened_at INTEGER, closed_at INTEGER, verdict TEXT, scope TEXT, scope_value TEXT, headline TEXT, confidence TEXT, closed_reason TEXT, annotation TEXT, annotated_at INTEGER)`,
				`CREATE TABLE attribution (incident_id TEXT, rank TEXT, kind TEXT, value TEXT, failing INTEGER, total INTEGER, share REAL, score REAL)`,
				`CREATE TABLE incident_target (incident_id TEXT, target_id TEXT)`,
				`INSERT INTO incident VALUES ('i1', 1, 0, 'INCIDENT', 'global', '', 'h', 'high', '', '', 0)`,
				`INSERT INTO attribution VALUES ('i1', 'bad', 'asn', '1', 1, 1, 1, 1)`,
			},
			call: func(s *Store) error { _, _, _, err := s.IncidentByID(ctx, "i1"); return err },
		},
		{
			name: "incident targets",
			setup: []string{
				`CREATE TABLE incident (id TEXT, opened_at INTEGER, closed_at INTEGER, verdict TEXT, scope TEXT, scope_value TEXT, headline TEXT, confidence TEXT, closed_reason TEXT, annotation TEXT, annotated_at INTEGER)`,
				`CREATE TABLE attribution (incident_id TEXT, rank INTEGER, kind TEXT, value TEXT, failing INTEGER, total INTEGER, share REAL, score REAL)`,
				`INSERT INTO incident VALUES ('i1', 1, 0, 'INCIDENT', 'global', '', 'h', 'high', '', '', 0)`,
			},
			call: func(s *Store) error { _, _, _, err := s.IncidentByID(ctx, "i1"); return err },
		},
		{
			name: "dns baselines",
			setup: []string{
				`CREATE TABLE dns_observation (target_id TEXT, resolver TEXT, kind TEXT, value TEXT, last_seen TEXT)`,
				`INSERT INTO dns_observation VALUES ('t1', 'a:53', 'address', '192.0.2.1', 'bad')`,
			},
			call: func(s *Store) error { _, err := s.DNSBaselines(ctx, "t1", now.Add(-time.Hour)); return err },
		},
		{
			name: "recent dns divergences",
			setup: []string{
				`CREATE TABLE target (id TEXT, host TEXT)`,
				`CREATE TABLE dns_divergence (id INTEGER, target_id TEXT, ts TEXT, verdict TEXT, confidence TEXT, detail TEXT, resolvers TEXT)`,
				`INSERT INTO target VALUES ('t1', 'example.test')`,
				`INSERT INTO dns_divergence VALUES (1, 't1', 'bad', 'DNS_ANOMALY', 'high', '', '')`,
			},
			call: func(s *Store) error { _, err := s.RecentDNSDivergences(ctx, 10); return err },
		},
		{
			name: "external events",
			setup: []string{
				`CREATE TABLE external_event (id TEXT, feed TEXT, external_id TEXT, kind TEXT, severity REAL, country TEXT, asn INTEGER, started_at INTEGER, ended_at INTEGER, observed_at INTEGER, payload TEXT)`,
				`INSERT INTO external_event VALUES ('bad', 'feed', 'e1', 'outage', 1, '', 0, 1, 0, 1, '')`,
			},
			call: func(s *Store) error { _, err := s.ExternalEvents(ctx, 10); return err },
		},
		{
			name: "feed states",
			setup: []string{
				`CREATE TABLE feed_state (feed TEXT, last_ok_at TEXT, last_err TEXT, consecutive_failures TEXT, next_poll_at INTEGER)`,
				`INSERT INTO feed_state VALUES ('feed', 'bad', '', 'bad', 0)`,
			},
			call: func(s *Store) error { _, err := s.FeedStates(ctx); return err },
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := brokenStore(t, tc.setup...)
			if err := tc.call(s); err == nil {
				t.Fatalf("%s returned nil for a malformed row", tc.name)
			}
		})
	}

	s := brokenStore(t,
		`CREATE TABLE dns_observation (target_id TEXT, resolver TEXT, kind TEXT, value TEXT, last_seen INTEGER)`,
		`INSERT INTO dns_observation VALUES ('t1', 'a:53', 'asn', 'not-an-asn', 1)`,
	)
	baselines, err := s.DNSBaselines(ctx, "t1", now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("DNSBaselines with a bad ASN: %v", err)
	}
	if len(baselines) != 0 {
		t.Fatalf("DNSBaselines kept a non-numeric ASN: %+v", baselines)
	}
}

func TestSnapshotCoverageErrorPaths(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	missingState := brokenStore(t,
		`CREATE TABLE target (id TEXT, enabled INTEGER, sector TEXT, country TEXT)`,
		`INSERT INTO target VALUES ('t1', 1, 'airline', 'US')`,
	)
	if err := missingState.SnapshotCoverage(ctx, "local", now); err == nil {
		t.Fatal("SnapshotCoverage hid a ScopeStates error")
	}

	missingSnapshot := brokenStore(t,
		`CREATE TABLE target (id TEXT, enabled INTEGER, sector TEXT, country TEXT)`,
		`CREATE TABLE target_state (target_id TEXT, vantage_id TEXT, state TEXT, measurability TEXT)`,
		`CREATE TABLE atypical_day (day TEXT, scope TEXT, scope_value TEXT)`,
		`INSERT INTO target VALUES ('t1', 1, 'airline', 'US')`,
		`INSERT INTO target_state VALUES ('t1', 'local', 'up', 'ok')`,
	)
	if err := missingSnapshot.SnapshotCoverage(ctx, "local", now); err == nil {
		t.Fatal("SnapshotCoverage hid a write error")
	}
}

func TestCoverageInnerQueryErrors(t *testing.T) {
	t.Parallel()

	for _, column := range []string{"class", "sector", "country", "asn", "interval_s", "as_name"} {
		column := column
		t.Run(column, func(t *testing.T) {
			t.Parallel()

			s, path := openInternalTest(t)
			db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
			if err != nil {
				t.Fatalf("open direct connection: %v", err)
			}
			defer func() { _ = db.Close() }()
			indexes, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'index' AND tbl_name = 'target' AND sql IS NOT NULL`)
			if err != nil {
				t.Fatalf("list target indexes: %v", err)
			}
			var names []string
			for indexes.Next() {
				var name string
				if err := indexes.Scan(&name); err != nil {
					t.Fatalf("scan index name: %v", err)
				}
				names = append(names, name)
			}
			if err := indexes.Close(); err != nil {
				t.Fatalf("close index list: %v", err)
			}
			for _, name := range names {
				if _, err := db.Exec(`DROP INDEX IF EXISTS "` + name + `"`); err != nil {
					t.Fatalf("drop index %s: %v", name, err)
				}
			}
			if _, err := db.Exec(`ALTER TABLE target DROP COLUMN ` + column); err != nil {
				t.Fatalf("drop %s: %v", column, err)
			}
			if _, err := s.Coverage(context.Background(), "local", time.Now().UTC()); err == nil {
				t.Fatalf("Coverage hid an error after dropping %s", column)
			}
		})
	}
}

func TestPruneReportsEveryMissingTable(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	tables := []string{
		`CREATE TABLE probe (id INTEGER, ts INTEGER)`,
		`CREATE TABLE probe_archive (ts INTEGER)`,
		`CREATE TABLE rollup_5m (bucket INTEGER)`,
		`CREATE TABLE rollup_1h (bucket INTEGER)`,
		`CREATE TABLE rollup_1d (bucket INTEGER)`,
		`CREATE TABLE anomaly (ts INTEGER)`,
		`CREATE TABLE external_event (observed_at INTEGER)`,
		`CREATE TABLE self_check (ts INTEGER)`,
		`CREATE TABLE scope_sample (bucket INTEGER)`,
		`CREATE TABLE vantage_change (changed_at INTEGER)`,
	}
	names := []string{
		"probe", "probe_archive", "rollup_5m", "rollup_1h", "rollup_1d",
		"anomaly", "external_event", "self_check", "scope_sample", "vantage_change",
	}

	for i := 1; i < len(tables); i++ {
		i := i
		t.Run(names[i], func(t *testing.T) {
			t.Parallel()
			s := brokenStore(t, tables[:i]...)
			if _, err := s.Prune(context.Background(), now); err == nil {
				t.Fatalf("Prune hid a missing %s table", names[i])
			}
		})
	}

	s := brokenStore(t, tables...)
	if _, err := s.deleteOlderThan(context.Background(), `DELETE FROM missing`, now.UnixMilli()); err == nil {
		t.Fatal("deleteOlderThan hid a query error")
	}
}

func TestMigrationErrorBranches(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	closedWriter := brokenStore(t)
	_ = closedWriter.writer.Close()
	if err := closedWriter.migrate(ctx); err == nil {
		t.Fatal("migrate hid a schema_meta error")
	}

	closedReader := brokenStore(t)
	_ = closedReader.reader.Close()
	if err := closedReader.migrate(ctx); err == nil {
		t.Fatal("migrate hid a schema version error")
	}

	failingStore, _ := openInternalTest(t)
	if _, err := failingStore.writer.ExecContext(ctx,
		`UPDATE schema_meta SET value = '0' WHERE key = 'schema_version'`); err != nil {
		t.Fatalf("reset schema version: %v", err)
	}
	if err := failingStore.migrate(ctx); err == nil {
		t.Fatal("migrate hid an applyMigration error")
	}

	beginStore := brokenStore(t)
	_ = beginStore.writer.Close()
	if err := beginStore.applyMigration(ctx, migration{version: 1, name: "001_x.sql", sql: `SELECT 1`}); err == nil {
		t.Fatal("applyMigration hid a begin error")
	}

	invalid := brokenStore(t)
	if err := invalid.applyMigration(ctx, migration{version: 1, name: "001_x.sql", sql: `THIS IS NOT SQL`}); err == nil {
		t.Fatal("applyMigration hid an invalid statement")
	}

	record := brokenStore(t)
	if err := record.applyMigration(ctx, migration{version: 1, name: "001_x.sql", sql: `DROP TABLE schema_meta`}); err == nil {
		t.Fatal("applyMigration hid a failed version record")
	}
}

func TestRecordDNSAnswerDefaultsAndFailures(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	table := `CREATE TABLE dns_observation (
		target_id TEXT, resolver TEXT, kind TEXT, value TEXT,
		first_seen INTEGER, last_seen INTEGER,
		PRIMARY KEY (target_id, resolver, kind, value))`

	zero := brokenStore(t, table)
	if err := zero.RecordDNSAnswer(ctx, "t1", dnsdiv.Answer{
		Resolver:  "192.0.2.53:53",
		Addresses: []string{"192.0.2.1"},
	}); err != nil {
		t.Fatalf("RecordDNSAnswer with zero time: %v", err)
	}
	var lastSeen int64
	if err := zero.reader.QueryRowContext(ctx,
		`SELECT last_seen FROM dns_observation`).Scan(&lastSeen); err != nil {
		t.Fatalf("read stored answer: %v", err)
	}
	if lastSeen <= 0 {
		t.Fatalf("zero-time answer stored last_seen = %d", lastSeen)
	}

	missing := brokenStore(t)
	if err := missing.RecordDNSAnswer(ctx, "t1", dnsdiv.Answer{
		Resolver:  "192.0.2.53:53",
		Addresses: []string{"192.0.2.1"},
	}); err == nil {
		t.Fatal("RecordDNSAnswer hid a missing table")
	}

	cases := []struct {
		name   string
		kind   string
		answer dnsdiv.Answer
	}{
		{"asn", "asn", dnsdiv.Answer{Resolver: "r", Addresses: []string{"192.0.2.1"}, ASNs: []int{64500}}},
		{"cname", "cname_suffix", dnsdiv.Answer{Resolver: "r", CNAMESuffixes: []string{"example.test"}}},
		{"delegation", "delegation", dnsdiv.Answer{Resolver: "r", Delegations: []string{"example.test"}}},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := brokenStore(t, table,
				`CREATE TRIGGER reject_kind BEFORE INSERT ON dns_observation
				 WHEN NEW.kind = '`+tc.kind+`'
				 BEGIN SELECT RAISE(ABORT, 'rejected'); END`)
			if err := s.RecordDNSAnswer(ctx, "t1", tc.answer); err == nil {
				t.Fatalf("RecordDNSAnswer hid a %s error", tc.name)
			}
		})
	}
}

func TestDisableUnusedTorVantagesErrorPaths(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	closed := brokenStore(t)
	_ = closed.writer.Close()
	if err := closed.DisableUnusedTorVantages(ctx, nil); err == nil {
		t.Fatal("DisableUnusedTorVantages hid a begin error")
	}

	missing := brokenStore(t)
	if err := missing.DisableUnusedTorVantages(ctx, nil); err == nil {
		t.Fatal("DisableUnusedTorVantages hid a query error")
	}

	if _, err := missing.TorExits(ctx); err == nil {
		t.Fatal("TorExits hid a query error")
	}

	update := brokenStore(t,
		`CREATE TABLE vantage (id TEXT PRIMARY KEY, kind TEXT, enabled INTEGER)`,
		`INSERT INTO vantage VALUES ('tor-us', 'socks5', 1)`,
		`CREATE TRIGGER no_disable BEFORE UPDATE ON vantage
		 WHEN NEW.enabled = 0
		 BEGIN SELECT RAISE(ABORT, 'rejected'); END`,
	)
	if err := update.DisableUnusedTorVantages(ctx, nil); err == nil {
		t.Fatal("DisableUnusedTorVantages hid an update error")
	}
}
