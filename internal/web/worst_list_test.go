package web_test

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
	flagassets "github.com/Greg-2600/netweather/internal/web/flags"
	"golang.org/x/net/html"
)

func worstField(n *html.Node, class string) *html.Node {
	var found *html.Node
	eachHTMLNode(n, func(cur *html.Node) {
		if found == nil && cur.Type == html.ElementNode && atlasHasClass(cur, class) {
			found = cur
		}
	})
	return found
}

func TestWorstListRanksStartAtOneAndUsePlainReasons(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Add(-26 * time.Hour)
	m := board.NewMemory(
		board.Target{
			ID: "down", Name: "Government of South Africa", Host: "gov.za",
			Sector: "gov", Country: "ZA", State: board.StateDown,
			ErrorClass: "http_timeout", Since: now,
		},
		board.Target{
			ID: "degraded", Name: "University of Nairobi", Host: "uonbi.ac.ke",
			Sector: "education", Country: "KE", State: board.StateDegraded,
			ErrorClass: "tls_cert_untrusted", Since: now,
		},
		board.Target{
			ID: "svc-sfmta", Name: "San Francisco, CA hub — SFMTA transit", Host: "www.sfmta.com",
			Sector: "us/hub", State: board.StateBlocked,
			Detail: "challenge: header:cf-mitigated", Since: now,
		},
	)

	root := atlasHTML(t, "/atlas", m)
	rows := atlasNodes(root, "atlas-worst-row")
	if len(rows) != 3 {
		t.Fatalf("worst rows = %d, want 3", len(rows))
	}

	seen := map[string]bool{}
	for i, row := range rows {
		rank := worstField(row, "worst-rank")
		if rank == nil || nodeText(rank) != strconv.Itoa(i+1) {
			t.Fatalf("row %d rank = %q, want %d", i, nodeText(rank), i+1)
		}
		if len(atlasImages(row, "favicon-inline")) != 0 {
			t.Error("worst row still carries a generated favicon")
		}
		if len(atlasImages(row, "flag")) == 0 {
			t.Error("worst row has no flag")
		}
		pill := worstField(row, "worst-pill")
		detail := worstField(row, "worst-detail")
		duration := worstField(row, "worst-duration")
		label := worstField(row, "worst-duration-label")
		href := htmlAttr(row, "href")

		switch {
		case strings.HasSuffix(href, "/down"):
			seen["down"] = true
			if nodeText(pill) != "DOWN" || !atlasHasClass(pill, "state-down") {
				t.Errorf("down pill = %q class=%q", nodeText(pill), htmlAttr(pill, "class"))
			}
			if nodeText(detail) != "Request timed out" || htmlAttr(detail, "title") != "http_timeout" {
				t.Errorf("down reason = %q title=%q", nodeText(detail), htmlAttr(detail, "title"))
			}
			if nodeText(label) != "down for" || !strings.HasPrefix(nodeText(duration), "down for ") {
				t.Errorf("down duration = %q", nodeText(duration))
			}
		case strings.HasSuffix(href, "/degraded"):
			seen["degraded"] = true
			if nodeText(pill) != "DEGRADED" || !atlasHasClass(pill, "state-degraded") {
				t.Errorf("degraded pill = %q class=%q", nodeText(pill), htmlAttr(pill, "class"))
			}
			if nodeText(detail) != "Certificate not trusted" || htmlAttr(detail, "title") != "tls_cert_untrusted" {
				t.Errorf("degraded reason = %q title=%q", nodeText(detail), htmlAttr(detail, "title"))
			}
			if nodeText(label) != "degraded for" {
				t.Errorf("degraded duration = %q", nodeText(duration))
			}
		case strings.HasSuffix(href, "/svc-sfmta"):
			seen["svc-sfmta"] = true
			if nodeText(pill) != "BOT CHALLENGE" || !atlasHasClass(pill, "state-blocked") {
				t.Errorf("challenge pill = %q class=%q", nodeText(pill), htmlAttr(pill, "class"))
			}
			if nodeText(detail) != "Bot check page returned" {
				t.Errorf("challenge reason = %q, want the bot-check wording", nodeText(detail))
			}
			if nodeText(label) != "blocked for" {
				t.Errorf("challenge duration = %q", nodeText(duration))
			}
			if got := htmlAttr(atlasImages(row, "flag")[0], "src"); got != "/flag/us-ca.svg" {
				t.Errorf("SF hub flag = %q, want /flag/us-ca.svg", got)
			}
		}
	}
	for _, id := range []string{"down", "degraded", "svc-sfmta"} {
		if !seen[id] {
			t.Errorf("worst list did not render %s", id)
		}
	}

	// The legacy map page uses the same list and the same 1-based rank.
	mapRows := atlasNodes(atlasHTML(t, "/map", m), "worst-row")
	if len(mapRows) != 3 {
		t.Fatalf("map worst rows = %d, want 3", len(mapRows))
	}
	for i, row := range mapRows {
		if got := nodeText(worstField(row, "worst-rank")); got != strconv.Itoa(i+1) {
			t.Errorf("map worst rank %d = %q", i, got)
		}
	}
}

func TestAllUSStateFlagsAreEmbeddedAndServed(t *testing.T) {
	t.Parallel()

	stateCodes := make([]string, 0, 51)
	for _, code := range flagassets.Codes() {
		if strings.HasPrefix(code, "us-") {
			stateCodes = append(stateCodes, code)
		}
	}
	if len(stateCodes) != 51 {
		t.Fatalf("embedded US state flags = %d, want 51", len(stateCodes))
	}
	want := map[string]bool{"us-ca": false, "us-dc": false, "us-wy": false}
	for _, code := range stateCodes {
		if _, ok := want[code]; ok {
			want[code] = true
		}
	}
	for code, found := range want {
		if !found {
			t.Errorf("%s is not embedded", code)
		}
	}

	ts := newServer(t, testToken, fixture())
	for _, code := range stateCodes {
		resp, err := http.Get(ts.URL + "/flag/" + code + ".svg") //nolint:bodyclose // body() closes it
		if err != nil {
			t.Fatal(err)
		}
		page := body(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET /flag/%s.svg status = %d", code, resp.StatusCode)
		}
		if !strings.Contains(page, "<svg") {
			t.Errorf("/flag/%s.svg is not an SVG", code)
		}
	}
}

func TestTargetPageAndBoardShowUSStateFlag(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(board.Target{
		ID: "svc-sfmta", Name: "San Francisco, CA hub — SFMTA transit", Host: "www.sfmta.com",
		Sector: "us/hub", State: board.StateDown, ErrorClass: "http_timeout",
	})

	targetPage := flagGet(t, "/targets/svc-sfmta", m)
	for _, want := range []string{
		`data-testid="target-flag"`, `src="/flag/us-ca.svg"`, `>CA</span>`,
	} {
		if !strings.Contains(targetPage, want) {
			t.Errorf("target page missing %q", want)
		}
	}

	boardPage := flagGet(t, "/", m)
	for _, want := range []string{
		`data-testid="tile-flag"`, `src="/flag/us-ca.svg"`, `>CA</span>`,
	} {
		if !strings.Contains(boardPage, want) {
			t.Errorf("board tile missing %q", want)
		}
	}
}

func TestHubCityBlockHeadersShowStateFlags(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{
			ID: "svc-b", Name: "Boston, MA hub — city portal", Host: "bos.example",
			Sector: "us/hub", State: board.StateDown, ErrorClass: "http_timeout",
		},
		board.Target{
			ID: "svc-c", Name: "Austin, TX hub — city portal", Host: "aus.example",
			Sector: "us/hub", State: board.StateUp,
		},
	)
	for _, tc := range []struct{ path, hubID string }{
		{"/hubs", `data-testid="hub"`},
		{"/atlas", `data-testid="atlas-hub"`},
	} {
		page := flagGet(t, tc.path, m)
		for _, want := range []string{
			tc.hubID, `src="/flag/us-ma.svg"`, `src="/flag/us-tx.svg"`,
		} {
			if !strings.Contains(page, want) {
				t.Errorf("%s page missing %q", tc.path, want)
			}
		}
	}
}
