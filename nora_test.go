package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestNoraRulesOff(t *testing.T) {
	wa := &fakeWA{state: "connected"}
	s := &Server{wa: wa, inbox: newTestInbox(t), maxLen: 4096, sendTimeout: time.Second, start: time.Now(),
		rules: newRules(loadNora(func(string) string { return "" }), "", wa)}
	h := s.routes()
	if code, out := call(t, h, "GET", "/health", ""); code != 200 || len(out["rules"].([]any)) != 0 {
		t.Fatalf("health %v", out)
	}
	call(t, h, "POST", "/send", `{"chatId":"1@s.whatsapp.net","message":"claude lead 0042"}`)
	if wa.sent[0] != "1@s.whatsapp.net|claude lead 0042" {
		t.Fatalf("rules must be off without env: %v", wa.sent)
	}
}

func TestNoraSendRules(t *testing.T) {
	dir := t.TempDir()
	optout, quiet, held, meta := filepath.Join(dir, "optout.json"), filepath.Join(dir, "hq_quiet.json"), filepath.Join(dir, "hq_held.jsonl"), filepath.Join(dir, ".env.meta")
	os.WriteFile(optout, []byte(`{"9@s.whatsapp.net":{"at":"x","chat":"9@s.whatsapp.net","replied":true}}`), 0o600)
	os.WriteFile(quiet, []byte(`{"enabled":true,"hold":["NORA \\| NEW LEAD","(?<=bad)"]}`), 0o600)
	var graph []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		if r.Header.Get("Authorization") != "Bearer tok" || r.URL.Path != "/v21.0/me/messages" {
			t.Errorf("graph request %s %s", r.URL.Path, r.Header.Get("Authorization"))
		}
		graph = append(graph, m)
		w.Write([]byte(`{"message_id":"m1"}`))
	}))
	defer srv.Close()
	old := metaGraph
	metaGraph = srv.URL
	t.Cleanup(func() { metaGraph = old })
	os.WriteFile(meta, []byte("META_PAGE_TOKEN='tok'\n"), 0o600)

	env := map[string]string{"WHATSAPP_LEAK_BLOCK": "1", "WHATSAPP_FOUNDER_IDS": "999", "WHATSAPP_OPTOUT_FILE": optout,
		"WHATSAPP_HQ_CHAT": "hq@lid", "WHATSAPP_CRM_BASE": "https://crm.example.com", "WHATSAPP_HQ_QUIET_FILE": quiet, "WHATSAPP_HQ_HELD_FILE": held, "WHATSAPP_META_ENV": meta}
	wa := &fakeWA{state: "disconnected"}
	s := &Server{wa: wa, inbox: newTestInbox(t), maxLen: 4096, sendTimeout: time.Second, start: time.Now(),
		rules: newRules(loadNora(func(k string) string { return env[k] }), "", wa)}
	h := s.routes()
	if _, out := call(t, h, "GET", "/health", ""); len(out["rules"].([]any)) != 5 { // all but leak_alert
		t.Fatalf("active rules %v", out["rules"])
	}

	// HQ hold and Meta work while WhatsApp is down, like bridge.js.
	if _, out := call(t, h, "POST", "/send", `{"chatId":"hq@lid","message":"NORA | NEW LEAD 0042"}`); out["held"] != true {
		t.Fatalf("hold %v", out)
	}
	if b, _ := os.ReadFile(held); !strings.Contains(string(b), `"text":"NORA | NEW LEAD 0042"`) {
		t.Fatalf("held file %s", b)
	}
	if _, out := call(t, h, "POST", "/send", `{"chatId":"ig:123","message":"*hi* there"}`); out["success"] != true || out["messageId"] != "m1" ||
		graph[0]["message"].(map[string]any)["text"] != "hi there" {
		t.Fatalf("meta %v %v", out, graph)
	}
	if code, _ := call(t, h, "POST", "/send-media", `{"chatId":"fb:5","filePath":"/x.jpg"}`); code != 400 {
		t.Fatalf("meta media %d", code)
	}

	wa.state = "connected"
	call(t, h, "POST", "/send", `{"chatId":"hq@lid","message":"NORA | NEW LEAD 0042","force":true}`)
	call(t, h, "POST", "/send", `{"chatId":"1@s.whatsapp.net","message":"the claude agent said"}`)
	call(t, h, "POST", "/send", `{"chatId":"999@s.whatsapp.net","message":"claude ok"}`)
	call(t, h, "POST", "/send", `{"chatId":"1@s.whatsapp.net","message":"こんにちは"}`)
	want := []string{"hq@lid|NORA | NEW LEAD 0042\n\n🔗 https://crm.example.com/l/0042", "1@s.whatsapp.net|" + safeLine,
		"999@s.whatsapp.net|claude ok", "1@s.whatsapp.net|" + safeLine}
	if strings.Join(wa.sent, "\n#") != strings.Join(want, "\n#") {
		t.Fatalf("sent %q", wa.sent)
	}

	// Opt-out: a LID client says stop; the chat and its phone twin are blocked on every send route.
	now := time.Now()
	s.rules.inbound(BridgeEvent{ChatID: "5@lid", SenderID: "205@s.whatsapp.net", Body: " وقف الرسايل لو سمحت!"}, now.Add(-time.Hour))
	b, _ := os.ReadFile(optout)
	var d map[string]map[string]any
	if json.Unmarshal(b, &d) != nil || d["5@lid"] == nil || d["205@s.whatsapp.net"]["chat"] != "5@lid" || d["9@s.whatsapp.net"]["replied"] != true {
		t.Fatalf("optout file %s", b)
	}
	for _, c := range []string{
		`/send|{"chatId":"205@s.whatsapp.net","message":"follow up"}`,
		`/send-poll|{"chatId":"5@lid","question":"q","options":["a","b"]}`,
		`/send-location|{"chatId":"5@lid","latitude":1,"longitude":1}`,
		`/send-media|{"chatId":"9@s.whatsapp.net","filePath":"/x.jpg"}`,
	} {
		p := strings.SplitN(c, "|", 2)
		if _, out := call(t, h, "POST", p[0], p[1]); out["error"] != "opted_out" {
			t.Fatalf("%s not refused: %v", p[0], out)
		}
	}
	// The client writes again: NORA may answer for 20 minutes, also by phone.
	s.rules.inbound(BridgeEvent{ChatID: "5@lid", Body: "عايز اسأل"}, now)
	if _, out := call(t, h, "POST", "/send", `{"chatId":"205@s.whatsapp.net","message":"اهلا"}`); out["success"] != true {
		t.Fatalf("reply inside window refused: %v", out)
	}
}

func TestStopWords(t *testing.T) {
	for _, m := range []string{"stop", "Stop please!", "وقف", "بطلوا رسايل", "كفاية خلاص", "مش عايز رسائل", "unsubscribe"} {
		if !stopRE.MatchString(m) {
			t.Errorf("%q should opt out", m)
		}
	}
	for _, m := range []string{"stop by tomorrow", "عايز اوقف الاشتراك بكرة؟ لا", "متى تقف"} {
		if stopRE.MatchString(m) {
			t.Errorf("%q should not opt out", m)
		}
	}
}

func TestOptoutWindowSurvivesRestart(t *testing.T) {
	j := filepath.Join(t.TempDir(), "journal.jsonl")
	at := time.Now().Add(-5 * time.Minute)
	line, _ := json.Marshal(map[string]any{"at": at.UnixMilli(), "event": BridgeEvent{ChatID: "7@lid", Body: "hi"}})
	os.WriteFile(j, append(line, '\n'), 0o600)
	r := newRules(noraCfg{optoutFile: filepath.Join(t.TempDir(), "o.json")}, j, nil)
	if got := r.last["7@lid"]; got.UnixMilli() != at.UnixMilli() {
		t.Fatalf("last inbound %v, want %v", got, at)
	}
}

func TestMetaChunks(t *testing.T) {
	text := strings.Repeat("مرحبا بك ", 300)
	parts := metaChunks(text, 950)
	if len(parts) < 2 {
		t.Fatal("expected chunks")
	}
	for _, p := range parts {
		if len(p) > 950 || !utf8.ValidString(p) {
			t.Fatalf("bad chunk %d bytes", len(p))
		}
	}
}
