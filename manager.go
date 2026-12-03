package main

// Manager mode: many numbers in one process behind a token-protected admin API on 127.0.0.1.
// shim.js registers each number with the config Hermes gave it, then proxies to /n/{id}/...

import (
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
	"go.mau.fi/whatsmeow"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// registration is what shim.js sends and sessions.json keeps. Env holds WHATSAPP_* settings
// only (allowlists, policies, cache dirs); the engine's own environment is never consulted,
// so a number registered without an allowlist accepts nothing.
type registration struct {
	Session string            `json:"session"`
	Mode    string            `json:"mode"`
	Env     map[string]string `json:"env"`
	Keys    []apiKey          `json:"keys,omitempty"`    // set only through /sessions/{id}/keys
	Standby string            `json:"standby,omitempty"` // set only through /sessions/{id}/standby
}

func (r registration) equal(o registration) bool {
	return r.Session == o.Session && r.Mode == o.Mode && maps.Equal(r.Env, o.Env)
}

func (r registration) config() config {
	return buildConfig(config{session: r.Session, mode: r.Mode}, func(k string) string { return r.Env[k] })
}

type managed struct {
	reg registration
	s   *Session // nil when it failed to open
	err string
}

type Manager struct {
	mu     sync.Mutex
	file   string
	logger waLog.Logger
	list   map[string]*managed
}

var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// NewManager reopens every number in <dir>/sessions.json. One that fails does not stop the others.
func NewManager(dir string, logger waLog.Logger) (*Manager, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	m := &Manager{file: filepath.Join(dir, "sessions.json"), logger: logger, list: map[string]*managed{}}
	b, err := os.ReadFile(m.file)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	} else if err != nil {
		return nil, err
	}
	regs := map[string]registration{}
	if err := json.Unmarshal(b, &regs); err != nil {
		return nil, err
	}
	for id, r := range regs {
		m.list[id] = m.open(id, r)
	}
	return m, nil
}

func (m *Manager) open(id string, r registration) *managed {
	c := r.config()
	c.name = id
	s, err := openStore(c, m.logger.Sub(id))
	if err != nil {
		log.Printf("%s: %v", id, err)
		return &managed{reg: r, err: err.Error()}
	}
	s.start()
	return &managed{reg: r, s: s}
}

func (m *Manager) save() error {
	regs := map[string]registration{}
	for id, x := range m.list {
		regs[id] = x.reg
	}
	b, err := json.MarshalIndent(regs, "", " ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(m.file+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(m.file+".tmp", m.file)
}

func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.list {
		if x.s != nil {
			x.s.Close()
		}
	}
}

func (m *Manager) get(id string) *managed {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.list[id]
}

func (m *Manager) routes(token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /sessions", m.index)
	mux.HandleFunc("PUT /sessions/{id}", m.put)
	mux.HandleFunc("DELETE /sessions/{id}", m.remove)
	mux.HandleFunc("POST /sessions/{id}/pair", m.pair)
	mux.HandleFunc("GET /sessions/{id}/qr", m.qr)
	mux.HandleFunc("GET /sessions/{id}/messages", m.messages)
	mux.HandleFunc("GET /sessions/{id}/webhooks", m.hooks)
	mux.HandleFunc("PUT /sessions/{id}/webhooks", m.hooks)
	mux.HandleFunc("GET /metrics", m.metrics)
	mux.HandleFunc("POST /mcp", m.mcpHost("").serve)
	mux.HandleFunc("GET /mcp", m.mcpHost("").stream)
	mux.HandleFunc("GET /sessions/{id}/keys", m.keys)
	mux.HandleFunc("POST /sessions/{id}/keys", m.keys)
	mux.HandleFunc("DELETE /sessions/{id}/keys/{key}", m.keys)
	mux.HandleFunc("PUT /sessions/{id}/standby", m.setStandby)
	mux.HandleFunc("/n/{id}/", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		x := m.get(id)
		if x == nil || x.s == nil {
			writeJSON(w, 404, map[string]any{"error": "no such session: " + id})
			return
		}
		http.StripPrefix("/n/"+id, m.handler(x)).ServeHTTP(w, r)
	})
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The page holds no data and no secret; everything it shows comes from the token-checked API.
		if r.Method == http.MethodGet && r.URL.Path == "/dashboard" {
			serveDashboard(w)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/openapi.yaml" {
			w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
			_, _ = w.Write(openapiYAML)
			return
		}
		if token != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) == 1 {
			mux.ServeHTTP(w, r)
			return
		}
		if id := m.keyOwner(r.Header.Get("Authorization")); id != "" {
			m.scoped(id, w, r)
			return
		}
		writeJSON(w, 401, map[string]any{"error": "unauthorized"})
	})
}

//go:embed dashboard/index.html
var dashboardHTML []byte

//go:embed openapi.yaml
var openapiYAML []byte

func serveDashboard(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; img-src blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write(dashboardHTML)
}

func (m *Manager) index(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []map[string]any{}
	for _, id := range slices.Sorted(maps.Keys(m.list)) {
		x := m.list[id]
		row := map[string]any{"id": id, "session": x.reg.Session, "mode": x.reg.Mode, "state": "error", "error": x.err}
		if x.reg.Standby != "" {
			row["standby"] = x.reg.Standby
		}
		if s := x.s; s != nil {
			delete(row, "error")
			row["state"], row["queueLength"] = s.wa.State(), s.inbox.Len()
			row["disconnects24h"] = s.countSince("disconnected", 24*time.Hour)
			row["health"] = s.healthScore(time.Now())
			if at := s.lastAt("message"); at > 0 {
				row["lastMessageAt"] = at
			}
			if at := s.lastAt("connected"); at > 0 && row["state"] == "connected" {
				row["connectedSince"] = at
			}
			if s.cli.Store.ID != nil {
				row["jid"] = s.cli.Store.ID.String()
			}
		}
		out = append(out, row)
	}
	writeJSON(w, 200, out)
}

// put registers or updates a number. The same config on a paired, open number changes nothing,
// so a Hermes restart never reconnects WhatsApp.
func (m *Manager) put(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var reg registration
	if !readBody(r, &reg) || !validID.MatchString(id) || !filepath.IsAbs(reg.Session) || (reg.Mode != "bot" && reg.Mode != "self-chat") {
		writeJSON(w, 400, map[string]any{"error": "need id [a-z0-9_-], absolute session path and mode bot|self-chat"})
		return
	}
	reg.Session = filepath.Clean(reg.Session)
	reg.Keys, reg.Standby = nil, ""
	m.mu.Lock()
	defer m.mu.Unlock()
	if old := m.list[id]; old != nil {
		reg.Keys, reg.Standby = old.reg.Keys, old.reg.Standby // the shim re-PUTs without them
	}
	for other, x := range m.list {
		if other != id && x.reg.Session == reg.Session {
			// Two clients on one device kick each other off forever.
			writeJSON(w, 409, map[string]any{"error": "session folder already used by " + other})
			return
		}
	}
	old := m.list[id]
	// IsConnected covers an unpaired number in the middle of pairing.
	if old != nil && old.s != nil && old.reg.equal(reg) && (old.s.cli.Store.ID != nil || old.s.cli.IsConnected()) {
		writeJSON(w, 200, map[string]any{"success": true, "changed": false})
		return
	}
	if old != nil && old.s != nil {
		old.s.Close()
	}
	m.list[id] = m.open(id, reg)
	if err := m.save(); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	if e := m.list[id].err; e != "" {
		writeJSON(w, 500, map[string]any{"error": e})
		return
	}
	log.Printf("%s: registered (%s)", id, reg.Session)
	writeJSON(w, 200, map[string]any{"success": true, "changed": true})
}

// remove disconnects and forgets a number. Its session folder and login stay on disk.
func (m *Manager) remove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	m.mu.Lock()
	defer m.mu.Unlock()
	x := m.list[id]
	if x == nil {
		writeJSON(w, 404, map[string]any{"error": "no such session: " + id})
		return
	}
	if x.s != nil {
		x.s.Close()
	}
	delete(m.list, id)
	if err := m.save(); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"success": true})
}

// pair links an unpaired number: QR at GET /sessions/{id}/qr, or an 8-digit code for {"phone": "..."}.
func (m *Manager) pair(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Phone string `json:"phone"`
	}
	readBody(r, &body)
	x, status, msg := m.freshForPairing(id)
	if x == nil {
		writeJSON(w, status, map[string]any{"error": msg})
		return
	}
	code, err := startPairing(x.s, digits(body.Phone)) // unlocked: it waits on WhatsApp
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"success": true, "code": code, "qr": "/sessions/" + id + "/qr"})
}

// freshForPairing reopens an unpaired number, because a logged-out client holds a deleted device.
func (m *Manager) freshForPairing(id string) (*managed, int, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	x := m.list[id]
	if x == nil {
		return nil, 404, "no such session: " + id
	}
	if x.s != nil {
		if x.s.cli.Store.ID != nil {
			return nil, 409, "already paired"
		}
		x.s.Close()
	}
	x = m.open(id, x.reg)
	m.list[id] = x
	if x.s == nil {
		return nil, 500, x.err
	}
	return x, 200, ""
}

// startPairing keeps qr.png in the session folder current until the QR channel closes.
// After success whatsmeow reconnects by itself and the Connected event writes creds.json.
func startPairing(s *Session, phone string) (string, error) {
	askHistory(s.c.historyDays)
	qr, err := s.cli.GetQRChannel(context.Background())
	if err != nil {
		return "", err
	}
	if err := s.cli.Connect(); err != nil {
		return "", err
	}
	png := filepath.Join(s.c.session, "qr.png")
	write := func(item whatsmeow.QRChannelItem) {
		if item.Event == "code" {
			if err := qrcode.WriteFile(item.Code, qrcode.Medium, 512, png); err != nil {
				log.Printf("qr.png: %v", err)
			}
			s.emit("qr.updated", map[string]any{"available": true})
		} else {
			log.Printf("%s: pairing: %s %v", s.c.session, item.Event, item.Error)
			os.Remove(png)
		}
	}
	var first whatsmeow.QRChannelItem
	select {
	case first = <-qr:
	case <-time.After(20 * time.Second):
		return "", errors.New("no QR from WhatsApp in 20s")
	}
	if first.Event != "code" {
		return "", errors.New("pairing: " + first.Event)
	}
	write(first)
	go func() {
		for item := range qr {
			write(item)
		}
	}()
	if phone == "" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return s.cli.PairPhone(ctx, phone, true, whatsmeow.PairClientChrome, "Chrome (Linux)")
}

func (m *Manager) qr(w http.ResponseWriter, r *http.Request) {
	x := m.get(r.PathValue("id"))
	if x != nil {
		if b, err := os.ReadFile(filepath.Join(x.reg.Session, "qr.png")); err == nil {
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(b)
			return
		}
	}
	writeJSON(w, 404, map[string]any{"error": "no QR; start with POST /sessions/{id}/pair"})
}
