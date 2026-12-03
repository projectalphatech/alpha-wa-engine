package main

// Standby failover: a send to a number that is logged out or temporarily banned goes out from
// its standby number instead. The standby runs its own opt-out, ban guard and send rules, so a
// cold chat over the standby's cap is refused, not burst through.

import (
	"encoding/json"
	"io"
	"net/http"
	"time"
)

var failoverPaths = map[string]bool{"/send": true, "/send-media": true, "/send-poll": true, "/send-menu": true, "/send-location": true, "/send-contact": true}

// down: the number cannot send for a while (a plain reconnect is not down; schedules retry it).
func (s *Session) down() bool {
	st := s.wa.State()
	return st == "logged_out" || (st != "connected" && s.countSince("temporary_ban", 24*time.Hour) > 0)
}

// handler serves a number's routes, sending through its standby while it is down. The number's
// own routes answer first, so its opt-out list and HQ hold still apply; only their "not
// connected" 503 moves the send. One hop: the standby's own standby is never used.
// ponytail: scheduled sends replay on the number's own routes, so they wait instead of failing over.
func (m *Manager) handler(x *managed) http.Handler {
	if x.reg.Standby == "" {
		return x.s.routes
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !failoverPaths[r.URL.Path] || !x.s.down() {
			x.s.routes.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 20<<20))
		if err != nil {
			writeJSON(w, 413, map[string]any{"error": "body too large"})
			return
		}
		code, out := replayReq(x.s.routes, r.Method, r.URL.Path, body)
		if sb := m.get(x.reg.Standby); code == http.StatusServiceUnavailable && sb != nil && sb.s != nil && sb.s.wa.State() == "connected" {
			code, out = replayReq(sb.s.routes, r.Method, r.URL.Path, body)
			w.Header().Set("X-Alpha-Failover", x.reg.Standby)
			var res struct{ Success bool }
			if json.Unmarshal(out, &res) == nil && res.Success {
				x.s.failedOver(x.reg.Standby, time.Now())
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write(out)
	})
}

// failedOver posts a failover webhook and alerts, at most once per 30 minutes.
func (s *Session) failedOver(standby string, now time.Time) {
	if now.Unix()-s.lastAt("failover") < int64(alertEvery.Seconds()) {
		return
	}
	s.record("failover")
	s.emit("failover", map[string]any{"standby": standby, "state": s.wa.State()})
	s.alert("failover", "cannot send ("+s.wa.State()+"); sends go out from "+standby+".", now)
}

// PUT /sessions/{id}/standby {"standby":"<other id>"} sets the standby; "" removes it.
func (m *Manager) setStandby(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Standby string `json:"standby"`
	}
	if !readBody(r, &body) {
		writeJSON(w, 400, map[string]any{"error": "need {\"standby\": \"<number id>\"}"})
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	x := m.list[id]
	if x == nil {
		writeJSON(w, 404, map[string]any{"error": "no such session: " + id})
		return
	}
	if sb := body.Standby; sb != "" {
		if other := m.list[sb]; sb == id || other == nil || other.reg.Standby == id {
			writeJSON(w, 400, map[string]any{"error": "standby must be another registered number that does not stand by for this one"})
			return
		}
	}
	y := *x // a copy: handlers read the old one without the lock
	y.reg.Standby = body.Standby
	m.list[id] = &y
	if err := m.save(); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"success": true, "standby": body.Standby})
}
