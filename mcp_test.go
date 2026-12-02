package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

func TestHistory(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if h, _ := NewHistory(db, 0); h != nil {
		t.Fatal("days 0 must turn history off")
	}
	h, err := NewHistory(db, 30)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	h.In(BridgeEvent{MessageID: "A1", ChatID: "1@s.whatsapp.net", SenderID: "1@s.whatsapp.net", SenderName: "Sara", Timestamp: now.Add(-3 * time.Minute).Unix(), Body: "price of 100% cotton?"})
	h.In(BridgeEvent{MessageID: "A1", ChatID: "1@s.whatsapp.net", Timestamp: now.Unix(), Body: "dup"}) // same id: ignored
	h.Out("B1", "1@s.whatsapp.net", &waE2E.Message{Conversation: proto.String("200 EGP")}, now.Add(-2*time.Minute))
	h.Out("B2", "2@s.whatsapp.net", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("menu")}}, now.Add(-time.Minute))
	h.In(BridgeEvent{MessageID: "OLD", ChatID: "3@s.whatsapp.net", Timestamp: now.Add(-40 * 24 * time.Hour).Unix(), Body: "old"})
	h.prune(now)
	// A LID chat: our earlier send went to the phone JID; the reply shows the pair and merges them.
	h.Out("B3", "205@s.whatsapp.net", &waE2E.Message{Conversation: proto.String("hi")}, now.Add(-5*time.Minute))
	h.Out("B4", "5@lid", &waE2E.Message{Conversation: proto.String("before pair")}, now.Add(-5*time.Minute))
	h.In(BridgeEvent{MessageID: "C1", ChatID: "5@lid", SenderID: "205@s.whatsapp.net", Timestamp: now.Add(-4 * time.Minute).Unix(), Body: "hey"})
	h.Out("B5", "5@lid", &waE2E.Message{Conversation: proto.String("after pair")}, now.Add(-4*time.Minute))

	rt := (&Server{history: h}).routes()
	get := func(path string) []map[string]any {
		req := httptest.NewRequest("GET", path, nil)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		var out []map[string]any
		if json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("%s: %s", path, rec.Body)
		}
		return out
	}
	if m := get("/history?chatId=5@lid"); len(m) != 4 || m[0]["chatId"] != "205@s.whatsapp.net" {
		t.Fatalf("lid twin %v", m)
	}
	chats := get("/chats")
	if len(chats) != 3 || chats[0]["chatId"] != "2@s.whatsapp.net" || chats[1]["name"] != "Sara" || chats[1]["messages"] != 2.0 ||
		chats[1]["last"].(map[string]any)["body"] != "200 EGP" {
		t.Fatalf("chats %v", chats)
	}
	if m := get("/history?chatId=1@s.whatsapp.net"); len(m) != 2 || m[0]["id"] != "B1" || m[0]["fromMe"] != true || m[1]["body"] != "price of 100% cotton?" {
		t.Fatalf("history %v", m)
	}
	if m := get("/history?q=100%25"); len(m) != 1 || m[0]["id"] != "A1" {
		t.Fatalf("search %v", m)
	}
	if m := get("/history?q=0%25+c"); len(m) != 1 { // % is literal, not a wildcard
		t.Fatalf("literal %% %v", m)
	}
	if m := get("/history?q=1_0"); len(m) != 0 {
		t.Fatalf("_ must be literal: %v", m)
	}
	if m := get("/history?chatId=1@s.whatsapp.net&before=" + jsonNum(now.Add(-150*time.Second).Unix()) + "&limit=1"); len(m) != 1 || m[0]["id"] != "A1" {
		t.Fatalf("before %v", m)
	}
	if m := get("/history?chatId=2@s.whatsapp.net"); len(m) != 1 || m[0]["type"] != "image" || m[0]["body"] != "menu" {
		t.Fatalf("image %v", m)
	}
}

func jsonNum(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestMCP(t *testing.T) {
	wa := &fakeWA{state: "connected"}
	optout := filepath.Join(t.TempDir(), "optout.json")
	os.WriteFile(optout, []byte(`{"9@s.whatsapp.net":{"at":"x","chat":"9@s.whatsapp.net","replied":true}}`), 0o600)
	env := map[string]string{"WHATSAPP_OPTOUT_FILE": optout}
	db, err := openDB(filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sc, _ := NewSchedule(db)
	s := &Server{wa: wa, inbox: newTestInbox(t), maxLen: 100, sendTimeout: time.Second, start: time.Now(), sched: sc,
		rules: newRules(loadNora(func(k string) string { return env[k] }), "", wa)}
	rt := s.routes()
	host := mcpHost{
		numbers: func() []map[string]any { return []map[string]any{{"number": "main", "status": wa.state}} },
		route: func(n string) http.Handler {
			if n == "main" {
				return rt
			}
			return nil
		},
	}
	ts := httptest.NewServer(http.HandlerFunc(host.serve))
	defer ts.Close()
	rpc := func(body string) (int, map[string]any) {
		res, err := http.Post(ts.URL, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	tool := func(name, args string) (string, bool) {
		_, out := rpc(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`)
		r, ok := out["result"].(map[string]any)
		if !ok {
			t.Fatalf("%s: %v", name, out)
		}
		return r["content"].([]any)[0].(map[string]any)["text"].(string), r["isError"].(bool)
	}

	if _, out := rpc(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`); out["result"].(map[string]any)["protocolVersion"] != "2025-03-26" {
		t.Fatalf("initialize %v", out)
	}
	if _, out := rpc(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`); out["result"].(map[string]any)["protocolVersion"] != mcpVersions[0] {
		t.Fatalf("unknown version %v", out)
	}
	if code, _ := rpc(`{"jsonrpc":"2.0","method":"notifications/initialized"}`); code != 202 {
		t.Fatalf("notification = %d", code)
	}
	_, out := rpc(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if n := len(out["result"].(map[string]any)["tools"].([]any)); n != 13 {
		t.Fatalf("tools = %d", n)
	}
	if _, out := rpc(`{"jsonrpc":"2.0","id":3,"method":"nope"}`); out["error"].(map[string]any)["code"] != -32601.0 {
		t.Fatalf("unknown method %v", out)
	}
	if code, _ := rpc(`not json`); code != 400 {
		t.Fatal("bad json accepted")
	}

	if text, isErr := tool("send_text", `{"chatId":"+20 100 000 0001","text":"hello"}`); isErr || !strings.Contains(text, `"success":true`) {
		t.Fatalf("send_text %s", text)
	}
	if len(wa.sent) != 1 || wa.sent[0] != "201000000001@s.whatsapp.net|hello" {
		t.Fatalf("sent %q", wa.sent)
	}
	if text, isErr := tool("send_text", `{"chatId":"9@s.whatsapp.net","text":"x"}`); !isErr || !strings.Contains(text, "opted_out") || len(wa.sent) != 1 {
		t.Fatalf("opted-out chat through MCP: %s %q", text, wa.sent)
	}
	if text, isErr := tool("schedule_send", `{"chatId":"1@s.whatsapp.net","text":"later","at":"`+jsonNum(time.Now().Add(time.Hour).Unix())+`","repeat":"daily"}`); isErr {
		t.Fatalf("schedule_send with unix seconds: %s", text)
	}
	if text, _ := tool("list_scheduled", `{}`); !strings.Contains(text, "later") || !strings.Contains(text, "daily") {
		t.Fatalf("list_scheduled %s", text)
	}
	if text, isErr := tool("send_text", `{"number":"other","chatId":"1@s.whatsapp.net","text":"x"}`); !isErr || !strings.Contains(text, "no such number") {
		t.Fatalf("unknown number %s", text)
	}
	wa.state = "disconnected" // the route's own guard answers, MCP reports it as an error
	if _, isErr := tool("send_text", `{"chatId":"1@s.whatsapp.net","text":"x"}`); !isErr || len(wa.sent) != 1 {
		t.Fatalf("send while disconnected: err=%v sent=%q", isErr, wa.sent)
	}
	if text, isErr := tool("number_health", `{}`); isErr || !strings.Contains(text, `"status":"disconnected"`) {
		t.Fatalf("health %s", text)
	}
	if text, isErr := tool("list_chats", `{}`); isErr || text != "[]" {
		t.Fatalf("list_chats with history off %s", text)
	}
	if text, _ := tool("list_numbers", `{}`); !strings.Contains(text, `"number":"main"`) {
		t.Fatalf("list_numbers %s", text)
	}
	if _, out := rpc(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"nope","arguments":{}}}`); out["error"] == nil {
		t.Fatal("unknown tool accepted")
	}
}

func TestMCPScope(t *testing.T) {
	m, err := NewManager(t.TempDir(), waLog.Noop)
	if err != nil {
		t.Fatal(err)
	}
	h := m.mcpHost("a")
	if h.route("b") != nil {
		t.Fatal("scoped host opened another number")
	}
	if rows := h.numbers(); len(rows) != 0 {
		t.Fatalf("rows %v", rows)
	}
}

// Every route in the code is in openapi.yaml with its method.
func TestOpenAPICoversRoutes(t *testing.T) {
	spec := map[string]map[string]bool{}
	path := ""
	for _, line := range strings.Split(string(openapiYAML), "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "  /") && strings.HasSuffix(line, ":"):
			path = strings.TrimSuffix(strings.TrimSpace(line), ":")
			spec[path] = map[string]bool{}
		case path != "" && strings.HasPrefix(line, "    ") && !strings.HasPrefix(line, "     "):
			spec[path][strings.TrimSuffix(strings.Fields(line)[0], ":")] = true
		}
	}
	re := regexp.MustCompile(`HandleFunc\("([A-Z]+) ([^"]+)"`)
	for _, f := range []string{"http.go", "manager.go"} {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(src), -1) {
			if !spec[m[2]][strings.ToLower(m[1])] {
				t.Errorf("%s %s (%s) is not in openapi.yaml", m[1], m[2], f)
			}
		}
	}
	if !spec["/openapi.yaml"]["get"] || len(spec) < 30 {
		t.Fatalf("spec parse looks wrong: %d paths", len(spec))
	}
	h := (&Manager{list: map[string]*managed{}}).routes(testToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/openapi.yaml", nil))
	if rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), "openapi: 3") {
		t.Fatalf("GET /openapi.yaml without token = %d", rec.Code)
	}
}
