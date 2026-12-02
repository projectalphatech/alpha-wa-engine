package main

// Self-healing, a 0-100 health score per number, and daily snapshots of the number's engine.db.

import (
	"log"
	"os"
	"path/filepath"
	"time"
)

const snapshotKeep = 7

// checkDeaf catches a connection that sends but hears nothing: connected, we sent in the last
// WHATSAPP_DEAF_HOURS, yet no message or receipt came in. First time per quiet period it forces a
// reconnect; if that does not help, one HQ alert. Opt-in, because a quiet number is not deaf.
func (s *Session) checkDeaf(state string, now time.Time) {
	h := s.c.deafAfter
	if h <= 0 || state != "connected" {
		return
	}
	heard := s.lastInbound.Load()
	if now.Unix()-max(heard, s.lastAt("connected")) < int64(h.Seconds()) || len(s.wa.receipts.chatsSince(now.Add(-h))) == 0 {
		return
	}
	healed := s.lastAt("self_heal")
	if healed < heard {
		// The reconnect logs one "disconnected" line; self_heal counts let the score subtract it.
		log.Printf("%s: nothing received for %s while sending; self-heal reconnect", s.c.session, h)
		s.record("self_heal")
		s.cli.ResetConnection()
		return
	}
	if s.lastAt("alert:deaf") < healed {
		s.alert("deaf", "sending works but nothing came in for "+h.String()+", even after a reconnect.", now)
	}
}

// healthScore: 100 is a quiet, connected number. Logged out is 0.
// ponytail: blocks and failed sends are not recorded yet, so they do not count.
func (s *Session) healthScore(now time.Time) int {
	state := s.wa.State()
	if state == "logged_out" {
		return 0
	}
	heals := s.countSince("self_heal", 24*time.Hour)
	score := 100 - min(40, 4*max(0, s.countSince("disconnected", 24*time.Hour)-heals)) -
		min(30, 10*s.wa.receipts.undeliveredChats(now)) - 20*min(1, heals)
	if s.countSince("temporary_ban", 7*24*time.Hour) > 0 {
		score -= 50
	}
	if state != "connected" {
		score -= 20
	}
	return max(0, score)
}

// snapshot writes today's copy of engine.db (it holds the login: 0600) and keeps the last 7.
// VACUUM INTO, not a file copy, because the DB runs in WAL mode.
func (s *Session) snapshot(now time.Time) error {
	dir := filepath.Join(s.c.session, "snapshots")
	path := filepath.Join(dir, "engine-"+now.UTC().Format("2006-01-02")+".db")
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if _, err := s.db.Exec(`VACUUM INTO ?`, path); err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	old, _ := filepath.Glob(filepath.Join(dir, "engine-*.db")) // sorted, oldest first
	for len(old) > snapshotKeep {
		os.Remove(old[0])
		old = old[1:]
	}
	return nil
}
