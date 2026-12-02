package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeNumber is a managed number on a fake WhatsApp client, with a real DB for events.
func fakeNumber(t *testing.T, name, state string, rules *rules) (*managed, *fakeWA) {
	t.Helper()
	db, err := openDB(filepath.Join(t.TempDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{`CREATE TABLE alpha_events (at INTEGER NOT NULL, kind TEXT NOT NULL)`, notifySchema} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	wa := &fakeWA{state: state}
	s := &Session{c: config{name: name}, db: db, wa: &meow{}}
	s.wa.state.Store(state)
	s.routes = (&Server{wa: wa, inbox: newTestInbox(t), maxLen: 100, sendTimeout: 1e9, rules: rules}).routes()
	return &managed{reg: registration{Session: "/" + name, Mode: "bot"}, s: s}, wa
}

func TestFailover(t *testing.T) {
	optout := filepath.Join(t.TempDir(), "optout.json")
	os.WriteFile(optout, []byte(`{"9@s.whatsapp.net":{"at":"x","chat":"9@s.whatsapp.net","replied":true}}`), 0o600)
	wa0 := &fakeWA{}
	a, waA := fakeNumber(t, "a", "logged_out", newRules(loadNora(func(k string) string { return map[string]string{"WHATSAPP_OPTOUT_FILE": optout}[k] }), "", wa0))
	b, waB := fakeNumber(t, "b", "connected", nil)
	m := &Manager{file: filepath.Join(t.TempDir(), "sessions.json"), list: map[string]*managed{"a": a, "b": b}}
	h := m.routes(testToken)
	put := func(id, body string) int {
		req := httptest.NewRequest("PUT", "/sessions/"+id+"/standby", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+testToken)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	send := func(chat string) (int, string, map[string]any) {
		req := httptest.NewRequest("POST", "/n/a/send", strings.NewReader(`{"chatId":"`+chat+`","message":"hi"}`))
		req.Header.Set("Authorization", "Bearer "+testToken)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var o map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &o)
		return rec.Code, rec.Header().Get("X-Alpha-Failover"), o
	}
	if code, _, _ := send("1@s.whatsapp.net"); code != 503 {
		t.Fatalf("no standby: %d, want 503", code)
	}
	if put("a", `{"standby":"a"}`) != 400 || put("a", `{"standby":"zz"}`) != 400 {
		t.Fatal("self and unknown standby must be refused")
	}
	if put("a", `{"standby":"b"}`) != 200 || put("b", `{"standby":"a"}`) != 400 {
		t.Fatal("set standby, refuse the loop back")
	}
	if code, via, _ := send("1@s.whatsapp.net"); code != 200 || via != "b" || len(waB.sent) != 1 || len(waA.sent) != 0 {
		t.Fatalf("failover: %d via %q, b sent %v", code, via, waB.sent)
	}
	if m.get("a").s.countSince("failover", 3600e9) != 1 {
		t.Fatal("failover not recorded")
	}
	if _, via, out := send("9@s.whatsapp.net"); via != "" || out["error"] != "opted_out" || len(waB.sent) != 1 {
		t.Fatalf("the primary's opt-out must win: via %q %v", via, out)
	}
	req := httptest.NewRequest("POST", "/n/a/send-poll", strings.NewReader(`{"chatId":"9@s.whatsapp.net","question":"q","options":["a","b"]}`))
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("X-Alpha-Failover") != "" || !strings.Contains(rec.Body.String(), "opted_out") {
		t.Fatalf("poll to an opted-out contact: %s", rec.Body.String())
	}
	m.get("a").s.wa.state.Store("disconnected") // a reconnect is not down
	if code, via, _ := send("1@s.whatsapp.net"); code != 503 || via != "" {
		t.Fatalf("plain disconnect: %d via %q", code, via)
	}
}
