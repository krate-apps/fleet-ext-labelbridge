package main

import (
	"testing"
	"time"
)

func TestParsePairsText(t *testing.T) {
	pairs := parsePairsText("local-rtorrent->gw-qbit\n# comment\n!local-rtorrent->gw-deluge\nbadline\na=>b\n")
	if len(pairs) != 3 {
		t.Fatalf("got %d pairs: %+v", len(pairs), pairs)
	}
	if !pairs[0].Enabled || pairs[0].From != "local-rtorrent" || pairs[0].To != "gw-qbit" {
		t.Fatalf("pair0 %+v", pairs[0])
	}
	if pairs[1].Enabled {
		t.Fatalf("expected disabled pair1")
	}
	en := enabledPairs(pairs)
	if len(en) != 2 {
		t.Fatalf("enabled=%d", len(en))
	}
}

func TestPlanPrimaryToOthers(t *testing.T) {
	by := map[string]torrentView{
		"local-rtorrent": {Hash: "ABC", Label: "tv", ClientID: "local-rtorrent"},
		"gw-qbit":        {Hash: "ABC", Label: "", ClientID: "gw-qbit"},
		"gw-deluge":      {Hash: "ABC", Label: "tv", ClientID: "gw-deluge"},
	}
	pairs := []pair{
		{From: "local-rtorrent", To: "gw-qbit", Enabled: true},
		{From: "local-rtorrent", To: "gw-deluge", Enabled: true},
		{From: "gw-qbit", To: "local-rtorrent", Enabled: true}, // ignored in primary mode
	}
	kindOf := func(id string) string {
		if id == "gw-qbit" {
			return "qbittorrent"
		}
		if id == "gw-deluge" {
			return "deluge"
		}
		return "rtorrent"
	}
	acts := planSync("ABC", by, nil, pairs, directionPrimaryToOthers, "local-rtorrent", kindOf)
	if len(acts) != 1 || acts[0].ClientID != "gw-qbit" || acts[0].Label != "tv" {
		t.Fatalf("acts=%+v", acts)
	}
}

func TestPlanLWW(t *testing.T) {
	now := time.Now().UTC()
	older := now.Add(-time.Minute).Format(time.RFC3339Nano)
	newer := now.Format(time.RFC3339Nano)
	by := map[string]torrentView{
		"local-rtorrent": {Hash: "ABC", Label: "old", ClientID: "local-rtorrent"},
		"gw-qbit":        {Hash: "ABC", Label: "new", ClientID: "gw-qbit"},
	}
	state := map[string]labelStamp{
		"ABC@local-rtorrent": {Label: "old", SeenAt: older},
		"ABC@gw-qbit":        {Label: "new", SeenAt: newer},
	}
	pairs := []pair{{From: "local-rtorrent", To: "gw-qbit", Enabled: true}}
	kindOf := func(string) string { return "qbittorrent" }
	acts := planSync("ABC", by, state, pairs, directionBidirectional, "local-rtorrent", kindOf)
	if len(acts) != 1 || acts[0].ClientID != "local-rtorrent" || acts[0].Label != "new" || acts[0].Reason != "lww" {
		t.Fatalf("acts=%+v", acts)
	}
}

func TestPlanSkipTransmission(t *testing.T) {
	by := map[string]torrentView{
		"local-rtorrent": {Hash: "ABC", Label: "tv", ClientID: "local-rtorrent"},
		"gw-trans":       {Hash: "ABC", Label: "", ClientID: "gw-trans"},
	}
	pairs := []pair{{From: "local-rtorrent", To: "gw-trans", Enabled: true}}
	kindOf := func(id string) string {
		if id == "gw-trans" {
			return "transmission"
		}
		return "rtorrent"
	}
	acts := planSync("ABC", by, nil, pairs, directionPrimaryToOthers, "local-rtorrent", kindOf)
	if len(acts) != 1 || !acts[0].Skip {
		t.Fatalf("expected skip: %+v", acts)
	}
}

func TestUpdateLabelState(t *testing.T) {
	now := time.Date(2026, 11, 12, 15, 0, 0, 0, time.UTC)
	prev := map[string]labelStamp{
		"ABC@local-rtorrent": {Label: "tv", SeenAt: "2026-11-12T14:00:00Z"},
	}
	views := []torrentView{
		{Hash: "ABC", ClientID: "local-rtorrent", Label: "tv"},
		{Hash: "ABC", ClientID: "gw-qbit", Label: "movies"},
	}
	next := updateLabelState(prev, views, now)
	if next["ABC@local-rtorrent"].SeenAt != "2026-11-12T14:00:00Z" {
		t.Fatalf("unchanged stamp rewritten: %+v", next["ABC@local-rtorrent"])
	}
	if next["ABC@gw-qbit"].Label != "movies" || next["ABC@gw-qbit"].SeenAt == "" {
		t.Fatalf("new stamp missing: %+v", next["ABC@gw-qbit"])
	}
	next2 := updateLabelState(next, []torrentView{{Hash: "ABC", ClientID: "gw-qbit", Label: "tv"}}, now.Add(time.Second))
	if next2["ABC@gw-qbit"].Label != "tv" || next2["ABC@gw-qbit"].SeenAt == next["ABC@gw-qbit"].SeenAt {
		t.Fatalf("label change should bump seenAt: %+v", next2["ABC@gw-qbit"])
	}
}

func TestEmptyLabelClear(t *testing.T) {
	by := map[string]torrentView{
		"local-rtorrent": {Hash: "ABC", Label: "", ClientID: "local-rtorrent"},
		"gw-qbit":        {Hash: "ABC", Label: "tv", ClientID: "gw-qbit"},
	}
	pairs := []pair{{From: "local-rtorrent", To: "gw-qbit", Enabled: true}}
	kindOf := func(string) string { return "qbittorrent" }
	acts := planSync("ABC", by, nil, pairs, directionPrimaryToOthers, "local-rtorrent", kindOf)
	if len(acts) != 1 || acts[0].Label != "" {
		t.Fatalf("expected clear label action: %+v", acts)
	}
}
