package main

// Live inbound for agents: GET /mcp is an SSE stream of notifications/message for every new
// message on the numbers the caller can see, and the wait_for_message tool long-polls for clients
// without SSE. Only messages that are handed out on /messages (not paused by a takeover) go out.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

type busMsg struct {
	Number  string      `json:"number"`
	Message BridgeEvent `json:"message"`
}

type bus struct {
	mu   sync.Mutex
	subs map[chan busMsg]bool
}

var inbound = &bus{subs: map[chan busMsg]bool{}}

func (b *bus) sub() (chan busMsg, func()) {
	ch := make(chan busMsg, 64)
	b.mu.Lock()
	b.subs[ch] = true
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		delete(b.subs, ch)
		b.mu.Unlock()
	}
}

// pub never blocks: it runs on the whatsmeow event goroutine, so a slow subscriber loses messages.
func (b *bus) pub(number string, ev BridgeEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- busMsg{number, ev}:
		default:
		}
	}
}

// sees is true when this host may read the number's messages.
func (h mcpHost) sees(number string) bool { return h.route != nil && h.route(number) != nil }

func notification(m busMsg) []byte {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/message",
		"params": map[string]any{"level": "info", "logger": "whatsapp", "data": m}})
	return b
}

// GET /mcp: the streamable-HTTP server-to-client stream.
func (h mcpHost) stream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 405, map[string]any{"error": "streaming not supported"})
		return
	}
	ch, done := inbound.sub()
	defer done()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(200)
	fl.Flush()
	ping := time.NewTicker(25 * time.Second) // keeps proxies from closing an idle stream
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
		case m := <-ch:
			if !h.sees(m.Number) {
				continue
			}
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", notification(m))
		}
		fl.Flush()
	}
}

// waitForMessage returns the next message (on number and chat, when given) within timeout.
// ponytail: a message that lands between two calls is missed; read_chat catches up on those.
func (h mcpHost) waitForMessage(ctx context.Context, a mcpArgs) (string, bool) {
	number, chat := a.s("number"), a.chat("chatId")
	if number != "" && !h.sees(number) {
		return "no such number: " + number, true
	}
	secs := 30
	if n, err := fmt.Sscan(a.s("timeout"), &secs); n != 1 || err != nil || secs <= 0 {
		secs = 30
	}
	ch, done := inbound.sub()
	defer done()
	t := time.NewTimer(time.Duration(min(secs, 120)) * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return `{"timeout":true}`, false
		case <-t.C:
			return `{"timeout":true}`, false
		case m := <-ch:
			if !h.sees(m.Number) || (number != "" && m.Number != number) ||
				(chat != "" && bareUser(chat) != bareUser(m.Message.ChatID) && bareUser(chat) != bareUser(m.Message.SenderID)) {
				continue
			}
			b, _ := json.Marshal(m)
			return string(b), false
		}
	}
}
