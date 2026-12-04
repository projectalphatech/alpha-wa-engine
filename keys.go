package main

// Per-number API keys: a key opens only its own number's routes (/n/{id}/...) and /mcp scoped
// to that number. The admin token still opens everything. Keys are kept as SHA-256 in
// sessions.json and shown once, when made.

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

type apiKey struct {
	Hash    string `json:"hash,omitempty"`
	Prefix  string `json:"prefix"` // first characters, to tell keys apart
	Created int64  `json:"created"`
}

func keyHash(k string) string {
	h := sha256.Sum256([]byte(k))
	return hex.EncodeToString(h[:])
}

// GET lists keys (prefix, created), POST makes one, DELETE /keys/{prefix} revokes it.
func (m *Manager) keys(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	m.mu.Lock()
	defer m.mu.Unlock()
	x := m.list[id]
	if x == nil {
		writeJSON(w, 404, map[string]any{"error": "no such session: " + id})
		return
	}
	switch r.Method {
	case http.MethodGet:
		out := []apiKey{}
		for _, k := range x.reg.Keys {
			out = append(out, apiKey{Prefix: k.Prefix, Created: k.Created})
		}
		writeJSON(w, 200, map[string]any{"keys": out})
		return
	case http.MethodPost:
		if len(x.reg.Keys) >= 20 {
			writeJSON(w, 400, map[string]any{"error": "at most 20 keys per number"})
			return
		}
		b := make([]byte, 24)
		_, _ = rand.Read(b)
		key := "awk_" + hex.EncodeToString(b)
		x.reg.Keys = append(x.reg.Keys, apiKey{Hash: keyHash(key), Prefix: key[:12], Created: time.Now().Unix()})
		if err := m.save(); err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"key": key, "prefix": key[:12], "number": id,
			"note": "shown once; it opens /n/" + id + "/... and /mcp for this number only"})
	case http.MethodDelete:
		p, kept := r.PathValue("key"), []apiKey{}
		for _, k := range x.reg.Keys {
			if k.Prefix != p {
				kept = append(kept, k)
			}
		}
		if len(kept) == len(x.reg.Keys) {
			writeJSON(w, 404, map[string]any{"error": "no such key"})
			return
		}
		x.reg.Keys = kept
		if err := m.save(); err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"success": true})
	}
}

// keyOwner returns the number a Bearer key belongs to, or "".
func (m *Manager) keyOwner(auth string) string {
	k, ok := strings.CutPrefix(auth, "Bearer ")
	if !ok || !strings.HasPrefix(k, "awk_") {
		return ""
	}
	h := keyHash(k)
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, x := range m.list {
		for _, ak := range x.reg.Keys {
			if ak.Hash == h {
				return id
			}
		}
	}
	return ""
}

// scoped serves a request made with a number's key.
func (m *Manager) scoped(id string, w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/mcp" && r.Method == http.MethodPost {
		m.mcpHost(id).serve(w, r)
		return
	}
	if r.URL.Path == "/mcp" && r.Method == http.MethodGet {
		m.mcpHost(id).stream(w, r)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/n/"+id+"/")
	if !ok || strings.Contains(r.URL.Path, "..") {
		writeJSON(w, 403, map[string]any{"error": "this key only opens /n/" + id + "/... and /mcp"})
		return
	}
	// filePath reads any file on the host: not for key holders (another number's login, the admin token).
	// url and base64 media are fine.
	if (rest == "send-media" && r.Method == http.MethodPost && sendsHostFile(r)) || (rest == "schedule" && r.Method == http.MethodPost && scheduleSendsMedia(r)) {
		writeJSON(w, 403, map[string]any{"error": "send-media with filePath needs the admin token (filePath reads files on the engine host); use url or base64"})
		return
	}
	x := m.get(id)
	if x == nil || x.s == nil {
		writeJSON(w, 404, map[string]any{"error": "no such session: " + id})
		return
	}
	http.StripPrefix("/n/"+id, m.handler(x)).ServeHTTP(w, r)
}

// peekBody reads a request body and puts it back.
func peekBody(r *http.Request) []byte {
	b, _ := io.ReadAll(http.MaxBytesReader(nil, r.Body, 20<<20))
	r.Body = io.NopCloser(bytes.NewReader(b))
	return b
}

// sendsHostFile: a /send-media body with a filePath (or one we can't read, to be safe).
func sendsHostFile(r *http.Request) bool {
	var body struct {
		FilePath string `json:"filePath"`
	}
	return json.Unmarshal(peekBody(r), &body) != nil || body.FilePath != ""
}

// scheduleSendsMedia: a /schedule body that would send a host file.
func scheduleSendsMedia(r *http.Request) bool {
	var body struct {
		Path string `json:"path"`
		Body struct {
			FilePath string `json:"filePath"`
		} `json:"body"`
	}
	if json.Unmarshal(peekBody(r), &body) != nil {
		return true
	}
	return strings.Contains(body.Path, "send-media") && body.Body.FilePath != ""
}
