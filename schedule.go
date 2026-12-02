package main

// Scheduled sends. Rows live in engine.db, so they survive restarts. A due row is replayed
// in-process through the number's own routes, so opt-out, ban guard and send rules all apply.

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"time"
)

const scheduleSchema = `CREATE TABLE IF NOT EXISTS alpha_schedule (
	id INTEGER PRIMARY KEY, at INTEGER NOT NULL, next_at INTEGER NOT NULL, repeat TEXT NOT NULL DEFAULT '', path TEXT NOT NULL,
	body TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'pending', last_error TEXT NOT NULL DEFAULT '',
	created INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS alpha_schedule_due ON alpha_schedule (status, next_at);`

var schedulePaths = map[string]bool{"/send": true, "/send-media": true, "/send-poll": true, "/send-location": true, "/send-contact": true}

const (
	scheduleMax  = 1000           // pending rows per number
	scheduleLate = 12 * time.Hour // a row this far past its time is "missed" (one-shot) or skipped to the next run (repeat)
)

type Schedule struct {
	db      *sql.DB
	running atomic.Bool
}

func NewSchedule(db *sql.DB) (*Schedule, error) {
	if _, err := db.Exec(scheduleSchema); err != nil {
		return nil, err
	}
	return &Schedule{db: db}, nil
}

type schedRow struct {
	ID        int64           `json:"id"`
	At        string          `json:"at"`
	Repeat    string          `json:"repeat"`
	Path      string          `json:"path"`
	Body      json.RawMessage `json:"body"`
	Status    string          `json:"status"`
	LastError string          `json:"lastError"`
}

// parseAt takes RFC 3339 or unix seconds.
func parseAt(v any) (time.Time, bool) {
	switch x := v.(type) {
	case float64:
		return time.Unix(int64(x), 0), x > 0
	case string:
		if t, err := time.Parse(time.RFC3339, x); err == nil {
			return t, true
		}
		if n, err := strconv.ParseInt(x, 10, 64); err == nil && n > 0 {
			return time.Unix(n, 0), true
		}
	}
	return time.Time{}, false
}

// POST /schedule {"at","repeat"?,"path"?,"body":{...the send request...}}
func (s *Server) scheduleAdd(w http.ResponseWriter, r *http.Request) {
	if s.sched == nil {
		writeJSON(w, 503, map[string]any{"error": "schedule not available"})
		return
	}
	var body struct {
		At     any             `json:"at"`
		Repeat string          `json:"repeat"`
		Path   string          `json:"path"`
		Body   json.RawMessage `json:"body"`
	}
	ok := readBody(r, &body)
	if body.Path == "" {
		body.Path = "/send"
	}
	var target struct {
		ChatID string `json:"chatId"`
	}
	at, okAt := parseAt(body.At)
	now := time.Now()
	switch {
	case !ok || !okAt || json.Unmarshal(body.Body, &target) != nil || target.ChatID == "":
		writeJSON(w, 400, map[string]any{"error": "at and body.chatId are required"})
		return
	case !schedulePaths[body.Path]:
		writeJSON(w, 400, map[string]any{"error": "path must be /send, /send-media, /send-poll, /send-location or /send-contact"})
		return
	case body.Repeat != "" && body.Repeat != "daily" && body.Repeat != "weekly":
		writeJSON(w, 400, map[string]any{"error": "repeat must be daily or weekly"})
		return
	case at.Before(now.Add(-time.Minute)) || at.After(now.AddDate(1, 0, 0)):
		writeJSON(w, 400, map[string]any{"error": "at must be in the next 12 months"})
		return
	}
	var n int
	_ = s.sched.db.QueryRow(`SELECT COUNT(*) FROM alpha_schedule WHERE status = 'pending'`).Scan(&n)
	if n >= scheduleMax {
		writeJSON(w, 429, map[string]any{"error": "too many pending scheduled sends"})
		return
	}
	res, err := s.sched.db.Exec(`INSERT INTO alpha_schedule (at, next_at, repeat, path, body, created) VALUES (?, ?, ?, ?, ?, ?)`,
		at.Unix(), at.Unix(), body.Repeat, body.Path, string(body.Body), now.Unix())
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, 200, map[string]any{"success": true, "id": id, "at": at.UTC().Format(time.RFC3339)})
}

func (s *Server) scheduleList(w http.ResponseWriter, r *http.Request) {
	out := []schedRow{}
	if s.sched == nil {
		writeJSON(w, 200, out)
		return
	}
	rows, err := s.sched.db.Query(`SELECT id, at, repeat, path, body, status, last_error FROM alpha_schedule
		ORDER BY status = 'pending' DESC, at LIMIT 200`)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	defer rows.Close()
	for rows.Next() {
		var x schedRow
		var at int64
		var b string
		if rows.Scan(&x.ID, &at, &x.Repeat, &x.Path, &b, &x.Status, &x.LastError) == nil {
			x.At, x.Body = time.Unix(at, 0).UTC().Format(time.RFC3339), json.RawMessage(b)
			out = append(out, x)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) scheduleDelete(w http.ResponseWriter, r *http.Request) {
	if s.sched == nil {
		writeJSON(w, 404, map[string]any{"error": "not found"})
		return
	}
	res, err := s.sched.db.Exec(`DELETE FROM alpha_schedule WHERE id = ?`, r.PathValue("id"))
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeJSON(w, 404, map[string]any{"error": "not found"})
		return
	}
	writeJSON(w, 200, map[string]any{"success": true})
}

// runDue sends every due row once. Called from the session worker; one run at a time.
// at is the intended time and only moves for repeats; retries move next_at, so lateness and
// the repeat hour are always measured from at.
func (sc *Schedule) runDue(h http.Handler, now time.Time) {
	if sc == nil || !sc.running.CompareAndSwap(false, true) {
		return
	}
	defer sc.running.Store(false)
	rows, err := sc.db.Query(`SELECT id, at, repeat, path, body FROM alpha_schedule
		WHERE status = 'pending' AND next_at <= ? ORDER BY next_at LIMIT 20`, now.Unix())
	if err != nil {
		log.Printf("schedule: %v", err)
		return
	}
	type due struct {
		id, at             int64
		repeat, path, body string
	}
	var list []due
	for rows.Next() {
		var d due
		if rows.Scan(&d.id, &d.at, &d.repeat, &d.path, &d.body) == nil {
			list = append(list, d)
		}
	}
	rows.Close()
	for _, d := range list {
		step := map[string]time.Duration{"daily": 24 * time.Hour, "weekly": 7 * 24 * time.Hour}[d.repeat]
		nextRun := func() int64 { // the repeat's first slot after now, same hour as at
			next := time.Unix(d.at, 0)
			for !next.After(now) {
				next = next.Add(step)
			}
			return next.Unix()
		}
		if now.Sub(time.Unix(d.at, 0)) > scheduleLate {
			if d.repeat == "" {
				sc.set(d.id, d.at, d.at, "missed", "not sent within 12h of its time")
			} else {
				n := nextRun()
				sc.set(d.id, n, n, "pending", "missed one run")
			}
			continue
		}
		code, res := replay(h, d.path, d.body)
		var out struct {
			Success    bool    `json:"success"`
			Error      string  `json:"error"`
			RetryAfter float64 `json:"retryAfter"`
		}
		_ = json.Unmarshal(res, &out)
		failed := fmt.Sprintf("%d %s", code, bytes.TrimSpace(res))
		switch {
		case code == 503: // not connected: try again in a minute
			sc.set(d.id, d.at, now.Add(time.Minute).Unix(), "pending", out.Error)
		case out.Error == "rate_limited":
			sc.set(d.id, d.at, now.Add(time.Duration(max(out.RetryAfter, 60))*time.Second).Unix(), "pending", out.Error)
		case d.repeat != "":
			if code == 200 && out.Success {
				failed = ""
			}
			n := nextRun()
			sc.set(d.id, n, n, "pending", failed)
		case code == 200 && out.Success:
			sc.set(d.id, d.at, d.at, "sent", "")
		default:
			sc.set(d.id, d.at, d.at, "failed", failed)
		}
	}
}

func (sc *Schedule) set(id, at, nextAt int64, status, lastErr string) {
	if _, err := sc.db.Exec(`UPDATE alpha_schedule SET at = ?, next_at = ?, status = ?, last_error = ? WHERE id = ?`,
		at, nextAt, status, lastErr, id); err != nil {
		log.Printf("schedule %d: %v", id, err)
	}
}

func replay(h http.Handler, path, body string) (int, []byte) {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}
