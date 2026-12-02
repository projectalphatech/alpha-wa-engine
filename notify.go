package main

// Webhooks and HQ alerts. Both go into one per-number outbox; one worker per number delivers it,
// so a slow endpoint never stalls inbound messages and a restart loses nothing.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// notifyCfg comes from the engine's own environment only, so a registered number can neither
// redirect alerts nor read the secret. Empty home fields mean alerts are off.
var notifyCfg struct{ homeURL, homeChat, secret string }

func loadNotify() {
	notifyCfg.homeURL = os.Getenv("ALPHA_WA_HOME_URL")
	notifyCfg.homeChat = os.Getenv("ALPHA_WA_HOME_CHAT")
	notifyCfg.secret = os.Getenv("ALPHA_WA_WEBHOOK_SECRET")
}

// retryDelays: wait after the 1st, 2nd... failure. One more failure after the last marks the row dead.
var retryDelays = []time.Duration{time.Second, 5 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute}

const (
	alertEvery    = 30 * time.Minute
	downAfter     = 5 * time.Minute
	maxReconnects = 20   // per hour
	maxQueued     = 1000 // webhook rows per number; oldest drop first
)

const notifySchema = `
CREATE TABLE IF NOT EXISTS alpha_webhooks (url TEXT PRIMARY KEY, events TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS alpha_outbox (id INTEGER PRIMARY KEY AUTOINCREMENT, url TEXT NOT NULL, body BLOB NOT NULL,
	hook INTEGER NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, next_at INTEGER NOT NULL DEFAULT 0, dead INTEGER NOT NULL DEFAULT 0);`

// Redirects count as failures: a moved endpoint must be registered again.
var notifyHTTP = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// hook is one webhook URL; Events empty = every event.
type hook struct {
	URL    string   `json:"url"`
	Events []string `json:"events,omitempty"`
}

var hookEvents = map[string]bool{"messages.upsert": true, "message.status": true, "connection.update": true,
	"qr.updated": true, "session.logout": true, "call": true, "ban.risk": true, "failover": true, "takeover": true}

func (h hook) wants(event string) bool {
	return len(h.Events) == 0 || slices.Contains(h.Events, event)
}

func (s *Session) webhooks() []hook {
	out := []hook{}
	rows, err := s.db.Query(`SELECT url, events FROM alpha_webhooks ORDER BY url`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var h hook
		var ev string
		if rows.Scan(&h.URL, &ev) == nil {
			if ev != "" {
				h.Events = strings.Split(ev, ",")
			}
			out = append(out, h)
		}
	}
	return out
}

// setWebhooks replaces the list and drops what was still queued for removed URLs.
func (s *Session) setWebhooks(hooks []hook) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM alpha_webhooks`); err != nil {
		return err
	}
	for _, h := range hooks {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO alpha_webhooks (url, events) VALUES (?, ?)`, h.URL, strings.Join(h.Events, ",")); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM alpha_outbox WHERE hook = 1 AND url NOT IN (SELECT url FROM alpha_webhooks)`); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Session) enqueue(target string, payload any, hook bool) {
	body, err := json.Marshal(payload)
	if err == nil {
		_, err = s.db.Exec(`INSERT INTO alpha_outbox (url, body, hook) VALUES (?, ?, ?)`, target, body, hook)
	}
	if err != nil {
		log.Printf("%s: outbox: %v", s.c.name, err)
		return
	}
	_, _ = s.db.Exec(`DELETE FROM alpha_outbox WHERE hook = 1 AND id <= (SELECT MAX(id) FROM alpha_outbox) - ?`, maxQueued)
}

// emit queues an event (Evolution API names) for every webhook of this number.
func (s *Session) emit(event string, data any) {
	for _, h := range s.webhooks() {
		if h.wants(event) {
			s.enqueue(h.URL, map[string]any{"event": event, "instance": s.c.name, "data": data,
				"date_time": time.Now().UTC().Format(time.RFC3339)}, true)
		}
	}
}

// alert queues one HOME message, at most once per kind per 30 minutes (kept across restarts).
func (s *Session) alert(kind, text string, now time.Time) {
	if notifyCfg.homeURL == "" || notifyCfg.homeChat == "" || now.Unix()-s.lastAt("alert:"+kind) < int64(alertEvery.Seconds()) {
		return
	}
	s.record("alert:" + kind)
	who := s.c.name
	if id := s.cli.Store.ID; id != nil {
		who += " (" + id.User + ")"
	}
	// Same body as send_home in wa_watchdog.py.
	s.enqueue(notifyCfg.homeURL, map[string]any{"chatId": notifyCfg.homeChat, "message": "⚠️ alpha-wa " + who + ": " + text, "force": true}, false)
}

// checkDown alerts once per outage after 5 minutes without a connection. Only the worker calls it.
// The clock starts at the first check, so a restart or deploy does not fire it.
func (s *Session) checkDown(state string, now time.Time) {
	if state == "connected" || state == "logged_out" { // logout has its own alert
		s.downSince, s.downAlerted = time.Time{}, false
		return
	}
	if s.downSince.IsZero() {
		s.downSince = now
	} else if !s.downAlerted && now.Sub(s.downSince) >= downAfter {
		s.downAlerted = true
		s.alert("down", "disconnected for more than 5 minutes.", now)
	}
}

// checkUndelivered alerts when several chats did not get our messages for 10 minutes while
// connected: sends leave but never arrive, which a connection check cannot see.
func (s *Session) checkUndelivered(state string, now time.Time) {
	if state != "connected" {
		return // the down alert covers it
	}
	if n := s.wa.receipts.undeliveredChats(now); n >= undeliveredMin {
		s.alert("undelivered", fmt.Sprintf("messages to %d chats not delivered after 10 minutes.", n), now)
	}
}

// deliverDue posts every queued row that is due. Rows are read fully before any request,
// because the number's DB has a single connection.
// ponytail: one at a time per number, alerts first; a slow webhook delays the others.
func (s *Session) deliverDue(ctx context.Context, now time.Time) {
	type row struct {
		id       int64
		url      string
		body     []byte
		hook     bool
		attempts int
	}
	rows, err := s.db.Query(`SELECT id, url, body, hook, attempts FROM alpha_outbox
		WHERE dead = 0 AND next_at <= ? ORDER BY hook, id LIMIT 20`, now.UnixMilli())
	if err != nil {
		return
	}
	var due []row
	for rows.Next() {
		var r row
		if rows.Scan(&r.id, &r.url, &r.body, &r.hook, &r.attempts) == nil {
			due = append(due, r)
		}
	}
	rows.Close()
	for _, r := range due {
		err := post(ctx, r.url, r.body, r.hook)
		if ctx.Err() != nil { // closing: leave the row for the next start
			return
		}
		switch {
		case err == nil:
			_, _ = s.db.Exec(`DELETE FROM alpha_outbox WHERE id = ?`, r.id)
		case r.attempts < len(retryDelays):
			_, _ = s.db.Exec(`UPDATE alpha_outbox SET attempts = attempts + 1, next_at = ? WHERE id = ?`,
				now.Add(retryDelays[r.attempts]).UnixMilli(), r.id)
		default:
			_, _ = s.db.Exec(`UPDATE alpha_outbox SET dead = 1 WHERE id = ?`, r.id)
			log.Printf("%s: gave up on %s: %v", s.c.name, hostOf(r.url), err)
		}
	}
}

func post(ctx context.Context, target string, body []byte, hook bool) error {
	// 40 s for HOME matches send_home. ponytail: a send that times out but arrived is repeated.
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	if hook {
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
	}
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", target, bytes.NewReader(body))
	if err != nil {
		return errors.New("bad URL")
	}
	req.Header.Set("Content-Type", "application/json")
	if hook && notifyCfg.secret != "" {
		mac := hmac.New(sha256.New, []byte(notifyCfg.secret))
		mac.Write(body)
		req.Header.Set("X-Alpha-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	res, err := notifyHTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // drop the URL: it may carry a secret
		}
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return nil
}

func hostOf(target string) string {
	if u, err := url.Parse(target); err == nil {
		return u.Host
	}
	return "?"
}

func (s *Session) work(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			s.checkDown(s.wa.State(), now)
			if now.Sub(s.lastSlow) >= time.Minute {
				s.lastSlow = now
				s.checkUndelivered(s.wa.State(), now)
				s.checkDeaf(s.wa.State(), now)
				s.checkBanRisk(now)
				s.advanceWarmup(s.wa.State(), now)
				s.history.prune(now)
				if err := s.snapshot(now); err != nil {
					log.Printf("%s: snapshot: %v", s.c.name, err)
				}
			}
			s.deliverDue(ctx, now)
			s.worker.Add(1) // Close waits for an in-flight scheduled send before closing the DB
			go func() { defer s.worker.Done(); s.sched.runDue(s.routes, now) }()
		}
	}
}

// GET lists a number's webhooks; PUT {"urls":[...]} replaces them. Each entry is a URL string or
// {"url","events":[...]}. Kept in the number's own DB, so a re-registration from Hermes leaves them alone.
func (m *Manager) hooks(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	x := m.list[r.PathValue("id")]
	if x == nil || x.s == nil {
		writeJSON(w, 404, map[string]any{"error": "no such session"})
		return
	}
	if r.Method == http.MethodPut {
		var body struct {
			URLs *[]json.RawMessage `json:"urls"`
		}
		ok := readBody(r, &body) && body.URLs != nil && len(*body.URLs) <= 5
		hooks := []hook{}
		if ok {
			for _, raw := range *body.URLs {
				var h hook
				if json.Unmarshal(raw, &h.URL) != nil && json.Unmarshal(raw, &h) != nil {
					ok = false
					break
				}
				u, err := url.Parse(h.URL)
				ok = ok && err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
				for _, e := range h.Events {
					ok = ok && hookEvents[e]
				}
				hooks = append(hooks, h)
			}
		}
		if !ok {
			writeJSON(w, 400, map[string]any{"error": `need {"urls":[...]}, at most 5 http(s) URLs or {"url","events"}`})
			return
		}
		if err := x.s.setWebhooks(hooks); err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
	}
	hooks := x.s.webhooks()
	urls := []string{}
	for _, h := range hooks {
		urls = append(urls, h.URL)
	}
	writeJSON(w, 200, map[string]any{"urls": urls, "hooks": hooks})
}
