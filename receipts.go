package main

// Delivery and read tracking for messages this engine sent. bridge.js never kept these, so NORA
// could not tell "seen, no reply" from "never arrived".

import (
	"database/sql"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const receiptsSchema = `CREATE TABLE IF NOT EXISTS alpha_receipts (id TEXT PRIMARY KEY, chat TEXT NOT NULL,
	sent_at INTEGER NOT NULL, delivered_at INTEGER, read_at INTEGER, played_at INTEGER);
CREATE INDEX IF NOT EXISTS alpha_receipts_chat ON alpha_receipts (chat, sent_at);`

const (
	receiptsKeep    = 30 * 24 * time.Hour
	undeliveredWait = 10 * time.Minute
	undeliveredMin  = 3 // distinct chats; one client with the phone off is normal, three means our side
)

type Receipt struct {
	ID          string `json:"id"`
	Chat        string `json:"chatId"`
	SentAt      int64  `json:"sentAt"`
	DeliveredAt *int64 `json:"deliveredAt"`
	ReadAt      *int64 `json:"readAt"`
	PlayedAt    *int64 `json:"playedAt"`
}

// Receipts is nil-safe: tests and code paths without a DB just skip tracking.
type Receipts struct{ db *sql.DB }

func NewReceipts(db *sql.DB) (*Receipts, error) {
	_, err := db.Exec(receiptsSchema)
	return &Receipts{db: db}, err
}

func (r *Receipts) Sent(id, chat string, at time.Time) {
	if r == nil || id == "" {
		return
	}
	if _, err := r.db.Exec(`INSERT OR IGNORE INTO alpha_receipts (id, chat, sent_at) VALUES (?, ?, ?)`, id, chat, at.UnixMilli()); err != nil {
		log.Printf("receipts: %v", err)
	}
	_, _ = r.db.Exec(`DELETE FROM alpha_receipts WHERE sent_at < ?`, at.Add(-receiptsKeep).UnixMilli())
}

// Mark records a delivered/read/played receipt for our own messages and returns the ids it changed.
// Read and played imply delivered. Only the first time of each kind counts (groups send one per member).
func (r *Receipts) Mark(ids []string, kind string, at time.Time) []string {
	if r == nil || len(ids) == 0 {
		return nil
	}
	col := map[string]string{"delivered": "delivered_at", "read": "read_at", "played": "played_at"}[kind]
	if col == "" {
		return nil
	}
	ms := at.UnixMilli()
	changed := []string{}
	for _, id := range ids {
		res, err := r.db.Exec(`UPDATE alpha_receipts SET `+col+` = ?, delivered_at = COALESCE(delivered_at, ?)
			WHERE id = ? AND `+col+` IS NULL`, ms, ms, id)
		if err != nil {
			log.Printf("receipts: %v", err)
			continue
		}
		if n, _ := res.RowsAffected(); n > 0 {
			changed = append(changed, id)
		}
	}
	return changed
}

// List returns the newest receipts, for one chat when chat is set.
func (r *Receipts) List(chat string, limit int) ([]Receipt, error) {
	out := []Receipt{}
	if r == nil {
		return out, nil
	}
	q, args := `SELECT id, chat, sent_at, delivered_at, read_at, played_at FROM alpha_receipts`, []any{}
	if chat != "" {
		q += ` WHERE chat = ?`
		args = append(args, chat)
	}
	rows, err := r.db.Query(q+` ORDER BY sent_at DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var x Receipt
		if err := rows.Scan(&x.ID, &x.Chat, &x.SentAt, &x.DeliveredAt, &x.ReadAt, &x.PlayedAt); err != nil {
			return out, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// undeliveredChats counts chats with a message sent 10-60 minutes ago that never arrived.
func (r *Receipts) undeliveredChats(now time.Time) (n int) {
	if r == nil {
		return 0
	}
	_ = r.db.QueryRow(`SELECT COUNT(DISTINCT chat) FROM alpha_receipts WHERE delivered_at IS NULL AND sent_at BETWEEN ? AND ?`,
		now.Add(-time.Hour).UnixMilli(), now.Add(-undeliveredWait).UnixMilli()).Scan(&n)
	return n
}

// chatsSince lists the chats we sent to since t.
func (r *Receipts) chatsSince(t time.Time) []string {
	out := []string{}
	if r == nil {
		return out
	}
	rows, err := r.db.Query(`SELECT DISTINCT chat FROM alpha_receipts WHERE sent_at >= ?`, t.UnixMilli())
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var c string
		if rows.Scan(&c) == nil {
			out = append(out, c)
		}
	}
	return out
}

// GET /receipts?chat=&limit= (default 50, at most 500).
func (s *Server) receiptsList(w http.ResponseWriter, r *http.Request) {
	limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || limit <= 0 || limit > 500 {
		limit = 50
	}
	list, err := s.receipts.List(strings.TrimSpace(r.URL.Query().Get("chat")), limit)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"receipts": list})
}
