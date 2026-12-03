package main

import (
	"path/filepath"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"google.golang.org/protobuf/proto"
)

func syncMsg(id string, fromMe bool, at time.Time, m *waE2E.Message) *waHistorySync.HistorySyncMsg {
	return &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
		Key:              &waCommon.MessageKey{ID: proto.String(id), FromMe: proto.Bool(fromMe)},
		MessageTimestamp: proto.Uint64(uint64(at.Unix())),
		Message:          m,
	}}
}

func TestHistoryImport(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h, err := NewHistory(db, 180)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	week := now.Add(-7 * 24 * time.Hour)
	text := syncMsg("T1", false, week, &waE2E.Message{Conversation: proto.String("old hello")})
	data := &waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{
		{ID: proto.String("1@lid"), PnJID: proto.String("2@s.whatsapp.net"), Messages: []*waHistorySync.HistorySyncMsg{
			text, text, // sent twice by the phone: stored once
			syncMsg("I1", true, week.Add(time.Minute), &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("menu")}}),
			syncMsg("OLD", false, now.Add(-200*24*time.Hour), &waE2E.Message{Conversation: proto.String("too old")}),
			syncMsg("R1", false, week, &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{}}),
		}},
	}}
	h.Import(data, now)

	var rows []HistoryMessage
	r, err := db.Query(`SELECT id, chat, sender, from_me, at, type, body FROM alpha_messages ORDER BY at`)
	if err != nil {
		t.Fatal(err)
	}
	for r.Next() {
		var m HistoryMessage
		var fm int
		if err := r.Scan(&m.ID, &m.ChatID, &m.Sender, &fm, &m.At, &m.Type, &m.Body); err != nil {
			t.Fatal(err)
		}
		m.FromMe = fm == 1
		rows = append(rows, m)
	}
	r.Close()
	if len(rows) != 2 {
		t.Fatalf("want 2 rows, got %+v", rows)
	}
	if m := rows[0]; m.ID != "T1" || m.ChatID != "2@s.whatsapp.net" || m.Sender != "2@s.whatsapp.net" || m.FromMe || m.At != week.Unix() || m.Body != "old hello" {
		t.Fatalf("text row: %+v", m)
	}
	if m := rows[1]; m.ID != "I1" || !m.FromMe || m.Type != "image" || m.Body != "menu" {
		t.Fatalf("image row: %+v", m)
	}
	// A live message from the lid side lands in the same chat.
	if c := h.canon("1@lid"); c != "2@s.whatsapp.net" {
		t.Fatalf("lid not mapped: %s", c)
	}
	var nilH *History
	nilH.Import(data, now) // history off: no panic
}

func TestWaitHistory(t *testing.T) {
	q, m := historyQuiet, historyMax
	defer func() { historyQuiet, historyMax = q, m }()
	historyQuiet, historyMax = 1500*time.Millisecond, 5*time.Second
	lastHistory.Store(0)
	go func() { // one blob after 1s pushes the end out to ~2.5s
		time.Sleep(time.Second)
		lastHistory.Store(time.Now().UnixNano())
	}()
	start := time.Now()
	waitHistory(start)
	if d := time.Since(start); d < 2*time.Second || d > 4*time.Second {
		t.Fatalf("waited %v", d)
	}
}
