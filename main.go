// alpha-wa engine: Project Alpha's WhatsApp engine on whatsmeow. It speaks the
// same CLI and HTTP contract as bridge/bridge.js so Hermes and the NORA scripts
// do not change. See engine/README.md for what is ported and what is not.
package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mdp/qrterminal/v3"
	qrcode "github.com/skip2/go-qrcode"
	"go.mau.fi/whatsmeow"
	waCompanionReg "go.mau.fi/whatsmeow/proto/waCompanionReg"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	_ "modernc.org/sqlite"
)

// deviceName is what the phone shows under Linked devices. WhatsApp reads it only when a
// device links, so an already linked number shows the new name only after linking again.
const deviceName = "PROJECT ALPHA"

func init() {
	store.SetOSInfo(deviceName, [3]uint32{1, 0, 0})
	store.DeviceProps.PlatformType = waCompanionReg.DeviceProps_DESKTOP.Enum()
}

type config struct {
	name           string // used in webhooks and alerts; manager id or session folder
	port           int
	session        string
	mode           string
	pairOnly       bool
	pairingPhone   string
	scriptHash     string
	exitWithParent bool
	journal        string
	cacheDirs      map[string]string
	allowed        map[string]bool
	allowAll       bool
	dmPairing      bool
	ignored        []string
	forwardOwner   bool
	readReceipts   bool
	maxMsgAge      time.Duration
	maxLen         int
	chunkDelay     time.Duration
	sendTimeout    time.Duration
	labels         bool
	linkPreview    bool   // WHATSAPP_LINK_PREVIEW=1: link cards on /send
	menuButtons    bool   // WHATSAPP_MENU=1: a keycap numbered menu in /send goes out as a tap-to-pick button
	rejectCalls    bool   // WHATSAPP_REJECT_CALLS=1
	approval       string // WHATSAPP_APPROVAL=new_chats|all: /send waits for POST /approvals/{id}
	takeoverMin    int    // WHATSAPP_TAKEOVER_MIN: owner phone send pauses the bot in that chat this long; 0 = off
	historyDays    int    // WHATSAPP_HISTORY_DAYS: message history kept for /chats, /history and /mcp; 0 = off
	transcribe     transcriber
	autoReply      autoReply // WHATSAPP_AUTOREPLY_*: answer new messages with an LLM
	callReply      string    // WHATSAPP_CALL_REPLY: text sent after a rejected call
	nora           noraCfg
	guard          guardCfg
	deafAfter      time.Duration // WHATSAPP_DEAF_HOURS; 0 = no deaf check
	manager        bool
	data           string
}

type getenv func(string) string

func envOn(env getenv, k string) bool {
	switch strings.ToLower(env(k)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func envInt(env getenv, k string, d int) int {
	if n, err := strconv.Atoi(env(k)); err == nil {
		return n
	}
	return d
}

func envOr(env getenv, k, d string) string {
	if v := env(k); v != "" {
		return v
	}
	return d
}

func loadConfig() config {
	home, _ := os.UserHomeDir()
	c := config{}
	flag.IntVar(&c.port, "port", 0, "HTTP port on 127.0.0.1 (default 3000, manager 3100)")
	flag.StringVar(&c.session, "session", filepath.Join(home, ".hermes", "whatsapp", "session"), "session folder")
	flag.StringVar(&c.mode, "mode", envOr(os.Getenv, "WHATSAPP_MODE", "self-chat"), "bot | self-chat")
	flag.BoolVar(&c.pairOnly, "pair-only", false, "show QR / pairing code, save login, exit")
	flag.StringVar(&c.pairingPhone, "pairing-phone", os.Getenv("WHATSAPP_PAIRING_PHONE"), "link by 8-digit code to this phone (digits, country code)")
	flag.StringVar(&c.scriptHash, "script-hash", "", "hash Hermes expects in /health (set by shim.js)")
	flag.BoolVar(&c.exitWithParent, "exit-with-parent", false, "exit when the parent process dies (set by shim.js)")
	flag.BoolVar(&c.manager, "manager", false, "run many numbers behind the admin API (needs ALPHA_WA_ADMIN_TOKEN)")
	flag.StringVar(&c.data, "data", filepath.Join(home, ".hermes", "alpha-wa-engine"), "manager folder (sessions.json)")
	flag.Bool("pair-json", false, "accepted for bridge.js compatibility")
	flag.String("passkey-browser", "", "accepted for bridge.js compatibility")
	flag.Parse()
	if c.port == 0 {
		c.port = 3000
		if c.manager {
			c.port = 3100
		}
	}
	c.session, _ = filepath.Abs(c.session)
	c.pairingPhone = digits(c.pairingPhone)
	return buildConfig(c, os.Getenv)
}

// buildConfig fills the env-driven settings of one number. env is the process environment in
// single-number mode and the registered map in manager mode.
func buildConfig(c config, env getenv) config {
	home, _ := os.UserHomeDir()
	c.cacheDirs, c.allowed = map[string]string{}, map[string]bool{}
	// Default journal sits next to the session: NORA's session ~/.hermes/whatsapp/session gives the
	// path bridge.js uses; a test session elsewhere never feeds the NORA sweeper.
	c.journal = envOr(env, "WHATSAPP_INBOUND_JOURNAL", filepath.Join(filepath.Dir(c.session), "inbound-journal.jsonl"))
	c.cacheDirs["image"] = envOr(env, "HERMES_IMAGE_CACHE_DIR", filepath.Join(home, ".hermes", "image_cache"))
	c.cacheDirs["document"] = envOr(env, "HERMES_DOCUMENT_CACHE_DIR", filepath.Join(home, ".hermes", "document_cache"))
	c.cacheDirs["audio"] = envOr(env, "HERMES_AUDIO_CACHE_DIR", filepath.Join(home, ".hermes", "audio_cache"))
	for _, u := range strings.Split(env("WHATSAPP_ALLOWED_USERS"), ",") {
		u = strings.TrimPrefix(bareUser(strings.TrimSpace(u)), "+")
		if u == "*" {
			c.allowAll = true
		} else if u != "" {
			c.allowed[u] = true
		}
	}
	c.dmPairing = env("WHATSAPP_DM_POLICY") == "pairing"
	for _, x := range strings.Split(env("WHATSAPP_IGNORE_IDS"), ",") {
		if x = digits(x); x != "" {
			c.ignored = append(c.ignored, x)
		}
	}
	c.forwardOwner = envOn(env, "WHATSAPP_FORWARD_OWNER_MESSAGES")
	c.readReceipts = envOn(env, "WHATSAPP_SEND_READ_RECEIPTS")
	c.maxMsgAge = time.Duration(envInt(env, "WHATSAPP_MAX_MSG_AGE_SEC", 0)) * time.Second
	c.maxLen = max(1, envInt(env, "WHATSAPP_MAX_MESSAGE_LENGTH", 4096))
	c.chunkDelay = time.Duration(envInt(env, "WHATSAPP_CHUNK_DELAY_MS", 300)) * time.Millisecond
	c.sendTimeout = time.Duration(envInt(env, "WHATSAPP_SEND_TIMEOUT_MS", 60000)) * time.Millisecond
	c.labels = env("WHATSAPP_LABELS") == "1"
	c.linkPreview = envOn(env, "WHATSAPP_LINK_PREVIEW")
	c.menuButtons = envOn(env, "WHATSAPP_MENU")
	c.rejectCalls = envOn(env, "WHATSAPP_REJECT_CALLS")
	c.historyDays = envInt(env, "WHATSAPP_HISTORY_DAYS", 180)
	c.takeoverMin = max(0, envInt(env, "WHATSAPP_TAKEOVER_MIN", 0))
	c.approval = strings.TrimSpace(env("WHATSAPP_APPROVAL"))
	c.transcribe = transcriber{url: env("WHATSAPP_TRANSCRIBE_URL"), key: env("WHATSAPP_TRANSCRIBE_KEY"),
		model: envOr(env, "WHATSAPP_TRANSCRIBE_MODEL", "whisper-1")}
	c.callReply = strings.TrimSpace(env("WHATSAPP_CALL_REPLY"))
	c.autoReply = loadAutoReply(env)
	c.nora = loadNora(env)
	c.guard = loadGuard(env, c.nora.founders)
	c.deafAfter = time.Duration(max(0, envInt(env, "WHATSAPP_DEAF_HOURS", 0))) * time.Hour
	return c
}

func openDB(session string) (*sql.DB, error) {
	if err := os.MkdirAll(session, 0o700); err != nil {
		return nil, err
	}
	// engine.db lives beside the Baileys files; it never reads or changes them.
	dsn := "file:" + filepath.Join(session, "engine.db") +
		"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite: one writer; avoids SQLITE_BUSY between whatsmeow and the inbox
	return db, nil
}

func main() {
	c := loadConfig()
	// WHATSAPP_ENGINE_LOG was read as a level but the VPS unit set it to a file path; only real levels count.
	level := strings.ToUpper(os.Getenv("WHATSAPP_ENGINE_LOG"))
	if level != "DEBUG" && level != "WARN" && level != "ERROR" {
		level = "INFO"
	}
	logger := waLog.Stdout("engine", level, false)
	loadNotify()

	if c.exitWithParent {
		go exitWithParent()
	}
	if c.manager {
		token := os.Getenv("ALPHA_WA_ADMIN_TOKEN")
		if len(token) < 24 {
			log.Fatalf("FATAL: manager mode needs ALPHA_WA_ADMIN_TOKEN (24+ characters)")
		}
		ln := listen(os.Getenv("ALPHA_WA_LISTEN"), c.port) // bind first: a second manager must not open the same logins
		m, err := NewManager(c.data, logger)
		if err != nil {
			log.Fatalf("FATAL: manager: %v", err)
		}
		go func() { log.Fatal(http.Serve(ln, m.routes(token))) }()
		log.Printf("alpha-wa engine manager on port %d (data: %s)", c.port, c.data)
		waitSignal()
		m.Close()
		return
	}

	if c.pairOnly {
		s, err := openStore(c, logger)
		if err != nil {
			log.Fatalf("FATAL: %v", err)
		}
		// The phone sends old chats right after linking; keep them (the manager is not running this number yet).
		s.cli.AddEventHandler(func(evt any) {
			if v, ok := evt.(*events.HistorySync); ok {
				if n := s.history.Import(v.Data, time.Now()); n > 0 {
					fmt.Printf("old chats: %d more messages saved\n", n)
				}
				lastHistory.Store(time.Now().UnixNano())
			}
		})
		os.Exit(pair(context.Background(), s.cli, c))
	}
	ln := listen("", c.port) // single mode has no token: loopback only
	s, err := openStore(c, logger)
	if err != nil {
		log.Fatalf("FATAL: %v", err)
	}
	go func() { log.Fatal(http.Serve(ln, s.routes)) }()
	log.Printf("alpha-wa engine listening on port %d (mode: %s)", c.port, c.mode)
	log.Printf("session: %s", c.session)
	s.start()
	waitSignal()
	s.Close()
}

// listen binds host:port; host defaults to 127.0.0.1. ALPHA_WA_LISTEN=0.0.0.0 (manager only) is for Docker.
func listen(host string, port int) net.Listener {
	if host == "" {
		host = "127.0.0.1"
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("FATAL: %s already in use or not bindable: %v", addr, err)
	}
	return ln
}

func waitSignal() {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
}

// Hermes decides "paired?" by the Baileys file session/creds.json existing; the engine keeps
// that marker in step with its own store so Hermes starts the bridge unchanged.
func writeCredsMarker(session, jid string) {
	b, _ := json.Marshal(map[string]any{"engine": "alpha-wa-go", "me": map[string]string{"id": jid}})
	if err := os.WriteFile(filepath.Join(session, "creds.json"), b, 0o600); err != nil {
		log.Printf("creds.json marker: %v", err)
	}
}

func handleEvent(evt any, s *Session) {
	c, wa := s.c, s.wa
	switch v := evt.(type) {
	case *events.Connected:
		wa.state.Store("connected")
		if id := s.cli.Store.ID; id != nil {
			writeCredsMarker(c.session, id.String())
		}
		s.record("connected")
		s.emit("connection.update", map[string]any{"state": "open"})
		if n := s.countSince("connected", time.Hour); n > maxReconnects {
			s.alert("flapping", fmt.Sprintf("reconnected %d times in the last hour.", n), time.Now())
		}
		log.Printf("%s: connected", c.session)
	case *events.Disconnected:
		wa.state.Store("disconnected")
		s.record("disconnected")
		s.emit("connection.update", map[string]any{"state": "close"})
		log.Printf("%s: disconnected", c.session) // counted against the Baileys reconnect baseline in README.md
	case *events.StreamReplaced:
		wa.state.Store("disconnected")
		s.record("stream_replaced")
		s.emit("connection.update", map[string]any{"state": "close", "reason": "stream_replaced"})
		s.alert("stream_replaced", "another client took over this login.", time.Now())
		log.Printf("%s: stream replaced: another client logged in with this session", c.session)
	case *events.TemporaryBan:
		wa.state.Store("disconnected")
		s.record("temporary_ban")
		s.emit("connection.update", map[string]any{"state": "close", "reason": "temporary_ban"})
		s.alert("temporary_ban", v.String(), time.Now())
		log.Printf("%s: %s", c.session, v.String())
	case *events.LoggedOut:
		wa.state.Store("logged_out")
		os.Remove(filepath.Join(c.session, "creds.json"))
		s.record("logged_out")
		s.emit("session.logout", map[string]any{"reason": fmt.Sprint(v.Reason)})
		s.alert("logged_out", "logged out. Link it again from the dashboard.", time.Now())
		log.Printf("%s: logged out: reason %v; pair again", c.session, v.Reason)
	case *events.Receipt:
		s.lastInbound.Store(time.Now().Unix())
		kind := map[types.ReceiptType]string{types.ReceiptTypeDelivered: "delivered", types.ReceiptTypeRead: "read",
			types.ReceiptTypePlayed: "played"}[v.Type]
		if kind == "" || v.IsFromMe { // our own other devices reading the chat
			return
		}
		for _, id := range wa.receipts.Mark(v.MessageIDs, kind, v.Timestamp) {
			s.emit("message.status", map[string]any{"id": id, "chatId": jidStr(v.Chat), "status": kind,
				"at": v.Timestamp.UnixMilli()})
		}
	case *events.HistorySync:
		s.history.Import(v.Data, time.Now())
	case *events.CallOffer:
		go s.onCall(v)
	case *events.Message:
		s.lastInbound.Store(time.Now().Unix())
		if ev := onMessage(v, c, s.cli, wa, s.inbox); ev != nil {
			s.history.In(*ev)
			s.rules.inbound(*ev, time.Now())
			s.guard.inbound(*ev, time.Now())
			s.record("message")
			s.emit("messages.upsert", ev)
			if !ev.paused && !ev.FromOwner {
				inbound.pub(c.name, *ev)
			}
			if c.autoReply.wants(*ev, time.Now()) {
				go func(ev BridgeEvent) {
					if out, err := c.autoReply.run(s.history, s.routes, ev); err != nil || (out != nil && out["success"] != true) {
						log.Printf("%s: autoreply %s: %v %v", c.session, ev.MessageID, err, out)
					}
				}(*ev)
			}
		}
	}
}

func onMessage(v *events.Message, c config, cli *whatsmeow.Client, wa *meow, inbox *Inbox) *BridgeEvent {
	info := v.Info
	chat := jidStr(info.Chat)
	if strings.HasSuffix(chat, "@broadcast") || ignored(c, chat, jidStr(info.Sender), jidStr(info.SenderAlt)) {
		return nil
	}
	if c.maxMsgAge > 0 && time.Since(info.Timestamp) > c.maxMsgAge {
		log.Printf("skipped old message lag=%s", time.Since(info.Timestamp).Round(time.Second))
		return nil
	}
	fromOwner := false
	if info.IsFromMe {
		if info.IsGroup || wa.sent.Has(info.ID) {
			return nil
		}
		own := []string{bareUser(jidStr(cli.Store.GetJID())), bareUser(jidStr(cli.Store.GetLID()))}
		selfChat := bareUser(chat) == own[0] || bareUser(chat) == own[1]
		if !selfChat {
			if end, ok := wa.takeover.mark(info.Timestamp, time.Now(), chat, jidStr(info.RecipientAlt)); ok && wa.onTakeover != nil {
				wa.onTakeover(chat, end)
			}
		}
		switch {
		case c.mode == "bot" && c.forwardOwner && allowed(c, chat):
			fromOwner = true
		case c.mode != "bot" && selfChat:
		default:
			return nil
		}
	} else if c.mode == "bot" && !c.allowAll && !c.dmPairing &&
		!allowed(c, chat, jidStr(info.Sender), jidStr(info.SenderAlt)) {
		return nil
	} else if c.mode != "bot" {
		return nil // self-chat mode: only your own messages to yourself
	}

	botIDs := []string{}
	for _, j := range []string{jidStr(cli.Store.GetJID()), jidStr(cli.Store.GetLID())} {
		if j != "" {
			botIDs = append(botIDs, j)
		}
	}
	ev, media, ok := buildEvent(v, botIDs)
	if !ok {
		return nil
	}
	ev.FromOwner = fromOwner
	if ev.NativeType == "pollUpdateMessage" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if id, sel, err := wa.pollVote(ctx, v); err != nil {
			log.Printf("poll vote decrypt failed: %v", err)
		} else {
			ev.NativeMetadata["pollUpdate"] = map[string]any{"pollId": id, "selectedOptions": sel}
			ev.Body = "[Poll vote: " + strings.Join(sel, ", ") + "]"
			if _, known := wa.polls.Load(id); known && len(sel) > 0 {
				// A vote on our own poll reads like the client typed the option.
				menuReply(&ev, "poll", strings.Join(sel, ", "), "")
			}
		}
		cancel()
	}
	if media != nil {
		if path, err := saveMedia(cli, media, c.cacheDirs[media.Dir]); err != nil {
			log.Printf("failed to download inbound %s: %v", ev.MediaType, err)
			ev.Body = strings.TrimSpace(ev.Body + "\n[" + ev.MediaType + " could not be downloaded]")
		} else {
			ev.MediaURLs = append(ev.MediaURLs, path)
			if ev.MediaType == "ptt" && c.transcribe.url != "" {
				if text, err := c.transcribe.run(path); err != nil {
					log.Printf("transcribe: %v", err) // the event goes on unchanged
				} else if text != "" {
					ev.Body = "[voice] " + text
					ev.NativeMetadata["transcript"] = text
				}
			}
		}
	}
	if ev.paused = wa.takeover.left(time.Now(), chat, jidStr(info.Sender), jidStr(info.SenderAlt)) > 0; !ev.paused {
		if err := inbox.Push(ev); err != nil {
			log.Printf("ERROR inbox push: %v", err)
		}
	}
	journal(c.journal, ev)
	return &ev
}

func allowed(c config, ids ...string) bool {
	if c.allowAll {
		return true
	}
	for _, id := range ids {
		if id != "" && c.allowed[bareUser(id)] {
			return true
		}
	}
	return false
}

func ignored(c config, ids ...string) bool {
	for _, id := range ids {
		u := bareUser(id)
		for _, x := range c.ignored {
			if u != "" && u == x {
				return true
			}
		}
	}
	return false
}

var unsafeName = regexp.MustCompile(`[^a-zA-Z0-9._-]`)

func saveMedia(cli *whatsmeow.Client, m *MediaRef, dir string) (string, error) {
	dm, ok := m.Msg.(whatsmeow.DownloadableMessage)
	if !ok {
		return "", fmt.Errorf("not downloadable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	data, err := cli.Download(ctx, dm)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	rnd := make([]byte, 6)
	_, _ = rand.Read(rnd)
	name := m.Ext
	if m.FileName != "" {
		name = "_" + unsafeName.ReplaceAllString(filepath.Base(m.FileName), "_")
		if filepath.Ext(name) == "" {
			name += m.Ext
		}
	}
	p := filepath.Join(dir, m.Prefix+"_"+hex.EncodeToString(rnd)+name)
	return p, os.WriteFile(p, data, 0o644)
}

func journal(path string, ev BridgeEvent) {
	b, err := json.Marshal(map[string]any{"at": time.Now().UnixMilli(), "event": ev})
	if err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// pair links the number: 8-digit code when --pairing-phone is set, else a QR in the terminal.
func pair(ctx context.Context, cli *whatsmeow.Client, c config) int {
	if cli.Store.ID != nil {
		fmt.Println("already paired:", cli.Store.ID.String())
		return 0
	}
	// WhatsApp ends each QR session after ~2m20s. Like the Baileys bridge, start a new one
	// until someone links or the deadline passes, so a slow or remote scan still works.
	deadline := time.Now().Add(pairWindow)
	for {
		res := pairOnce(ctx, cli, c)
		if res != pairTimeout {
			return res
		}
		cli.Disconnect()
		if time.Now().After(deadline) {
			fmt.Println("pairing: gave up after", pairWindow)
			return 1
		}
		fmt.Println("pairing: QR expired, showing a new one")
		time.Sleep(2 * time.Second)
	}
}

const pairTimeout = -1

// lastHistory is when the last history-sync blob arrived (unix nanos; 0 = none yet).
var lastHistory atomic.Int64

// Old chats arrive in several blobs over a minute or two. Wait until none came for
// historyQuiet (counted from the link when none came at all), at most historyMax.
var historyQuiet, historyMax = 45 * time.Second, 10 * time.Minute

func waitHistory(linked time.Time) {
	fmt.Println("saving old chats from the phone; keep it online...")
	for start := time.Now(); time.Since(start) < historyMax; time.Sleep(time.Second) {
		last := linked
		if n := lastHistory.Load(); n > 0 {
			last = time.Unix(0, n)
		}
		if time.Since(last) > historyQuiet {
			break
		}
	}
	fmt.Println("old chats: done")
}

var pairWindow = 15 * time.Minute

// pairOnce runs one QR (or code) session: 0 paired, 1 error, pairTimeout when it expired unscanned.
func pairOnce(ctx context.Context, cli *whatsmeow.Client, c config) int {
	askHistory(c.historyDays)
	qr, err := cli.GetQRChannel(ctx)
	if err != nil {
		fmt.Println("ERROR:", err)
		return 1
	}
	if err := cli.Connect(); err != nil {
		fmt.Println("ERROR:", err)
		return 1
	}
	if c.pairingPhone != "" {
		code, err := cli.PairPhone(ctx, c.pairingPhone, true, whatsmeow.PairClientChrome, "Chrome (Linux)")
		if err != nil {
			fmt.Println("ERROR:", err)
			return 1
		}
		fmt.Println("Pairing code:", code, "(WhatsApp > Linked devices > Link with phone number)")
	}
	for item := range qr {
		switch item.Event {
		case "code":
			if c.pairingPhone == "" {
				// qr.png beside the session: lets someone scan from a screen when the terminal isn't theirs.
				if err := qrcode.WriteFile(item.Code, qrcode.Medium, 512, filepath.Join(c.session, "qr.png")); err != nil {
					fmt.Println("qr.png:", err)
				}
				qrterminal.GenerateHalfBlock(item.Code, qrterminal.L, os.Stdout)
				fmt.Println("Scan with WhatsApp > Linked devices > Link a device")
			}
		case "success":
			// Stay connected briefly so the first app-state sync and prekey upload finish.
			time.Sleep(10 * time.Second)
			writeCredsMarker(c.session, cli.Store.ID.String())
			fmt.Println("paired:", cli.Store.ID.String())
			if c.historyDays > 0 {
				waitHistory(time.Now())
			}
			cli.Disconnect()
			return 0
		default:
			fmt.Println("pairing:", item.Event, item.Error)
			if item.Event == "timeout" {
				return pairTimeout
			}
			if item.Error != nil {
				return 1
			}
		}
	}
	return 1
}

// exitWithParent stops an orphaned engine: Hermes only kills `node` processes on its port,
// so an engine left behind by a killed shim would hold the port forever.
func exitWithParent() {
	parent := os.Getppid()
	for range time.Tick(2 * time.Second) {
		if os.Getppid() != parent {
			log.Printf("parent %d gone, exiting", parent)
			os.Exit(0)
		}
	}
}

// askHistory sets how many days of old chats the phone sends when this device links.
// WhatsApp reads it only at link time; 0 (history off) asks for none beyond the default.
func askHistory(days int) {
	full := days > 0
	store.DeviceProps.RequireFullSync = &full
	if full {
		d := uint32(days)
		store.DeviceProps.HistorySyncConfig.FullSyncDaysLimit = &d
	}
}
