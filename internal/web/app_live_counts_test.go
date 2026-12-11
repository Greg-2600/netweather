package web_test

import (
	"os"
	"strings"
	"testing"
)

// TestLiveDeltasAdjustCountsInsteadOfRescanningTiles pins the Atlas live-update
// path. A 1,000-target board used to rebuild the whole state summary from every
// tile for each SSE delta, so a batch that changed the fleet cost O(targets²).
// The script must index the tiles and summary chips once per rendered board,
// then move one counter per state when a delta arrives.
func TestLiveDeltasAdjustCountsInsteadOfRescanningTiles(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)

	index := appFunction(t, js, "indexTiles")
	for _, want := range []string{
		`querySelectorAll('[data-testid="tile"]')`,
		"counts.clear()",
		"for (const el of tiles.values()) addCount(tileState(el), 1)",
		`querySelectorAll("[data-count-state], [data-live-count-state]")`,
		"chips = []",
	} {
		if !strings.Contains(index, want) {
			t.Errorf("indexTiles no longer builds the cached counts and chips: missing %q", want)
		}
	}

	recount := appFunction(t, js, "recount")
	for _, gone := range []string{"tiles", "querySelectorAll"} {
		if strings.Contains(recount, gone) {
			t.Errorf("recount still scans the document for %q on every delta", gone)
		}
	}
	for _, want := range []string{"counts.get(chip.key)", "chip.count.textContent", "chip.el.hidden"} {
		if !strings.Contains(recount, want) {
			t.Errorf("recount does not update the cached counts/chips: missing %q", want)
		}
	}

	apply := appFunction(t, js, "applyState")
	for _, want := range []string{
		"const before = tileState(el)",
		"const after = tileState(el)",
		"addCount(before, -1)",
		"addCount(after, 1)",
	} {
		if !strings.Contains(apply, want) {
			t.Errorf("applyState no longer adjusts the state counters: missing %q", want)
		}
	}

	if got := strings.Count(js, `querySelectorAll('[data-testid="tile"]')`); got != 1 {
		t.Errorf("app.js scans tiles %d times; want one index per rendered board", got)
	}
	if got := strings.Count(js, `querySelectorAll("[data-count-state], [data-live-count-state]")`); got != 1 {
		t.Errorf("app.js scans summary chips %d times; want one index per rendered board", got)
	}
}

// appFunction returns the body of a top-level function in the static script,
// stopping at its two-space-indented closing brace.
func appFunction(t *testing.T, js, name string) string {
	t.Helper()
	start := strings.Index(js, "function "+name+"(")
	if start < 0 {
		t.Fatalf("app.js has no function %s", name)
	}
	rest := js[start:]
	end := strings.Index(rest, "\n  }")
	if end < 0 {
		t.Fatalf("app.js function %s has no two-space closing brace", name)
	}
	return rest[:end]
}
