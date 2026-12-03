package main

// Message history in engine.db, so agents (and /mcp) can list chats, read a chat and search.
// Inbound comes from handleEvent, outbound from meow.send, older chats from the history sync
// the phone sends when a device links. Kept WHATSAPP_HISTORY_DAYS days.

import (
	"database/sql"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types/events"
)

const historySchema = `CREATE TABLE IF NOT EXISTS alpha_messages (
	id TEXT NOT NULL, chat TEXT NOT NULL, sender TEXT NOT NULL DEFAULT '', name TEXT NOT NULL DEFAULT '',
	from_me INTEGER NOT NULL, at INTEGER NOT NULL, type TEXT NOT NULL DEFAULT 'text', body TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (chat, id));
CREATE INDEX IF NOT EXISTS alpha_messages_at ON alpha_messages (chat, at);
CREATE TABLE IF NOT EXISTS alpha_chat_twins (lid TEXT PRIMARY KEY, pn TEXT NOT NULL);`

type History struct {
	db   *sql.DB
	keep time.Duration
}

// NewHistory returns nil (history off) when days is 0.
func NewHistory(db *sql.DB, days int) (*History, error) {
	if days <= 0 {
		return nil, nil
	}
	if _, err := db.Exec(historySchema); err != nil {
		return nil, err
	}
	return &History{db: db, keep: time.Duration(days) * 24 * time.Hour}, nil
}

type HistoryMessage struct {
	ID     string `json:"id"`
	ChatID string `json:"chatId"`
	Sender string `json:"sender,omitempty"`
	Name   string `json:"name,omitempty"`
	FromMe bool   `json:"fromMe"`
	At     int64  `json:"at"` // unix seconds
	Type   string `json:"type"`
	Body   string `json:"body"`
}

func (h *History) add(m HistoryMessage) {
	if h == nil || m.ID == "" || m.ChatID == "" {
		return
	}
	if _, err := h.db.Exec(`INSERT OR IGNORE INTO alpha_messages (id, chat, sender, name, from_me, at, type, body)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, m.ID, m.ChatID, m.Sender, m.Name, b2i(m.FromMe), m.At, m.Type, m.Body); err != nil {
		log.Printf("history: %v", err)
	}
}

// A 1:1 chat can arrive as …@lid while we send to …@s.whatsapp.net. Rows are kept under the
// phone JID once an inbound message has shown the pair, so one chat stays one chat.
func (h *History) canon(chat string) string {
	if !strings.HasSuffix(chat, "@lid") {
		return chat
	}
	var pn string
	if h.db.QueryRow(`SELECT pn FROM alpha_chat_twins WHERE lid = ?`, chat).Scan(&pn) == nil {
		return pn
	}
	return chat
}

func (h *History) In(ev BridgeEvent) {
	if h == nil {
		return
	}
	if !ev.IsGroup && !ev.FromOwner && strings.HasSuffix(ev.ChatID, "@lid") && strings.HasSuffix(ev.SenderID, "@s.whatsapp.net") &&
		h.canon(ev.ChatID) != ev.SenderID {
		_, _ = h.db.Exec(`INSERT OR REPLACE INTO alpha_chat_twins (lid, pn) VALUES (?, ?)`, ev.ChatID, ev.SenderID)
		_, _ = h.db.Exec(`UPDATE OR IGNORE alpha_messages SET chat = ? WHERE chat = ?`, ev.SenderID, ev.ChatID)
	}
	t := ev.MediaType
	if t == "" {
		t = "text"
	}
	h.add(HistoryMessage{ID: ev.MessageID, ChatID: h.canon(ev.ChatID), Sender: ev.SenderID, Name: ev.SenderName,
		FromMe: ev.FromOwner, At: ev.Timestamp, Type: t, Body: ev.Body})
}

func (h *History) Out(id, chat string, msg *waE2E.Message, at time.Time) {
	if h == nil {
		return
	}
	t, body := outText(msg)
	h.add(HistoryMessage{ID: id, ChatID: h.canon(chat), FromMe: true, At: at.Unix(), Type: t, Body: body})
}

// outText names what we sent: its text or caption, and a type.
func outText(m *waE2E.Message) (string, string) {
	switch {
	case m.GetConversation() != "":
		return "text", m.GetConversation()
	case m.GetExtendedTextMessage() != nil:
		return "text", m.GetExtendedTextMessage().GetText()
	case m.GetImageMessage() != nil:
		return "image", m.GetImageMessage().GetCaption()
	case m.GetVideoMessage() != nil:
		return "video", m.GetVideoMessage().GetCaption()
	case m.GetDocumentMessage() != nil:
		return "document", m.GetDocumentMessage().GetCaption()
	case m.GetAudioMessage() != nil:
		return "audio", ""
	case m.GetStickerMessage() != nil:
		return "sticker", ""
	case m.GetContactMessage() != nil:
		return "contact", m.GetContactMessage().GetDisplayName()
	case m.GetLocationMessage() != nil:
		return "location", m.GetLocationMessage().GetName()
	case m.GetPollCreationMessageV3() != nil:
		return "poll", m.GetPollCreationMessageV3().GetName()
	}
	return "other", ""
}

// Import stores the chats the phone sends right after a device links (history sync).
// History only: nothing here reaches /messages, webhooks, rules or auto-reply.
func (h *History) Import(data *waHistorySync.HistorySync, now time.Time) int {
	if h == nil || data == nil {
		return 0
	}
	chats, n := 0, 0
	for _, conv := range data.GetConversations() {
		chat := conv.GetID()
		if strings.HasSuffix(chat, "@lid") && strings.HasSuffix(conv.GetPnJID(), "@s.whatsapp.net") {
			_, _ = h.db.Exec(`INSERT OR REPLACE INTO alpha_chat_twins (lid, pn) VALUES (?, ?)`, chat, conv.GetPnJID())
		}
		chat = h.canon(chat)
		if k := h.importConv(chat, conv.GetMessages(), now); k > 0 {
			chats, n = chats+1, n+k
		}
	}
	if n > 0 {
		log.Printf("history import: %d chats, %d messages", chats, n)
	}
	return n
}

func (h *History) importConv(chat string, msgs []*waHistorySync.HistorySyncMsg, now time.Time) int {
	oldest, n := now.Add(-h.keep).Unix(), 0
	group := strings.HasSuffix(chat, "@g.us")
	for _, hm := range msgs {
		w := hm.GetMessage()
		at := int64(w.GetMessageTimestamp())
		if w.GetMessage() == nil || at < oldest {
			continue
		}
		msg := (&events.Message{RawMessage: w.GetMessage()}).UnwrapRaw().Message
		t, body := outText(msg)
		if t == "other" {
			continue // protocol messages, reactions, edits: not chat lines
		}
		fromMe, sender := w.GetKey().GetFromMe(), ""
		switch {
		case fromMe:
		case group:
			sender = w.GetKey().GetParticipant()
			if sender == "" {
				sender = w.GetParticipant()
			}
		default:
			sender = chat
		}
		h.add(HistoryMessage{ID: w.GetKey().GetID(), ChatID: chat, Sender: sender, Name: w.GetPushName(),
			FromMe: fromMe, At: at, Type: t, Body: body})
		n++
	}
	return n
}

func (h *History) prune(now time.Time) {
	if h == nil {
		return
	}
	if _, err := h.db.Exec(`DELETE FROM alpha_messages WHERE at < ?`, now.Add(-h.keep).Unix()); err != nil {
		log.Printf("history prune: %v", err)
	}
}

func queryInt(r *http.Request, k string, def, hi int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(k))
	if err != nil || n <= 0 {
		return def
	}
	return min(n, hi)
}

// GET /chats?limit: chats with their last message, newest first.
func (s *Server) chats(w http.ResponseWriter, r *http.Request) {
	out := []map[string]any{}
	if s.history == nil {
		writeJSON(w, 200, out)
		return
	}
	rows, err := s.history.db.Query(`SELECT m.chat, m.at, m.from_me, m.type, m.body, c.n,
		(SELECT name FROM alpha_messages WHERE chat = m.chat AND name != '' ORDER BY at DESC LIMIT 1)
		FROM (SELECT chat, MAX(at) AS last, COUNT(*) AS n FROM alpha_messages GROUP BY chat) c
		JOIN alpha_messages m ON m.chat = c.chat AND m.at = c.last
		GROUP BY m.chat ORDER BY m.at DESC LIMIT ?`, queryInt(r, "limit", 50, 500))
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	defer rows.Close()
	for rows.Next() {
		var chat, typ, body string
		var name sql.NullString
		var at, n int64
		var fromMe bool
		if rows.Scan(&chat, &at, &fromMe, &typ, &body, &n, &name) == nil {
			out = append(out, map[string]any{"chatId": chat, "name": name.String, "messages": n,
				"last": map[string]any{"at": at, "fromMe": fromMe, "type": typ, "body": body}})
		}
	}
	writeJSON(w, 200, out)
}

// GET /history?chatId&q&before&limit: messages, newest first. q searches the text.
func (s *Server) historyList(w http.ResponseWriter, r *http.Request) {
	out := []HistoryMessage{}
	if s.history == nil {
		writeJSON(w, 200, out)
		return
	}
	q := r.URL.Query()
	where, args := []string{"1 = 1"}, []any{}
	if c := strings.TrimSpace(q.Get("chatId")); c != "" {
		where, args = append(where, "chat = ?"), append(args, s.history.canon(c))
	}
	if t := strings.TrimSpace(q.Get("q")); t != "" {
		where, args = append(where, "body LIKE ? ESCAPE '\\'"), append(args, "%"+likeEscape(t)+"%")
	}
	if b, err := strconv.ParseInt(q.Get("before"), 10, 64); err == nil && b > 0 {
		where, args = append(where, "at < ?"), append(args, b)
	}
	args = append(args, queryInt(r, "limit", 50, 500))
	rows, err := s.history.db.Query(`SELECT id, chat, sender, name, from_me, at, type, body FROM alpha_messages
		WHERE `+strings.Join(where, " AND ")+` ORDER BY at DESC, rowid DESC LIMIT ?`, args...)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	defer rows.Close()
	for rows.Next() {
		var m HistoryMessage
		if rows.Scan(&m.ID, &m.ChatID, &m.Sender, &m.Name, &m.FromMe, &m.At, &m.Type, &m.Body) == nil {
			out = append(out, m)
		}
	}
	writeJSON(w, 200, out)
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
