package state_test

import (
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/state"
)

// The zero value and unrecognized values must degrade to the Unknown
// vocabulary rather than panicking or returning empty strings: state arrives
// from SQLite and SSE, where old rows or new builds can disagree.
func TestEmptyAndUnknownStates(t *testing.T) {
	t.Parallel()

	tests := []state.State{
		state.State(""),
		state.State("UP"),
		state.State("Up"),
		state.State("unknown "),
		state.State(" not-a-state "),
	}

	for _, s := range tests {
		if got := s.Text(); got != "Unknown" {
			t.Errorf("%q.Text() = %q, want %q", s, got, "Unknown")
		}
		if got := s.Glyph(); got != "?" {
			t.Errorf("%q.Glyph() = %q, want %q", s, got, "?")
		}
		want := "state-" + string(s)
		if got := s.CSSClass(); got != want {
			t.Errorf("%q.CSSClass() = %q, want %q", s, got, want)
		}
	}
}

// Unknown values must render identically to the Unknown state so the default
// arms of Text and Glyph stay consistent with the declared vocabulary.
func TestUnknownStatesMatchUnknownState(t *testing.T) {
	t.Parallel()

	odd := state.State("brand-new-state")
	if odd.Text() != state.Unknown.Text() {
		t.Errorf("%q.Text() = %q, want %q", odd, odd.Text(), state.Unknown.Text())
	}
	if odd.Glyph() != state.Unknown.Glyph() {
		t.Errorf("%q.Glyph() = %q, want %q", odd, odd.Glyph(), state.Unknown.Glyph())
	}
}

// Every declared state needs a distinct human label, the same way each needs
// a distinct glyph: two states sharing a label would be indistinguishable to
// screen readers and in exported text.
func TestLabelsAreDistinct(t *testing.T) {
	t.Parallel()

	all := []state.State{
		state.Up, state.UpReachability, state.Degraded, state.Down,
		state.Blocked, state.ConfigError, state.Unmeasurable, state.Unknown,
	}

	seen := make(map[string]state.State, len(all))
	for _, s := range all {
		text := s.Text()
		if strings.TrimSpace(text) == "" {
			t.Errorf("%q has no label", s)
			continue
		}
		if other, dup := seen[text]; dup {
			t.Errorf("%q and %q share label %q", s, other, text)
		}
		seen[text] = s
	}
}

// CSSClass must always be the "state-" prefix plus the raw value, including
// for the zero value and unrecognized values, so the stylesheet class name
// can be derived from any persisted string without a lookup table.
func TestCSSClassAlwaysDerivedFromRawValue(t *testing.T) {
	t.Parallel()

	all := append([]state.State{state.State("")},
		state.Up, state.UpReachability, state.Degraded, state.Down,
		state.Blocked, state.ConfigError, state.Unmeasurable, state.Unknown,
		state.State("something-new"))

	for _, s := range all {
		got := s.CSSClass()
		if !strings.HasPrefix(got, "state-") {
			t.Errorf("%q.CSSClass() = %q, missing prefix", s, got)
		}
		if strings.TrimPrefix(got, "state-") != string(s) {
			t.Errorf("%q.CSSClass() = %q, suffix is not the raw value", s, got)
		}
	}
}
