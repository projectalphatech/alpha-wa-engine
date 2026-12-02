package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDeafAndScore(t *testing.T) {
	s := testSession(t)
	s.wa.state.Store("connected")
	s.record("connected")
	now := time.Now().Add(3 * time.Hour) // 3 h with nothing heard
	s.checkDeaf("connected", now)
	if s.countSince("self_heal", time.Hour) != 0 {
		t.Fatal("deaf check must be off without WHATSAPP_DEAF_HOURS")
	}
	s.c.deafAfter = time.Hour
	s.checkDeaf("connected", now)
	if s.countSince("self_heal", time.Hour) != 0 {
		t.Fatal("no sends: a quiet number is not deaf")
	}
	s.wa.receipts.Sent("m1", "1@s.whatsapp.net", now.Add(-30*time.Minute))
	notifyCfg.homeURL, notifyCfg.homeChat = "http://127.0.0.1:1", "test-chat"
	s.checkDeaf("connected", now)
	if s.countSince("self_heal", time.Hour) != 1 || queued(t, s, "1") != 0 {
		t.Fatal("first deaf period: reconnect, no alert")
	}
	s.checkDeaf("connected", now) // still deaf after the reconnect
	s.checkDeaf("connected", now)
	if s.countSince("self_heal", time.Hour) != 1 || queued(t, s, "CAST(body AS TEXT) LIKE '%nothing came in%'") != 1 {
		t.Fatal("second check: one alert, no second reconnect")
	}

	if got := s.healthScore(time.Now()); got != 80 { // one self-heal today
		t.Fatalf("score %d, want 80", got)
	}
	s.record("disconnected") // the self-heal's own disconnect is not counted
	if got := s.healthScore(time.Now()); got != 80 {
		t.Fatalf("score after heal disconnect %d", got)
	}
	s.wa.state.Store("logged_out")
	if s.healthScore(time.Now()) != 0 {
		t.Fatal("logged out must score 0")
	}
}

func TestSnapshot(t *testing.T) {
	s := testSession(t)
	dir := filepath.Join(s.c.session, "snapshots")
	os.MkdirAll(dir, 0o700)
	for d := 1; d <= 8; d++ {
		os.WriteFile(filepath.Join(dir, "engine-2026-01-0"+string(rune('0'+d))+".db"), nil, 0o600)
	}
	now := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	if err := s.snapshot(now); err != nil {
		t.Fatal(err)
	}
	if err := s.snapshot(now); err != nil { // same day: no second copy
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "engine-*.db"))
	if len(files) != snapshotKeep || filepath.Base(files[len(files)-1]) != "engine-2026-12-01.db" {
		t.Fatalf("snapshots %v", files)
	}
	if st, err := os.Stat(files[len(files)-1]); err != nil || st.Size() == 0 {
		t.Fatalf("snapshot empty: %v", err)
	}
}
