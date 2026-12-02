package main

import (
	"testing"
	"time"
)

func TestTakeover(t *testing.T) {
	if newTakeover(0) != nil {
		t.Fatal("takeover must be off without WHATSAPP_TAKEOVER_MIN")
	}
	tk := newTakeover(30)
	now := time.Now()
	if _, ok := tk.mark(now.Add(-time.Hour), now, "7@s.whatsapp.net"); ok {
		t.Fatal("an hour-old phone message started a pause")
	}
	if _, ok := tk.mark(now, now, "5@lid", "6@s.whatsapp.net"); !ok {
		t.Fatal("phone send did not pause")
	}
	founders := []string{"8"}
	s := &Server{wa: &fakeWA{state: "connected"}, inbox: newTestInbox(t), maxLen: 100, sendTimeout: time.Second, takeover: tk, founders: founders}
	h := s.routes()
	// The phone twin of the @lid chat is paused too.
	code, out := call(t, h, "POST", "/send", `{"chatId":"6@s.whatsapp.net","message":"hi"}`)
	if code != 200 || out["error"] != "human_active" || out["retryAfter"].(float64) < 1700 {
		t.Fatalf("send to paused chat = %d %v", code, out)
	}
	if _, out := call(t, h, "POST", "/send-poll", `{"chatId":"5@lid","question":"q","options":["a","b"]}`); out["error"] != "human_active" {
		t.Fatalf("poll to paused chat = %v", out)
	}
	tk.mark(now, now, "8@s.whatsapp.net")
	if _, out := call(t, h, "POST", "/send", `{"chatId":"8@s.whatsapp.net","message":"hi"}`); out["success"] != true {
		t.Fatalf("founder chat was paused: %v", out)
	}
	if _, out := call(t, h, "POST", "/chat/6@s.whatsapp.net/resume", ``); out["resumed"] != true {
		t.Fatalf("resume = %v", out)
	}
	if _, out := call(t, h, "POST", "/send", `{"chatId":"5@lid","message":"hi"}`); out["success"] != true {
		t.Fatalf("resume left the @lid twin paused: %v", out)
	}
	if _, out := call(t, (&Server{wa: &fakeWA{}}).routes(), "POST", "/chat/1@lid/resume", ``); out["resumed"] != false {
		t.Fatalf("resume with takeover off = %v", out)
	}
}
