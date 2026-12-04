package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	waLog "go.mau.fi/whatsmeow/util/log"
)

const testToken = "test-token-test-token-test"

func do(t *testing.T, method, url, token, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func regBody(session string) string {
	b, _ := json.Marshal(registration{Session: session, Mode: "bot"})
	return string(b)
}

// Unpaired numbers never dial WhatsApp, so this runs offline.
func TestManager(t *testing.T) {
	data, a, b := t.TempDir(), t.TempDir(), t.TempDir()
	m, err := NewManager(data, waLog.Noop)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(m.routes(testToken))
	defer ts.Close()

	for _, path := range []string{"/sessions", "/n/a/health", "/sessions/a/qr"} {
		if code, _ := do(t, "GET", ts.URL+path, "wrong", ""); code != 401 {
			t.Fatalf("%s without token: %d", path, code)
		}
	}
	for id, dir := range map[string]string{"a": a, "b": b} {
		if code, out := do(t, "PUT", ts.URL+"/sessions/"+id, testToken, regBody(dir)); code != 200 {
			t.Fatalf("put %s: %d %s", id, code, out)
		}
	}
	if code, _ := do(t, "PUT", ts.URL+"/sessions/c", testToken, regBody(a)); code != 409 {
		t.Fatalf("shared session folder: %d", code)
	}
	if code, out := do(t, "GET", ts.URL+"/metrics", testToken, ""); code != 200 || !strings.Contains(out, `alpha_wa_up{number="a"} 0`) ||
		!strings.Contains(out, "# TYPE alpha_wa_sent_24h gauge") {
		t.Fatalf("metrics %d %s", code, out)
	}
	if code, _ := do(t, "GET", ts.URL+"/metrics", "", ""); code != 401 {
		t.Fatalf("metrics without token = %d", code)
	}
	for _, bad := range []string{"/sessions/Bad.Id", "/sessions/..%2Fx"} {
		if code, _ := do(t, "PUT", ts.URL+bad, testToken, regBody(t.TempDir())); code != 400 {
			t.Fatalf("%s: %d", bad, code)
		}
	}
	if c := (registration{Session: a, Mode: "bot"}).config(); c.dmPairing || allowed(c, "201000000000@s.whatsapp.net") {
		t.Fatal("a number registered without an allowlist must accept nobody")
	}

	// Each number keeps its own queue.
	if err := m.get("a").s.inbox.Push(BridgeEvent{Body: "only a"}); err != nil {
		t.Fatal(err)
	}
	if _, out := do(t, "GET", ts.URL+"/n/b/messages", testToken, ""); strings.Contains(out, "only a") {
		t.Fatalf("b read a's message: %s", out)
	}
	if _, out := do(t, "GET", ts.URL+"/n/a/messages", testToken, ""); !strings.Contains(out, "only a") {
		t.Fatalf("a lost its message: %s", out)
	}

	if code, out := do(t, "GET", ts.URL+"/dashboard", "", ""); code != 200 || !strings.Contains(out, "alpha-wa") || strings.Contains(out, testToken) {
		t.Fatalf("dashboard: %d", code)
	}
	if code, _ := do(t, "POST", ts.URL+"/dashboard", "", ""); code != 401 {
		t.Fatal("only GET /dashboard is open")
	}
	m.get("a").s.record("message")
	if _, out := do(t, "GET", ts.URL+"/sessions", testToken, ""); !strings.Contains(out, `"lastMessageAt":`) || strings.Contains(out, `"connectedSince"`) {
		t.Fatalf("times: %s", out)
	}
	hooksURL := ts.URL + "/sessions/a/webhooks"
	if code, out := do(t, "PUT", hooksURL, testToken, `{"urls":["http://127.0.0.1:1/hook"]}`); code != 200 {
		t.Fatalf("webhooks: %d %s", code, out)
	}
	for _, bad := range []string{`{}`, `{"urls":["file:///etc/passwd"]}`, `{"urls":["nohost"]}`, `{"urls":[{"url":"http://x.test","events":["nope"]}]}`, `{"urls":[5]}`} {
		if code, _ := do(t, "PUT", hooksURL, testToken, bad); code != 400 {
			t.Fatalf("bad webhooks %s: %d", bad, code)
		}
	}
	// Hermes re-registering a number must not wipe them.
	do(t, "PUT", ts.URL+"/sessions/a", testToken, regBody(a))
	if _, out := do(t, "GET", hooksURL, testToken, ""); !strings.Contains(out, "127.0.0.1:1/hook") {
		t.Fatalf("webhooks lost on re-register: %s", out)
	}
	journalPath := m.get("a").s.c.journal
	_ = os.Remove(journalPath)
	t.Cleanup(func() { _ = os.Remove(journalPath) })
	journal(journalPath, BridgeEvent{ChatID: "201@s.whatsapp.net", Body: "first"})
	journal(journalPath, BridgeEvent{SenderName: "Test", Body: strings.Repeat("م", 300)})
	if got := recent(journalPath, 10); len(got) != 2 || got[0].From != "Test" || len([]rune(got[0].Body)) != 201 || got[1].From != "201" {
		t.Fatalf("recent: %+v", got)
	}
	if code, out := do(t, "GET", ts.URL+"/sessions/a/messages", testToken, ""); code != 200 || !strings.Contains(out, `"first"`) {
		t.Fatalf("messages: %d %s", code, out)
	}
	if code, _ := do(t, "GET", ts.URL+"/sessions/a/messages", "wrong", ""); code != 401 {
		t.Fatalf("messages without token: %d", code)
	}
	m.get("a").s.record("disconnected")
	if _, out := do(t, "GET", ts.URL+"/sessions", testToken, ""); !strings.Contains(out, `"disconnects24h":1`) || !strings.Contains(out, `"id":"b"`) {
		t.Fatalf("index: %s", out)
	}
	if code, _ := do(t, "DELETE", ts.URL+"/sessions/b", testToken, ""); code != 200 {
		t.Fatalf("delete: %d", code)
	}
	if code, _ := do(t, "GET", ts.URL+"/n/b/health", testToken, ""); code != 404 {
		t.Fatalf("deleted session still routed: %d", code)
	}
	if _, err := os.Stat(filepath.Join(b, "engine.db")); err != nil {
		t.Fatal("delete must keep the login on disk")
	}

	m.Close()
	again, err := NewManager(data, waLog.Noop)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if x := again.get("a"); x == nil || x.s == nil || again.get("b") != nil {
		t.Fatalf("reload from sessions.json: %+v", again.list)
	}
}

func TestShimProxy(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	m, err := NewManager(t.TempDir(), waLog.Noop)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	ts := httptest.NewServer(m.routes(testToken))
	defer ts.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	session := t.TempDir()
	cmd := exec.Command(node, "shim.js", "--port", fmt.Sprint(port), "--session", session, "--mode", "bot")
	cmd.Env = append(os.Environ(), "ALPHA_WA_MANAGER="+ts.URL, "ALPHA_WA_ADMIN_TOKEN="+testToken,
		"HERMES_HOME="+filepath.Join(t.TempDir(), "alpha-test"), "WHATSAPP_ALLOWED_USERS=201000000000", "WHATSAPP_SEND_READ_RECEIPTS=true")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()

	deadline := time.Now().Add(15 * time.Second)
	for m.get("alpha-test") == nil {
		if time.Now().After(deadline) {
			t.Fatal("shim never registered")
		}
		time.Sleep(100 * time.Millisecond)
	}
	s := m.get("alpha-test").s
	if !s.c.allowed["201000000000"] {
		t.Fatal("allowlist not forwarded")
	}
	// Hermes compares these four values before it adopts a running bridge.
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	shim, err := os.ReadFile("shim.js")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(shim)
	hash := hex.EncodeToString(sum[:])[:16]
	_, out := do(t, "GET", base+"/health", "", "")
	var h map[string]any
	_ = json.Unmarshal([]byte(out), &h)
	if h["scriptHash"] != hash || h["session"] != session || h["sendReadReceipts"] != true || h["status"] != "logged_out" {
		t.Fatalf("health: %s", out)
	}
	if err := s.inbox.Push(BridgeEvent{Body: "through the shim"}); err != nil {
		t.Fatal(err)
	}
	if _, out := do(t, "GET", base+"/messages", "", ""); !strings.Contains(out, "through the shim") {
		t.Fatalf("messages: %s", out)
	}
	if code, out := do(t, "POST", base+"/send", "", `{"chatId":"201000000000","message":"x"}`); code != 503 || !strings.Contains(out, "error") {
		t.Fatalf("send while not connected: %d %s", code, out)
	}
	ts.Close() // engine down: Hermes still gets a health answer
	if code, out := do(t, "GET", base+"/health", "", ""); code != 200 || !strings.Contains(out, `"disconnected"`) || !strings.Contains(out, hash) {
		t.Fatalf("health with engine down: %d %s", code, out)
	}
}

func TestKeys(t *testing.T) {
	data, a, b := t.TempDir(), t.TempDir(), t.TempDir()
	m, err := NewManager(data, waLog.Noop)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	ts := httptest.NewServer(m.routes(testToken))
	defer ts.Close()
	for id, dir := range map[string]string{"a": a, "b": b} {
		if code, out := do(t, "PUT", ts.URL+"/sessions/"+id, testToken, regBody(dir)); code != 200 {
			t.Fatalf("put %s: %d %s", id, code, out)
		}
	}
	code, out := do(t, "POST", ts.URL+"/sessions/a/keys", testToken, "")
	var made struct{ Key, Prefix string }
	if code != 200 || json.Unmarshal([]byte(out), &made) != nil || !strings.HasPrefix(made.Key, "awk_") {
		t.Fatalf("make key %d %s", code, out)
	}
	key := made.Key
	for path, want := range map[string]int{
		"/n/a/health": 200, "/n/b/health": 403, "/sessions": 403, "/sessions/a/keys": 403, "/metrics": 403,
		"/n/a/../b/health": 403,
	} {
		if code, _ := do(t, "GET", ts.URL+path, key, ""); code != want && !(path == "/n/a/../b/health" && code == 404) {
			t.Fatalf("key on %s = %d, want %d", path, code, want)
		}
	}
	if code, _ := do(t, "POST", ts.URL+"/n/a/send-media", key, `{"chatId":"1@s.whatsapp.net","filePath":"/etc/passwd"}`); code != 403 {
		t.Fatalf("send-media with a key = %d", code)
	}
	if code, out := do(t, "POST", ts.URL+"/n/a/send-media", key, `{"chatId":"1@s.whatsapp.net","url":"https://example.com/a.jpg"}`); code == 403 {
		t.Fatalf("url send-media with a key = %d %s", code, out)
	}
	if code, _ := do(t, "POST", ts.URL+"/n/a/schedule", key, `{"at":"x","path":"/send-media","body":{"filePath":"/etc/passwd"}}`); code != 403 {
		t.Fatalf("scheduled send-media with a key = %d", code)
	}
	if code, out := do(t, "POST", ts.URL+"/mcp", key, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_numbers","arguments":{}}}`); code != 200 ||
		!strings.Contains(out, `\"number\":\"a\"`) || strings.Contains(out, `\"number\":\"b\"`) {
		t.Fatalf("scoped mcp %d %s", code, out)
	}
	if _, out := do(t, "POST", ts.URL+"/mcp", key, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"number_health","arguments":{"number":"b"}}}`); !strings.Contains(out, "no such number") {
		t.Fatalf("scoped mcp reached b: %s", out)
	}
	if _, out := do(t, "GET", ts.URL+"/sessions/a/keys", testToken, ""); strings.Contains(out, "hash") || !strings.Contains(out, made.Prefix) {
		t.Fatalf("list keys %s", out)
	}
	// Re-registering (shim.js on restart) keeps the key; the key survives a manager restart.
	do(t, "PUT", ts.URL+"/sessions/a", testToken, strings.Replace(regBody(a), `"bot"`, `"self-chat"`, 1))
	if code, _ := do(t, "GET", ts.URL+"/n/a/health", key, ""); code != 200 {
		t.Fatalf("key lost on re-register: %d", code)
	}
	if b, _ := os.ReadFile(filepath.Join(data, "sessions.json")); strings.Contains(string(b), key) {
		t.Fatal("raw key stored")
	}
	if code, _ := do(t, "DELETE", ts.URL+"/sessions/a/keys/"+made.Prefix, testToken, ""); code != 200 {
		t.Fatal("revoke")
	}
	if code, _ := do(t, "GET", ts.URL+"/n/a/health", key, ""); code != 401 {
		t.Fatalf("revoked key = %d", code)
	}
}
