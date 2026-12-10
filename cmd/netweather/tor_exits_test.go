package main

import (
	"context"
	"testing"

	"github.com/Greg-2600/netweather/internal/store"
)

type stubTorExits []store.TorExit

func (s stubTorExits) TorExits(context.Context) ([]store.TorExit, error) { return s, nil }

func TestConfiguredTorExitsHidesVantagesThatAreNotConfigured(t *testing.T) {
	t.Parallel()

	r := configuredTorExits{
		src: stubTorExits{{VantageID: "tor-de", Country: "DE"}, {VantageID: "tor-old", Country: "OL"}},
		ids: map[string]bool{"tor-de": true},
	}
	got, err := r.TorExits(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].VantageID != "tor-de" {
		t.Fatalf("exits = %+v, want only tor-de", got)
	}
}
