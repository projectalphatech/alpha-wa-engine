package main

// GET /metrics on the manager: Prometheus text format, one series per number.

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

func (m *Manager) metrics(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var b strings.Builder
	series := []struct{ name, help string }{
		{"alpha_wa_up", "1 when connected to WhatsApp"},
		{"alpha_wa_logged_out", "1 when the login is gone and the number must be linked again"},
		{"alpha_wa_queue_length", "inbound messages waiting for a client"},
		{"alpha_wa_health", "health score 0-100"},
		{"alpha_wa_disconnects_24h", "disconnects in the last 24 hours"},
		{"alpha_wa_sent_24h", "messages sent in the last 24 hours"},
		{"alpha_wa_delivered_24h", "of those, delivered"},
		{"alpha_wa_read_24h", "of those, read"},
		{"alpha_wa_webhooks_queued", "webhook and alert deliveries waiting"},
		{"alpha_wa_webhooks_dead", "webhook and alert deliveries given up on"},
		{"alpha_wa_ban_risk", "1 when a quarter of recent sends did not arrive, or after a temporary ban"},
	}
	vals := map[string][]string{}
	now := time.Now()
	for _, id := range slices.Sorted(maps.Keys(m.list)) {
		s := m.list[id].s
		if s == nil {
			continue
		}
		state := s.wa.State()
		var sent, delivered, read, queued, dead int
		_ = s.db.QueryRow(`SELECT COUNT(*), COUNT(delivered_at), COUNT(read_at) FROM alpha_receipts WHERE sent_at >= ?`,
			now.Add(-24*time.Hour).UnixMilli()).Scan(&sent, &delivered, &read)
		_ = s.db.QueryRow(`SELECT COUNT(*) - COALESCE(SUM(dead), 0), COALESCE(SUM(dead), 0) FROM alpha_outbox`).Scan(&queued, &dead)
		for name, v := range map[string]int{
			"alpha_wa_up": b2i(state == "connected"), "alpha_wa_logged_out": b2i(state == "logged_out"),
			"alpha_wa_queue_length": s.inbox.Len(), "alpha_wa_health": s.healthScore(now),
			"alpha_wa_disconnects_24h": s.countSince("disconnected", 24*time.Hour),
			"alpha_wa_sent_24h":        sent, "alpha_wa_delivered_24h": delivered, "alpha_wa_read_24h": read,
			"alpha_wa_webhooks_queued": queued, "alpha_wa_webhooks_dead": dead, "alpha_wa_ban_risk": b2i(s.banRisk.Load()),
		} {
			vals[name] = append(vals[name], fmt.Sprintf("%s{number=%q} %d\n", name, id, v))
		}
	}
	for _, x := range series {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s gauge\n", x.name, x.help, x.name)
		for _, line := range vals[x.name] {
			b.WriteString(line)
		}
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write([]byte(b.String()))
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
