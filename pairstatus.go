package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/mdp/qrterminal/v3"
)

// pairStatus keeps --pair-only output to the QR (redrawn in place) and one status line.
type pairStatus struct {
	w     io.Writer
	tty   bool
	drawn int  // lines of the QR block on screen
	live  bool // a status line is on screen
}

var pairOut = newPairStatus(os.Stdout)

func newPairStatus(f *os.File) *pairStatus {
	fi, err := f.Stat()
	return &pairStatus{w: f, tty: err == nil && fi.Mode()&os.ModeCharDevice != 0}
}

func (p *pairStatus) clear() {
	if !p.tty {
		return
	}
	if p.live {
		fmt.Fprint(p.w, "\r\x1b[K")
		p.live = false
	}
	if p.drawn > 0 {
		fmt.Fprintf(p.w, "\x1b[%dA\x1b[J", p.drawn)
		p.drawn = 0
	}
}

func (p *pairStatus) block(s string) {
	p.clear()
	fmt.Fprint(p.w, s)
	p.drawn = strings.Count(s, "\n")
}

func (p *pairStatus) qr(code string) {
	var b bytes.Buffer
	qrterminal.GenerateHalfBlock(code, qrterminal.L, &b)
	b.WriteString("Scan with WhatsApp > Linked devices > Link a device\n")
	p.block(b.String())
}

func (p *pairStatus) line(s string) {
	if !p.tty {
		return
	}
	p.clear()
	fmt.Fprint(p.w, s)
	p.live = true
}

func (p *pairStatus) done(s string) {
	p.clear()
	fmt.Fprintln(p.w, s)
}

func (p *pairStatus) failed(why any) int {
	p.done(fmt.Sprint("❌ Connection failed: ", why))
	return 1
}
