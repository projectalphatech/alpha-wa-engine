package main

import (
	"database/sql"
	"encoding/json"
)

// Inbox is the durable inbound queue. bridge.js keeps it in memory, so a crash
// between receive and Hermes' next /messages poll lost the message; here it is
// in SQLite until /messages hands it out.
type Inbox struct {
	db  *sql.DB
	max int
}

func NewInbox(db *sql.DB, max int) (*Inbox, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS alpha_inbox (id INTEGER PRIMARY KEY AUTOINCREMENT, event TEXT NOT NULL)`)
	return &Inbox{db: db, max: max}, err
}

func (q *Inbox) Push(ev any) error {
	b, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	if _, err = q.db.Exec(`INSERT INTO alpha_inbox (event) VALUES (?)`, string(b)); err != nil {
		return err
	}
	// Same cap as bridge.js MAX_QUEUE_SIZE: oldest drops first.
	_, err = q.db.Exec(`DELETE FROM alpha_inbox WHERE id <= (SELECT MAX(id) FROM alpha_inbox) - ?`, q.max)
	return err
}

func (q *Inbox) Len() int {
	var n int
	_ = q.db.QueryRow(`SELECT COUNT(*) FROM alpha_inbox`).Scan(&n)
	return n
}

// Drain returns every queued event (oldest first) and removes exactly those rows.
func (q *Inbox) Drain() ([]json.RawMessage, error) {
	tx, err := q.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT id, event FROM alpha_inbox ORDER BY id`)
	if err != nil {
		return nil, err
	}
	out := []json.RawMessage{}
	var last int64
	for rows.Next() {
		var s string
		if err := rows.Scan(&last, &s); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, json.RawMessage(s))
	}
	rows.Close()
	if len(out) == 0 {
		return out, nil
	}
	if _, err := tx.Exec(`DELETE FROM alpha_inbox WHERE id <= ?`, last); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}
