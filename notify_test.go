package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// No worker runs here (openStore without start); the test drives delivery with its own clock.
func testSession(t *testing.T) *Session {
	t.Helper()
	s, err := openStore(config{session: t.TempDir(), name: "t"}, waLog.Noop)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	old := notifyCfg
	t.Cleanup(func() { notifyCfg = old })
	return s
}

func queued(t *testing.T, s *Session, where string) (n int) {
	t.Helper()
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM alpha_outbox WHERE ` + where).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestWebhookRetry(t *testing.T) {
	s := testSession(t)
	notifyCfg.secret = "test-secret"
	calls, status := 0, 500
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		b, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte("test-secret"))
		mac.Write(b)
		if r.Header.Get("X-Alpha-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) || !strings.Contains(string(b), `"event":"messages.upsert"`) {
			t.Errorf("bad request: %s", b)
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	if err := s.setWebhooks([]hook{{URL: srv.URL}}); err != nil {
		t.Fatal(err)
	}
	s.emit("messages.upsert", map[string]any{"body": "hi"})
	ctx, now := context.Background(), time.Now()
	s.deliverDue(ctx, now)
	s.deliverDue(ctx, now) // not due yet
	if calls != 1 || queued(t, s, "dead = 0") != 1 {
		t.Fatalf("after first failure: calls %d", calls)
	}
	status = 200
	s.deliverDue(ctx, now.Add(time.Second))
	if calls != 2 || queued(t, s, "1") != 0 {
		t.Fatalf("retry: calls %d", calls)
	}

	status, calls = 302, 0 // a redirect is a failure
	s.emit("messages.upsert", map[string]any{})
	for range 10 {
		now = now.Add(time.Hour)
		s.deliverDue(ctx, now)
	}
	if calls != len(retryDelays)+1 || queued(t, s, "dead = 1") != 1 {
		t.Fatalf("give up: calls %d", calls)
	}
	s.emit("messages.upsert", map[string]any{})
	if err := s.setWebhooks(nil); err != nil || queued(t, s, "1") != 0 {
		t.Fatal("removing a webhook must drop its queue")
	}
}

func TestEventsQueue(t *testing.T) {
	s := testSession(t)
	notifyCfg.homeURL, notifyCfg.homeChat = "http://127.0.0.1:1", "test-chat"
	if err := s.setWebhooks([]hook{{URL: "http://127.0.0.1:1/hook"}}); err != nil {
		t.Fatal(err)
	}
	handleEvent(&events.Disconnected{}, s)
	handleEvent(&events.TemporaryBan{}, s)
	handleEvent(&events.StreamReplaced{}, s)
	handleEvent(&events.LoggedOut{}, s)
	for like, want := range map[string]int{`%"connection.update"%`: 3, `%"session.logout"%`: 1, `%"chatId":"test-chat"%`: 3} {
		if n := queued(t, s, "CAST(body AS TEXT) LIKE '"+like+"'"); n != want {
			t.Fatalf("%s: %d, want %d", like, n, want)
		}
	}
}

func TestAlerts(t *testing.T) {
	s := testSession(t)
	now := time.Now()
	s.alert("logged_out", "x", now)
	if queued(t, s, "1") != 0 {
		t.Fatal("alerts must be off without HOME settings")
	}
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Header.Get("X-Alpha-Signature") != "" {
			t.Error("HOME request must not be signed")
		}
		got = append(got, string(b))
	}))
	defer srv.Close()
	notifyCfg.homeURL, notifyCfg.homeChat, notifyCfg.secret = srv.URL, "test-chat", "test-secret"

	s.alert("logged_out", "logged out", now)
	s.alert("logged_out", "logged out", now.Add(time.Minute))
	s.alert("replaced", "replaced", now)
	if queued(t, s, "1") != 2 {
		t.Fatalf("one per kind per 30 min: %d", queued(t, s, "1"))
	}
	s.deliverDue(context.Background(), now)
	if len(got) != 2 || !strings.Contains(got[0], `"chatId":"test-chat"`) || !strings.Contains(got[0], `"force":true`) {
		t.Fatalf("HOME body: %v", got)
	}

	s.checkDown("connecting", now)
	s.checkDown("disconnected", now.Add(4*time.Minute))
	if queued(t, s, "1") != 0 {
		t.Fatal("down alert too early")
	}
	s.checkDown("disconnected", now.Add(5*time.Minute))
	s.checkDown("disconnected", now.Add(time.Hour)) // same outage
	if queued(t, s, "1") != 1 {
		t.Fatalf("down alert: %d", queued(t, s, "1"))
	}
	s.checkDown("connected", now.Add(time.Hour))
	if !s.downSince.IsZero() || s.downAlerted {
		t.Fatal("reconnect must reset the outage")
	}
}

func TestWebhookOldSchema(t *testing.T) {
	dir := t.TempDir()
	db, err := openDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE alpha_webhooks (url TEXT PRIMARY KEY); INSERT INTO alpha_webhooks VALUES ('http://x.test/h')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := openStore(config{session: dir, name: "t"}, waLog.Noop)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if h := s.webhooks(); len(h) != 1 || h[0].URL != "http://x.test/h" || !h[0].wants("call") {
		t.Fatalf("old row after migration: %+v", h)
	}
}

func TestWebhookEventFilter(t *testing.T) {
	s := testSession(t)
	if err := s.setWebhooks([]hook{{URL: "http://a.test/"}, {URL: "http://b.test/", Events: []string{"call"}}}); err != nil {
		t.Fatal(err)
	}
	s.emit("messages.upsert", map[string]any{})
	s.emit("call", map[string]any{})
	if a, b := queued(t, s, "url = 'http://a.test/'"), queued(t, s, "url = 'http://b.test/'"); a != 2 || b != 1 {
		t.Fatalf("a=%d b=%d", a, b)
	}
	if hs := s.webhooks(); len(hs) != 2 || len(hs[1].Events) != 1 || hs[1].Events[0] != "call" {
		t.Fatalf("hooks %+v", hs)
	}
}
