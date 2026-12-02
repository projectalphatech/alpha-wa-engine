package main

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLinkCard(t *testing.T) {
	var pic bytes.Buffer
	png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 800, 400)))
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/img.png":
			w.Header().Set("Content-Type", "image/png")
			w.Write(pic.Bytes())
		case "/bare":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<html><head><title> Plain &amp; simple </title></head></html>`))
		case "/missing":
			http.NotFound(w, r)
		case "/slow":
			time.Sleep(4 * time.Second)
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte(`<meta content="Fast sites &amp; more" property="og:title">
<meta property='og:description' content='Cairo studio'><meta property="og:image" content="` + srv.URL + `/img.png">`))
		}
	}))
	defer srv.Close()

	// The real client refuses the loopback test server.
	if fetchPreview(context.Background(), srv.URL+"/") != nil {
		t.Fatal("loopback must be refused")
	}
	real := previewHTTP
	previewHTTP = srv.Client()
	defer func() { previewHTTP = real }()

	p := fetchPreview(context.Background(), srv.URL+"/")
	if p == nil || p.Title != "Fast sites & more" || p.Description != "Cairo studio" || len(p.Thumb) == 0 {
		t.Fatalf("preview %+v", p)
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(p.Thumb)); err != nil || cfg.Width != thumbMax || cfg.Height != thumbMax/2 {
		t.Fatalf("thumb %v %v", cfg, err)
	}
	if p := fetchPreview(context.Background(), srv.URL+"/bare"); p == nil || p.Title != "Plain & simple" || p.Thumb != nil {
		t.Fatalf("title fallback %+v", p)
	}
	start := time.Now()
	if fetchPreview(context.Background(), srv.URL+"/slow") != nil || time.Since(start) > previewTimeout+time.Second {
		t.Fatal("slow page must give up after the timeout")
	}
	if got := firstURL("see " + srv.URL + "/x)."); got != srv.URL+"/x" {
		t.Fatalf("firstURL %q", got)
	}

	wa := &fakeWA{state: "connected"}
	s := &Server{wa: wa, inbox: newTestInbox(t), maxLen: 4096, sendTimeout: 5 * time.Second, start: time.Now()}
	h := s.routes()
	msg := `{"chatId":"1@s.whatsapp.net","message":"your site: ` + srv.URL + `/ enjoy"}`
	call(t, h, "POST", "/send", msg)
	s.linkPreview = true
	call(t, h, "POST", "/send", msg)
	call(t, h, "POST", "/send", `{"chatId":"1@s.whatsapp.net","message":"broken `+srv.URL+`/missing x"}`)
	s.rules = &rules{noraCfg: noraCfg{hqChat: "1@s.whatsapp.net"}}
	call(t, h, "POST", "/send", msg) // HQ: never fetched
	if len(wa.sent) != 4 || strings.HasPrefix(wa.sent[0], "link|") || !strings.HasPrefix(wa.sent[1], "link|Fast sites & more|your site") ||
		strings.HasPrefix(wa.sent[2], "link|") || strings.HasPrefix(wa.sent[3], "link|") {
		t.Fatalf("sent %q", wa.sent)
	}
}
