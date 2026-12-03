package main

// One WhatsApp number: its own engine.db in its session folder, client, inbox and HTTP routes.
// Single-number mode runs one; the manager runs many in one process.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"
	waLog "go.mau.fi/whatsmeow/util/log"
)

type Session struct {
	c       config
	db      *sql.DB
	cli     *whatsmeow.Client
	wa      *meow
	inbox   *Inbox
	rules   *rules
	guard   *guard
	sched   *Schedule
	history *History
	routes  http.Handler
	cancel  context.CancelFunc
	worker  sync.WaitGroup
	// outage tracking, owned by the worker goroutine
	downSince   time.Time
	downAlerted bool
	lastSlow    time.Time    // last once-a-minute check
	lastInbound atomic.Int64 // unix time of the last message or receipt, for deaf detection
	banRisk     atomic.Bool  // ban warning on (checkBanRisk)
}

// openStore opens the number's DB and client without connecting.
func openStore(c config, logger waLog.Logger) (*Session, error) {
	db, err := openDB(c.session)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	if c.name == "" {
		c.name = filepath.Base(c.session)
	}
	s := &Session{c: c, db: db, cancel: func() {}}
	s.lastInbound.Store(time.Now().Unix())
	fail := func(what string, err error) (*Session, error) {
		db.Close()
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	ctx := context.Background()
	container := sqlstore.NewWithDB(db, "sqlite3", logger.Sub("store"))
	if err := container.Upgrade(ctx); err != nil {
		return fail("store upgrade", err)
	}
	device, err := container.GetFirstDevice(ctx)
	if err != nil {
		return fail("load device", err)
	}
	s.cli = whatsmeow.NewClient(device, logger.Sub("wa"))
	s.wa = &meow{cli: s.cli, sent: newIDRing(512)}
	s.wa.state.Store("connecting")
	if s.inbox, err = NewInbox(db, 100); err != nil {
		return fail("inbox", err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS alpha_events (at INTEGER NOT NULL, kind TEXT NOT NULL)`); err != nil {
		return fail("events table", err)
	}
	if _, err := db.Exec(notifySchema); err != nil {
		return fail("notify tables", err)
	}
	if _, err := db.Exec(metaSchema); err != nil {
		return fail("meta table", err)
	}
	_, _ = db.Exec(`ALTER TABLE alpha_webhooks ADD COLUMN events TEXT NOT NULL DEFAULT ''`) // DBs from before filters
	if s.wa.receipts, err = NewReceipts(db); err != nil {
		return fail("receipts table", err)
	}
	if s.sched, err = NewSchedule(db); err != nil {
		return fail("schedule table", err)
	}
	if s.history, err = NewHistory(db, c.historyDays); err != nil {
		return fail("history table", err)
	}
	s.wa.history = s.history
	approvals, err := NewApprovals(db, c.approval)
	if err != nil {
		return fail("approvals table", err)
	}
	s.wa.takeover = newTakeover(c.takeoverMin)
	s.wa.onTakeover = func(chat string, until time.Time) {
		s.emit("takeover", map[string]any{"chatId": chat, "until": until.UTC().Format(time.RFC3339)})
	}
	s.rules = newRules(c.nora, c.journal, s.wa)
	s.guard = newGuard(c.guard, c.journal, s.wa.receipts)
	s.initWarmup(s.cli.Store.ID != nil)
	srv := &Server{wa: s.wa, inbox: s.inbox, scriptHash: c.scriptHash, session: c.session, readReceipts: c.readReceipts,
		maxLen: c.maxLen, chunkDelay: c.chunkDelay, linkPreview: c.linkPreview, menuButtons: c.menuButtons, sendTimeout: c.sendTimeout, start: time.Now(),
		labelsOn: c.labels, labelsFile: filepath.Join(c.session, "labels.json"), rules: s.rules, receipts: s.wa.receipts,
		guard: s.guard, sched: s.sched, history: s.history, callReply: c.callReply,
		takeover: s.wa.takeover, founders: c.nora.founders, approvals: approvals}
	s.routes = srv.routes()
	return s, nil
}

// start handles events and connects, retrying a failed first dial; whatsmeow reconnects on its own after that.
func (s *Session) start() {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.worker.Add(1)
	go func() {
		defer s.worker.Done()
		s.work(ctx)
	}()
	s.cli.AddEventHandler(func(evt any) { handleEvent(evt, s) })
	if s.cli.Store.ID == nil {
		log.Printf("%s: not paired", s.c.session)
		s.wa.state.Store("logged_out")
		os.Remove(filepath.Join(s.c.session, "creds.json"))
		return
	}
	writeCredsMarker(s.c.session, s.cli.Store.ID.String())
	go func() {
		for d := 2 * time.Second; ctx.Err() == nil; d = min(d*2, 2*time.Minute) {
			err := s.cli.Connect()
			if err == nil || errors.Is(err, whatsmeow.ErrAlreadyConnected) {
				if ctx.Err() != nil { // closed while dialing
					s.cli.Disconnect()
				}
				return
			}
			wait := d + rand.N(d/2) // jitter, so many numbers do not redial together
			log.Printf("%s: connect failed: %v; retry in %s", s.c.session, err, wait.Round(time.Second))
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
		}
	}()
}

func (s *Session) Close() {
	s.cancel()
	s.worker.Wait() // before the DB closes under it
	s.cli.Disconnect()
	s.db.Close()
}

// record keeps a week of connection events for the reconnect counter.
func (s *Session) record(kind string) {
	now := time.Now()
	if _, err := s.db.Exec(`INSERT INTO alpha_events (at, kind) VALUES (?, ?)`, now.Unix(), kind); err != nil {
		log.Printf("event log: %v", err)
		return
	}
	_, _ = s.db.Exec(`DELETE FROM alpha_events WHERE at < ?`, now.Add(-7*24*time.Hour).Unix())
}

func (s *Session) countSince(kind string, d time.Duration) (n int) {
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM alpha_events WHERE kind = ? AND at >= ?`, kind, time.Now().Add(-d).Unix()).Scan(&n)
	return n
}

// lastAt is the unix time of the newest event of a kind, 0 when none in the last week.
func (s *Session) lastAt(kind string) (at int64) {
	_ = s.db.QueryRow(`SELECT COALESCE(MAX(at), 0) FROM alpha_events WHERE kind = ?`, kind).Scan(&at)
	return at
}
