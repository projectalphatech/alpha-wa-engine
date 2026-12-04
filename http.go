package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
)

// WA is what the HTTP layer needs from WhatsApp; whatsmeow in production, a fake in tests.
type WA interface {
	State() string // "connected" | "connecting" | "disconnected" | "logged_out"
	SendText(ctx context.Context, chatID, text, replyTo string) (string, error)
	SendLink(ctx context.Context, chatID, text, replyTo string, p LinkPreview) (string, error)
	Typing(ctx context.Context, chatID string) error
	MarkRead(ctx context.Context, key ReceiptKey) error
	OnWhatsApp(ctx context.Context, phones []string) (map[string]OnWA, error)
	UploadMedia(ctx context.Context, m *OutMedia) error // runs outside sendMu; SendMedia uploads itself if skipped
	SendMedia(ctx context.Context, chatID string, m OutMedia) (string, error)
	SendPoll(ctx context.Context, chatID, question string, options []string, selectable int) (string, error)
	SendMenu(ctx context.Context, chatID, style, text, title string, options []string) (string, error)
	SendLocation(ctx context.Context, chatID string, lat, lng float64, name, address string) (string, error)
	Edit(ctx context.Context, chatID, messageID, text string) error
	GroupInfo(ctx context.Context, chatID string) (name string, participants []string, err error)
	CreateLabel(ctx context.Context, id, name string, color int32) error
	LabelChat(ctx context.Context, chatID, labelID string, on bool) error
	React(ctx context.Context, chatID, messageID, sender, emoji string) error // sender "" = our message
	Revoke(ctx context.Context, chatID, messageID string) error
	SendContact(ctx context.Context, chatID, name, phone string) (string, error)
}

// OutMedia is a file ready to upload: type decided, audio already converted.
type OutMedia struct {
	Data     []byte
	Kind     string // image | video | audio | document | sticker
	Mime     string
	Caption  string
	FileName string
	PTT, GIF bool
	Seconds  uint32 // voice notes and videos: length; voice notes also get 64 bars for the bubble
	Waveform []byte
	Thumb    []byte // small JPEG shown before the download (images, videos)
	Width    uint32
	Height   uint32
	ReplyTo  string                    // message id to quote
	Up       *whatsmeow.UploadResponse // set by UploadMedia
}

type OnWA struct {
	Exists bool    `json:"exists"`
	JID    *string `json:"jid"`
}

type Server struct {
	wa           WA
	inbox        *Inbox
	scriptHash   string
	session      string
	readReceipts bool
	maxLen       int
	chunkDelay   time.Duration
	linkPreview  bool
	menuButtons  bool
	sendTimeout  time.Duration
	start        time.Time
	sendMu       sync.Mutex // one send at a time per number, like bridge.js _sendQueue
	labelsOn     bool       // WHATSAPP_LABELS=1
	labelsFile   string     // created/seen label state, per session
	labelMu      sync.Mutex
	rules        *rules     // NORA send rules; nil = all off
	receipts     *Receipts  // nil = /receipts returns an empty list
	guard        *guard     // ban-risk limits; nil = off
	sched        *Schedule  // scheduled sends; nil = off
	history      *History   // message history; nil = off
	callReply    string     // WHATSAPP_CALL_REPLY, which the spam check lets repeat
	takeover     *takeover  // human takeover; nil = off
	founders     []string   // WHATSAPP_FOUNDER_IDS: never paused or queued
	approvals    *Approvals // WHATSAPP_APPROVAL queue; nil = off
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("GET /messages", s.messages)
	mux.HandleFunc("POST /requeue", s.requeue)
	mux.HandleFunc("POST /send", s.send)
	mux.HandleFunc("POST /typing", s.typing)
	mux.HandleFunc("POST /read", s.read)
	mux.HandleFunc("POST /onwhatsapp", s.onWhatsApp)
	mux.HandleFunc("POST /edit", s.edit)
	mux.HandleFunc("POST /send-media", s.sendMedia)
	mux.HandleFunc("POST /send-poll", s.sendPoll)
	mux.HandleFunc("POST /send-menu", s.sendMenu)
	mux.HandleFunc("POST /send-location", s.sendLocation)
	mux.HandleFunc("GET /chat/{id}", s.chatInfo)
	mux.HandleFunc("POST /chat/{id}/resume", s.resume)
	mux.HandleFunc("GET /labels", s.labels)
	mux.HandleFunc("POST /label", s.label)
	mux.HandleFunc("GET /receipts", s.receiptsList)
	mux.HandleFunc("GET /chats", s.chats)
	mux.HandleFunc("GET /history", s.historyList)
	mux.HandleFunc("POST /react", s.react)
	mux.HandleFunc("POST /revoke", s.revoke)
	mux.HandleFunc("POST /send-contact", s.sendContact)
	mux.HandleFunc("POST /schedule", s.scheduleAdd)
	mux.HandleFunc("GET /schedule", s.scheduleList)
	mux.HandleFunc("DELETE /schedule/{id}", s.scheduleDelete)
	mux.HandleFunc("GET /approvals", s.approvalList)
	mux.HandleFunc("POST /approvals/{id}", s.approvalDecide)
	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func readBody(r *http.Request, v any) bool {
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 20<<20)).Decode(v) == nil
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	on := []string{}
	if s.rules != nil {
		on = s.rules.active()
	}
	on = append(on, s.guardActive()...)
	writeJSON(w, 200, map[string]any{
		"rules":            on,
		"status":           s.wa.State(),
		"queueLength":      s.inbox.Len(),
		"uptime":           time.Since(s.start).Seconds(),
		"scriptHash":       s.scriptHash,
		"sendReadReceipts": s.readReceipts,
		"session":          s.session,
		"capabilities":     map[string]any{"outboundMentions": false},
		"engine":           "alpha-wa-go",
	})
}

func (s *Server) messages(w http.ResponseWriter, r *http.Request) {
	evs, err := s.inbox.Drain()
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, evs)
}

func (s *Server) requeue(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Event map[string]any `json:"event"`
	}
	if !readBody(r, &body) || body.Event == nil || body.Event["chatId"] == nil {
		writeJSON(w, 400, map[string]any{"error": "event with chatId required"})
		return
	}
	body.Event["requeued"] = true
	if err := s.inbox.Push(body.Event); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"success": true, "queueLength": s.inbox.Len()})
}

func (s *Server) connected(w http.ResponseWriter, msg string) bool {
	if s.wa.State() == "connected" {
		return true
	}
	writeJSON(w, 503, map[string]any{"error": msg})
	return false
}

func (s *Server) send(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChatID         string `json:"chatId"`
		Message        string `json:"message"`
		ReplyTo        string `json:"replyTo"`
		RequireExists  bool   `json:"requireExists"`
		RequireOnWhats bool   `json:"requireOnWhatsApp"`
		Force          bool   `json:"force"`
	}
	ok := readBody(r, &body)
	// Same order as bridge.js /send: these run before the connection check.
	now := time.Now()
	if s.rules.hqHold(body.ChatID, body.Message, body.Force, now) {
		writeJSON(w, 200, map[string]any{"success": true, "held": true})
		return
	}
	if s.optedOut(w, body.ChatID) {
		return
	}
	if isMeta(body.ChatID) {
		s.rules.metaSend(r.Context(), w, body.ChatID, body.Message)
		return
	}
	if !s.connected(w, "Not connected to WhatsApp") {
		return
	}
	if !ok || body.ChatID == "" || body.Message == "" {
		writeJSON(w, 400, map[string]any{"error": "chatId and message are required"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.sendTimeout)
	defer cancel()
	chatID := body.ChatID
	if (body.RequireExists || body.RequireOnWhats) && strings.HasSuffix(chatID, "@s.whatsapp.net") {
		num := digits(chatID)
		res, err := s.wa.OnWhatsApp(ctx, []string{num})
		if err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		hit := res[num]
		if !hit.Exists {
			writeJSON(w, 200, map[string]any{"success": false, "error": "not_on_whatsapp", "chatId": chatID, "phone": num})
			return
		}
		if hit.JID != nil {
			chatID = *hit.JID
		}
	}
	risk, blocked := s.riskCheck(chatID, body.Message)
	if blocked {
		writeJSON(w, 200, map[string]any{"success": false, "error": "risk_blocked", "risk": risk, "chatId": chatID})
		return
	}
	if s.needsApproval(r, chatID) {
		s.queued(w, chatID, body.Message, body.ReplyTo)
		return
	}
	if s.guarded(w, r, chatID) {
		return
	}
	msg := s.rules.crmLinks(chatID, body.Message)
	if t, blocked := s.rules.leakCheck(chatID, msg); blocked {
		s.rules.reportLeak(chatID, msg)
		msg = t
	}
	if d := s.guard.typingFor(chatID, msg); d > 0 && s.wa.Typing(ctx, chatID) == nil {
		time.Sleep(d)
	}
	if s.menuButtons && !s.rules.isHQ(chatID) {
		if intro, opts := keycapMenu(msg); opts != nil {
			s.sendMu.Lock()
			id, err := s.wa.SendMenu(ctx, chatID, "buttons", intro, "", opts)
			s.sendMu.Unlock()
			if err == nil {
				writeJSON(w, 200, map[string]any{"success": true, "messageId": id, "messageIds": []string{id}, "chatId": chatID, "menu": true})
				return
			}
			log.Printf("menu buttons to %s failed, sending as text: %v", chatID, err)
		}
	}
	// Fetched before the lock so a slow site never holds up other sends. Never for HQ: its CRM
	// login links are one-time, and a GET could use them up.
	var card *LinkPreview
	if u := firstURL(msg); s.linkPreview && u != "" && !s.rules.isHQ(chatID) {
		card = fetchPreview(ctx, u)
	}
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	ids := []string{}
	chunks := splitMessage(msg, s.maxLen)
	for i, c := range chunks {
		reply := ""
		if i == 0 {
			reply = body.ReplyTo
		}
		var id string
		var err error
		if card != nil && strings.Contains(c, card.URL) {
			id, err = s.wa.SendLink(ctx, chatID, c, reply, *card)
			card = nil
		} else {
			id, err = s.wa.SendText(ctx, chatID, c, reply)
		}
		if err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		ids = append(ids, id)
		if i < len(chunks)-1 {
			time.Sleep(s.chunkDelay)
		}
	}
	out := map[string]any{"success": true, "messageId": ids[len(ids)-1], "messageIds": ids, "chatId": chatID}
	if len(risk) > 0 {
		out["risk"] = risk
	}
	writeJSON(w, 200, out)
}

func (s *Server) typing(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChatID string `json:"chatId"`
	}
	ok := readBody(r, &body)
	if m := metaRE.FindStringSubmatch(body.ChatID); m != nil {
		_, err := s.rules.metaPost(r.Context(), map[string]any{"recipient": map[string]string{"id": m[2]}, "sender_action": "typing_on"})
		writeJSON(w, 200, map[string]any{"success": err == nil})
		return
	}
	if !s.connected(w, "Not connected") {
		return
	}
	if !ok || body.ChatID == "" {
		writeJSON(w, 400, map[string]any{"error": "chatId required"})
		return
	}
	writeJSON(w, 200, map[string]any{"success": s.wa.Typing(r.Context(), body.ChatID) == nil})
}

// optedOut refuses a send to a chat that said stop; same reply as bridge.js.
func (s *Server) optedOut(w http.ResponseWriter, chatID string) bool {
	if !s.rules.blocks(chatID, time.Now()) {
		return false
	}
	writeJSON(w, 200, map[string]any{"success": false, "error": "opted_out", "chatId": chatID})
	return true
}

func (s *Server) read(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key *ReceiptKey `json:"key"`
	}
	readBody(r, &body)
	if !s.connected(w, "Not connected") {
		return
	}
	k := body.Key
	if !s.readReceipts || k == nil || k.FromMe || k.ID == "" || k.RemoteJid == "" {
		writeJSON(w, 200, map[string]any{"success": true, "marked": false})
		return
	}
	if err := s.wa.MarkRead(r.Context(), *k); err != nil {
		writeJSON(w, 500, map[string]any{"error": "Failed to send read receipt"})
		return
	}
	writeJSON(w, 200, map[string]any{"success": true, "marked": true})
}

func (s *Server) onWhatsApp(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Phones  []any `json:"phones"`
		Numbers []any `json:"numbers"`
		Phone   any   `json:"phone"`
		JID     any   `json:"jid"`
		ChatID  any   `json:"chatId"`
	}
	readBody(r, &body)
	if !s.connected(w, "Not connected to WhatsApp") {
		return
	}
	raw := append(append([]any{}, body.Phones...), body.Numbers...)
	raw = append(raw, body.Phone, body.JID, body.ChatID)
	phones, seen := []string{}, map[string]bool{}
	for _, v := range raw {
		s, _ := v.(string)
		if p := digits(strings.SplitN(s, "@", 2)[0]); len(p) >= 8 && !seen[p] {
			seen[p] = true
			phones = append(phones, p)
		}
	}
	if len(phones) == 0 {
		writeJSON(w, 400, map[string]any{"error": "phone(s) required"})
		return
	}
	res, err := s.wa.OnWhatsApp(r.Context(), phones)
	if err != nil {
		writeJSON(w, 500, map[string]any{"success": false, "error": err.Error()})
		return
	}
	all := true
	for _, p := range phones {
		if !res[p].Exists {
			all = false
			res[p] = OnWA{}
		}
	}
	writeJSON(w, 200, map[string]any{"success": true, "exists": all, "phones": phones, "byPhone": res})
}

var nonDigit = regexp.MustCompile(`\D`)

func digits(s string) string { return nonDigit.ReplaceAllString(s, "") }

// splitMessage cuts text into chunks of at most max runes, preferring a newline, then a space.
func splitMessage(text string, max int) []string {
	r := []rune(text)
	out := []string{}
	for len(r) > max {
		cut := max
		for i := max; i > max/2; i-- {
			if r[i] == '\n' {
				cut = i
				break
			}
		}
		if cut == max {
			for i := max; i > max/2; i-- {
				if r[i] == ' ' {
					cut = i
					break
				}
			}
		}
		out = append(out, strings.TrimSpace(string(r[:cut])))
		r = []rune(strings.TrimSpace(string(r[cut:])))
	}
	if len(r) > 0 {
		out = append(out, string(r))
	}
	return out
}
