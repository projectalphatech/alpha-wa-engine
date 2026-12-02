package main

// Message actions: react, revoke (delete for everyone), contact cards.

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

func (s *Server) react(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChatID      string `json:"chatId"`
		MessageID   string `json:"messageId"`
		Emoji       string `json:"emoji"`
		FromMe      bool   `json:"fromMe"`
		Participant string `json:"participant"` // groups: who sent the message
	}
	ok := readBody(r, &body)
	if !s.connected(w, "Not connected to WhatsApp") {
		return
	}
	if !ok || body.ChatID == "" || body.MessageID == "" {
		writeJSON(w, 400, map[string]any{"error": "chatId and messageId are required"})
		return
	}
	sender := body.ChatID // DM from the client
	if body.FromMe {
		sender = ""
	} else if strings.HasSuffix(body.ChatID, "@g.us") {
		if body.Participant == "" {
			writeJSON(w, 400, map[string]any{"error": "participant is required in groups"})
			return
		}
		sender = body.Participant
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.sendTimeout)
	defer cancel()
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	if err := s.wa.React(ctx, body.ChatID, body.MessageID, sender, body.Emoji); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"success": true})
}

// revoke deletes one of our own messages for everyone.
func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChatID    string `json:"chatId"`
		MessageID string `json:"messageId"`
	}
	ok := readBody(r, &body)
	if !s.connected(w, "Not connected to WhatsApp") {
		return
	}
	if !ok || body.ChatID == "" || body.MessageID == "" {
		writeJSON(w, 400, map[string]any{"error": "chatId and messageId are required"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.sendTimeout)
	defer cancel()
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	if err := s.wa.Revoke(ctx, body.ChatID, body.MessageID); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"success": true})
}

func (s *Server) sendContact(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChatID string `json:"chatId"`
		Name   string `json:"name"`
		Phone  string `json:"phone"`
	}
	ok := readBody(r, &body)
	if s.optedOut(w, body.ChatID) {
		return
	}
	if !s.connected(w, "Not connected to WhatsApp") {
		return
	}
	phone := digits(body.Phone)
	name := strings.TrimSpace(body.Name)
	if !ok || body.ChatID == "" || name == "" || len(phone) < 8 {
		writeJSON(w, 400, map[string]any{"error": "chatId, name and phone are required"})
		return
	}
	if s.guarded(w, r, body.ChatID) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.sendTimeout)
	defer cancel()
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	id, err := s.wa.SendContact(ctx, body.ChatID, name, phone)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"success": true, "messageId": id})
}

// vcard builds the card WhatsApp shows with "Message" / "Add contact" buttons.
func vcard(name, phone string) string {
	name = strings.NewReplacer("\n", " ", "\r", " ", ";", " ").Replace(name)
	return fmt.Sprintf("BEGIN:VCARD\nVERSION:3.0\nFN:%s\nTEL;type=CELL;waid=%s:+%s\nEND:VCARD", name, phone, phone)
}
