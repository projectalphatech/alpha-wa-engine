package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestTranscribe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" || r.ParseMultipartForm(1<<20) != nil || r.FormValue("model") != "whisper-1" {
			w.WriteHeader(400)
			return
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			w.WriteHeader(400)
			return
		}
		f.Close()
		w.Write([]byte(`{"text":" ana 3ayez a7gez bokra "}`))
	}))
	defer srv.Close()
	p := filepath.Join(t.TempDir(), "v.ogg")
	os.WriteFile(p, []byte("OggS"), 0o600)
	if text, err := (transcriber{url: srv.URL, key: "k", model: "whisper-1"}).run(p); err != nil || text != "ana 3ayez a7gez bokra" {
		t.Fatalf("%q %v", text, err)
	}
	if _, err := (transcriber{url: srv.URL, key: "wrong", model: "whisper-1"}).run(p); err == nil {
		t.Fatal("a failed call must return an error so the event goes on unchanged")
	}
	c := buildConfig(config{}, func(k string) string { return map[string]string{"WHATSAPP_TRANSCRIBE_URL": "http://x"}[k] })
	if c.transcribe.url != "http://x" || c.transcribe.model != "whisper-1" {
		t.Fatalf("config %+v", c.transcribe)
	}
}
