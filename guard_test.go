package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGuard(t *testing.T) {
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rec, _ := NewReceipts(db)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	// 7 wrote three days ago: not exempt, but not a new chat either. Group lines are skipped.
	j := filepath.Join(dir, "journal.jsonl")
	os.WriteFile(j, []byte(fmt.Sprintf(`{"at":%d,"event":{"chatId":"7@s.whatsapp.net"}}`+"\n"+`{"at":%d,"event":{"chatId":"8@g.us","isGroup":true}}`+"\n",
		now.AddDate(0, 0, -3).UnixMilli(), now.UnixMilli())), 0o600)

	env := map[string]string{"WHATSAPP_NEW_CHATS_PER_DAY": "2"}
	if newGuard(loadGuard(func(string) string { return "" }, nil), j, rec) != nil {
		t.Fatal("guard must be off without env")
	}
	g := newGuard(loadGuard(func(k string) string { return env[k] }, []string{"999"}), j, rec)
	send := func(chat string) int {
		n, _ := g.check(chat, now)
		if n == 0 {
			rec.Sent(chat+fmt.Sprint(now.UnixNano()), chat, now)
			now = now.Add(time.Second)
		}
		return n
	}
	// Sends to a group and a founder never use a new-chat slot.
	if send("8@g.us") != 0 || send("999@s.whatsapp.net") != 0 {
		t.Fatal("group and founder must pass")
	}
	if send("1@s.whatsapp.net") != 0 || send("2@s.whatsapp.net") != 0 || send("1@s.whatsapp.net") != 0 {
		t.Fatal("first two new chats, and a repeat, must pass")
	}
	if n := send("3@s.whatsapp.net"); n <= 0 || n > 12*3600+1 {
		t.Fatalf("third new chat: retryAfter %d, want until midnight", n)
	}
	for _, c := range []string{"7@s.whatsapp.net", "999@s.whatsapp.net", "8@g.us"} {
		if send(c) != 0 {
			t.Fatalf("%s must pass (wrote before, founder, group)", c)
		}
	}
	// A LID client writes; its phone twin may be answered.
	g.inbound(BridgeEvent{ChatID: "55@lid", SenderID: "3@s.whatsapp.net"}, now)
	if send("3@s.whatsapp.net") != 0 {
		t.Fatal("reply to a client who just wrote was limited")
	}

	g.warmup = now.AddDate(0, 0, -1)
	g.perDay = 28
	if c := g.capFor(now); c != warmupMin {
		t.Fatalf("warm-up day 2 cap %d", c)
	}
	if g.warmup = now.AddDate(0, 0, -13); g.capFor(now) != 28 {
		t.Fatalf("warm-up day 14 cap %d", g.capFor(now))
	}

	gap := &guard{guardCfg: guardCfg{minGap: 60 * time.Millisecond}, wrote: map[string]time.Time{}}
	t0 := time.Now()
	_, w1 := gap.check("a@s.whatsapp.net", t0)
	_, w2 := gap.check("a@s.whatsapp.net", t0.Add(10*time.Millisecond))
	_, w3 := gap.check("b@s.whatsapp.net", t0.Add(20*time.Millisecond))
	_, w4 := gap.check("c@s.whatsapp.net", t0.Add(20*time.Millisecond)) // queued behind b's reserved slot
	if w1 != 0 || w2 != 0 || w3 != 50*time.Millisecond || w4 != 110*time.Millisecond {
		t.Fatalf("gap waits %v %v %v %v", w1, w2, w3, w4)
	}

	if (&guard{guardCfg: guardCfg{typing: true}}).typingFor("1@s.whatsapp.net", strings.Repeat("x", 500)) != 5*time.Second {
		t.Fatal("typing must stop at 5 s")
	}
	var off *guard
	if n, w := off.check("x", now); n != 0 || w != 0 || off.typingFor("x", "hi") != 0 {
		t.Fatal("nil guard must allow")
	}

	g.warmup = time.Time{}
	g.perDay = 2
	rec.Sent("h1", "1@s.whatsapp.net", time.Now()) // the handler uses the real clock
	rec.Sent("h2", "2@s.whatsapp.net", time.Now())
	wa := &fakeWA{state: "connected"}
	s := &Server{wa: wa, inbox: newTestInbox(t), maxLen: 4096, sendTimeout: time.Second, start: time.Now(), guard: g}
	h := s.routes()
	if _, out := call(t, h, "POST", "/send", `{"chatId":"4@s.whatsapp.net","message":"hi"}`); out["error"] != "rate_limited" || len(wa.sent) != 0 {
		t.Fatalf("send over cap %v %v", out, wa.sent)
	}
	if _, out := call(t, h, "GET", "/health", ""); fmt.Sprint(out["rules"]) != "[new_chats_per_day:2]" {
		t.Fatalf("health rules %v", out["rules"])
	}
}
