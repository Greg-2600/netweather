package web //nolint:testpackage // exercises the unexported age helpers

import (
	"testing"
	"time"
)

func TestFormatAge(t *testing.T) {
	t.Parallel()

	cases := []struct {
		d    time.Duration
		want string
	}{
		{-time.Second, "under 1m"},
		{0, "under 1m"},
		{59999 * time.Millisecond, "under 1m"},
		{time.Minute, "1m"},
		{3599 * time.Second, "59m"},
		{time.Hour, "1h 0m"},
		{3*time.Hour + 12*time.Minute, "3h 12m"},
		{24 * time.Hour, "1d 0h"},
		{200000 * time.Second, "2d 7h"},
	}
	for _, c := range cases {
		if got := formatAge(c.d); got != c.want {
			t.Errorf("formatAge(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

func TestNewAgeClampsFutureTimestamps(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	got := newAge(now.Add(time.Hour), now)
	if !got.Known || got.AgeMS != 0 || got.Ago != "under 1m" {
		t.Errorf("future timestamp = %+v, want a zero age, not a negative one", got)
	}
	if got := newAge(time.Time{}, now); !got.Show || got.Known {
		t.Errorf("zero time = %+v, want shown but not known", got)
	}
}
