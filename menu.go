package main

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// sendMenu sends a tappable menu. style: "poll" (native poll) or "buttons" (one native-flow
// "اختار" button opening the options). A tap comes back as a plain text event whose body is
// the chosen option (see menuReply).
func (s *Server) sendMenu(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChatID  string `json:"chatId"`
		Text    string `json:"text"`
		Title   string `json:"title"`
		Style   string `json:"style"`
		Options []any  `json:"options"`
	}
	ok := readBody(r, &body)
	if s.optedOut(w, body.ChatID) {
		return
	}
	if !s.connected(w, "Not connected to WhatsApp") {
		return
	}
	if !ok || body.ChatID == "" || body.Options == nil {
		writeJSON(w, 400, map[string]any{"error": "chatId and options are required"})
		return
	}
	style := orDefault(body.Style, "poll")
	if style != "poll" && style != "buttons" {
		writeJSON(w, 400, map[string]any{"error": "style must be poll or buttons"})
		return
	}
	title, opts, _, err := pollArgs(orDefault(body.Title, "اختار"), body.Options, 1)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	if s.guarded(w, r, body.ChatID) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.sendTimeout)
	defer cancel()
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	out := map[string]any{"success": true, "style": style}
	var id string
	if style == "poll" {
		if body.Text != "" {
			tid, err := s.wa.SendText(ctx, body.ChatID, body.Text, "")
			if err != nil {
				writeJSON(w, 400, map[string]any{"error": err.Error()})
				return
			}
			out["textMessageId"] = tid
		}
		id, err = s.wa.SendPoll(ctx, body.ChatID, title, opts, 1)
	} else {
		id, err = s.wa.SendMenu(ctx, body.ChatID, style, body.Text, title, opts)
	}
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	out["messageId"] = id
	writeJSON(w, 200, out)
}

// keycapLine matches a menu line like "‏1️⃣ موقع" (optional RTL mark, digit, FE0F, keycap).
var keycapLine = regexp.MustCompile(`^[\s\x{200E}\x{200F}]*([1-9])\x{FE0F}?\x{20E3}\s*(.+?)\s*$`)

// keycapMenu finds one block of 2-9 consecutive lines numbered 1️⃣, 2️⃣, … in order and returns
// the rest of the message as intro plus the option texts. No block = nil options. The intro
// must fit WhatsApp's 1024-char interactive body, else the message stays text.
func keycapMenu(msg string) (string, []string) {
	lines := strings.Split(msg, "\n")
	start, opts := -1, []string(nil)
	for i, l := range lines {
		m := keycapLine.FindStringSubmatch(l)
		if m != nil && m[1] == strconv.Itoa(len(opts)+1) && (start < 0 || i == start+len(opts)) {
			if start < 0 {
				start = i
			}
			opts = append(opts, m[2])
		} else if start >= 0 {
			break
		}
	}
	if len(opts) < 2 {
		return "", nil
	}
	rest := append(append([]string{}, lines[:start]...), lines[start+len(opts):]...)
	intro := strings.TrimSpace(strings.Join(rest, "\n"))
	if len([]rune(intro)) > 1024 {
		return "", nil
	}
	return intro, opts
}

// menuReply turns a tapped list row / button into a plain text event, as if the client had
// typed the option. Row and button ids are the option text itself, so no state is needed.
func menuReply(ev *BridgeEvent, style, id, title string) {
	ev.Body, ev.MediaType, ev.NativeType = orDefault(title, id), "", "conversation"
	ev.NativeMetadata["menuReply"] = map[string]any{"id": id, "style": style}
}
