package agent

import "testing"

func TestMonitorPathReasonTable(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		resolve   bool
		reference bool
		want      string
	}{
		{
			name: "both failing checks are named", resolve: true, reference: true,
			want: "resolve check and reference guard",
		},
		{
			name: "a resolve failure alone is named", resolve: true,
			want: "resolve check",
		},
		{
			name: "a reference failure alone is named", reference: true,
			want: "reference guard",
		},
		{
			name: "no failure has no reason",
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := monitorPathReason(tc.resolve, tc.reference); got != tc.want {
				t.Fatalf("monitorPathReason(%t, %t) = %q, want %q", tc.resolve, tc.reference, got, tc.want)
			}
		})
	}
}
