package store_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// sha256Hex is the pin key the store derives from an issuer DN.
func sha256Hex(t *testing.T, issuer string) string {
	t.Helper()

	sum := sha256.Sum256([]byte(issuer))
	return hex.EncodeToString(sum[:])
}

// openPinsDB opens the store's SQLite file directly so a test can count and
// inspect the learned pin rows without going through the public read path.
func openPinsDB(t *testing.T, path string) *sql.DB {
	t.Helper()

	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	return raw
}

// countCertPins returns the number of cert_pin rows for one target.
func countCertPins(t *testing.T, db *sql.DB, targetID string) int {
	t.Helper()

	var n int
	if err := db.QueryRow(
		`SELECT COUNT(*) FROM cert_pin WHERE target_id = ?`, targetID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// pinTimes returns the first_seen/last_seen millis of the single pin row for
// one target and issuer hash, or ok=false when there is no such row.
func pinTimes(t *testing.T, db *sql.DB, targetID, issuerSet string) (first, last int64, ok bool) {
	t.Helper()

	err := db.QueryRow(`
		SELECT first_seen, last_seen FROM cert_pin WHERE target_id = ? AND issuer_set = ?`,
		targetID, issuerSet).Scan(&first, &last)
	if err == sql.ErrNoRows {
		return 0, 0, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return first, last, true
}

// leafTimes returns the cert_leaf row for a target, or ok=false when absent.
func leafTimes(t *testing.T, db *sql.DB, targetID string) (first, last int64, fp string, ok bool) {
	t.Helper()

	err := db.QueryRow(
		`SELECT first_seen, last_seen, fingerprint FROM cert_leaf WHERE target_id = ?`,
		targetID).Scan(&first, &last, &fp)
	if err == sql.ErrNoRows {
		return 0, 0, "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return first, last, fp, true
}

// TestCertPinDuplicateObservationStoresOneRow covers duplicates: re-observing
// a known issuer (including one that differs only in surrounding whitespace,
// which hashes to the same pin) must refresh last_seen without ever creating a
// second row or re-flagging. The same holds for leaf fingerprints.
func TestCertPinDuplicateObservationStoresOneRow(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	seed(t, s)
	db := openPinsDB(t, path)
	ctx := context.Background()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	const issuer = "CN=R11,O=Let's Encrypt,C=US"

	// The baseline observation.
	if changed, err := s.ObserveCertIssuer(ctx, "t1", issuer, now); err != nil || changed {
		t.Fatalf("baseline = (%v, %v)", changed, err)
	}

	// An exact duplicate at the same instant is quiet and idempotent: one row,
	// first_seen == last_seen.
	if changed, err := s.ObserveCertIssuer(ctx, "t1", issuer, now); err != nil || changed {
		t.Fatalf("exact duplicate = (%v, %v)", changed, err)
	}
	if n := countCertPins(t, db, "t1"); n != 1 {
		t.Fatalf("cert_pin rows after duplicate = %d, want 1", n)
	}
	first, last, ok := pinTimes(t, db, "t1", sha256Hex(t, issuer))
	if !ok {
		t.Fatal("the baseline pin row is missing")
	}
	if first != now.UnixMilli() || last != now.UnixMilli() {
		t.Fatalf("duplicate at the same instant moved the row: first=%d last=%d", first, last)
	}

	// A duplicate one hour later refreshes last_seen only.
	later := now.Add(time.Hour)
	if changed, err := s.ObserveCertIssuer(ctx, "t1", issuer, later); err != nil || changed {
		t.Fatalf("later duplicate = (%v, %v)", changed, err)
	}
	first, last, ok = pinTimes(t, db, "t1", sha256Hex(t, issuer))
	if !ok || first != now.UnixMilli() || last != later.UnixMilli() {
		t.Fatalf("row after refresh = (%d, %d, %v)", first, last, ok)
	}
	if n := countCertPins(t, db, "t1"); n != 1 {
		t.Fatalf("cert_pin rows after refresh = %d, want 1", n)
	}

	// The same issuer padded with whitespace trims to the same pin: still one
	// row and no change flag.
	if changed, err := s.ObserveCertIssuer(ctx, " t1 ", "  "+issuer+"  ", later.Add(time.Hour)); err != nil || changed {
		t.Fatalf("whitespace-padded duplicate = (%v, %v)", changed, err)
	}
	if n := countCertPins(t, db, "t1"); n != 1 {
		t.Fatalf("cert_pin rows after padded duplicate = %d, want 1", n)
	}

	// Leaf fingerprints behave the same way: a repeat is one row with a moved
	// last_seen, never a second row and never a change.
	if changed, err := s.ObserveLeaf(ctx, "t1", "aaaa", now); err != nil || changed {
		t.Fatalf("leaf baseline = (%v, %v)", changed, err)
	}
	if changed, err := s.ObserveLeaf(ctx, "t1", "aaaa", now); err != nil || changed {
		t.Fatalf("leaf exact duplicate = (%v, %v)", changed, err)
	}
	if changed, err := s.ObserveLeaf(ctx, "t1", " aaaa ", later); err != nil || changed {
		t.Fatalf("leaf padded duplicate = (%v, %v)", changed, err)
	}
	var leafRows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM cert_leaf WHERE target_id = 't1'`).Scan(&leafRows); err != nil {
		t.Fatal(err)
	}
	if leafRows != 1 {
		t.Fatalf("cert_leaf rows = %d, want 1", leafRows)
	}
	lf, ll, fp, ok := leafTimes(t, db, "t1")
	if !ok || fp != "aaaa" || lf != now.UnixMilli() || ll != later.UnixMilli() {
		t.Fatalf("leaf row = (%d, %d, %q, %v)", lf, ll, fp, ok)
	}
}

// TestCertPinUnknownTargetIDs covers ids the store has never seen: the read
// path reports "not learned" instead of failing, and the write paths refuse
// the row via the foreign key rather than storing an orphan pin.
func TestCertPinUnknownTargetIDs(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	seed(t, s)
	db := openPinsDB(t, path)
	ctx := context.Background()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	// An unknown id is "not learned yet", not an error, on the read path.
	for _, id := range []string{"ghost", "", "   "} {
		if known, err := s.CertPinKnown(ctx, id); err != nil || known {
			t.Fatalf("CertPinKnown(%q) = (%v, %v), want (false, nil)", id, known, err)
		}
	}

	// The write paths must refuse an unknown target instead of creating an
	// orphan row; the foreign key is what stops them.
	if _, _, err := s.ObserveCert(ctx, store.CertObservation{
		TargetID: "ghost", Issuer: "CN=x", ChainLength: 2,
	}, now); err == nil {
		t.Fatal("a cert pin for an unknown target was accepted")
	}
	if _, err := s.ObserveLeaf(ctx, "ghost", "aaaa", now); err == nil {
		t.Fatal("a leaf fingerprint for an unknown target was accepted")
	}
	if n := countCertPins(t, db, "ghost"); n != 0 {
		t.Fatalf("cert_pin rows for an unknown target = %d, want 0", n)
	}
	var leafRows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM cert_leaf WHERE target_id = 'ghost'`).Scan(&leafRows); err != nil {
		t.Fatal(err)
	}
	if leafRows != 0 {
		t.Fatalf("cert_leaf rows for an unknown target = %d, want 0", leafRows)
	}
	if known, err := s.CertPinKnown(ctx, "ghost"); err != nil || known {
		t.Fatalf("CertPinKnown after refused write = (%v, %v)", known, err)
	}

	// Once the target exists, the same observation succeeds as a baseline: the
	// earlier refusal was the foreign key, not the pin logic.
	if err := s.UpsertTarget(ctx, store.Target{
		ID: "ghost", Host: "ghost.example", Port: 443, Probe: "http",
		Name: "Ghost", Class: "service", Tier: 2, IntervalS: 300,
	}); err != nil {
		t.Fatal(err)
	}
	if changed, err := s.ObserveCertIssuer(ctx, "ghost", "CN=x", now); err != nil || changed {
		t.Fatalf("first observation for a new target = (%v, %v)", changed, err)
	}
	if changed, err := s.ObserveLeaf(ctx, "ghost", "aaaa", now); err != nil || changed {
		t.Fatalf("leaf for a new target = (%v, %v)", changed, err)
	}
}

// TestCertPinEmptyInputsRejectedAndNothingStored covers the empty-list side of
// the API: empty or whitespace-only arguments are errors, the chainless form
// stores "chain not observed" (length 0, NULL intermediate) rather than a
// claim, and a refused call leaves the tables untouched.
func TestCertPinEmptyInputsRejectedAndNothingStored(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	seed(t, s)
	db := openPinsDB(t, path)
	ctx := context.Background()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

	// Empty and whitespace-only arguments are rejected on every write path.
	cases := []struct {
		name string
		call func() error
	}{
		{"empty target", func() error {
			_, _, err := s.ObserveCert(ctx, store.CertObservation{TargetID: "", Issuer: "CN=x"}, now)
			return err
		}},
		{"whitespace target", func() error {
			_, _, err := s.ObserveCert(ctx, store.CertObservation{TargetID: "   ", Issuer: "CN=x"}, now)
			return err
		}},
		{"empty issuer", func() error {
			_, _, err := s.ObserveCert(ctx, store.CertObservation{TargetID: "t1", Issuer: ""}, now)
			return err
		}},
		{"whitespace issuer", func() error {
			_, _, err := s.ObserveCert(ctx, store.CertObservation{TargetID: "t1", Issuer: "\t "}, now)
			return err
		}},
		{"empty leaf target", func() error {
			_, err := s.ObserveLeaf(ctx, "", "aaaa", now)
			return err
		}},
		{"empty leaf fingerprint", func() error {
			_, err := s.ObserveLeaf(ctx, "t1", "  ", now)
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); err == nil {
				t.Fatal("an empty argument was accepted")
			}
		})
	}
	if n := countCertPins(t, db, "t1"); n != 0 {
		t.Fatalf("cert_pin rows after refused calls = %d, want 0", n)
	}
	var leafRows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM cert_leaf WHERE target_id = 't1'`).Scan(&leafRows); err != nil {
		t.Fatal(err)
	}
	if leafRows != 0 {
		t.Fatalf("cert_leaf rows after refused calls = %d, want 0", leafRows)
	}

	// The chainless form (ObserveCertIssuer / zero-value chain fields) records
	// the issuer without claiming any chain shape: length stays 0 and the
	// intermediate stays NULL, which the read path reports as empty.
	if changed, err := s.ObserveCertIssuer(ctx, "t1", "CN=x", now); err != nil || changed {
		t.Fatalf("chainless baseline = (%v, %v)", changed, err)
	}
	row, err := s.TargetByID(ctx, "local", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if !row.CertPinned || row.CertChainLen != 0 || row.CertIntermediateSPKI != "" {
		t.Fatalf("chainless read = (pinned %v, len %d, spki %q)",
			row.CertPinned, row.CertChainLen, row.CertIntermediateSPKI)
	}

	// A whitespace-only intermediate is stored as NULL, so it never reads back
	// as a claimed intermediate and never trips the "changed" advisory.
	if changed, advisory, err := s.ObserveCert(ctx, store.CertObservation{
		TargetID: "t1", Issuer: "CN=x", ChainLength: 2, IntermediateSPKI: "   ",
	}, now.Add(time.Hour)); err != nil || changed || advisory != "" {
		t.Fatalf("whitespace intermediate = (%v, %q, %v)", changed, advisory, err)
	}
	row, err = s.TargetByID(ctx, "local", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if row.CertIntermediateSPKI != "" {
		t.Fatalf("whitespace intermediate read back as %q, want empty", row.CertIntermediateSPKI)
	}
}

// TestCertPinBoundaryTimestampsAndChainZero covers the boundaries: the zero
// time is storable and still refreshes the pin, and a stored chain length of 0
// means "not observed", so the first real chain shape is silent instead of an
// advisory. The first genuine shape change is advisory exactly once.
func TestCertPinBoundaryTimestampsAndChainZero(t *testing.T) {
	t.Parallel()

	s, path := openTest(t)
	seed(t, s)
	db := openPinsDB(t, path)
	ctx := context.Background()

	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	zero := time.Time{}
	const issuer = "CN=R11,O=Let's Encrypt,C=US"
	const spki = "aaaa"

	// The zero time is a legitimate (if ancient) timestamp: it stores, and a
	// later observation moves last_seen forward from it.
	if changed, _, err := s.ObserveCert(ctx, store.CertObservation{
		TargetID: "t1", Issuer: issuer, ChainLength: 2, IntermediateSPKI: spki,
	}, zero); err != nil || changed {
		t.Fatalf("zero-time baseline = (%v, %v)", changed, err)
	}
	first, last, ok := pinTimes(t, db, "t1", sha256Hex(t, issuer))
	if !ok || first != zero.UnixMilli() || last != zero.UnixMilli() {
		t.Fatalf("zero-time row = (%d, %d, %v)", first, last, ok)
	}
	if changed, _, err := s.ObserveCert(ctx, store.CertObservation{
		TargetID: "t1", Issuer: issuer, ChainLength: 2, IntermediateSPKI: spki,
	}, now); err != nil || changed {
		t.Fatalf("observation after zero-time baseline = (%v, %v)", changed, err)
	}
	first, last, ok = pinTimes(t, db, "t1", sha256Hex(t, issuer))
	if !ok || first != zero.UnixMilli() || last != now.UnixMilli() {
		t.Fatalf("row after refresh = (%d, %d, %v)", first, last, ok)
	}

	// A stored chain length of 0 is "not observed": the first real shape is
	// recorded silently, not flagged as a change, and it does not overwrite
	// the 0 baseline.
	other := "CN=GTS CA 1P5,O=Google Trust Services LLC,C=US"
	if changed, advisory, err := s.ObserveCert(ctx, store.CertObservation{
		TargetID: "t1", Issuer: other, // chainless: length 0 stored
	}, now); err != nil || !changed || advisory != "" {
		t.Fatalf("new issuer with no chain = (%v, %q, %v)", changed, advisory, err)
	}
	if changed, advisory, err := s.ObserveCert(ctx, store.CertObservation{
		TargetID: "t1", Issuer: other, ChainLength: 3, IntermediateSPKI: "bbbb",
	}, now.Add(time.Hour)); err != nil || changed || advisory != "" {
		t.Fatalf("first chain shape after 0 = (%v, %q, %v)", changed, advisory, err)
	}
	var storedChain int
	if err := db.QueryRow(`
		SELECT chain_len FROM cert_pin WHERE target_id = 't1' AND issuer_set = ?`,
		sha256Hex(t, other)).Scan(&storedChain); err != nil {
		t.Fatal(err)
	}
	if storedChain != 0 {
		t.Fatalf("stored chain length = %d, want the 0 baseline kept", storedChain)
	}

	// The first genuine shape change on a row with a learned chain is advisory
	// exactly once, then quiet.
	if changed, advisory, err := s.ObserveCert(ctx, store.CertObservation{
		TargetID: "t1", Issuer: issuer, ChainLength: 3, IntermediateSPKI: spki,
	}, now.Add(2*time.Hour)); err != nil || changed {
		t.Fatalf("chain change = (%v, %v)", changed, err)
	} else if !strings.Contains(advisory, "chain length changed from 2 to 3") {
		t.Fatalf("advisory = %q", advisory)
	}
	if changed, advisory, err := s.ObserveCert(ctx, store.CertObservation{
		TargetID: "t1", Issuer: issuer, ChainLength: 3, IntermediateSPKI: spki,
	}, now.Add(3*time.Hour)); err != nil || changed || advisory != "" {
		t.Fatalf("repeat of new shape = (%v, %q, %v)", changed, advisory, err)
	}
}
