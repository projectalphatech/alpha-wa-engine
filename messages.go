package main

// Last inbound messages for the dashboard, read from the end of the number's journal.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"slices"
)

type recentMessage struct {
	At    int64  `json:"at"` // unix ms
	From  string `json:"from"`
	Body  string `json:"body"`
	Media string `json:"media,omitempty"`
}

// recent returns up to n messages, newest first. Only the last 256 KB are read, so a journal that
// grows forever stays cheap; a cut or broken line is skipped.
func recent(path string, n int) []recentMessage {
	out := []recentMessage{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > 256<<10 {
		_, _ = f.Seek(-256<<10, io.SeekEnd)
	}
	b, _ := io.ReadAll(f)
	lines := bytes.Split(b, []byte("\n"))
	for _, line := range slices.Backward(lines) {
		var row struct {
			At    int64       `json:"at"`
			Event BridgeEvent `json:"event"`
		}
		if json.Unmarshal(line, &row) != nil || row.At == 0 {
			continue
		}
		from := row.Event.SenderName
		if from == "" {
			from = bareUser(row.Event.ChatID)
		}
		body := []rune(row.Event.Body)
		if len(body) > 200 {
			body = append(body[:200], '…')
		}
		out = append(out, recentMessage{At: row.At, From: from, Body: string(body), Media: row.Event.MediaType})
		if len(out) == n {
			break
		}
	}
	return out
}

func (m *Manager) messages(w http.ResponseWriter, r *http.Request) {
	x := m.get(r.PathValue("id"))
	if x == nil || x.s == nil {
		writeJSON(w, 404, map[string]any{"error": "no such session"})
		return
	}
	writeJSON(w, 200, recent(x.s.c.journal, 10))
}
