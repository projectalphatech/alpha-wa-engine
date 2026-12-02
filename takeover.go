package main

// Human takeover: when the owner writes into a chat from the phone, the bot steps back from that
// chat for WHATSAPP_TAKEOVER_MIN minutes. API, MCP and scheduled sends to it are refused with
// human_active, and its inbound messages are not handed out on /messages. Off until the key is set.

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

type takeover struct {
	d     time.Duration
	mu    sync.Mutex
	until map[string]time.Time // bare user -> end of the pause
}

func newTakeover(minutes int) *takeover {
	if minutes <= 0 {
		return nil
	}
	return &takeover{d: time.Duration(minutes) * time.Minute, until: map[string]time.Time{}}
}

// mark pauses every id from at (the phone message's own time, so a backlog delivered after a
// reconnect does not start a fresh pause). ok is false when the pause would already be over.
func (t *takeover) mark(at, now time.Time, ids ...string) (end time.Time, ok bool) {
	if t == nil {
		return
	}
	end = at.Add(t.d)
	if !end.After(now) {
		return end, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, id := range ids {
		if u := bareUser(id); u != "" && end.After(t.until[u]) {
			t.until[u] = end
		}
	}
	return end, true
}

// left is how long the pause on any of ids still runs; 0 = not paused.
func (t *takeover) left(now time.Time, ids ...string) time.Duration {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var d time.Duration
	for _, id := range ids {
		if u := bareUser(id); u != "" {
			d = max(d, t.until[u].Sub(now))
		}
	}
	return d
}

func (t *takeover) resume(id string) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	end, ok := t.until[bareUser(id)]
	for k, e := range t.until {
		if e.Equal(end) { // the @lid and phone twins were marked together, with the same end
			delete(t.until, k)
		}
	}
	return ok
}

// staffChat: founders and the HOME chat are never paused or queued for approval, so alerts and
// the founder's own commands always go through.
func (s *Server) staffChat(chatID string) bool {
	if notifyCfg.homeChat != "" && bareUser(chatID) == bareUser(notifyCfg.homeChat) {
		return true
	}
	return slices.ContainsFunc(s.founders, func(f string) bool { return f != "" && strings.Contains(chatID, f) })
}

// humanActive refuses a send to a chat the owner is handling from the phone.
func (s *Server) humanActive(w http.ResponseWriter, chatID string) bool {
	left := s.takeover.left(time.Now(), chatID)
	if left <= 0 || s.staffChat(chatID) {
		return false
	}
	writeJSON(w, 200, map[string]any{"success": false, "error": "human_active", "retryAfter": int(left.Seconds()) + 1, "chatId": chatID})
	return true
}

// POST /chat/{id}/resume ends a takeover early.
func (s *Server) resume(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"success": true, "resumed": s.takeover.resume(r.PathValue("id"))})
}
