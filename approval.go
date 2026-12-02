package main

// Approval queue: with WHATSAPP_APPROVAL=new_chats (people who never wrote) or all, a /send is
// stored as pending instead of sent, until someone approves, edits or rejects it with
// POST /approvals/{id}. Other send types to such a chat are refused with approval_required.
// "Never wrote" comes from message history; with history off every chat counts as new.

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"time"
)

const approvalSchema = `CREATE TABLE IF NOT EXISTS alpha_approvals (id INTEGER PRIMARY KEY AUTOINCREMENT,
	chat TEXT NOT NULL, message TEXT NOT NULL, reply_to TEXT NOT NULL DEFAULT '', at INTEGER NOT NULL,
	status TEXT NOT NULL DEFAULT 'pending', last_error TEXT NOT NULL DEFAULT '')`

type Approvals struct {
	db   *sql.DB
	mode string // new_chats | all
}

// NewApprovals returns nil (off) unless mode is new_chats or all.
func NewApprovals(db *sql.DB, mode string) (*Approvals, error) {
	if mode != "new_chats" && mode != "all" {
		if mode != "" {
			log.Printf("WHATSAPP_APPROVAL=%q is not new_chats or all: approvals are off", mode)
		}
		return nil, nil
	}
	if _, err := db.Exec(approvalSchema); err != nil {
		return nil, err
	}
	return &Approvals{db: db, mode: mode}, nil
}

// approvedKey marks a send that an approval let through. A context value, so no API caller can set it.
type approvedKey struct{}

func (s *Server) needsApproval(r *http.Request, chatID string) bool {
	a := s.approvals
	if a == nil || r.Context().Value(approvedKey{}) != nil || s.staffChat(chatID) {
		return false
	}
	if a.mode == "all" || s.history == nil {
		return true
	}
	var one int
	return s.history.db.QueryRow(`SELECT 1 FROM alpha_messages WHERE chat IN (?, ?) AND from_me = 0 LIMIT 1`,
		chatID, s.history.canon(chatID)).Scan(&one) != nil
}

// queued stores a /send for approval and answers it.
func (s *Server) queued(w http.ResponseWriter, chatID, message, replyTo string) {
	res, err := s.approvals.db.Exec(`INSERT INTO alpha_approvals (chat, message, reply_to, at) VALUES (?, ?, ?, ?)`,
		chatID, message, replyTo, time.Now().Unix())
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, 200, map[string]any{"success": true, "status": "pending_approval", "approvalId": id, "chatId": chatID})
}

// GET /approvals?status: pending sends (or another status), oldest first.
func (s *Server) approvalList(w http.ResponseWriter, r *http.Request) {
	out := []map[string]any{}
	if s.approvals == nil {
		writeJSON(w, 200, out)
		return
	}
	st := r.URL.Query().Get("status")
	if st == "" {
		st = "pending"
	}
	rows, err := s.approvals.db.Query(`SELECT id, chat, message, reply_to, at, status, last_error FROM alpha_approvals
		WHERE status = ? ORDER BY id LIMIT ?`, st, queryInt(r, "limit", 100, 500))
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, at int64
		var chat, msg, reply, status, lastErr string
		if rows.Scan(&id, &chat, &msg, &reply, &at, &status, &lastErr) == nil {
			out = append(out, map[string]any{"id": id, "chatId": chat, "message": msg, "replyTo": reply, "at": at,
				"status": status, "lastError": lastErr})
		}
	}
	writeJSON(w, 200, out)
}

// POST /approvals/{id} {"action":"approve"|"edit"|"reject","message"}: edit sends the new text.
func (s *Server) approvalDecide(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action  string `json:"action"`
		Message string `json:"message"`
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if !readBody(r, &body) || err != nil || s.approvals == nil {
		writeJSON(w, 400, map[string]any{"error": "approvals are off, or bad id or body"})
		return
	}
	body.Message = strings.TrimSpace(body.Message)
	if body.Action != "approve" && body.Action != "reject" && (body.Action != "edit" || body.Message == "") {
		writeJSON(w, 400, map[string]any{"error": `action is approve, reject or edit (with message)`})
		return
	}
	db := s.approvals.db
	var chat, msg, reply string
	// Claim the row so two clicks never send it twice.
	if db.QueryRow(`UPDATE alpha_approvals SET status = 'sending' WHERE id = ? AND status = 'pending'
		RETURNING chat, message, reply_to`, id).Scan(&chat, &msg, &reply) != nil {
		writeJSON(w, 404, map[string]any{"error": "no pending approval " + strconv.FormatInt(id, 10)})
		return
	}
	if body.Action == "reject" {
		_, _ = db.Exec(`UPDATE alpha_approvals SET status = 'rejected' WHERE id = ?`, id)
		writeJSON(w, 200, map[string]any{"success": true, "status": "rejected"})
		return
	}
	if body.Action == "edit" {
		msg = body.Message
	}
	raw, _ := json.Marshal(map[string]any{"chatId": chat, "message": msg, "replyTo": reply})
	req := httptest.NewRequestWithContext(context.WithValue(r.Context(), approvedKey{}, true), "POST", "/send", strings.NewReader(string(raw)))
	rec := httptest.NewRecorder()
	s.send(rec, req) // every other rule (opt-out, takeover, guard, leak check) still applies
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code == 200 && out["success"] == true {
		_, _ = db.Exec(`UPDATE alpha_approvals SET status = 'sent', message = ?, last_error = '' WHERE id = ?`, msg, id)
	} else { // back to pending, so it can be approved again once the reason is gone
		_, _ = db.Exec(`UPDATE alpha_approvals SET status = 'pending', message = ?, last_error = ? WHERE id = ?`,
			msg, strings.TrimSpace(rec.Body.String()), id)
	}
	writeJSON(w, rec.Code, out)
}
