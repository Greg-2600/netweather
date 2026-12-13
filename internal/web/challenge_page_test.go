package web_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Greg-2600/netweather/internal/board"
)

func TestTargetPageExplainsABotChallenge(t *testing.T) {
	t.Parallel()

	m := board.NewMemory(
		board.Target{
			ID: "wall", Name: "San Francisco, CA hub — city portal", Host: "www.sf.gov",
			State: board.StateBlocked, HTTPStatus: 202,
			Detail: "challenge: header:x-amzn-waf-action",
			Since:  time.Date(2026, 12, 1, 23, 12, 32, 0, time.UTC),
		},
		board.Target{
			ID: "plain", Name: "Plain wall", Host: "wall.example",
			State: board.StateBlocked, HTTPStatus: 403, Detail: "forbidden (403)",
			Since: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC),
		},
	)
	ts := newServer(t, testToken, m)
	client, _ := newClient(t)
	login(t, ts, client, testToken)

	resp, err := client.Get(ts.URL + "/targets/wall") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	for _, want := range []string{
		`data-testid="target-challenge-note"`,
		"Bot challenge (AWS WAF)",
		"since 2026-12-01 23:12 UTC",
		"x-amzn-waf-action",
		"not an outage",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("challenge page missing %q:\n%s", want, page)
		}
	}

	resp, err = client.Get(ts.URL + "/targets/plain") //nolint:bodyclose // body() closes it
	if err != nil {
		t.Fatal(err)
	}
	plain := body(t, resp)
	if strings.Contains(plain, `data-testid="target-challenge-note"`) {
		t.Fatal("a plain blocked target got a bot-challenge explanation")
	}
	if !strings.Contains(plain, ">Blocked<") {
		t.Fatal("a plain blocked target was relabeled")
	}
}
