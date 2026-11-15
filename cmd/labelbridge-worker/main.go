package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	ID      any             `json:"id"`
}

type settings struct {
	Enabled         bool   `json:"enabled"`
	IntervalSec     int    `json:"intervalSec"`
	Direction       string `json:"direction"`
	PrimaryClientID string `json:"primaryClientId"`
	PairsText       string `json:"pairsText"`
	Pairs           []pair `json:"-"`
}

type logEntry struct {
	Time     string `json:"time"`
	Hash     string `json:"hash"`
	ClientID string `json:"clientId"`
	Label    string `json:"label"`
	Reason   string `json:"reason"`
	Error    string `json:"error,omitempty"`
	Skipped  bool   `json:"skipped,omitempty"`
}

type hostReply struct {
	result json.RawMessage
	err    string
}

var (
	mu       sync.Mutex
	nextHost = int64(1)
	pending  = map[int64]chan hostReply{}
	outMu    sync.Mutex
)

const logLimit = 200

func main() {
	go loopScan()
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64*1024), 8<<20)
	for in.Scan() {
		line := append([]byte(nil), in.Bytes()...)
		if len(line) == 0 {
			continue
		}
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(line, &probe); err != nil {
			continue
		}
		if _, hasMethod := probe["method"]; !hasMethod {
			var resp struct {
				ID     any             `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  *struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(line, &resp); err != nil {
				continue
			}
			idNum, ok := asInt64(resp.ID)
			if !ok {
				continue
			}
			mu.Lock()
			ch := pending[idNum]
			delete(pending, idNum)
			mu.Unlock()
			if ch == nil {
				continue
			}
			msg := ""
			if resp.Error != nil {
				msg = resp.Error.Message
			}
			ch <- hostReply{result: resp.Result, err: msg}
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}
		go handleRequest(req)
	}
}

func handleRequest(req request) {
	switch req.Method {
	case "fleet.handshake", "fleet.ping", "ext.activate", "ext.deactivate", "ext.health", "ext.upgrade":
		reply(req.ID, map[string]any{"ok": true})
	case "fleet.shutdown":
		reply(req.ID, map[string]any{"ok": true})
		os.Exit(0)
	case "ext.labelbridge.getSettings":
		st, err := loadSettings()
		if err != nil {
			replyErr(req.ID, err.Error())
			return
		}
		reply(req.ID, publicSettings(st))
	case "ext.labelbridge.saveSettings":
		handleSave(req.ID, req.Params)
	case "ext.labelbridge.scan":
		res, err := scanOnce()
		if err != nil {
			replyErr(req.ID, err.Error())
			return
		}
		reply(req.ID, res)
	case "ext.labelbridge.listLog":
		list, err := loadLog()
		if err != nil {
			replyErr(req.ID, err.Error())
			return
		}
		reply(req.ID, map[string]any{"entries": list})
	case "ext.labelbridge.clearLog":
		if err := saveLog(nil); err != nil {
			replyErr(req.ID, err.Error())
			return
		}
		reply(req.ID, map[string]any{"ok": true})
	case "ext.labelbridge.getStatus":
		res, err := getStatus()
		if err != nil {
			replyErr(req.ID, err.Error())
			return
		}
		reply(req.ID, res)
	default:
		replyErr(req.ID, fmt.Sprintf("method not found: %s", req.Method))
	}
}

func handleSave(id any, params json.RawMessage) {
	var p struct {
		Enabled         bool   `json:"enabled"`
		IntervalSec     int    `json:"intervalSec"`
		Direction       string `json:"direction"`
		PrimaryClientID string `json:"primaryClientId"`
		PairsText       string `json:"pairsText"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		replyErr(id, "invalid settings")
		return
	}
	st := normalizeSettings(settings{
		Enabled:         p.Enabled,
		IntervalSec:     p.IntervalSec,
		Direction:       p.Direction,
		PrimaryClientID: p.PrimaryClientID,
		PairsText:       p.PairsText,
	})
	if err := saveSettings(&st); err != nil {
		replyErr(id, err.Error())
		return
	}
	reply(id, publicSettings(st))
}

func publicSettings(st settings) map[string]any {
	return map[string]any{
		"enabled":         st.Enabled,
		"intervalSec":     st.IntervalSec,
		"direction":       st.Direction,
		"primaryClientId": st.PrimaryClientID,
		"pairsText":       pairsText(st.Pairs),
		"pairs":           st.Pairs,
	}
}

func normalizeSettings(p settings) settings {
	if p.IntervalSec < 5 || p.IntervalSec > 3600 {
		p.IntervalSec = 10
	}
	d := strings.TrimSpace(p.Direction)
	if d != directionBidirectional {
		d = directionPrimaryToOthers
	}
	p.Direction = d
	p.PrimaryClientID = strings.TrimSpace(p.PrimaryClientID)
	if p.PrimaryClientID == "" {
		p.PrimaryClientID = "local-rtorrent"
	}
	p.Pairs = parsePairsText(p.PairsText)
	p.PairsText = pairsText(p.Pairs)
	return p
}

func loopScan() {
	time.Sleep(3 * time.Second)
	for {
		st, err := loadSettings()
		interval := 10
		if err == nil && st.IntervalSec > 0 {
			interval = st.IntervalSec
		}
		if err == nil && st.Enabled {
			_, _ = scanOnce()
		}
		time.Sleep(time.Duration(interval) * time.Second)
	}
}

func scanOnce() (map[string]any, error) {
	st, err := loadSettings()
	if err != nil {
		return nil, err
	}
	raw, err := hostCall("fleet.torrents.list", map[string]any{"allClients": true})
	if err != nil {
		return nil, err
	}
	var wrap struct {
		Torrents []struct {
			Hash     string `json:"hash"`
			Label    string `json:"label"`
			ClientID string `json:"clientId"`
		} `json:"torrents"`
	}
	_ = json.Unmarshal(raw, &wrap)

	gwRaw, _ := hostCall("fleet.gateways.list", map[string]any{})
	var gwWrap struct {
		Clients []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"clients"`
	}
	_ = json.Unmarshal(gwRaw, &gwWrap)
	gwKinds := make([]struct {
		ID   string
		Kind string
	}, 0, len(gwWrap.Clients))
	for _, c := range gwWrap.Clients {
		gwKinds = append(gwKinds, struct {
			ID   string
			Kind string
		}{ID: c.ID, Kind: c.Kind})
	}
	kindOf := func(clientID string) string {
		return kindByClient(gwKinds, clientID)
	}

	views := make([]torrentView, 0, len(wrap.Torrents))
	for _, t := range wrap.Torrents {
		cid := strings.TrimSpace(t.ClientID)
		if cid == "" {
			cid = "local-rtorrent"
		}
		views = append(views, torrentView{
			Hash: t.Hash, Label: strings.TrimSpace(t.Label), ClientID: cid, Kind: kindOf(cid),
		})
	}

	prevState, _ := loadLabelState()
	now := time.Now().UTC()
	nextState := updateLabelState(prevState, views, now)
	if err := saveLabelState(nextState); err != nil {
		return nil, err
	}

	byHash := groupByHash(views)
	applied := 0
	skipped := 0
	errs := 0
	log := make([]logEntry, 0)
	for hash, byClient := range byHash {
		acts := planSync(hash, byClient, nextState, st.Pairs, st.Direction, st.PrimaryClientID, kindOf)
		for _, a := range acts {
			ent := logEntry{
				Time: now.Format(time.RFC3339), Hash: a.Hash, ClientID: a.ClientID,
				Label: a.Label, Reason: a.Reason, Skipped: a.Skip,
			}
			if a.Skip {
				ent.Error = a.SkipWhy
				skipped++
				log = append(log, ent)
				continue
			}
			if _, err := hostCall("fleet.torrents.setLabel", map[string]any{
				"hash": a.Hash, "label": a.Label, "clientId": a.ClientID,
			}); err != nil {
				ent.Error = err.Error()
				errs++
				log = append(log, ent)
				continue
			}
			applied++
			// Optimistic state update so next LWW sees our write.
			nextState[stateKey(a.Hash, a.ClientID)] = labelStamp{
				Label: a.Label, SeenAt: now.Format(time.RFC3339Nano),
			}
			log = append(log, ent)
		}
	}
	_ = saveLabelState(nextState)
	if len(log) > 0 {
		prev, _ := loadLog()
		merged := append(log, prev...)
		if len(merged) > logLimit {
			merged = merged[:logLimit]
		}
		_ = saveLog(merged)
	}
	status := buildSyncStatus(st, now, applied, skipped, errs, len(byHash), log, kindOf)
	_ = saveSyncStatus(status)
	return map[string]any{
		"applied": applied, "skipped": skipped, "errors": errs,
		"hashes": len(byHash), "pairs": len(enabledPairs(st.Pairs)),
		"entries": log,
		"status":  status,
	}, nil
}

func getStatus() (syncStatus, error) {
	st, err := loadSettings()
	if err != nil {
		return syncStatus{}, err
	}
	status, _ := loadSyncStatus()
	gwRaw, _ := hostCall("fleet.gateways.list", map[string]any{})
	var gwWrap struct {
		Clients []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"clients"`
	}
	_ = json.Unmarshal(gwRaw, &gwWrap)
	gwKinds := make([]struct {
		ID   string
		Kind string
	}, 0, len(gwWrap.Clients))
	for _, c := range gwWrap.Clients {
		gwKinds = append(gwKinds, struct {
			ID   string
			Kind string
		}{ID: c.ID, Kind: c.Kind})
	}
	kindOf := func(clientID string) string {
		return kindByClient(gwKinds, clientID)
	}
	return mergeStatusWithSettings(status, st, kindOf), nil
}

func loadSyncStatus() (syncStatus, error) {
	raw, err := hostCall("fleet.storage.get", map[string]any{"key": "syncStatus"})
	if err != nil {
		return syncStatus{}, nil
	}
	if string(raw) == "null" || len(raw) == 0 {
		return syncStatus{}, nil
	}
	var st syncStatus
	_ = json.Unmarshal(raw, &st)
	return st, nil
}

func saveSyncStatus(st syncStatus) error {
	_, err := hostCall("fleet.storage.put", map[string]any{"key": "syncStatus", "value": st})
	return err
}

func loadSettings() (settings, error) {
	raw, err := hostCall("fleet.storage.get", map[string]any{"key": "settings"})
	if err != nil {
		return settings{}, err
	}
	st := settings{}
	if string(raw) == "null" || len(raw) == 0 {
		return normalizeSettings(st), nil
	}
	_ = json.Unmarshal(raw, &st)
	return normalizeSettings(st), nil
}

func saveSettings(st *settings) error {
	*st = normalizeSettings(*st)
	_, err := hostCall("fleet.storage.put", map[string]any{"key": "settings", "value": publicSettings(*st)})
	return err
}

func loadLabelState() (map[string]labelStamp, error) {
	raw, err := hostCall("fleet.storage.get", map[string]any{"key": "labelState"})
	if err != nil {
		return map[string]labelStamp{}, nil
	}
	out := map[string]labelStamp{}
	if string(raw) == "null" || len(raw) == 0 {
		return out, nil
	}
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]labelStamp{}
	}
	return out, nil
}

func saveLabelState(state map[string]labelStamp) error {
	if state == nil {
		state = map[string]labelStamp{}
	}
	_, err := hostCall("fleet.storage.put", map[string]any{"key": "labelState", "value": state})
	return err
}

func loadLog() ([]logEntry, error) {
	raw, err := hostCall("fleet.storage.get", map[string]any{"key": "log"})
	if err != nil {
		return nil, err
	}
	if string(raw) == "null" || len(raw) == 0 {
		return []logEntry{}, nil
	}
	var list []logEntry
	_ = json.Unmarshal(raw, &list)
	return list, nil
}

func saveLog(list []logEntry) error {
	if list == nil {
		list = []logEntry{}
	}
	_, err := hostCall("fleet.storage.put", map[string]any{"key": "log", "value": list})
	return err
}

func hostCall(method string, params map[string]any) (json.RawMessage, error) {
	id := nextHostID()
	ch := make(chan hostReply, 1)
	mu.Lock()
	pending[id] = ch
	mu.Unlock()
	writeLine(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	timer := time.NewTimer(60 * time.Second)
	defer timer.Stop()
	select {
	case r := <-ch:
		if r.err != "" {
			return nil, fmt.Errorf("%s", r.err)
		}
		return r.result, nil
	case <-timer.C:
		mu.Lock()
		delete(pending, id)
		mu.Unlock()
		return nil, fmt.Errorf("host call timeout: %s", method)
	}
}

func nextHostID() int64 {
	mu.Lock()
	defer mu.Unlock()
	nextHost++
	return nextHost
}

func reply(id any, result any) {
	writeLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func replyErr(id any, msg string) {
	writeLine(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": -32000, "message": msg},
	})
}

func writeLine(v any) {
	b, _ := json.Marshal(v)
	outMu.Lock()
	defer outMu.Unlock()
	_, _ = os.Stdout.Write(append(b, '\n'))
}

func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case int:
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}
