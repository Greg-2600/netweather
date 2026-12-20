package feeds_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/feeds"
	"github.com/Greg-2600/netweather/internal/store"
)

// leakConn feeds valid frames as fast as the reader asks for them. Its Close is
// deliberately a no-op: the test wants to prove the reader stops because the
// run ended, not because closing the socket happened to unblock it.
type leakConn struct {
	frame []byte
	reads atomic.Int32
}

func (c *leakConn) Read(p []byte) (int, error) {
	c.reads.Add(1)
	return copy(p, c.frame), nil
}

func (c *leakConn) Write(p []byte) (int, error) { return len(p), nil }
func (c *leakConn) Close() error                { return nil }

// blockingSink holds the first flush in progress so the reader has time to fill
// the frame queue and block on the send. failed is closed once StreamLoop has
// recorded the disconnect, which is after the run returned.
type blockingSink struct {
	started chan struct{}
	release chan error
	failed  chan struct{}
	once    sync.Once
}

func (s *blockingSink) UpsertExternalEvents(ctx context.Context, _ []store.ExternalEvent) error {
	s.once.Do(func() { close(s.started) })
	select {
	case err := <-s.release:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *blockingSink) RecordFeedSuccess(context.Context, string, time.Time) error { return nil }

func (s *blockingSink) RecordFeedFailure(context.Context, string, string, time.Time) error {
	select {
	case <-s.failed:
	default:
		close(s.failed)
	}
	return nil
}

func (s *blockingSink) SetFeedNextPoll(context.Context, string, time.Time) error { return nil }

// TestRISLiveWSReaderStopsWhenRunReturns is the regression test for the reader
// goroutine leaking when one connection's run returns while the frame queue is
// full. Before the fix the goroutine stayed blocked sending on frames until the
// process-wide context ended, so a reconnect accumulated one reader per lost
// connection.
func TestRISLiveWSReaderStopsWhenRunReturns(t *testing.T) {
	frame := []byte(`{"type":"ris_message","data":{"type":"UPDATE","host":"rrc00","id":"u1","timestamp":1763000000.25,"peer":"192.0.2.1","peer_asn":"64496","path":[15169,3356],"announcements":[{"next_hop":"192.0.2.1","prefixes":["198.51.100.0/24"]}]}}`)
	conn := &leakConn{frame: frame}
	sink := &blockingSink{
		started: make(chan struct{}),
		release: make(chan error, 1),
		failed:  make(chan struct{}),
	}

	stream := feeds.NewRISLiveWS(sink, []int{15169})
	stream.FlushEvery = time.Millisecond
	// Keep the stream in its backoff after the failed run; the test is about the
	// previous reader, not a second connection.
	stream.ReconnectBase = time.Hour
	stream.ReconnectMax = time.Hour
	stream.Dial = func(context.Context, string) (feeds.WSConn, error) { return conn, nil }

	ctx, cancel := context.WithCancel(context.Background())
	loopDone := make(chan struct{})
	go func() {
		feeds.StreamLoop(ctx, stream, slog.New(slog.NewTextHandler(io.Discard, nil)))
		close(loopDone)
	}()
	t.Cleanup(func() {
		cancel()
		<-loopDone
	})

	select {
	case <-sink.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the stream never reached the sink flush")
	}

	// The queue holds eight frames. Once nine reads have happened the reader is
	// blocked on the send rather than on the socket, which is the state the bug
	// left behind.
	deadline := time.Now().Add(2 * time.Second)
	for conn.reads.Load() < 9 {
		if time.Now().After(deadline) {
			t.Fatalf("reader only read %d frames; it never filled the queue", conn.reads.Load())
		}
		time.Sleep(time.Millisecond)
	}

	sink.release <- errors.New("stop the run")
	select {
	case <-sink.failed:
	case <-time.After(2 * time.Second):
		t.Fatal("StreamLoop did not record the failed run")
	}

	// A correct implementation has closed the reader by now; the old one is
	// still parked on the full frame queue. Look for it in the full stack dump.
	deadline = time.Now().Add(2 * time.Second)
	for {
		if !goroutineRunning("RISLiveWS).runOnce.func") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("reader goroutine still blocked after the run returned")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func goroutineRunning(name string) bool {
	buf := make([]byte, 4<<20)
	n := runtime.Stack(buf, true)
	return strings.Contains(string(buf[:n]), name)
}
