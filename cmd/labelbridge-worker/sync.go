package main

import (
	"strings"
	"time"
)

const (
	directionPrimaryToOthers = "primaryToOthers"
	directionBidirectional   = "bidirectional"
)

type pair struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Enabled bool   `json:"enabled"`
}

type torrentView struct {
	Hash     string
	Label    string
	ClientID string
	Kind     string
}

type labelStamp struct {
	Label  string `json:"label"`
	SeenAt string `json:"seenAt"` // RFC3339
}

type syncAction struct {
	Hash     string
	ClientID string
	Label    string
	Reason   string
	Skip     bool
	SkipWhy  string
}

// parsePairsText accepts lines "from->to" or "from=>to" (optional leading ! disables).
func parsePairsText(text string) []pair {
	out := make([]pair, 0)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		enabled := true
		if strings.HasPrefix(line, "!") {
			enabled = false
			line = strings.TrimSpace(line[1:])
		}
		sep := "->"
		if i := strings.Index(line, "=>"); i >= 0 {
			sep = "=>"
		}
		parts := strings.SplitN(line, sep, 2)
		if len(parts) != 2 {
			continue
		}
		from := strings.TrimSpace(parts[0])
		to := strings.TrimSpace(parts[1])
		if from == "" || to == "" || from == to {
			continue
		}
		out = append(out, pair{From: from, To: to, Enabled: enabled})
	}
	return out
}

func pairsText(pairs []pair) string {
	lines := make([]string, 0, len(pairs))
	for _, p := range pairs {
		line := p.From + "->" + p.To
		if !p.Enabled {
			line = "!" + line
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func enabledPairs(pairs []pair) []pair {
	out := make([]pair, 0, len(pairs))
	for _, p := range pairs {
		if p.Enabled && p.From != "" && p.To != "" && p.From != p.To {
			out = append(out, p)
		}
	}
	return out
}

func kindByClient(gateways []struct {
	ID   string
	Kind string
}, clientID string) string {
	if clientID == "" || clientID == "local-rtorrent" {
		return "rtorrent"
	}
	for _, g := range gateways {
		if g.ID == clientID {
			return strings.ToLower(strings.TrimSpace(g.Kind))
		}
	}
	return ""
}

func isTransmission(kind string) bool {
	return strings.EqualFold(kind, "transmission")
}

// updateLabelState refreshes seenAt when the live label differs from stored,
// or creates an entry on first sight. Returns the next state map.
func updateLabelState(prev map[string]labelStamp, views []torrentView, now time.Time) map[string]labelStamp {
	next := map[string]labelStamp{}
	for k, v := range prev {
		next[k] = v
	}
	ts := now.UTC().Format(time.RFC3339Nano)
	for _, v := range views {
		key := stateKey(v.Hash, v.ClientID)
		cur, ok := next[key]
		if !ok || cur.Label != v.Label {
			next[key] = labelStamp{Label: v.Label, SeenAt: ts}
			continue
		}
		// unchanged: keep prior SeenAt
		next[key] = cur
	}
	return next
}

func stateKey(hash, clientID string) string {
	h := strings.ToUpper(strings.TrimSpace(hash))
	c := strings.TrimSpace(clientID)
	if c == "" {
		c = "local-rtorrent"
	}
	return h + "@" + c
}

// planSync decides writes for one hash across enabled pairs.
func planSync(
	hash string,
	byClient map[string]torrentView,
	state map[string]labelStamp,
	pairs []pair,
	direction string,
	primaryClientID string,
	kindOf func(clientID string) string,
) []syncAction {
	hash = strings.ToUpper(strings.TrimSpace(hash))
	primaryClientID = strings.TrimSpace(primaryClientID)
	if primaryClientID == "" {
		primaryClientID = "local-rtorrent"
	}
	actions := make([]syncAction, 0)
	seenWrite := map[string]bool{} // clientID already targeted

	for _, p := range enabledPairs(pairs) {
		fromView, fromOK := byClient[p.From]
		toView, toOK := byClient[p.To]
		if !fromOK || !toOK {
			continue
		}
		toKind := kindOf(p.To)
		if isTransmission(toKind) {
			actions = append(actions, syncAction{
				Hash: hash, ClientID: p.To, Label: fromView.Label,
				Skip: true, SkipWhy: "transmission write unsupported", Reason: "skip-transmission",
			})
			continue
		}
		fromKind := kindOf(p.From)
		if direction == directionBidirectional && isTransmission(fromKind) {
			// Still allow primary→others style from non-transmission source below.
		}

		switch direction {
		case directionBidirectional:
			fromStamp := state[stateKey(hash, p.From)]
			toStamp := state[stateKey(hash, p.To)]
			if fromView.Label == toView.Label {
				continue
			}
			winnerID, winnerLabel := pickLWW(p.From, fromView.Label, fromStamp, p.To, toView.Label, toStamp)
			loserID := p.To
			if winnerID == p.To {
				loserID = p.From
			}
			loserKind := kindOf(loserID)
			if isTransmission(loserKind) {
				actions = append(actions, syncAction{
					Hash: hash, ClientID: loserID, Label: winnerLabel,
					Skip: true, SkipWhy: "transmission write unsupported", Reason: "skip-transmission",
				})
				continue
			}
			if seenWrite[loserID] {
				continue
			}
			seenWrite[loserID] = true
			actions = append(actions, syncAction{
				Hash: hash, ClientID: loserID, Label: winnerLabel, Reason: "lww",
			})
		default: // primaryToOthers
			if p.From != primaryClientID {
				continue
			}
			if fromView.Label == toView.Label {
				continue
			}
			if seenWrite[p.To] {
				continue
			}
			seenWrite[p.To] = true
			actions = append(actions, syncAction{
				Hash: hash, ClientID: p.To, Label: fromView.Label, Reason: "primaryToOthers",
			})
		}
	}
	return actions
}

func pickLWW(aID, aLabel string, aStamp labelStamp, bID, bLabel string, bStamp labelStamp) (winnerID, winnerLabel string) {
	aTime, aOK := parseStamp(aStamp.SeenAt)
	bTime, bOK := parseStamp(bStamp.SeenAt)
	if aOK && bOK {
		if aTime.After(bTime) {
			return aID, aLabel
		}
		if bTime.After(aTime) {
			return bID, bLabel
		}
	} else if aOK && !bOK {
		return aID, aLabel
	} else if bOK && !aOK {
		return bID, bLabel
	}
	// Tie / missing stamps: prefer lexicographically smaller client id for stability.
	if aID < bID {
		return aID, aLabel
	}
	return bID, bLabel
}

func parseStamp(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t, err = time.Parse(time.RFC3339, s)
	}
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func groupByHash(views []torrentView) map[string]map[string]torrentView {
	out := map[string]map[string]torrentView{}
	for _, v := range views {
		h := strings.ToUpper(strings.TrimSpace(v.Hash))
		c := strings.TrimSpace(v.ClientID)
		if c == "" {
			c = "local-rtorrent"
		}
		v.Hash = h
		v.ClientID = c
		if out[h] == nil {
			out[h] = map[string]torrentView{}
		}
		out[h][c] = v
	}
	return out
}
