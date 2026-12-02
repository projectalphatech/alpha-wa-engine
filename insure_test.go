package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func insureSession(t *testing.T, env map[string]string) *Session {
	t.Helper()
	db, err := openDB(filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{`CREATE TABLE alpha_events (at INTEGER NOT NULL, kind TEXT NOT NULL)`, notifySchema, metaSchema} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	rec, _ := NewReceipts(db)
	g := newGuard(loadGuard(func(k string) string { return env[k] }, nil), "", rec)
	return &Session{db: db, wa: &meow{receipts: rec}, guard: g}
}

func TestWarmupAuto(t *testing.T) {
	env := map[string]string{"WHATSAPP_NEW_CHATS_PER_DAY": "28", "WHATSAPP_WARMUP_AUTO": "1"}
	s := insureSession(t, env)
	s.initWarmup(false)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	if c := s.guard.capFor(now); c != warmupMin {
		t.Fatalf("new number cap %d", c)
	}
	s.advanceWarmup("connected", now) // day 0 starts
	s.advanceWarmup("connected", now.Add(time.Hour))
	s.advanceWarmup("disconnected", now.AddDate(0, 0, 1))
	if d := s.guard.rampDay.Load(); d != 0 {
		t.Fatalf("same day or offline must not advance: %d", d)
	}
	for i := 1; i <= 3; i++ {
		s.advanceWarmup("connected", now.AddDate(0, 0, i))
	}
	if d := s.guard.rampDay.Load(); d != 3 || s.guard.capFor(now) != 8 {
		t.Fatalf("after 3 days: day %d cap %d", d, s.guard.capFor(now))
	}
	s.record("temporary_ban")
	s.advanceWarmup("connected", now.AddDate(0, 0, 4))
	if d := s.guard.rampDay.Load(); d != 3 {
		t.Fatalf("a ban must pause the ramp: %d", d)
	}
	s.db.Exec(`DELETE FROM alpha_events`)
	s.banRisk.Store(true) // used up the day
	s.advanceWarmup("connected", now.AddDate(0, 0, 8))
	s.banRisk.Store(false)
	s.advanceWarmup("connected", now.AddDate(0, 0, 8).Add(time.Hour))
	if d := s.guard.rampDay.Load(); d != 3 {
		t.Fatalf("a day with a ban signal must not advance later that day: %d", d)
	}
	if s.advanceWarmup("connected", now.AddDate(0, 0, 9)); s.guard.rampDay.Load() != 4 {
		t.Fatal("next clean day must advance")
	}
	// Kept across restarts.
	s.guard.rampDay.Store(0)
	s.initWarmup(false)
	if d := s.guard.rampDay.Load(); d != 4 {
		t.Fatalf("reloaded day %d", d)
	}

	// Already linked before the autopilot: warm. An explicit start date turns auto off.
	old := insureSession(t, env)
	old.initWarmup(true)
	if c := old.guard.capFor(now); c != 28 {
		t.Fatalf("linked number cap %d", c)
	}
	env["WHATSAPP_WARMUP_START"] = "2026-12-01"
	if loadGuard(func(k string) string { return env[k] }, nil).auto {
		t.Fatal("start date must win over auto")
	}
}

func TestRisk(t *testing.T) {
	env := map[string]string{"WHATSAPP_RISK": "block", "WHATSAPP_CALL_REPLY": "x"}
	s := insureSession(t, env)
	g := s.guard
	g.founders = []string{"999"}
	now := time.Now()
	text := "Hello! We have a new offer on websites this week"
	for i := 1; i <= 4; i++ {
		if why := g.riskOf(fmt.Sprintf("%d@s.whatsapp.net", i), text, now); len(why) != 0 {
			t.Fatalf("send %d flagged %v", i, why)
		}
	}
	if why := g.riskOf("1@s.whatsapp.net", text, now); len(why) != 0 {
		t.Fatalf("repeat to the same chat flagged %v", why)
	}
	if why := g.riskOf("5@s.whatsapp.net", text, now); fmt.Sprint(why) != "[same_text_many_chats]" {
		t.Fatalf("fifth chat: %v", why)
	}
	if why := g.riskOf("5@s.whatsapp.net", text, now.Add(2*time.Hour)); len(why) != 0 {
		t.Fatalf("an hour later: %v", why)
	}
	if why := g.riskOf("6@s.whatsapp.net", "https://x.example/p", now); fmt.Sprint(why) != "[link_only_cold]" {
		t.Fatalf("link only: %v", why)
	}
	if why := g.riskOf("7@s.whatsapp.net", "BUY NOW BEFORE IT IS GONE FOREVER", now); fmt.Sprint(why) != "[shouting]" {
		t.Fatalf("caps: %v", why)
	}
	if g.riskOf("8@g.us", "BUY NOW BEFORE IT IS GONE FOREVER", now) != nil || g.riskOf("999@s.whatsapp.net", "https://x.example", now) != nil {
		t.Fatal("groups and founders are exempt")
	}
	g.inbound(BridgeEvent{ChatID: "7@s.whatsapp.net"}, now)
	if g.riskOf("7@s.whatsapp.net", "BUY NOW BEFORE IT IS GONE FOREVER", now) != nil {
		t.Fatal("a chat that just wrote is exempt")
	}

	wa := &fakeWA{state: "connected"}
	reply := strings.Repeat("Sorry, I can't take calls. Text me. ", 2)
	srv := &Server{wa: wa, inbox: newTestInbox(t), maxLen: 4096, sendTimeout: time.Second, start: time.Now(), guard: g, callReply: reply}
	h := srv.routes()
	for i := 20; i < 27; i++ { // the call reply repeats by design
		if _, out := call(t, h, "POST", "/send", fmt.Sprintf(`{"chatId":"%d@s.whatsapp.net","message":%q}`, i, reply)); out["success"] != true {
			t.Fatalf("call reply %d refused %v", i, out)
		}
	}
	if _, out := call(t, h, "POST", "/send", `{"chatId":"30@s.whatsapp.net","message":"WIN A FREE PHONE TODAY CLICK HERE"}`); out["error"] != "risk_blocked" || fmt.Sprint(out["risk"]) != "[shouting]" {
		t.Fatalf("block mode %v", out)
	}
	g.risk = "warn"
	if _, out := call(t, h, "POST", "/send", `{"chatId":"30@s.whatsapp.net","message":"WIN A FREE PHONE TODAY CLICK HERE"}`); out["success"] != true || fmt.Sprint(out["risk"]) != "[shouting]" {
		t.Fatalf("warn mode %v", out)
	}
	if _, out := call(t, h, "GET", "/health", ""); !strings.Contains(fmt.Sprint(out["rules"]), "risk:warn") {
		t.Fatalf("health rules %v", out["rules"])
	}
}

func TestBanRisk(t *testing.T) {
	s := insureSession(t, map[string]string{})
	now := time.Now()
	for i := 0; i < 40; i++ {
		id := fmt.Sprint("m", i)
		s.wa.receipts.Sent(id, fmt.Sprintf("%d@s.whatsapp.net", i), now.Add(-2*time.Hour))
		if i < 28 {
			s.wa.receipts.Mark([]string{id}, "delivered", now.Add(-2*time.Hour))
		}
	}
	s.wa.receipts.Sent("fresh", "1@s.whatsapp.net", now) // too new to count
	s.checkBanRisk(now)
	if !s.banRisk.Load() || s.countSince("ban_risk", time.Hour) != 1 {
		t.Fatal("12 of 40 undelivered must warn")
	}
	s.checkBanRisk(now.Add(time.Minute))
	if s.countSince("ban_risk", time.Hour) != 1 {
		t.Fatal("warn once a day")
	}
	s.wa.receipts.Mark([]string{"m28", "m29", "m30"}, "delivered", now)
	s.checkBanRisk(now)
	if s.banRisk.Load() {
		t.Fatal("9 of 40 is fine")
	}
}
