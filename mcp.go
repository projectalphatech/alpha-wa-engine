package main

// POST /mcp: a Model Context Protocol server (streamable HTTP, JSON responses) so an agent such as
// Claude can read chats and send through the engine. Hand-written JSON-RPC, no dependency.
// Every tool calls the number's own routes, so opt-out, ban guard and send rules still apply.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// mcpHost is what the MCP server needs from the manager (or a test).
type mcpHost struct {
	numbers func() []map[string]any          // list_numbers rows; each has "number"
	route   func(number string) http.Handler // nil when the number is unknown
	noMedia bool                             // per-number key: send_media reads host files, so not allowed
}

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

var mcpVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

func (h mcpHost) serve(w http.ResponseWriter, r *http.Request) {
	var req rpcReq
	if !readBody(r, &req) || req.Method == "" {
		writeJSON(w, 400, map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32700, "message": "parse error"}})
		return
	}
	if len(req.ID) == 0 { // a notification (initialized, cancelled): nothing to answer
		w.WriteHeader(http.StatusAccepted)
		return
	}
	res, code, msg := h.handle(r.Context(), req)
	out := map[string]any{"jsonrpc": "2.0", "id": req.ID}
	if code != 0 {
		out["error"] = map[string]any{"code": code, "message": msg}
	} else {
		out["result"] = res
	}
	writeJSON(w, 200, out)
}

func (h mcpHost) handle(ctx context.Context, req rpcReq) (any, int, string) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		v := mcpVersions[0]
		if slices.Contains(mcpVersions, p.ProtocolVersion) {
			v = p.ProtocolVersion
		}
		return map[string]any{"protocolVersion": v, "capabilities": map[string]any{"tools": map[string]any{}, "logging": map[string]any{}},
			"serverInfo": map[string]any{"name": "alpha-wa-engine", "version": "1"},
			"instructions": "WhatsApp through alpha-wa-engine. Chat ids are JIDs (2010...@s.whatsapp.net, ...@lid, ...@g.us); " +
				"bare phone digits are accepted. Sends pass the engine's ban guard and opt-out list. " +
				"New messages arrive as notifications/message on GET /mcp, or call wait_for_message."}, 0, ""
	case "ping", "logging/setLevel": // every new message is sent at level info
		return map[string]any{}, 0, ""
	case "tools/list":
		return map[string]any{"tools": mcpTools}, 0, ""
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, -32602, "bad params"
		}
		text, isErr, known := h.call(ctx, p.Name, mcpArgs(p.Arguments))
		if !known {
			return nil, -32602, "unknown tool: " + p.Name
		}
		return map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isErr}, 0, ""
	}
	return nil, -32601, "method not found: " + req.Method
}

type mcpArgs map[string]any

func (a mcpArgs) s(k string) string {
	switch v := a[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

func (a mcpArgs) b(k string) bool { v, _ := a[k].(bool); return v }

var bareDigits = regexp.MustCompile(`^\+?[0-9][0-9 -]{5,}$`)

// chat turns a bare phone number into a JID; anything else is passed as is.
func (a mcpArgs) chat(k string) string {
	c := a.s(k)
	if bareDigits.MatchString(c) {
		return strings.NewReplacer("+", "", " ", "", "-", "").Replace(c) + "@s.whatsapp.net"
	}
	return c
}

// call runs one tool. The text is the route's JSON reply.
func (h mcpHost) call(ctx context.Context, name string, a mcpArgs) (string, bool, bool) {
	if name == "wait_for_message" {
		text, isErr := h.waitForMessage(ctx, a)
		return text, isErr, true
	}
	if name == "send_media" && h.noMedia && a.s("filePath") != "" {
		return "send_media with filePath needs the admin token (filePath reads files on the engine host); use url or base64", true, true
	}
	if name == "list_numbers" {
		b, _ := json.Marshal(h.numbers())
		return string(b), false, true
	}
	var method, path string
	var body any
	q := url.Values{}
	if v := a.s("limit"); v != "" {
		q.Set("limit", v)
	}
	switch name {
	case "list_chats":
		method, path = "GET", "/chats"
	case "read_chat":
		method, path = "GET", "/history"
		q.Set("chatId", a.chat("chatId"))
		if v := a.s("before"); v != "" {
			q.Set("before", v)
		}
	case "search_messages":
		method, path = "GET", "/history"
		q.Set("q", a.s("query"))
		if c := a.chat("chatId"); c != "" {
			q.Set("chatId", c)
		}
	case "send_text":
		method, path = "POST", "/send"
		body = map[string]any{"chatId": a.chat("chatId"), "message": a.s("text"), "replyTo": a.s("replyTo")}
	case "send_media":
		method, path = "POST", "/send-media"
		mb := map[string]any{"chatId": a.chat("chatId"), "filePath": a.s("filePath"), "url": a.s("url"), "base64": a.s("base64"),
			"mediaType": a.s("mediaType"), "caption": a.s("caption"), "fileName": a.s("fileName"), "replyTo": a.s("replyTo")}
		if v, ok := a["voice"].(bool); ok {
			mb["voice"] = v
		}
		body = mb
	case "react":
		method, path = "POST", "/react"
		body = map[string]any{"chatId": a.chat("chatId"), "messageId": a.s("messageId"), "emoji": a.s("emoji"),
			"fromMe": a.b("fromMe"), "participant": a.chat("participant")}
	case "schedule_send":
		method, path = "POST", "/schedule"
		body = map[string]any{"at": a.s("at"), "repeat": a.s("repeat"), "body": map[string]any{"chatId": a.chat("chatId"), "message": a.s("text")}}
	case "list_scheduled":
		method, path = "GET", "/schedule"
	case "check_number":
		method, path = "POST", "/onwhatsapp"
		body = map[string]any{"phones": a["phones"]}
	case "delivery_status":
		method, path = "GET", "/receipts"
		if c := a.chat("chatId"); c != "" {
			q.Set("chat", c)
		}
	case "number_health":
		method, path = "GET", "/health"
	default:
		return "", false, false
	}
	rt, err := h.pick(a.s("number"))
	if err != "" {
		return err, true, true
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	code, out := replayReq(rt, method, path, raw)
	var res struct {
		Success *bool `json:"success"`
	}
	_ = json.Unmarshal(out, &res)
	isErr := code >= 400 || (res.Success != nil && !*res.Success)
	if code >= 400 && len(out) == 0 {
		out = []byte(fmt.Sprintf(`{"error":"HTTP %d"}`, code))
	}
	return strings.TrimSpace(string(out)), isErr, true
}

// pick finds the number a tool acts on. It may be left out when the engine has only one.
func (h mcpHost) pick(number string) (http.Handler, string) {
	if number == "" {
		rows := h.numbers()
		if len(rows) != 1 {
			ids := []string{}
			for _, r := range rows {
				ids = append(ids, fmt.Sprint(r["number"]))
			}
			return nil, `"number" is required; one of: ` + strings.Join(ids, ", ")
		}
		number = fmt.Sprint(rows[0]["number"])
	}
	rt := h.route(number)
	if rt == nil {
		return nil, "no such number: " + number
	}
	return rt, ""
}

// replayReq sends one request through a handler in-process.
func replayReq(h http.Handler, method, path string, body []byte) (int, []byte) {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// mcpHost for the manager. only != "" limits it to one number (a per-number key).
func (m *Manager) mcpHost(only string) mcpHost {
	return mcpHost{
		noMedia: only != "",
		numbers: func() []map[string]any {
			m.mu.Lock()
			defer m.mu.Unlock()
			rows := []map[string]any{}
			now := time.Now()
			for _, id := range slices.Sorted(maps.Keys(m.list)) {
				x := m.list[id]
				if only != "" && id != only {
					continue
				}
				row := map[string]any{"number": id, "status": "failed", "error": x.err}
				if x.s != nil {
					row = map[string]any{"number": id, "status": x.s.wa.State(), "health": x.s.healthScore(now)}
				}
				rows = append(rows, row)
			}
			return rows
		},
		route: func(number string) http.Handler {
			if only != "" && number != only {
				return nil
			}
			x := m.get(number)
			if x == nil || x.s == nil {
				return nil
			}
			return m.handler(x)
		},
	}
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }

func tool(name, desc string, req []string, props map[string]any) map[string]any {
	props["number"] = str("Engine number id (from list_numbers). Optional when the engine has one number.")
	return map[string]any{"name": name, "description": desc,
		"inputSchema": map[string]any{"type": "object", "properties": props, "required": req}}
}

var (
	chatProp  = str("Chat id: a JID (…@s.whatsapp.net, …@lid, …@g.us) or bare phone digits with country code")
	limitProp = map[string]any{"type": "integer", "description": "Max rows (default 50, max 500)"}
	mcpTools  = []map[string]any{
		{"name": "list_numbers", "description": "List the WhatsApp numbers this engine runs, with connection status and health score (0-100).",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
		tool("list_chats", "Recent chats, newest first, with the last message and message count.", []string{},
			map[string]any{"limit": limitProp}),
		tool("read_chat", "Messages in one chat, newest first. Page back with before (unix seconds of the oldest message seen).",
			[]string{"chatId"}, map[string]any{"chatId": chatProp, "limit": limitProp, "before": str("Unix seconds; only older messages")}),
		tool("search_messages", "Search message text across chats (or in one chat).", []string{"query"},
			map[string]any{"query": str("Text to find"), "chatId": chatProp, "limit": limitProp}),
		tool("send_text", "Send a text message. Refused for opted-out chats and when the ban guard says slow down.",
			[]string{"chatId", "text"}, map[string]any{"chatId": chatProp, "text": str("Message text"), "replyTo": str("Message id to quote")}),
		tool("send_media", "Send an image, video, audio, voice note, document or sticker. Give exactly one of url, base64 or filePath.",
			[]string{"chatId"}, map[string]any{"chatId": chatProp,
				"url":       str("Public http(s) link to the file"),
				"base64":    str("File bytes as base64 or a data: URI (up to ~15 MB)"),
				"filePath":  str("Absolute path on the engine host (admin token only)"),
				"mediaType": str("image, video, audio, voice, document or sticker (guessed from the file when empty)"),
				"voice":     map[string]any{"type": "boolean", "description": "Audio only: true (default) = voice note, false = music file"},
				"caption":   str("Caption"), "fileName": str("File name shown for documents"), "replyTo": str("Message id to quote")}),
		tool("react", "React to a message with an emoji; empty emoji removes the reaction.", []string{"chatId", "messageId", "emoji"},
			map[string]any{"chatId": chatProp, "messageId": str("Message id"), "emoji": str("One emoji, or empty"),
				"fromMe":      map[string]any{"type": "boolean", "description": "The message is ours"},
				"participant": str("In groups: who sent the message (unless fromMe)")}),
		tool("schedule_send", "Send a text later, once or repeating. Kept across restarts.", []string{"chatId", "text", "at"},
			map[string]any{"chatId": chatProp, "text": str("Message text"), "at": str("RFC 3339 time or unix seconds, within 12 months"),
				"repeat": map[string]any{"type": "string", "enum": []string{"", "daily", "weekly"}}}),
		tool("list_scheduled", "Scheduled sends with their status and last error.", []string{}, map[string]any{}),
		tool("check_number", "Check which phone numbers have WhatsApp.", []string{"phones"},
			map[string]any{"phones": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Phone numbers with country code"}}),
		tool("delivery_status", "Recent sent messages with delivered and read times.", []string{},
			map[string]any{"chatId": chatProp, "limit": limitProp}),
		tool("number_health", "Connection state, queue and guard status of a number.", []string{}, map[string]any{}),
		tool("wait_for_message", "Wait for the next incoming message (on one number or chat, when given). Returns it, or {\"timeout\":true}.",
			[]string{}, map[string]any{"chatId": chatProp, "timeout": map[string]any{"type": "integer", "description": "Seconds to wait (default 30, max 120)"}}),
	}
)
