package store //nolint:testpackage // drives the unexported reader and a faulting SQL driver

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
)

// corridorFaultConnector runs CorridorStatus against a driver that yields one
// row and then fails, which is how a real read error arrives: after the query
// has started and some rows have been scanned.
type corridorFaultConnector struct {
	failIn string
}

func (c corridorFaultConnector) Connect(context.Context) (driver.Conn, error) {
	return corridorFaultConn(c), nil
}

func (c corridorFaultConnector) Driver() driver.Driver { return corridorFaultDriver{} }

type corridorFaultDriver struct{}

func (corridorFaultDriver) Open(string) (driver.Conn, error) {
	return corridorFaultConn{}, nil
}

type corridorFaultConn struct {
	failIn string
}

func (c corridorFaultConn) Prepare(query string) (driver.Stmt, error) {
	return corridorFaultStmt{query: query, failIn: c.failIn}, nil
}

func (corridorFaultConn) Close() error { return nil }

func (corridorFaultConn) Begin() (driver.Tx, error) {
	return nil, errors.New("transactions are not used by this test")
}

type corridorFaultStmt struct {
	query  string
	failIn string
}

func (corridorFaultStmt) Close() error  { return nil }
func (corridorFaultStmt) NumInput() int { return -1 }

func (corridorFaultStmt) Exec([]driver.Value) (driver.Result, error) {
	return nil, errors.New("exec is not used by this test")
}

func (s corridorFaultStmt) Query([]driver.Value) (driver.Rows, error) {
	return newCorridorFaultRows(s.query, s.failIn), nil
}

type corridorFaultRows struct {
	columns []string
	step    int
	fail    bool
}

func newCorridorFaultRows(query, failIn string) *corridorFaultRows {
	r := &corridorFaultRows{}
	switch {
	case strings.Contains(query, "FROM corridor_sample"):
		r.columns = []string{
			"corridor_id", "ts", "rtt_ms", "loss", "ok",
			"vantage", "series", "near_ms", "far_ms",
		}
		r.fail = strings.Contains(failIn, "sample")
	case strings.Contains(query, "FROM corridor_event"):
		r.columns = []string{
			"id", "corridor_id", "kind", "started_at", "ended_at", "detail", "trace",
		}
		r.fail = strings.Contains(failIn, "event")
	default:
		r.columns = []string{"id", "from_label", "to_label"}
	}
	return r
}

func (r *corridorFaultRows) Columns() []string { return r.columns }
func (r *corridorFaultRows) Close() error      { return nil }

func (r *corridorFaultRows) Next(dest []driver.Value) error {
	if r.step > 0 {
		if r.fail && r.step == 1 {
			r.step++
			return errors.New("simulated mid-iteration read failure")
		}
		return io.EOF
	}
	r.step++

	switch len(dest) {
	case 3: // corridor
		dest[0], dest[1], dest[2] = "cor1", "from", "to"
	case 7: // corridor_event
		dest[0], dest[1], dest[2] = "ev1", "cor1", "step"
		dest[3], dest[4] = int64(1_700_000_000_000), int64(0)
		dest[5], dest[6] = "detail", ""
	case 9: // corridor_sample
		dest[0], dest[1] = "cor1", int64(1_700_000_000_000)
		dest[2], dest[3], dest[4] = 10.0, 0.0, int64(1)
		dest[5], dest[6] = "direct", "series"
		dest[7], dest[8] = 5.0, 5.0
	default:
		return errors.New("unexpected column count")
	}
	return nil
}

// TestCorridorStatusReportsRowsError is the regression: a driver failure after
// the first row used to end the loop silently, so CorridorStatus returned a
// partial status with a nil error and the page could show a corridor with no
// sample or no open event even though the read had failed.
func TestCorridorStatusReportsRowsError(t *testing.T) {
	for _, failIn := range []string{"corridor_sample", "corridor_event"} {
		t.Run(failIn, func(t *testing.T) {
			db := sql.OpenDB(corridorFaultConnector{failIn: failIn})
			t.Cleanup(func() { _ = db.Close() })
			s := &Store{reader: db}

			status, err := s.CorridorStatus(context.Background())
			if err == nil {
				t.Fatalf("CorridorStatus returned %d status rows and no error; a mid-iteration read failure was swallowed", len(status))
			}
			if !strings.Contains(err.Error(), "corridor") {
				t.Fatalf("CorridorStatus error = %v, want a corridor read error", err)
			}
		})
	}
}
