package main

import (
	"testing"
	"time"
)

func TestBuildSyncStatus_success(t *testing.T) {
	st := settings{
		Direction:       directionBidirectional,
		PrimaryClientID: "local-rtorrent",
		Pairs: []pair{
			{From: "local-rtorrent", To: "gw-qbit", Enabled: true},
			{From: "local-rtorrent", To: "gw-trans", Enabled: true},
		},
	}
	kindOf := func(id string) string {
		switch id {
		case "gw-qbit":
			return "qbittorrent"
		case "gw-trans":
			return "transmission"
		default:
			return "rtorrent"
		}
	}
	log := []logEntry{
		{Hash: "ABC", ClientID: "local-rtorrent", Label: "tv", Reason: "lww"},
		{Hash: "DEF", ClientID: "gw-trans", Skipped: true, Error: "transmission write unsupported", Reason: "skip-transmission"},
		{Hash: "GHI", ClientID: "gw-qbit", Error: "boom", Reason: "primaryToOthers"},
	}
	status := buildSyncStatus(st, time.Now().UTC(), 1, 1, 1, 3, log, kindOf)
	if len(status.Pairs) != 2 {
		t.Fatalf("pairs=%d", len(status.Pairs))
	}
	var qbit, trans *pairStatus
	for i := range status.Pairs {
		if status.Pairs[i].To == "gw-qbit" {
			qbit = &status.Pairs[i]
		}
		if status.Pairs[i].To == "gw-trans" {
			trans = &status.Pairs[i]
		}
	}
	if qbit == nil || qbit.LastErrors != 1 {
		t.Fatalf("qbit=%+v", qbit)
	}
	// LWW write targeted local-rtorrent (From of both pairs) → conflict counted on each pair.
	if qbit.LastConflicts < 1 {
		t.Fatalf("qbit conflicts=%d", qbit.LastConflicts)
	}
	if trans == nil || !trans.TransmissionSkip || trans.LastSkipped != 1 {
		t.Fatalf("trans=%+v", trans)
	}
	if len(status.RecentConflicts) != 1 || len(status.RecentErrors) != 1 {
		t.Fatalf("conflicts=%d errors=%d", len(status.RecentConflicts), len(status.RecentErrors))
	}
}

func TestMergeStatusWithSettings_refreshesPairs(t *testing.T) {
	prev := syncStatus{
		LastScanAt: "2026-01-01T00:00:00Z",
		Pairs:      []pairStatus{{From: "a", To: "b", LastApplied: 3}},
	}
	st := settings{
		Direction:       directionPrimaryToOthers,
		PrimaryClientID: "local-rtorrent",
		Pairs:           []pair{{From: "a", To: "b", Enabled: true}, {From: "a", To: "c", Enabled: false}},
	}
	kindOf := func(string) string { return "rtorrent" }
	got := mergeStatusWithSettings(prev, st, kindOf)
	if len(got.Pairs) != 2 {
		t.Fatalf("%+v", got.Pairs)
	}
	if got.Pairs[0].LastApplied != 3 {
		t.Fatalf("should keep prior counters: %+v", got.Pairs[0])
	}
	if got.Pairs[1].Enabled {
		t.Fatal("expected disabled")
	}
}
