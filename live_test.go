package main

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveMCP(t *testing.T) {
	a, _ := fakeNumber(t, "a", "connected", nil)
	b, _ := fakeNumber(t, "b", "connected", nil)
	m := &Manager{file: filepath.Join(t.TempDir(), "sessions.json"), list: map[string]*managed{"a": a, "b": b}}

	// A key for a never sees b's messages on the stream.
	ts := httptest.NewServer(http.HandlerFunc(m.mcpHost("a").stream))
	defer ts.Close()
	res, err := http.Get(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	for subs := 0; subs == 0; time.Sleep(time.Millisecond) {
		inbound.mu.Lock()
		subs = len(inbound.subs)
		inbound.mu.Unlock()
	}
	inbound.pub("b", BridgeEvent{ChatID: "2@lid", Body: "for b"})
	inbound.pub("a", BridgeEvent{ChatID: "1@lid", Body: "for a"})
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() {
		line := sc.Text()
		if strings.Contains(line, "for b") {
			t.Fatal("scoped stream leaked another number's message")
		}
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, `"method":"notifications/message"`) && strings.Contains(line, "for a") {
			break
		}
	}

	// wait_for_message filters by chat and number.
	h := m.mcpHost("")
	go func() {
		time.Sleep(50 * time.Millisecond)
		inbound.pub("a", BridgeEvent{ChatID: "3@lid", Body: "other chat"})
		inbound.pub("b", BridgeEvent{ChatID: "1@lid", Body: "other number"})
		inbound.pub("a", BridgeEvent{ChatID: "1@lid", Body: "wanted"})
	}()
	text, isErr, _ := h.call(context.Background(), "wait_for_message", mcpArgs{"number": "a", "chatId": "1@lid", "timeout": float64(5)})
	if isErr || !strings.Contains(text, "wanted") {
		t.Fatalf("wait = %v %s", isErr, text)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if text, _, _ := h.call(ctx, "wait_for_message", mcpArgs{}); text != `{"timeout":true}` {
		t.Fatalf("cancelled wait = %s", text)
	}
	if _, isErr, _ := m.mcpHost("a").call(context.Background(), "wait_for_message", mcpArgs{"number": "b"}); !isErr {
		t.Fatal("key for a waited on b")
	}
}
