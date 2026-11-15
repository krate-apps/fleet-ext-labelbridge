package main

import (
	"strings"
	"time"
)

type pairStatus struct {
	From               string `json:"from"`
	To                 string `json:"to"`
	Enabled            bool   `json:"enabled"`
	FromKind           string `json:"fromKind,omitempty"`
	ToKind             string `json:"toKind,omitempty"`
	LastSyncAt         string `json:"lastSyncAt,omitempty"`
	LastApplied        int    `json:"lastApplied"`
	LastSkipped        int    `json:"lastSkipped"`
	LastErrors         int    `json:"lastErrors"`
	LastConflicts      int    `json:"lastConflicts"`
	LastError          string `json:"lastError,omitempty"`
	TransmissionSkip   bool   `json:"transmissionSkip,omitempty"`
}

type syncStatus struct {
	LastScanAt        string       `json:"lastScanAt,omitempty"`
	Direction         string       `json:"direction,omitempty"`
	PrimaryClientID   string       `json:"primaryClientId,omitempty"`
	Applied           int          `json:"applied"`
	Skipped           int          `json:"skipped"`
	Errors            int          `json:"errors"`
	Hashes            int          `json:"hashes"`
	Pairs             []pairStatus `json:"pairs"`
	RecentConflicts   []logEntry   `json:"recentConflicts,omitempty"`
	RecentErrors      []logEntry   `json:"recentErrors,omitempty"`
	Note              string       `json:"note,omitempty"`
}

func buildSyncStatus(
	st settings,
	scanAt time.Time,
	applied, skipped, errs, hashCount int,
	scanLog []logEntry,
	kindOf func(string) string,
) syncStatus {
	byPair := map[string]*pairStatus{}
	for _, p := range st.Pairs {
		key := p.From + "->" + p.To
		ps := &pairStatus{
			From:     p.From,
			To:       p.To,
			Enabled:  p.Enabled,
			FromKind: kindOf(p.From),
			ToKind:   kindOf(p.To),
		}
		if isTransmission(ps.ToKind) || (st.Direction == directionBidirectional && isTransmission(ps.FromKind)) {
			ps.TransmissionSkip = true
		}
		byPair[key] = ps
	}

	conflicts := make([]logEntry, 0)
	errors := make([]logEntry, 0)
	for _, e := range scanLog {
		// Attribute to pairs involving this client as write target.
		for _, p := range st.Pairs {
			if !p.Enabled {
				continue
			}
			if e.ClientID != p.To && e.ClientID != p.From {
				continue
			}
			key := p.From + "->" + p.To
			ps := byPair[key]
			if ps == nil {
				continue
			}
			ps.LastSyncAt = scanAt.UTC().Format(time.RFC3339)
			if e.Error != "" && !e.Skipped {
				ps.LastErrors++
				if ps.LastError == "" {
					ps.LastError = e.Error
				}
			} else if e.Skipped {
				ps.LastSkipped++
			} else {
				ps.LastApplied++
			}
			if e.Reason == "lww" {
				ps.LastConflicts++
			}
		}
		if e.Reason == "lww" {
			conflicts = append(conflicts, e)
		}
		if e.Error != "" && !e.Skipped {
			errors = append(errors, e)
		}
	}

	pairs := make([]pairStatus, 0, len(st.Pairs))
	for _, p := range st.Pairs {
		key := p.From + "->" + p.To
		if ps := byPair[key]; ps != nil {
			pairs = append(pairs, *ps)
		}
	}
	if len(conflicts) > 20 {
		conflicts = conflicts[:20]
	}
	if len(errors) > 20 {
		errors = errors[:20]
	}
	return syncStatus{
		LastScanAt:      scanAt.UTC().Format(time.RFC3339),
		Direction:       st.Direction,
		PrimaryClientID: st.PrimaryClientID,
		Applied:         applied,
		Skipped:         skipped,
		Errors:          errs,
		Hashes:          hashCount,
		Pairs:           pairs,
		RecentConflicts: conflicts,
		RecentErrors:    errors,
		Note:            "Pair status from last scan; LWW conflicts listed when direction=bidirectional",
	}
}

func mergeStatusWithSettings(status syncStatus, st settings, kindOf func(string) string) syncStatus {
	// Keep last scan counters but refresh pair list from current settings.
	existing := map[string]pairStatus{}
	for _, p := range status.Pairs {
		existing[p.From+"->"+p.To] = p
	}
	out := make([]pairStatus, 0, len(st.Pairs))
	for _, p := range st.Pairs {
		key := p.From + "->" + p.To
		ps, ok := existing[key]
		if !ok {
			ps = pairStatus{From: p.From, To: p.To}
		}
		ps.Enabled = p.Enabled
		ps.FromKind = kindOf(p.From)
		ps.ToKind = kindOf(p.To)
		ps.TransmissionSkip = isTransmission(ps.ToKind) ||
			(st.Direction == directionBidirectional && isTransmission(ps.FromKind))
		out = append(out, ps)
	}
	status.Pairs = out
	status.Direction = st.Direction
	status.PrimaryClientID = st.PrimaryClientID
	if strings.TrimSpace(status.Note) == "" {
		status.Note = "Pair status from last scan; LWW conflicts listed when direction=bidirectional"
	}
	return status
}
