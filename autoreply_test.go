package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAutoReply(t *testing.T) {
	var got struct {
		Model    string              `json:"model"`
		Messages []map[string]string `json:"messages"`
	}
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(401)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Write([]byte(`{"choices":[{"message":{"content":" 200 EGP "}}]}`))
	}))
	defer llm.Close()
	dir := t.TempDir()
	prompt, optout := filepath.Join(dir, "p.txt"), filepath.Join(dir, "optout.json")
	os.WriteFile(prompt, []byte("You sell shirts."), 0o600)
	os.WriteFile(optout, []byte(`{"9@s.whatsapp.net":{"at":"x","chat":"9@s.whatsapp.net","replied":true}}`), 0o600)
	env := map[string]string{"WHATSAPP_AUTOREPLY_URL": llm.URL, "WHATSAPP_AUTOREPLY_KEY": "k", "WHATSAPP_AUTOREPLY_PROMPT_FILE": prompt,
		"WHATSAPP_OPTOUT_FILE": optout}
	a := loadAutoReply(func(k string) string { return env[k] })
	now := time.Now()
	text := BridgeEvent{Body: "hi", NativeType: "conversation", Timestamp: now.Unix()}
	if loadAutoReply(func(string) string { return "" }).wants(text, now) || !a.wants(text, now) {
		t.Fatal("auto-reply must be off without the URL, and on with it")
	}
	group, paused, reaction, stale := text, text, text, text
	group.IsGroup, paused.paused, reaction.NativeType, stale.Timestamp = true, true, "reactionMessage", now.Add(-10*time.Minute).Unix()
	for _, ev := range []BridgeEvent{group, paused, reaction, stale} {
		if a.wants(ev, now) {
			t.Fatalf("answered %+v", ev)
		}
	}

	db, err := openDB(filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hist, _ := NewHistory(db, 30)
	hist.In(BridgeEvent{MessageID: "A1", ChatID: "1@s.whatsapp.net", Timestamp: now.Add(-time.Minute).Unix(), Body: "hello"})
	ev := BridgeEvent{MessageID: "A2", ChatID: "1@s.whatsapp.net", Timestamp: now.Unix(), Body: "price?"}
	hist.In(ev)
	wa := &fakeWA{state: "connected"}
	s := &Server{wa: wa, inbox: newTestInbox(t), maxLen: 4096, sendTimeout: time.Second, start: time.Now(), history: hist,
		rules: newRules(loadNora(func(k string) string { return env[k] }), "", wa)}
	h := s.routes()

	out, err := a.run(hist, h, ev)
	if err != nil || out["success"] != true || len(wa.sent) != 1 || wa.sent[0] != "1@s.whatsapp.net|200 EGP" {
		t.Fatalf("run = %v %v, sent %v", out, err, wa.sent)
	}
	if len(got.Messages) != 3 || got.Messages[0]["role"] != "system" || got.Messages[1]["content"] != "hello" || got.Messages[2]["content"] != "price?" {
		t.Fatalf("prompt sent %v", got.Messages)
	}
	// A newer message in the chat gets the reply instead: no second send.
	hist.In(BridgeEvent{MessageID: "A3", ChatID: "1@s.whatsapp.net", Timestamp: now.Unix() + 1, Body: "and size?"})
	if out, err := a.run(hist, h, ev); out != nil || err != nil || len(wa.sent) != 1 {
		t.Fatalf("burst answered twice: %v %v %v", out, err, wa.sent)
	}
	// The answer goes through /send, so an opted-out contact is refused.
	if out, _ := a.run(nil, h, BridgeEvent{ChatID: "9@s.whatsapp.net", Body: "hi"}); out["error"] != "opted_out" || len(wa.sent) != 1 {
		t.Fatalf("opted-out reply = %v, sent %v", out, wa.sent)
	}
	a.key = "bad"
	if _, err := a.run(nil, h, ev); err == nil {
		t.Fatal("HTTP 401 was not an error")
	}
}
