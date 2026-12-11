package web //nolint:testpackage // the size guard drives the unexported atlas builder and templates

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
)

// TestAtlasPageSizeBudget renders the signed-in /atlas document for the 1,000
// target fixture and keeps it under 2 MiB.
//
// The page is mostly repeated per-target markup: 1,000 treemap tiles, ~700
// board tiles, and one country tile per country. The map tile used to repeat
// the whole plain-text tooltip in both aria-label and title, and the tile
// templates carried most of their indentation into every row. This guard keeps
// either pattern from creeping back; it is deliberately looser than the
// current size so age strings and state durations can move a little.
func TestAtlasPageSizeBudget(t *testing.T) {
	const (
		fleet  = 1000
		budget = 2 << 20 // 2 MiB
	)

	mem := board.NewMemory(atlasBenchTargets(fleet)...)
	tmpl, err := loadTemplates()
	if err != nil {
		t.Fatalf("load templates: %v", err)
	}
	s := &server{
		deps: Deps{
			Source:  mem,
			Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
			Vantage: "local",
			Version: "test",
		},
		now:  time.Now,
		tmpl: tmpl,
	}

	view, err := s.buildAtlasView(context.Background(), boardParams{
		Group:   "sector",
		Density: densityComfortable,
	})
	if err != nil {
		t.Fatalf("build atlas view: %v", err)
	}
	// Populate the fields the signed-in handler adds, so the budget reflects
	// the real document rather than a bare view struct.
	view.Version = "test"
	view.Board.Version = "test"
	view.CSRF = "test-csrf"
	view.Board.CSRF = "test-csrf"

	var page bytes.Buffer
	if err := tmpl.ExecuteTemplate(&page, "atlas.html", view); err != nil {
		t.Fatalf("render atlas: %v", err)
	}

	body := page.String()
	if got := strings.Count(body, `data-testid="map-tile"`); got != fleet {
		t.Fatalf("rendered %d treemap tiles, want %d", got, fleet)
	}
	if got := page.Len(); got > budget {
		t.Fatalf("atlas page for %d targets is %d bytes, over the %d byte budget", fleet, got, budget)
	} else {
		t.Logf("atlas page for %d targets: %d bytes (budget %d)", fleet, got, budget)
	}
}
