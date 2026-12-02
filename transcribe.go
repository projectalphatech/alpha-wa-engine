package main

// Optional: inbound voice notes as text. WHATSAPP_TRANSCRIBE_URL is any OpenAI-compatible
// /audio/transcriptions endpoint (OpenAI, Groq, a local whisper server). Off when unset.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type transcriber struct{ url, key, model string }

// ponytail: runs inside the message handler, so a slow endpoint delays the next inbound
// message by up to 20 s. Move to a worker if numbers get busy voice traffic.
var transcribeClient = &http.Client{Timeout: 20 * time.Second}

func (t transcriber) run(path string) (string, error) {
	f, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	_ = w.WriteField("model", t.model)
	part, _ := w.CreateFormFile("file", filepath.Base(path))
	_, _ = part.Write(f)
	_ = w.Close()
	req, err := http.NewRequest(http.MethodPost, t.url, &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	if t.key != "" {
		req.Header.Set("Authorization", "Bearer "+t.key)
	}
	res, err := transcribeClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != 200 {
		return "", fmt.Errorf("HTTP %d: %.200s", res.StatusCode, b)
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.Text), nil
}
