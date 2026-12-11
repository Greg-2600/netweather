package selfcheck //nolint:testpackage // white-box test covers the unexported error wording helper

import (
	"context"
	"errors"
	"testing"
)

func TestErrText(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  error
		want string
	}{
		{name: "nil error has explicit wording", want: "no detail"},
		{name: "deadline is named", err: context.DeadlineExceeded, want: "deadline exceeded"},
		{name: "other errors keep their text", err: errors.New("connection refused"), want: "connection refused"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := errText(tc.err); got != tc.want {
				t.Fatalf("errText(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}
