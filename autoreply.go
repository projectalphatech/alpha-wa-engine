package main

// No-code auto-reply: with WHATSAPP_AUTOREPLY_URL (any OpenAI-compatible /chat/completions), each
// new text message is answered by that model, given the system prompt from WHATSAPP_AUTOREPLY_PROMPT_FILE
// and the chat's last 20 messages. The answer goes out through this number's own POST /send, so
// opt-out, the ban guard, takeover and approval all still apply. Off when the URL is unset.
// ponytail: no tool calling; agents that need tools use MCP.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"time"
)

type autoReply struct{ url, key, model, prompt string }

var autoReplyClient = &http.Client{Timeout: 60 * time.Second}

func loadAutoReply(env getenv) autoReply {
	a := autoReply{url: env("WHATSAPP_AUTOREPLY_URL"), key: env("WHATSAPP_AUTOREPLY_KEY"),
		model: envOr(env, "WHATSAPP_AUTOREPLY_MODEL", "gpt-4o-mini")}
	if f := env("WHATSAPP_AUTOREPLY_PROMPT_FILE"); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			log.Printf("autoreply: prompt file: %v", err)
		}
		a.prompt = strings.TrimSpace(string(b))
	}
	return a
}

// wants: only a fresh 1:1 text message from a contact, not paused by a takeover. Fresh, so the
// backlog delivered after a reconnect is not answered message by message.
func (a autoReply) wants(ev BridgeEvent, now time.Time) bool {
	return a.url != "" && !ev.paused && !ev.FromOwner && !ev.IsGroup && strings.TrimSpace(ev.Body) != "" &&
		(ev.NativeType == "conversation" || ev.NativeType == "extendedTextMessage") &&
		now.Unix()-ev.Timestamp < 300
}

// newest is false when a later inbound message landed in the chat: that one gets the reply, so
// four quick messages get one answer.
func newest(h *History, ev BridgeEvent) bool {
	if h == nil {
		return true
	}
	var id string
	if h.db.QueryRow(`SELECT id FROM alpha_messages WHERE chat = ? AND from_me = 0 ORDER BY at DESC, rowid DESC LIMIT 1`,
		h.canon(ev.ChatID)).Scan(&id) != nil {
		return true
	}
	return id == ev.MessageID
}

// thread is the chat's last 20 messages, oldest first, as chat roles. Without history, just ev.
func thread(h *History, ev BridgeEvent) []map[string]string {
	var out []map[string]string
	if h != nil {
		rows, err := h.db.Query(`SELECT from_me, body FROM alpha_messages WHERE chat = ? AND body != ''
			ORDER BY at DESC, rowid DESC LIMIT 20`, h.canon(ev.ChatID))
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var fromMe bool
				var body string
				if rows.Scan(&fromMe, &body) == nil {
					role := "user"
					if fromMe {
						role = "assistant"
					}
					out = append(out, map[string]string{"role": role, "content": body})
				}
			}
		}
		slices.Reverse(out)
	}
	if len(out) == 0 {
		out = []map[string]string{{"role": "user", "content": ev.Body}}
	}
	return out
}

func (a autoReply) answer(msgs []map[string]string) (string, error) {
	if a.prompt != "" {
		msgs = append([]map[string]string{{"role": "system", "content": a.prompt}}, msgs...)
	}
	raw, _ := json.Marshal(map[string]any{"model": a.model, "messages": msgs})
	req, err := http.NewRequest(http.MethodPost, a.url, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if a.key != "" {
		req.Header.Set("Authorization", "Bearer "+a.key)
	}
	res, err := autoReplyClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != 200 {
		return "", fmt.Errorf("HTTP %d: %.200s", res.StatusCode, b)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(b, &out); err != nil || len(out.Choices) == 0 {
		return "", fmt.Errorf("bad completion: %.200s", b)
	}
	return strings.TrimSpace(out.Choices[0].Message.Content), nil
}

// run answers ev and sends the answer through routes' POST /send; it returns the /send response.
func (a autoReply) run(h *History, routes http.Handler, ev BridgeEvent) (map[string]any, error) {
	text, err := a.answer(thread(h, ev))
	if err != nil || text == "" || !newest(h, ev) {
		return nil, err
	}
	raw, _ := json.Marshal(map[string]any{"chatId": ev.ChatID, "message": text})
	rec := httptest.NewRecorder()
	routes.ServeHTTP(rec, httptest.NewRequest("POST", "/send", bytes.NewReader(raw)))
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out, nil
}
