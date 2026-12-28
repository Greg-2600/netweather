package api //nolint:testpackage // white-box tests cover the replay ring

import (
	"strings"
	"sync"
	"testing"
)

func TestEventLogAssignsOpaqueIDs(t *testing.T) {
	t.Parallel()

	log := newEventLog(4)
	first := log.append("state", []byte(`{"n":1}`))

	id := log.id(first.seq)
	if !strings.Contains(id, ":") {
		t.Fatalf("id = %q, want an epoch-prefixed id", id)
	}
	seq, ok := log.parseID(id)
	if !ok || seq != first.seq {
		t.Fatalf("parseID(%q) = %d, %v", id, seq, ok)
	}

	// An id from another process must not resume: the sequence number would
	// point at unrelated history.
	other := newEventLog(4)
	if _, ok := log.parseID(other.id(1)); ok {
		t.Fatal("an id from another epoch was accepted")
	}
	for _, bad := range []string{"", "nonsense", log.epoch + ":", log.epoch + ":x", log.epoch + ":-1"} {
		if _, ok := log.parseID(bad); ok {
			t.Errorf("parseID(%q) accepted a malformed id", bad)
		}
	}
	if _, ok := log.parseID(other.id(-5)); ok {
		t.Fatal("a negative sequence was accepted")
	}
}

func TestEventLogResumesWhatItCan(t *testing.T) {
	t.Parallel()

	log := newEventLog(4)
	first := log.append("state", []byte(`{"n":1}`))
	second := log.append("state", []byte(`{"n":2}`))
	third := log.append("incident", []byte(`{"n":3}`))

	// A client that is current gets nothing to replay.
	backlog, ch, ok, cancel := log.resume(log.id(third.seq))
	if !ok || len(backlog) != 0 {
		t.Fatalf("resume(current) = %+v, %v", backlog, ok)
	}
	cancel()
	if ch == nil {
		t.Fatal("a resumed client got no live channel")
	}

	// One behind gets exactly the missed event.
	backlog, _, ok, cancel = log.resume(log.id(second.seq))
	if !ok || len(backlog) != 1 || backlog[0].seq != third.seq {
		t.Fatalf("resume(second) = %+v, %v", backlog, ok)
	}
	cancel()

	// Two behind gets both.
	backlog, _, ok, cancel = log.resume(log.id(first.seq))
	if !ok || len(backlog) != 2 {
		t.Fatalf("resume(first) = %+v, %v", backlog, ok)
	}
	cancel()

	// A gap older than the ring is not bridged; the caller must snapshot.
	log.append("state", []byte(`{"n":4}`))
	log.append("state", []byte(`{"n":5}`))
	if _, _, ok, _ := log.resume(log.id(0)); ok {
		t.Fatal("a gap older than the ring was replayed")
	}

	// An unknown id is never replayable.
	if _, _, ok, _ := log.resume("garbage"); ok {
		t.Fatal("a garbage id was replayed")
	}
}

func TestEventLogEmptyIsCurrent(t *testing.T) {
	t.Parallel()

	log := newEventLog(2)
	backlog, _, ok, cancel := log.resume(log.id(0))
	if !ok || len(backlog) != 0 {
		t.Fatalf("empty log resume = %+v, %v", backlog, ok)
	}
	cancel()

	if got := log.current(); got != 0 {
		t.Fatalf("current = %d, want 0 before any event", got)
	}
}

func TestEventLogClosesASlowSubscriber(t *testing.T) {
	t.Parallel()

	log := newEventLog(256)
	backlog, ch, cancel := log.attach(log.current())
	defer cancel()
	if len(backlog) != 0 {
		t.Fatalf("backlog = %+v", backlog)
	}

	// The subscriber buffer is 64; the 65th event must close it rather than
	// silently drop a delta and leave the client diverged.
	for i := 0; i < 70; i++ {
		log.append("state", []byte(`{"n":1}`))
	}

	count := 0
	for range ch {
		count++
	}
	if count == 0 {
		t.Fatal("no event reached the subscriber before it was closed")
	}
	if count >= 70 {
		t.Fatalf("subscriber received %d events; a slow one was never closed", count)
	}
}

func TestEventLogEmptyLogQueries(t *testing.T) {
	t.Parallel()

	log := newEventLog(2)

	// Attaching to an empty log yields no backlog but a live channel that
	// receives everything appended after the attach point.
	backlog, ch, cancel := log.attach(log.current())
	defer cancel()
	if len(backlog) != 0 {
		t.Fatalf("backlog on empty log = %+v, want none", backlog)
	}

	entry := log.append("state", []byte(`{"n":1}`))
	select {
	case got := <-ch:
		if got.seq != entry.seq {
			t.Fatalf("subscriber got seq %d, want %d", got.seq, entry.seq)
		}
	default:
		t.Fatal("event appended after attach did not reach the subscriber")
	}

	// A client that attaches before the first event still sees it in the
	// backlog: the empty-log window does not swallow history.
	backlog, ch2, cancel2 := log.attach(entry.seq - 1)
	cancel2()
	if len(backlog) != 1 || backlog[0].seq != entry.seq {
		t.Fatalf("backlog after first append = %+v, want just %d", backlog, entry.seq)
	}
	if ch2 == nil {
		t.Fatal("a client attaching after the first event got no live channel")
	}
}

func TestEventLogRingWraparound(t *testing.T) {
	t.Parallel()

	const capacity = 4
	log := newEventLog(capacity)
	var last logEntry
	for i := 1; i <= 10; i++ {
		last = log.append("state", []byte{byte(i)})
	}

	if got := log.current(); got != 10 {
		t.Fatalf("current = %d, want 10", got)
	}

	// The ring keeps exactly the newest `capacity` entries: seqs 7..10.
	// Attaching at oldest-1 bridges the whole remaining ring.
	backlog, _, cancel := log.attach(6)
	defer cancel()
	if len(backlog) != capacity {
		t.Fatalf("backlog after wraparound = %d entries, want %d", len(backlog), capacity)
	}
	for i, entry := range backlog {
		if want := int64(7 + i); entry.seq != want {
			t.Fatalf("backlog[%d].seq = %d, want %d", i, entry.seq, want)
		}
		if entry.data[0] != byte(7+i) {
			t.Fatalf("backlog[%d].data = %v, payload was corrupted by the wrap", i, entry.data)
		}
	}

	// A client whose position was evicted cannot be bridged; the handler must
	// send a fresh snapshot instead of a partial history.
	if _, _, ok, _ := log.resume(log.id(5)); ok {
		t.Fatal("resume from an evicted sequence was bridged")
	}

	// A client inside the ring still resumes with exactly what it missed.
	backlog, _, ok, cancel := log.resume(log.id(8))
	cancel()
	if !ok || len(backlog) != 2 || backlog[0].seq != 9 || backlog[1].seq != 10 {
		t.Fatalf("resume(8) = %+v, %v", backlog, ok)
	}

	// The newest entry survives the wraparound intact.
	if len(last.data) != 1 || last.data[0] != 10 {
		t.Fatalf("newest entry data = %v, want [10]", last.data)
	}
}

func TestEventLogCapacityLimits(t *testing.T) {
	t.Parallel()

	// A non-positive limit means "use the default window".
	for _, limit := range []int{0, -1} {
		log := newEventLog(limit)
		if log.max != DefaultEventLogSize {
			t.Fatalf("newEventLog(%d).max = %d, want %d", limit, log.max, DefaultEventLogSize)
		}
	}

	// The default window is enforced: one entry past the default capacity
	// evicts the oldest, and a client beyond the window cannot be bridged.
	log := newEventLog(0)
	for i := 1; i <= DefaultEventLogSize+1; i++ {
		log.append("state", []byte(`{}`))
	}
	if got := log.current(); got != int64(DefaultEventLogSize+1) {
		t.Fatalf("current = %d, want %d", got, DefaultEventLogSize+1)
	}
	if _, _, ok, _ := log.resume(log.id(0)); ok {
		t.Fatal("resume beyond the default window was bridged")
	}
	backlog, _, cancel := log.attach(log.current() - DefaultEventLogSize)
	defer cancel()
	if len(backlog) != DefaultEventLogSize {
		t.Fatalf("backlog = %d entries, want the full default window of %d", len(backlog), DefaultEventLogSize)
	}

	// A limit larger than the number of events behaves like an unbounded log:
	// nothing is evicted and the full history resumes from the start.
	big := newEventLog(DefaultEventLogSize * 4)
	for i := 1; i <= 10; i++ {
		big.append("state", []byte(`{}`))
	}
	backlog, _, ok, cancel := big.resume(big.id(0))
	cancel()
	if !ok || len(backlog) != 10 {
		t.Fatalf("resume on an oversized log = %d entries, %v", len(backlog), ok)
	}
}

func TestEventLogConcurrentAppends(t *testing.T) {
	t.Parallel()

	const (
		writers  = 8
		perWrite = 50
		capacity = 64
	)
	log := newEventLog(capacity)
	total := writers * perWrite

	var wg sync.WaitGroup
	seqs := make([][]int64, writers)
	for w := range writers {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			mine := make([]int64, 0, perWrite)
			for range perWrite {
				mine = append(mine, log.append("state", []byte(`{}`)).seq)
			}
			seqs[w] = mine
		}(w)
	}
	// Concurrent readers exercise the same lock; they must never observe a
	// sequence count outside the valid range.
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				if got := log.current(); got < 0 || got > int64(total) {
					t.Errorf("current = %d during appends, want 0..%d", got, total)
					return
				}
			}
		}()
	}
	wg.Wait()

	if got := log.current(); got != int64(total) {
		t.Fatalf("current = %d, want %d", got, total)
	}

	// Every append got a unique sequence and the sequences are exactly
	// 1..total, even though the ring wrapped around many times.
	seen := make(map[int64]bool, total)
	for w, mine := range seqs {
		if len(mine) != perWrite {
			t.Fatalf("writer %d recorded %d entries, want %d", w, len(mine), perWrite)
		}
		for _, seq := range mine {
			if seen[seq] {
				t.Fatalf("sequence %d was assigned twice", seq)
			}
			seen[seq] = true
		}
	}
	for seq := int64(1); seq <= int64(total); seq++ {
		if !seen[seq] {
			t.Fatalf("sequence %d was never assigned", seq)
		}
	}

	// The ring is still bounded after the storm.
	backlog, _, cancel := log.attach(log.current() - capacity)
	defer cancel()
	if len(backlog) != capacity {
		t.Fatalf("backlog = %d entries, want %d after wraparound", len(backlog), capacity)
	}
}
