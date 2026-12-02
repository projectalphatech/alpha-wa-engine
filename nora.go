package main

// NORA's send rules, ported from bridge/bridge.js: PATCH52 opt-out, the leak block and its HOME
// report, PATCH82 CRM links, PATCH_HQ_QUIET and PATCH110 Meta (Instagram/Messenger) routing.
// Unlike bridge.js there are no NORA defaults here: each rule is off until its env key is set for
// the number, so a test or client number never inherits NORA's ids or files.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type noraCfg struct {
	leak       bool     // WHATSAPP_LEAK_BLOCK
	founders   []string // WHATSAPP_FOUNDER_IDS: never leak-checked or opted out
	leakAlert  string   // WHATSAPP_LEAK_ALERT_JID: where blocked text is reported; empty = log only
	optoutFile string   // WHATSAPP_OPTOUT_FILE
	hqChat     string   // WHATSAPP_HQ_CHAT: CRM links and quiet hold apply only to this chat
	crmBase    string   // WHATSAPP_CRM_BASE: CRM URL for HQ lead links; empty = no links
	hqQuiet    string   // WHATSAPP_HQ_QUIET_FILE (hq_quiet.json, read on every send)
	hqHeld     string   // WHATSAPP_HQ_HELD_FILE (hq_held.jsonl)
	metaEnv    string   // WHATSAPP_META_ENV: file with META_PAGE_TOKEN, META_API_VERSION
}

func loadNora(env getenv) noraCfg {
	n := noraCfg{leak: envOn(env, "WHATSAPP_LEAK_BLOCK"), leakAlert: env("WHATSAPP_LEAK_ALERT_JID"),
		optoutFile: env("WHATSAPP_OPTOUT_FILE"), hqChat: env("WHATSAPP_HQ_CHAT"), crmBase: strings.TrimRight(env("WHATSAPP_CRM_BASE"), "/"),
		hqQuiet: env("WHATSAPP_HQ_QUIET_FILE"), hqHeld: env("WHATSAPP_HQ_HELD_FILE"), metaEnv: env("WHATSAPP_META_ENV")}
	for _, x := range strings.Split(env("WHATSAPP_FOUNDER_IDS"), ",") {
		if x = strings.TrimSpace(x); x != "" {
			n.founders = append(n.founders, x)
		}
	}
	return n
}

// active names the rules that are on; /health shows it so a cutover can check them.
func (n noraCfg) active() []string {
	on := []string{}
	for name, ok := range map[string]bool{"leak": n.leak, "leak_alert": n.leak && n.leakAlert != "", "optout": n.optoutFile != "",
		"crm_links": n.hqChat != "" && n.crmBase != "", "hq_quiet": n.hqChat != "" && n.hqQuiet != "" && n.hqHeld != "", "meta": n.metaEnv != ""} {
		if ok {
			on = append(on, name)
		}
	}
	return on
}

const (
	optoutWindow = 20 * time.Minute
	safeLine     = "ثواني وهرد عليك بالتفصيل 🙏"
)

var (
	// Go's \s is ASCII only; [\s\p{Z}] matches what JS \s matches under the u flag.
	stopRE    = regexp.MustCompile(strings.ReplaceAll(`(?i)^[^\p{L}\p{N}]*(?:(?:وقف|اوقف|أوقف|توقف|بطل|بطّل|بطلوا|كفاي[ةه])(?:\s*(?:ال)?(?:متابع[ةه]|متابعات|رسا[يئ]ل|الرسا[يئ]ل|ارسال|إرسال))?(?:\s*(?:دي|ده|دى|خلاص|لو\s*سمحت|من\s*فضلك|يا\s*فندم|شكرا|شكرًا))?|stop(?:\s*(?:please|it|messages|messaging))?|ستوب|unsubscribe|متبعتش\s*تاني|مش\s*عايز\s*رسا[يئ]ل|مش\s*عايز\s*متابع[ةه])[^\p{L}\p{N}]*$`, `\s`, `[\s\p{Z}]`))
	leakRE    = regexp.MustCompile(`(?i)(GO received|reply-quote|@lid\b|\bLID\b|kanban|\bt_[0-9a-f]{6,}\b|\bpj_[0-9a-f]{6,}|PRIOR CONTEXT|COMPACTION|context window|Traceback|stderr|exit code|exit=\d|Cursor engine|\bcursor\b|\bclaude\b|anthropic|NORA \| ALERT|proto_gate|wa_map|kanban_create|\.py\b|chat_id|system prompt|\bSOUL\b|longcat|hermes|thinking process|let'?s tackle|the user (?:is|wants|asks|said)|as an ai language)`)
	namesRE   = regexp.MustCompile(`\b(MAX|REKO|SONA|BERO|SAMO|ABEL)\b|@(max|reko|sona|bero|samo|abel)\b`)
	cjkRE     = regexp.MustCompile(`[\x{3040}-\x{30FF}\x{3400}-\x{9FFF}\x{AC00}-\x{D7AF}]`)
	leadRE    = regexp.MustCompile(`\b(?:lead|LEAD|Lead|ليد)\s*#?\s*(\d{4})\b`)
	summaryRE = regexp.MustCompile(`(?i)NORA \| (Morning|Needs You|Cold review|DIGEST|Digest)|nightly audit|Daily digest`)
	metaRE    = regexp.MustCompile(`^(ig|fb):(\d+)$`)
	boldRE    = regexp.MustCompile(`\*([^*\n]+)\*`)
	envLineRE = regexp.MustCompile(`^\s*([A-Z_]+)\s*=\s*(.*?)\s*$`)
	metaGraph = "https://graph.facebook.com" // tests point this at a fake
)

// rules is a number's NORA rules plus the state they need. A nil *rules turns every rule off.
type rules struct {
	noraCfg
	wa     WA
	mu     sync.Mutex
	last   map[string]time.Time // last client message per chat, for the opt-out window
	fileMu sync.Mutex           // optout.json and hq_held.jsonl writes
}

func newRules(n noraCfg, journalPath string, wa WA) *rules {
	r := &rules{noraCfg: n, wa: wa, last: map[string]time.Time{}}
	if n.optoutFile != "" {
		// Rebuild the opt-out window from the journal, so a restart keeps it (bridge.js reads 4000 lines).
		journalTail(journalPath, func(chat, _ string, at time.Time) { r.last[chat] = at })
	}
	return r
}

// journalTail calls fn for every client message in the last 4 MB of the journal, oldest first.
func journalTail(path string, fn func(chat, sender string, at time.Time)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	const tail = 4 << 20
	if st, err := f.Stat(); err == nil && st.Size() > tail {
		_, _ = f.Seek(st.Size()-tail, 0)
	}
	b := new(bytes.Buffer)
	_, _ = b.ReadFrom(f)
	for _, l := range strings.Split(b.String(), "\n") {
		var j struct {
			At    int64 `json:"at"`
			Event struct {
				ChatID    string `json:"chatId"`
				SenderID  string `json:"senderId"`
				FromOwner bool   `json:"fromOwner"`
				IsGroup   bool   `json:"isGroup"`
			} `json:"event"`
		}
		if json.Unmarshal([]byte(l), &j) == nil && j.Event.ChatID != "" && !j.Event.FromOwner && !j.Event.IsGroup {
			fn(j.Event.ChatID, j.Event.SenderID, time.UnixMilli(j.At))
		}
	}
}

func (r *rules) founder(chatID string) bool {
	for _, id := range r.founders {
		if strings.Contains(chatID, id) {
			return true
		}
	}
	return strings.HasSuffix(chatID, "@g.us")
}

// inbound records a client message and opts the chat out when it is a stop request.
func (r *rules) inbound(ev BridgeEvent, now time.Time) {
	if r == nil || r.optoutFile == "" || ev.FromOwner || ev.IsGroup || ev.ChatID == "" {
		return
	}
	r.mu.Lock()
	r.last[ev.ChatID] = now
	r.mu.Unlock()
	if !stopRE.MatchString(strings.TrimSpace(ev.Body)) {
		return
	}
	keys := []string{ev.ChatID}
	// A LID chat also blocks its phone twin: follow-up scripts address clients by phone.
	if strings.HasSuffix(ev.ChatID, "@lid") && strings.HasSuffix(ev.SenderID, "@s.whatsapp.net") {
		keys = append(keys, ev.SenderID)
	}
	if err := r.optoutAdd(keys, ev.ChatID, ev.Body, now); err != nil {
		log.Printf("ERROR opt-out not saved for %s: %v", ev.ChatID, err)
	}
}

func (r *rules) optoutAdd(keys []string, chatID, text string, now time.Time) error {
	r.fileMu.Lock()
	defer r.fileMu.Unlock()
	d := map[string]json.RawMessage{} // RawMessage keeps fields other scripts add (e.g. "replied")
	mode := os.FileMode(0o600)
	if b, err := os.ReadFile(r.optoutFile); err == nil {
		if err := json.Unmarshal(b, &d); err != nil {
			return fmt.Errorf("unreadable %s: %w", r.optoutFile, err) // never overwrite a file we cannot parse
		}
		if st, err := os.Stat(r.optoutFile); err == nil {
			mode = st.Mode().Perm()
		}
	}
	if rs := []rune(text); len(rs) > 40 {
		text = string(rs[:40])
	}
	rec, _ := json.Marshal(map[string]string{"at": now.UTC().Format("2006-01-02T15:04:05.000Z"), "text": text, "by": "bridge", "chat": chatID})
	changed := false
	for _, k := range keys {
		if _, ok := d[k]; !ok {
			d[k], changed = rec, true
		}
	}
	if !changed {
		return nil
	}
	b, err := json.MarshalIndent(d, "", " ")
	if err != nil {
		return err
	}
	tmp := r.optoutFile + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, r.optoutFile)
}

// blocks: an opted-out chat gets nothing unless the client wrote in the last 20 minutes.
func (r *rules) blocks(chatID string, now time.Time) bool {
	if r == nil || r.optoutFile == "" || r.founder(chatID) {
		return false
	}
	b, err := os.ReadFile(r.optoutFile)
	if err != nil {
		return false
	}
	var d map[string]struct {
		Chat string `json:"chat"`
	}
	if json.Unmarshal(b, &d) != nil {
		return false
	}
	rec, ok := d[chatID]
	if !ok {
		return false
	}
	r.mu.Lock()
	t := r.last[chatID]
	if t2 := r.last[rec.Chat]; t2.After(t) {
		t = t2
	}
	r.mu.Unlock()
	if now.Sub(t) > optoutWindow {
		log.Printf("[nora-optout] refused send to %s (client said stop)", chatID)
		return true
	}
	return false
}

// leakCheck replaces internal or system text with a safe line before it reaches a client.
func (r *rules) leakCheck(chatID, msg string) (string, bool) {
	if r == nil || !r.leak || r.founder(chatID) {
		return msg, false
	}
	if leakRE.MatchString(msg) || namesRE.MatchString(msg) || cjkRE.MatchString(msg) {
		return safeLine, true
	}
	return msg, false
}

// reportLeak tells HOME what was blocked. It runs outside sendMu and never fails the send.
func (r *rules) reportLeak(chatID, original string) {
	log.Printf("[nora-leak-block] blocked text to %s: %s", chatID, cut(original, 200))
	if r.leakAlert == "" || r.wa == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		text := "*NORA | BRIDGE BLOCKED LEAK*\n\nTo: " + chatID + "\nReplaced with a safe line. Original:\n" + cut(original, 700)
		if _, err := r.wa.SendText(ctx, r.leakAlert, text, ""); err != nil {
			log.Printf("leak report failed: %v", err)
		}
	}()
}

func cut(s string, n int) string {
	if rs := []rune(s); len(rs) > n {
		return string(rs[:n])
	}
	return s
}

func (r *rules) isHQ(chatID string) bool { return r != nil && r.hqChat != "" && chatID == r.hqChat }

// crmLinks adds CRM links to HQ messages that name a lead or are a summary.
func (r *rules) crmLinks(chatID, msg string) string {
	if r == nil || r.crmBase == "" || r.hqChat == "" || chatID != r.hqChat || strings.Contains(msg, r.crmBase) {
		return msg
	}
	lines := []string{}
	seen := map[string]bool{}
	for _, m := range leadRE.FindAllStringSubmatch(msg, -1) {
		if len(seen) == 3 {
			break
		}
		if !seen[m[1]] {
			seen[m[1]] = true
			lines = append(lines, "🔗 "+r.crmBase+"/l/"+m[1])
		}
	}
	if len(lines) == 0 && summaryRE.MatchString(msg) {
		lines = append(lines, "🔗 "+r.crmBase)
	}
	if len(lines) == 0 {
		return msg
	}
	return msg + "\n\n" + strings.Join(lines, "\n")
}

// hqHold parks low-priority HQ notices for the 11:00/19:00 summary. Any error means send normally.
func (r *rules) hqHold(chatID, msg string, force bool, now time.Time) bool {
	if r == nil || force || r.hqChat == "" || r.hqQuiet == "" || r.hqHeld == "" || chatID != r.hqChat || msg == "" {
		return false
	}
	b, err := os.ReadFile(r.hqQuiet)
	if err != nil {
		return false
	}
	var cfg struct {
		Enabled *bool    `json:"enabled"`
		Hold    []string `json:"hold"`
	}
	if json.Unmarshal(b, &cfg) != nil || (cfg.Enabled != nil && !*cfg.Enabled) {
		return false
	}
	hit := false
	for _, p := range cfg.Hold {
		re, err := regexp.Compile(p)
		if err != nil {
			log.Printf("hq_quiet: pattern %q does not compile in Go, ignored: %v", p, err)
			continue
		}
		if re.MatchString(msg) {
			hit = true
			break
		}
	}
	if !hit {
		return false
	}
	line, _ := json.Marshal(map[string]string{"ts": now.UTC().Format("2006-01-02T15:04:05.000Z"), "text": msg})
	r.fileMu.Lock()
	defer r.fileMu.Unlock()
	f, err := os.OpenFile(r.hqHeld, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return false
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err == nil
}

func isMeta(chatID string) bool { return metaRE.MatchString(chatID) }

func (r *rules) metaPost(ctx context.Context, body any) (map[string]any, error) {
	env := map[string]string{}
	if r != nil && r.metaEnv != "" {
		if b, err := os.ReadFile(r.metaEnv); err == nil {
			for _, l := range strings.Split(string(b), "\n") {
				if m := envLineRE.FindStringSubmatch(l); m != nil {
					env[m[1]] = strings.Trim(m[2], `'"`)
				}
			}
		}
	}
	if env["META_PAGE_TOKEN"] == "" {
		return nil, fmt.Errorf("META_PAGE_TOKEN missing in .env.meta")
	}
	ver := env["META_API_VERSION"]
	if ver == "" {
		ver = "v21.0"
	}
	js, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", metaGraph+"/"+ver+"/me/messages", bytes.NewReader(js))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+env["META_PAGE_TOKEN"])
	resp, err := notifyHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&data)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		e, _ := json.Marshal(data)
		return nil, fmt.Errorf("graph %d: %s", resp.StatusCode, cut(string(e), 300))
	}
	return data, nil
}

// metaSend answers an Instagram (ig:<IGSID>) or Messenger (fb:<PSID>) chat through the Graph API.
func (r *rules) metaSend(ctx context.Context, w http.ResponseWriter, chatID, msg string) {
	if strings.TrimSpace(msg) == "" {
		writeJSON(w, 400, map[string]any{"error": "chatId and message are required"})
		return
	}
	if t, blocked := r.leakCheck(chatID, msg); blocked {
		r.reportLeak(chatID, msg)
		msg = t
	}
	msg = boldRE.ReplaceAllString(msg, "$1") // IG/FB show *bold* literally
	m := metaRE.FindStringSubmatch(chatID)
	limit := 1900
	if m[1] == "ig" {
		limit = 950
	}
	ids := []any{}
	for _, part := range metaChunks(msg, limit) {
		d, err := r.metaPost(ctx, map[string]any{"recipient": map[string]string{"id": m[2]}, "messaging_type": "RESPONSE", "message": map[string]string{"text": part}})
		if err != nil {
			log.Printf("[meta-send] %s: %v", chatID, err)
			writeJSON(w, 500, map[string]any{"success": false, "error": err.Error(), "chatId": chatID, "sent": len(ids)})
			return
		}
		ids = append(ids, d["message_id"])
	}
	writeJSON(w, 200, map[string]any{"success": true, "messageId": ids[len(ids)-1], "messageIds": ids, "chatId": chatID})
}

// metaChunks splits on byte size (Graph limits are bytes), preferring a newline or space.
func metaChunks(text string, maxBytes int) []string {
	out := []string{}
	rest := text
	for len(rest) > maxBytes {
		c := maxBytes
		for c > 0 && !utf8.RuneStart(rest[c]) {
			c--
		}
		if nl := max(strings.LastIndex(rest[:c], "\n"), strings.LastIndex(rest[:c], " ")); nl > c/2 {
			c = nl
		}
		out = append(out, strings.TrimSpace(rest[:c]))
		rest = strings.TrimSpace(rest[c:])
	}
	if rest != "" {
		out = append(out, rest)
	}
	return out
}
