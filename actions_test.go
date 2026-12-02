package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestReactRevokeContact(t *testing.T) {
	wa := &fakeWA{state: "connected"}
	s := &Server{wa: wa, inbox: newTestInbox(t), maxLen: 100, sendTimeout: time.Second, start: time.Now()}
	h := s.routes()

	// DM: the reacted message is the client's, so sender = the chat.
	if code, out := call(t, h, "POST", "/react", `{"chatId":"1@s.whatsapp.net","messageId":"A1","emoji":"👍"}`); code != 200 || out["success"] != true {
		t.Fatalf("react %d %v", code, out)
	}
	// Own message, empty emoji = remove.
	call(t, h, "POST", "/react", `{"chatId":"1@s.whatsapp.net","messageId":"A2","fromMe":true}`)
	if code, _ := call(t, h, "POST", "/react", `{"chatId":"9-9@g.us","messageId":"A3","emoji":"x"}`); code != 400 {
		t.Fatalf("group react without participant = %d", code)
	}
	if code, _ := call(t, h, "POST", "/revoke", `{"chatId":"1@s.whatsapp.net","messageId":"A2"}`); code != 200 {
		t.Fatalf("revoke = %d", code)
	}
	if code, _ := call(t, h, "POST", "/revoke", `{"chatId":"1@s.whatsapp.net"}`); code != 400 {
		t.Fatalf("revoke without id = %d", code)
	}
	code, out := call(t, h, "POST", "/send-contact", `{"chatId":"1@s.whatsapp.net","name":"Support","phone":"+20 100 000 0000"}`)
	if code != 200 || out["messageId"] != "C1" {
		t.Fatalf("contact %d %v", code, out)
	}
	want := "react|A1|1@s.whatsapp.net|👍,react|A2||,revoke|A2,contact|Support|201000000000"
	if got := strings.Join(wa.sent, ","); got != want {
		t.Fatalf("sent %s", got)
	}
	if v := vcard("A;B\nC", "2010"); !strings.Contains(v, "FN:A B C\n") || !strings.Contains(v, "waid=2010:+2010") {
		t.Fatalf("vcard %q", v)
	}
}

func TestStickerWebp(t *testing.T) {
	wa := &fakeWA{state: "connected"}
	s := &Server{wa: wa, inbox: newTestInbox(t), maxLen: 100, sendTimeout: time.Second, start: time.Now()}
	p := filepath.Join(t.TempDir(), "s.webp")
	os.WriteFile(p, []byte("RIFF"), 0o600)
	code, _ := call(t, s.routes(), "POST", "/send-media", `{"chatId":"1@s.whatsapp.net","mediaType":"sticker","caption":"x","filePath":`+strconv.Quote(p)+`}`)
	if code != 200 || len(wa.media) != 1 || wa.media[0].Kind != "sticker" || wa.media[0].Mime != "image/webp" || wa.media[0].Caption != "" {
		t.Fatalf("sticker %d %+v", code, wa.media)
	}
}

func TestCallConfigAndEvent(t *testing.T) {
	env := map[string]string{"WHATSAPP_REJECT_CALLS": "1", "WHATSAPP_CALL_REPLY": " busy, text me "}
	c := buildConfig(config{}, func(k string) string { return env[k] })
	if !c.rejectCalls || c.callReply != "busy, text me" {
		t.Fatalf("config %v %q", c.rejectCalls, c.callReply)
	}
	now := time.Now()
	gate := config{rejectCalls: true, mode: "bot", allowed: map[string]bool{"1": true}, maxMsgAge: time.Minute}
	for _, x := range []struct {
		c         config
		from, alt string
		at        time.Time
		want      bool
	}{
		{gate, "1@lid", "", now, true},
		{gate, "9@lid", "1@s.whatsapp.net", now, true},  // allowed by its phone twin
		{gate, "2@lid", "", now, false},                 // not on the allowlist
		{gate, "1@lid", "", now.Add(-time.Hour), false}, // replayed after a reconnect
		{config{rejectCalls: true, mode: "self", allowAll: true}, "1@lid", "", now, false},
		{config{mode: "bot", allowAll: true}, "1@lid", "", now, false}, // feature off
	} {
		if got := callAllowed(x.c, x.from, x.alt, x.at, now); got != x.want {
			t.Fatalf("callAllowed(%s, %s) = %v", x.from, x.alt, got)
		}
	}
	ev := callEvent("1@lid", "C9", time.Unix(5, 0))
	if ev.MessageID != "call-C9" || ev.NativeType != "call" || ev.Body != "[call]" || ev.Timestamp != 5 {
		t.Fatalf("event %+v", ev)
	}
}
