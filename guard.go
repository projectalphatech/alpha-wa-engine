package main

// Ban-risk guard: caps how many people who never wrote to this number it messages per day, spaces
// sends to different chats, and can show typing before a reply. Every limit is off until its key is
// set for the number, like the NORA rules.

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	warmupDays = 14
	warmupMin  = 5 // new chats per day on day 1 of the warm-up
	recentAsk  = 24 * time.Hour
)

type guardCfg struct {
	perDay   int           // WHATSAPP_NEW_CHATS_PER_DAY: people who never wrote, per local day; 0 = no cap
	minGap   time.Duration // WHATSAPP_MIN_GAP_MS: wait between sends to different chats
	typing   bool          // WHATSAPP_HUMAN_TYPING=1: typing for 1-5 s before /send
	warmup   time.Time     // WHATSAPP_WARMUP_START (YYYY-MM-DD): cap ramps up over 14 days
	auto     bool          // WHATSAPP_WARMUP_AUTO=1: ramp from the first connected day, pausing on ban signals
	risk     string        // WHATSAPP_RISK=warn|block: spam-risk check on /send
	riskDup  int           // WHATSAPP_RISK_DUP: same text to this many cold chats in an hour is spam (default 5)
	founders []string
}

func loadGuard(env getenv, founders []string) guardCfg {
	g := guardCfg{perDay: max(0, envInt(env, "WHATSAPP_NEW_CHATS_PER_DAY", 0)), typing: envOn(env, "WHATSAPP_HUMAN_TYPING"),
		minGap: time.Duration(max(0, envInt(env, "WHATSAPP_MIN_GAP_MS", 0))) * time.Millisecond, founders: founders}
	g.warmup, _ = time.ParseInLocation("2006-01-02", strings.TrimSpace(env("WHATSAPP_WARMUP_START")), time.Local)
	g.auto = g.warmup.IsZero() && envOn(env, "WHATSAPP_WARMUP_AUTO") // an explicit start date wins
	if r := strings.TrimSpace(env("WHATSAPP_RISK")); r == "warn" || r == "block" {
		g.risk = r
	}
	g.riskDup = max(2, envInt(env, "WHATSAPP_RISK_DUP", 5))
	return g
}

func (g guardCfg) on() bool { return g.perDay > 0 || g.minGap > 0 || g.typing || g.risk != "" }

// guard is nil when every limit is off.
type guard struct {
	guardCfg
	receipts *Receipts
	mu       sync.Mutex
	wrote    map[string]time.Time // bare user -> last message from them (chat id and phone twin)
	lastChat string
	lastAt   time.Time
	rampDay  atomic.Int32                    // warm-up day with WHATSAPP_WARMUP_AUTO, kept in alpha_meta
	texts    map[string]map[string]time.Time // spam check: normalized text -> bare user -> sent at
}

func newGuard(c guardCfg, journalPath string, receipts *Receipts) *guard {
	if !c.on() {
		return nil
	}
	g := &guard{guardCfg: c, receipts: receipts, wrote: map[string]time.Time{}, texts: map[string]map[string]time.Time{}}
	journalTail(journalPath, func(chat, sender string, at time.Time) {
		g.note(chat, at)
		g.note(sender, at)
	})
	return g
}

func (g *guard) note(id string, at time.Time) {
	if u := bareUser(id); u != "" && at.After(g.wrote[u]) {
		g.wrote[u] = at
	}
}

func (g *guard) inbound(ev BridgeEvent, now time.Time) {
	if g == nil || ev.FromOwner || ev.IsGroup {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.note(ev.ChatID, now)
	g.note(ev.SenderID, now)
}

func (g *guard) exempt(chatID string, now time.Time) bool {
	if strings.HasSuffix(chatID, "@g.us") {
		return true
	}
	for _, f := range g.founders {
		if strings.Contains(chatID, f) {
			return true
		}
	}
	return now.Sub(g.wrote[bareUser(chatID)]) < recentAsk
}

// capFor is today's new-chat cap: perDay, or less during the warm-up.
func (g *guard) capFor(now time.Time) int {
	day := int(g.rampDay.Load())
	if !g.auto {
		if g.warmup.IsZero() {
			return g.perDay
		}
		day = int(now.Sub(g.warmup).Hours() / 24)
	}
	if day < 0 || day >= warmupDays {
		return g.perDay
	}
	return min(g.perDay, max(warmupMin, g.perDay*(day+1)/warmupDays))
}

// check returns retryAfter > 0 (seconds) when chatID is over today's new-chat cap, else how long to
// wait for the gap between chats. The slot is reserved here, so callers sleep without the lock
// (inbound events take it too). A cold chat already messaged today does not count again.
// ponytail: today's count comes from sent receipts, so two parallel sends to new chats can both pass.
func (g *guard) check(chatID string, now time.Time) (retryAfter int, wait time.Duration) {
	if g == nil {
		return 0, 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.exempt(chatID, now) {
		return 0, 0
	}
	if g.perDay > 0 && g.wrote[bareUser(chatID)].IsZero() {
		y, m, d := now.Date()
		midnight := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
		cold := map[string]bool{}
		for _, c := range g.receipts.chatsSince(midnight) {
			if u := bareUser(c); g.wrote[u].IsZero() && !g.exempt(c, now) {
				cold[u] = true
			}
		}
		if !cold[bareUser(chatID)] && len(cold) >= g.capFor(now) {
			return int(midnight.AddDate(0, 0, 1).Sub(now).Seconds()) + 1, 0
		}
	}
	if w := g.minGap - now.Sub(g.lastAt); g.minGap > 0 && chatID != g.lastChat && w > 0 {
		wait = w
	}
	g.lastChat, g.lastAt = chatID, now.Add(wait)
	return 0, wait
}

// typingFor is how long /send shows typing first: 1 s plus 40 ms a character, at most 5 s.
func (g *guard) typingFor(chatID, text string) time.Duration {
	if g == nil || !g.typing || strings.HasSuffix(chatID, "@g.us") {
		return 0
	}
	return min(5*time.Second, time.Second+time.Duration(len([]rune(text)))*40*time.Millisecond)
}

// guarded refuses a send over the cap, or waits out the gap between chats.
func (s *Server) guarded(w http.ResponseWriter, r *http.Request, chatID string) bool {
	if s.humanActive(w, chatID) {
		return true
	}
	if s.needsApproval(r, chatID) { // /send queues instead; other types are refused
		writeJSON(w, 200, map[string]any{"success": false, "error": "approval_required", "chatId": chatID})
		return true
	}
	n, wait := s.guard.check(chatID, time.Now())
	if n == 0 {
		select {
		case <-r.Context().Done():
		case <-time.After(wait):
		}
		return false
	}
	writeJSON(w, 200, map[string]any{"success": false, "error": "rate_limited", "retryAfter": n, "chatId": chatID})
	return true
}

func (s *Server) guardActive() []string {
	on := []string{}
	if g := s.guard; g != nil {
		if g.perDay > 0 {
			on = append(on, "new_chats_per_day:"+strconv.Itoa(g.capFor(time.Now())))
		}
		if g.minGap > 0 {
			on = append(on, "min_gap")
		}
		if g.typing {
			on = append(on, "human_typing")
		}
		if g.risk != "" {
			on = append(on, "risk:"+g.risk)
		}
	}
	if s.approvals != nil {
		on = append(on, "approval:"+s.approvals.mode)
	}
	if s.takeover != nil {
		on = append(on, "takeover:"+strconv.Itoa(int(s.takeover.d.Minutes())))
	}
	return on
}
