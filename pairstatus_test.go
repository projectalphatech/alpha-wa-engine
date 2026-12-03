package main

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
)

func TestPairStatus(t *testing.T) {
	// Piped: the QR (so it can still be scanned) and the result; no status lines or escapes.
	var b bytes.Buffer
	p := &pairStatus{w: &b}
	p.qr("2@abc")
	p.line("Linking…")
	if p.failed("boom") != 1 {
		t.Fatal("failed must return exit code 1")
	}
	out := b.String()
	if strings.Contains(out, "\x1b") || strings.Contains(out, "Linking") || !strings.HasSuffix(out, "❌ Connection failed: boom\n") {
		t.Fatalf("piped output: %q", out)
	}

	// Terminal: a new QR erases the old one, the status line erases the QR, done ends the line.
	b.Reset()
	p = &pairStatus{w: &b, tty: true}
	p.qr("2@abc")
	n := p.drawn
	p.qr("2@def")
	if !strings.Contains(b.String(), "\x1b["+strconv.Itoa(n)+"A\x1b[J") {
		t.Fatalf("QR not redrawn in place (%d lines)", n)
	}
	p.line("Linking…")
	p.line("Linking… saving old chats (5 messages)")
	p.done("✅ Connected successfully: 20100")
	if p.drawn != 0 || p.live || !strings.HasSuffix(b.String(), "\r\x1b[K✅ Connected successfully: 20100\n") {
		t.Fatalf("tty tail: %q", b.String()[len(b.String())-80:])
	}
}
