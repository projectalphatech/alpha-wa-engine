package main

// Ban insurance on top of the guard: a warm-up that ramps by itself, a spam-risk check on each
// /send, and an early warning when sends stop arriving. Off until set, except the warning, which
// only alerts and posts a webhook.

import (
	"fmt"
	"strings"
	"time"
	"unicode"
)

const (
	riskWindow   = time.Hour
	riskMinRunes = 20 // shorter texts ("ok", "thanks") repeat honestly
	banRiskMin   = 30 // sends in the window before the undelivered rate means anything
	banRiskRate  = 25 // percent undelivered
)

// ---- warm-up autopilot ----

const metaSchema = `CREATE TABLE IF NOT EXISTS alpha_meta (k TEXT PRIMARY KEY, v TEXT NOT NULL)`

func (s *Session) meta(k string) (v string, ok bool) {
	return v, s.db.QueryRow(`SELECT v FROM alpha_meta WHERE k = ?`, k).Scan(&v) == nil
}

func (s *Session) setMeta(k, v string) {
	_, _ = s.db.Exec(`INSERT INTO alpha_meta (k, v) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v`, k, v)
}

// initWarmup loads the ramp day. A number that was already linked before the autopilot was turned
// on counts as warm; a new one starts at day 0.
func (s *Session) initWarmup(paired bool) {
	if s.guard == nil || !s.guard.auto {
		return
	}
	v, ok := s.meta("warmup_day")
	if !ok {
		v = "0"
		if paired {
			v = fmt.Sprint(warmupDays)
		}
		s.setMeta("warmup_day", v)
	}
	var day int
	fmt.Sscan(v, &day)
	s.guard.rampDay.Store(int32(min(max(day, 0), warmupDays)))
}

// advanceWarmup moves the ramp one day per local day, only on a connected day with no ban signal
// (temporary ban this week, undelivered chats now, or the ban warning on).
func (s *Session) advanceWarmup(state string, now time.Time) {
	g := s.guard
	if g == nil || !g.auto || state != "connected" || g.rampDay.Load() >= warmupDays {
		return
	}
	today := now.Format("2006-01-02")
	last, _ := s.meta("warmup_last")
	if last == today {
		return
	}
	if last == "" { // the first connected day is day 0
		s.setMeta("warmup_last", today)
		return
	}
	s.setMeta("warmup_last", today) // a day with a ban signal is used up, not retried later
	if s.countSince("temporary_ban", 7*24*time.Hour) > 0 || s.wa.receipts.undeliveredChats(now) >= undeliveredMin || s.banRisk.Load() {
		return
	}
	s.setMeta("warmup_day", fmt.Sprint(g.rampDay.Add(1)))
}

// ---- spam-risk check ----

// riskOf lists what looks like spam in a send to chatID. A passed send is remembered for the
// same-text rule. Groups, founders and people who wrote in the last day are never checked.
// ponytail: the text is remembered before it is sent, so a send that fails still counts.
func (g *guard) riskOf(chatID, text string, now time.Time) []string {
	if g == nil || g.risk == "" {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.exempt(chatID, now) {
		return nil
	}
	user := bareUser(chatID)
	var why []string
	norm := strings.ToLower(strings.Join(strings.Fields(text), " "))
	if len([]rune(norm)) >= riskMinRunes {
		for k, chats := range g.texts {
			for u, at := range chats {
				if now.Sub(at) > riskWindow {
					delete(chats, u)
				}
			}
			if len(chats) == 0 {
				delete(g.texts, k)
			}
		}
		if chats := g.texts[norm]; chats != nil && chats[user].IsZero() && len(chats)+1 >= g.riskDup {
			why = append(why, "same_text_many_chats")
		}
	} else {
		norm = ""
	}
	if u := firstURL(text); u != "" && g.wrote[user].IsZero() && letters(strings.Replace(text, u, "", 1)) < 10 {
		why = append(why, "link_only_cold")
	}
	upper, lower := 0, 0
	for _, r := range text {
		if unicode.IsUpper(r) {
			upper++
		} else if unicode.IsLower(r) {
			lower++
		}
	}
	if upper+lower >= 20 && upper*10 > 7*(upper+lower) {
		why = append(why, "shouting")
	}
	if norm != "" && (len(why) == 0 || g.risk == "warn") {
		if g.texts[norm] == nil {
			g.texts[norm] = map[string]time.Time{}
		}
		g.texts[norm][user] = now
	}
	return why
}

func letters(s string) (n int) {
	for _, r := range s {
		if unicode.IsLetter(r) {
			n++
		}
	}
	return n
}

// riskCheck runs before the guard reserves a slot. HQ and the call reply skip it: they repeat by design.
// ponytail: /send only; media captions, polls and contacts are not checked.
func (s *Server) riskCheck(chatID, text string) (why []string, blocked bool) {
	if s.rules.isHQ(chatID) || (s.callReply != "" && text == s.callReply) {
		return nil, false
	}
	why = s.guard.riskOf(chatID, text, time.Now())
	return why, len(why) > 0 && s.guard.risk == "block"
}

// ---- early ban warning ----

// checkBanRisk turns the ban warning on when a quarter of the sends from the last day (older than
// an hour, at least 30) never arrived, or after a temporary ban. Alerts and posts ban.risk once a day.
// ponytail: blocks are not seen (WhatsApp sends no event for them), so they do not count.
func (s *Session) checkBanRisk(now time.Time) {
	var sent, undelivered int
	_ = s.db.QueryRow(`SELECT COUNT(*), COUNT(*) - COUNT(delivered_at) FROM alpha_receipts WHERE sent_at BETWEEN ? AND ?`,
		now.Add(-24*time.Hour).UnixMilli(), now.Add(-time.Hour).UnixMilli()).Scan(&sent, &undelivered)
	var why []string
	if sent >= banRiskMin && undelivered*100 > banRiskRate*sent {
		why = append(why, fmt.Sprintf("undelivered:%d%%", undelivered*100/sent))
	}
	if s.countSince("temporary_ban", 24*time.Hour) > 0 {
		why = append(why, "temporary_ban")
	}
	s.banRisk.Store(len(why) > 0)
	if len(why) == 0 || now.Unix()-s.lastAt("ban_risk") < int64((24*time.Hour).Seconds()) {
		return
	}
	s.record("ban_risk")
	s.emit("ban.risk", map[string]any{"reasons": why, "sent": sent, "undelivered": undelivered})
	s.alert("ban_risk", "ban risk ("+strings.Join(why, ", ")+"). Slow down sends to new chats.", now)
}
