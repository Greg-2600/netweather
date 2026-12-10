package board

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Greg-2600/netweather/internal/store"
)

// StoreSource adapts the SQLite store to the UI's read model. It is the
// production Source; Memory remains for tests and demos.
type StoreSource struct {
	Store   *store.Store
	Vantage string
	Changes *Broadcast
}

// Snapshot returns the board as the store sees it.
func (s *StoreSource) Snapshot(ctx context.Context) ([]Target, error) {
	rows, err := s.Store.TargetsWithState(ctx, s.Vantage)
	if err != nil {
		return nil, err
	}

	out := make([]Target, 0, len(rows))
	for _, r := range rows {
		out = append(out, targetFromRow(r))
	}
	return out, nil
}

// LookupTarget reads one enabled target with the same fields Snapshot exposes,
// so the icon and logo routes do not pay for the whole fleet.
func (s *StoreSource) LookupTarget(ctx context.Context, id string) (Target, bool, error) {
	row, err := s.Store.TargetByID(ctx, s.Vantage, id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return Target{}, false, nil
	case err != nil:
		return Target{}, false, err
	default:
		return targetFromRow(row), true, nil
	}
}

// StateSnapshot implements StateSource: it reads only the fields a live state
// delta carries. The SSE handler takes a fresh snapshot on every agent batch,
// so this path must not pay for the board's certificate, logo, DNS and detail
// joins once per connected client.
func (s *StoreSource) StateSnapshot(ctx context.Context) ([]StateTarget, error) {
	rows, err := s.Store.TargetStates(ctx, s.Vantage)
	if err != nil {
		return nil, err
	}

	out := make([]StateTarget, 0, len(rows))
	for _, r := range rows {
		out = append(out, StateTarget{
			ID:     r.ID,
			Host:   r.Host,
			Name:   r.Name,
			State:  r.State,
			Since:  r.Since,
			LastUp: r.LastUp,
			Probed: r.Probed,
		})
	}
	return out, nil
}

func targetFromRow(r store.TargetRow) Target {
	return Target{
		ID:                   r.ID,
		Name:                 r.Name,
		Host:                 r.Host,
		Class:                r.Class,
		Sector:               r.Sector,
		Country:              r.Country,
		State:                r.State,
		Since:                r.Since,
		LastUp:               r.LastUp,
		Stage:                r.Stage,
		ErrorClass:           r.ErrorClass,
		HTTPStatus:           r.HTTPStatus,
		Detail:               r.Detail,
		Port:                 r.Port,
		Probe:                r.Probe,
		Tier:                 r.Tier,
		IntervalS:            r.IntervalS,
		ASN:                  r.ASN,
		Prefix:               r.Prefix,
		CDN:                  r.CDN,
		ASCountry:            r.ASCountry,
		ASName:               r.ASName,
		IXNames:              r.IXNames,
		Measurability:        r.Measurability,
		StatusURL:            r.StatusURL,
		CertIssuer:           r.CertIssuer,
		CertNotAfter:         r.CertNotAfter,
		CertPinned:           r.CertPinned,
		CertChainLen:         r.CertChainLen,
		CertIntermediateSPKI: r.CertIntermediateSPKI,
		CertLeafFingerprint:  r.CertLeafFingerprint,
		DNSVerdict:           r.DNSVerdict,
		DNSConfidence:        r.DNSConfidence,
		DNSDetail:            r.DNSDetail,
		DNSAt:                r.DNSAt,
		HasLogo:              r.HasLogo,
	}
}

// Subscribe implements Watcher. Without a broadcaster the board still renders;
// it simply does not receive live deltas.
func (s *StoreSource) Subscribe() (<-chan struct{}, func()) {
	if s.Changes == nil {
		ch := make(chan struct{})
		return ch, func() { close(ch) }
	}
	return s.Changes.Subscribe()
}
