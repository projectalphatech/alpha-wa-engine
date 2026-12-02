package main

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestSchedule(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sc, err := NewSchedule(db)
	if err != nil {
		t.Fatal(err)
	}
	wa := &fakeWA{state: "connected"}
	s := &Server{wa: wa, inbox: newTestInbox(t), maxLen: 100, sendTimeout: time.Second, start: time.Now(), sched: sc}
	h := s.routes()
	now := time.Now()
	soon := strconv.FormatInt(now.Add(time.Minute).Unix(), 10)

	for _, bad := range []string{
		`{"at":"x","body":{"chatId":"1@s.whatsapp.net","message":"hi"}}`,
		`{"at":` + soon + `,"body":{"message":"hi"}}`,
		`{"at":` + soon + `,"path":"/revoke","body":{"chatId":"1@s.whatsapp.net"}}`,
		`{"at":` + soon + `,"repeat":"hourly","body":{"chatId":"1@s.whatsapp.net","message":"hi"}}`,
		`{"at":"2001-01-01T00:00:00Z","body":{"chatId":"1@s.whatsapp.net","message":"hi"}}`,
	} {
		if code, _ := call(t, h, "POST", "/schedule", bad); code != 400 {
			t.Fatalf("%s = %d", bad, code)
		}
	}
	add := func(body string) float64 {
		code, out := call(t, h, "POST", "/schedule", body)
		if code != 200 {
			t.Fatalf("add %s = %d %v", body, code, out)
		}
		return out["id"].(float64)
	}
	once := add(`{"at":` + soon + `,"body":{"chatId":"1@s.whatsapp.net","message":"once"}}`)
	add(`{"at":` + soon + `,"repeat":"daily","body":{"chatId":"2@s.whatsapp.net","message":"daily"}}`)
	gone := add(`{"at":` + soon + `,"body":{"chatId":"3@s.whatsapp.net","message":"deleted"}}`)
	if code, _ := call(t, h, "DELETE", "/schedule/"+strconv.Itoa(int(gone)), ""); code != 200 {
		t.Fatalf("delete = %d", code)
	}

	sc.runDue(h, now) // nothing due yet
	if len(wa.sent) != 0 {
		t.Fatalf("early send %v", wa.sent)
	}
	later := now.Add(2 * time.Minute)
	sc.runDue(h, later)
	if len(wa.sent) != 2 {
		t.Fatalf("sent %v", wa.sent)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/schedule", nil))
	var rows []schedRow
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("list %s", rec.Body)
	}
	for _, r := range rows {
		at, _ := time.Parse(time.RFC3339, r.At)
		switch {
		case r.ID == int64(once) && r.Status != "sent":
			t.Fatalf("once %+v", r)
		case r.Repeat == "daily" && (r.Status != "pending" || at.Sub(now) < 23*time.Hour):
			t.Fatalf("daily not moved a day on: %+v", r)
		}
	}

	// Not connected: stays pending, retried in a minute. Over 12 h late: missed.
	wa.state = "disconnected"
	retry := add(`{"at":` + strconv.FormatInt(later.Unix(), 10) + `,"body":{"chatId":"1@s.whatsapp.net","message":"r"}}`)
	sc.runDue(h, later)
	var st string
	var at, next int64
	db.QueryRow(`SELECT status, at, next_at FROM alpha_schedule WHERE id = ?`, retry).Scan(&st, &at, &next)
	if st != "pending" || at != later.Unix() || next != later.Add(time.Minute).Unix() {
		t.Fatalf("retry %s %d %d", st, at, next)
	}
	// Retried while down for 13 h: still missed, not sent on reconnect.
	for tt := later; tt.Before(later.Add(13 * time.Hour)); tt = tt.Add(10 * time.Minute) {
		sc.runDue(h, tt)
	}
	db.QueryRow(`SELECT status FROM alpha_schedule WHERE id = ?`, retry).Scan(&st)
	if st != "missed" {
		t.Fatalf("late row = %s", st)
	}

	// A daily row that needed a retry keeps its hour.
	base := later.Add(20 * time.Hour)
	daily := add(`{"at":` + strconv.FormatInt(base.Unix(), 10) + `,"repeat":"daily","body":{"chatId":"4@s.whatsapp.net","message":"d"}}`)
	sc.runDue(h, base)
	wa.state = "connected"
	sc.runDue(h, base.Add(5*time.Minute))
	db.QueryRow(`SELECT status, at, next_at FROM alpha_schedule WHERE id = ?`, daily).Scan(&st, &at, &next)
	if st != "pending" || at != base.Add(24*time.Hour).Unix() || next != at {
		t.Fatalf("daily after retry %s %d %d, want %d", st, at, next, base.Add(24*time.Hour).Unix())
	}
}
