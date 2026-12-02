package main

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestApprovals(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if a, _ := NewApprovals(db, ""); a != nil {
		t.Fatal("approvals must be off without WHATSAPP_APPROVAL")
	}
	ap, err := NewApprovals(db, "new_chats")
	if err != nil {
		t.Fatal(err)
	}
	hist, err := NewHistory(db, 30)
	if err != nil {
		t.Fatal(err)
	}
	hist.In(BridgeEvent{MessageID: "A1", ChatID: "2@s.whatsapp.net", SenderID: "2@s.whatsapp.net", Timestamp: time.Now().Unix(), Body: "hi"})
	wa := &fakeWA{state: "connected"}
	s := &Server{wa: wa, inbox: newTestInbox(t), maxLen: 100, sendTimeout: time.Second, history: hist, approvals: ap, founders: []string{"8"}}
	h := s.routes()

	// A chat that never wrote is queued, not sent.
	_, out := call(t, h, "POST", "/send", `{"chatId":"1@s.whatsapp.net","message":"offer"}`)
	if out["status"] != "pending_approval" || len(wa.sent) != 0 {
		t.Fatalf("send to new chat = %v, sent %v", out, wa.sent)
	}
	id := int(out["approvalId"].(float64))
	_, out2 := call(t, h, "POST", "/send", `{"chatId":"1@s.whatsapp.net","message":"spam"}`)
	if _, out := call(t, h, "POST", "/send-poll", `{"chatId":"1@s.whatsapp.net","question":"q","options":["a","b"]}`); out["error"] != "approval_required" {
		t.Fatalf("poll to new chat = %v", out)
	}
	// A chat that wrote first, and a founder, go straight through.
	if _, out := call(t, h, "POST", "/send", `{"chatId":"2@s.whatsapp.net","message":"hi"}`); out["success"] != true || out["status"] == "pending_approval" {
		t.Fatalf("reply to known chat = %v", out)
	}
	if _, out := call(t, h, "POST", "/send", `{"chatId":"8@s.whatsapp.net","message":"hi"}`); out["status"] == "pending_approval" {
		t.Fatalf("founder queued: %v", out)
	}
	list := func() int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/approvals", nil))
		var rows []map[string]any
		if json.Unmarshal(rec.Body.Bytes(), &rows) != nil {
			t.Fatalf("list: %s", rec.Body)
		}
		return len(rows)
	}
	if n := list(); n != 2 {
		t.Fatalf("pending = %d", n)
	}
	// Edit sends the new text; a second click finds nothing to send.
	path := "/approvals/" + strconv.Itoa(id)
	if _, out := call(t, h, "POST", path, `{"action":"edit","message":"better offer"}`); out["success"] != true {
		t.Fatalf("edit = %v", out)
	}
	if wa.sent[len(wa.sent)-1] != "1@s.whatsapp.net|better offer" {
		t.Fatalf("sent %v", wa.sent)
	}
	if code, _ := call(t, h, "POST", path, `{"action":"approve"}`); code != 404 {
		t.Fatalf("double approve = %d", code)
	}
	if _, out := call(t, h, "POST", "/approvals/"+strconv.Itoa(int(out2["approvalId"].(float64))), `{"action":"reject"}`); out["status"] != "rejected" {
		t.Fatalf("reject = %v", out)
	}
	if n := list(); n != 0 {
		t.Fatalf("pending after decide = %d", n)
	}
	if code, _ := call(t, h, "POST", path, `{"action":"edit"}`); code != 400 {
		t.Fatalf("edit without message = %d", code)
	}
	// A refused approve goes back to pending with the reason.
	_, out = call(t, h, "POST", "/send", `{"chatId":"3@s.whatsapp.net","message":"x"}`)
	wa.state = "disconnected"
	call(t, h, "POST", "/approvals/"+strconv.Itoa(int(out["approvalId"].(float64))), `{"action":"approve"}`)
	wa.state = "connected"
	var st, lastErr string
	db.QueryRow(`SELECT status, last_error FROM alpha_approvals WHERE id = ?`, out["approvalId"]).Scan(&st, &lastErr)
	if st != "pending" || lastErr == "" {
		t.Fatalf("failed approve left %q %q", st, lastErr)
	}
	// mode all, and history off, queue even a chat that wrote.
	all, _ := NewApprovals(db, "all")
	for _, srv := range []*Server{{history: hist, approvals: all}, {approvals: ap}} {
		srv.wa, srv.inbox, srv.maxLen, srv.sendTimeout = wa, s.inbox, 100, time.Second
		if _, out := call(t, srv.routes(), "POST", "/send", `{"chatId":"2@s.whatsapp.net","message":"hi"}`); out["status"] != "pending_approval" {
			t.Fatalf("known chat not queued (mode %s, history %v): %v", srv.approvals.mode, srv.history != nil, out)
		}
	}
}
