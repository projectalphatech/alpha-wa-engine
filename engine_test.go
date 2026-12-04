package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestNormalizeID(t *testing.T) {
	for in, want := range map[string]string{
		"201000000001:12@s.whatsapp.net": "201000000001@s.whatsapp.net",
		"100000000000001:3@lid":          "100000000000001@lid",
		"100000000000001@lid":            "100000000000001@lid",
		"123-456@g.us":                   "123-456@g.us",
	} {
		if got := normalizeID(in); got != want {
			t.Errorf("normalizeID(%q) = %q, want %q", in, got, want)
		}
	}
}

// A DM from a LID contact: chatId stays the LID (as Baileys remoteJid), senderId is the phone twin.
func TestBuildEventLIDText(t *testing.T) {
	lid := types.NewJID("100000000000001", types.HiddenUserServer)
	pn := types.NewJID("201000000001", types.DefaultUserServer)
	v := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: lid, Sender: lid, SenderAlt: pn},
			ID:            "ABC", PushName: "Owner", Timestamp: time.Unix(1764590000, 0),
		},
		Message: &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text: proto.String("hi"),
			ContextInfo: &waE2E.ContextInfo{
				StanzaID: proto.String("Q1"), Participant: proto.String("1:2@lid"),
				QuotedMessage:   &waE2E.Message{Conversation: proto.String("old")},
				ExternalAdReply: &waE2E.ContextInfo_ExternalAdReplyInfo{Title: proto.String("ad"), CtwaClid: proto.String("c1")},
			},
		}},
	}
	ev, media, ok := buildEvent(v, []string{"bot@s.whatsapp.net"})
	if !ok || media != nil {
		t.Fatalf("ok=%v media=%v", ok, media)
	}
	if ev.ChatID != "100000000000001@lid" || ev.SenderID != "201000000001@s.whatsapp.net" {
		t.Errorf("ids: chat=%s sender=%s", ev.ChatID, ev.SenderID)
	}
	if ev.Body != "hi" || ev.NativeType != "extendedTextMessage" || ev.Timestamp != 1764590000 {
		t.Errorf("body/type/ts: %+v", ev)
	}
	if *ev.QuotedMessageID != "Q1" || *ev.QuotedParticipant != "1@lid" || ev.QuotedText != "old" || !ev.HasQuotedMessage {
		t.Errorf("quote: %+v", ev)
	}
	if ev.AdContext == nil || ev.AdContext.CtwaClid != "c1" {
		t.Errorf("ad: %+v", ev.AdContext)
	}
	if ev.ReadReceiptKey.RemoteJid != ev.ChatID || ev.ReadReceiptKey.Participant != "100000000000001@lid" {
		t.Errorf("receipt key: %+v", ev.ReadReceiptKey)
	}
	// JSON keys and nulls match bridge_helpers.js extractBridgeEvent.
	b, _ := json.Marshal(ev)
	for _, k := range []string{`"messageId":"ABC"`, `"mediaUrls":[]`, `"nativeMetadata":{}`, `"fromOwner":false`} {
		if !bytes.Contains(b, []byte(k)) {
			t.Errorf("json missing %s: %s", k, b)
		}
	}
}

// A reply to our product photo: the quoted caption becomes quotedText, so the bot knows which product.
func TestBuildEventQuotedImageCaption(t *testing.T) {
	pn := types.NewJID("201000000000", types.DefaultUserServer)
	v := &events.Message{
		Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: pn, Sender: pn}, ID: "R"},
		Message: &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text: proto.String("ده بكام"),
			ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("P1"),
				QuotedMessage: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("بوكس 590")}}},
		}},
	}
	ev, _, ok := buildEvent(v, nil)
	if !ok || ev.QuotedText != "بوكس 590" || ev.QuotedMediaType != "image" || *ev.QuotedMessageID != "P1" {
		t.Errorf("quoted image: %+v", ev)
	}
}

func TestBuildEventVoiceNote(t *testing.T) {
	pn := types.NewJID("201000000000", types.DefaultUserServer)
	v := &events.Message{
		Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: pn, Sender: pn}, ID: "V"},
		Message: &waE2E.Message{AudioMessage: &waE2E.AudioMessage{PTT: proto.Bool(true), Mimetype: proto.String("audio/ogg; codecs=opus")}},
	}
	ev, media, ok := buildEvent(v, nil)
	if !ok || media == nil || media.Dir != "audio" || media.Ext != ".ogg" {
		t.Fatalf("ok=%v media=%+v", ok, media)
	}
	if ev.MediaType != "ptt" || !ev.HasMedia || ev.Body != "[ptt received]" || ev.SenderName != "201000000000" {
		t.Errorf("%+v", ev)
	}
}

func TestBuildEventSkipsUnsupported(t *testing.T) {
	v := &events.Message{Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{}}}
	if _, _, ok := buildEvent(v, nil); ok {
		t.Fatal("protocol message should be skipped")
	}
}

func TestSplitMessage(t *testing.T) {
	s := strings.Repeat("a", 60) + "\n" + strings.Repeat("b", 60)
	got := splitMessage(s, 100)
	if len(got) != 2 || got[0] != strings.Repeat("a", 60) || got[1] != strings.Repeat("b", 60) {
		t.Fatalf("%q", got)
	}
	if got := splitMessage("مرحبا", 4096); len(got) != 1 {
		t.Fatalf("%q", got)
	}
}

func newTestInbox(t *testing.T) *Inbox {
	db, err := openDB(filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	q, err := NewInbox(db, 3)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestInboxDurableAndCapped(t *testing.T) {
	q := newTestInbox(t)
	for i := 0; i < 5; i++ {
		if err := q.Push(map[string]int{"n": i}); err != nil {
			t.Fatal(err)
		}
	}
	if q.Len() != 3 {
		t.Fatalf("len=%d want 3 (cap)", q.Len())
	}
	got, err := q.Drain()
	if err != nil || len(got) != 3 || string(got[0]) != `{"n":2}` {
		t.Fatalf("drain=%s err=%v", got, err)
	}
	if again, _ := q.Drain(); len(again) != 0 {
		t.Fatalf("second drain=%s", again)
	}
}

type fakeWA struct {
	state   string
	sent    []string
	media   []OutMedia
	lock    *sync.Mutex // when set, UploadMedia checks the send lock is free
	uploads int
}

func (f *fakeWA) State() string { return f.state }
func (f *fakeWA) SendText(_ context.Context, chat, text, _ string) (string, error) {
	f.sent = append(f.sent, chat+"|"+text)
	return "ID" + string(rune('0'+len(f.sent))), nil
}
func (f *fakeWA) SendLink(_ context.Context, chat, text, _ string, p LinkPreview) (string, error) {
	f.sent = append(f.sent, "link|"+p.Title+"|"+text)
	return "ID" + string(rune('0'+len(f.sent))), nil
}
func (f *fakeWA) Typing(context.Context, string) error       { return nil }
func (f *fakeWA) MarkRead(context.Context, ReceiptKey) error { return nil }
func (f *fakeWA) OnWhatsApp(_ context.Context, p []string) (map[string]OnWA, error) {
	return map[string]OnWA{}, nil
}
func (f *fakeWA) UploadMedia(_ context.Context, m *OutMedia) error {
	if f.lock != nil {
		if !f.lock.TryLock() {
			return errors.New("upload ran under the send lock")
		}
		f.lock.Unlock()
	}
	f.uploads++
	return nil
}
func (f *fakeWA) SendMedia(_ context.Context, chat string, m OutMedia) (string, error) {
	f.media = append(f.media, m)
	return "M1", nil
}
func (f *fakeWA) SendPoll(_ context.Context, chat, q string, opts []string, n int) (string, error) {
	f.sent = append(f.sent, fmt.Sprintf("poll|%s|%v|%d", q, opts, n))
	return "P1", nil
}
func (f *fakeWA) SendMenu(_ context.Context, chat, style, text, title string, opts []string) (string, error) {
	f.sent = append(f.sent, fmt.Sprintf("menu|%s|%s|%s|%v", style, text, title, opts))
	return "U1", nil
}
func (f *fakeWA) SendLocation(_ context.Context, chat string, lat, lng float64, name, addr string) (string, error) {
	f.sent = append(f.sent, fmt.Sprintf("loc|%v|%v|%s", lat, lng, name))
	return "L1", nil
}
func (f *fakeWA) Edit(_ context.Context, chat, id, text string) error {
	f.sent = append(f.sent, "edit|"+id+"|"+text)
	return nil
}
func (f *fakeWA) GroupInfo(context.Context, string) (string, []string, error) {
	return "", nil, fmt.Errorf("no group")
}
func (f *fakeWA) CreateLabel(_ context.Context, id, name string, _ int32) error {
	f.sent = append(f.sent, "mklabel|"+id+"|"+name)
	return nil
}
func (f *fakeWA) LabelChat(_ context.Context, chat, id string, on bool) error {
	f.sent = append(f.sent, fmt.Sprintf("label|%s|%s|%v", chat, id, on))
	return nil
}

func (f *fakeWA) React(_ context.Context, chat, id, sender, emoji string) error {
	f.sent = append(f.sent, "react|"+id+"|"+sender+"|"+emoji)
	return nil
}
func (f *fakeWA) Revoke(_ context.Context, chat, id string) error {
	f.sent = append(f.sent, "revoke|"+id)
	return nil
}
func (f *fakeWA) SendContact(_ context.Context, chat, name, phone string) (string, error) {
	f.sent = append(f.sent, "contact|"+name+"|"+phone)
	return "C1", nil
}

func TestMediaPollLocationEditLabels(t *testing.T) {
	wa := &fakeWA{state: "connected"}
	dir := t.TempDir()
	s := &Server{wa: wa, inbox: newTestInbox(t), maxLen: 10, sendTimeout: time.Second, start: time.Now(),
		labelsFile: filepath.Join(dir, "labels.json")}
	h := s.routes()

	// /edit: first chunk edits, extra chunks are new messages; messageIds only lists the new ones.
	code, out := call(t, h, "POST", "/edit", `{"chatId":"1@s.whatsapp.net","messageId":"E1","message":"hello world again"}`)
	if code != 200 || out["success"] != true || len(out["messageIds"].([]any)) != 1 || wa.sent[0] != "edit|E1|hello worl" {
		t.Fatalf("edit %d %v %v", code, out, wa.sent)
	}
	if code, _ := call(t, h, "POST", "/edit", `{"chatId":"1@s.whatsapp.net","message":"x"}`); code != 400 {
		t.Fatalf("edit without messageId = %d", code)
	}

	// /send-media: 404 for a missing file; pdf goes as a document named after the file.
	if code, _ := call(t, h, "POST", "/send-media", `{"chatId":"1@s.whatsapp.net","filePath":"/nope/x.pdf"}`); code != 404 {
		t.Fatalf("missing file = %d", code)
	}
	pdf := filepath.Join(dir, "menu.pdf")
	os.WriteFile(pdf, []byte("%PDF-1.4"), 0o644)
	ogg := filepath.Join(dir, "v.ogg")
	os.WriteFile(ogg, []byte("OggS"), 0o644)
	for _, f := range []string{pdf, ogg} {
		b, _ := json.Marshal(map[string]string{"chatId": "1@s.whatsapp.net", "filePath": f, "caption": "c"})
		if code, out := call(t, h, "POST", "/send-media", string(b)); code != 200 || out["messageId"] != "M1" {
			t.Fatalf("send-media %s %d %v", f, code, out)
		}
	}
	if d := wa.media[0]; d.Kind != "document" || d.FileName != "menu.pdf" || d.Mime != "application/pdf" || d.Caption != "c" {
		t.Errorf("pdf: %+v", d)
	}
	if a := wa.media[1]; a.Kind != "audio" || !a.PTT || a.Mime != "audio/ogg; codecs=opus" {
		t.Errorf("ogg: %+v", a)
	}

	// /send-poll: options trimmed, count clamped; under 2 options is a 400.
	if code, _ := call(t, h, "POST", "/send-poll", `{"chatId":"1@s.whatsapp.net","question":"q","options":["a"]}`); code != 400 {
		t.Fatalf("1-option poll = %d", code)
	}
	if code, _ := call(t, h, "POST", "/send-poll", `{"chatId":"1@s.whatsapp.net","question":"Lunch?","options":[" a ","","b"],"selectableCount":9}`); code != 200 ||
		wa.sent[len(wa.sent)-1] != "poll|Lunch?|[a b]|2" {
		t.Fatalf("poll %d %v", code, wa.sent)
	}

	// /send-location: string numbers accepted like JS Number(); out of range is a 400.
	if code, _ := call(t, h, "POST", "/send-location", `{"chatId":"1@s.whatsapp.net","latitude":"30.0444","longitude":31.2357,"name":"Cairo"}`); code != 200 ||
		wa.sent[len(wa.sent)-1] != "loc|30.0444|31.2357|Cairo" {
		t.Fatalf("location %d %v", code, wa.sent)
	}
	if code, _ := call(t, h, "POST", "/send-location", `{"chatId":"1@s.whatsapp.net","latitude":91,"longitude":0}`); code != 400 {
		t.Fatalf("lat 91 = %d", code)
	}

	// /chat/:id falls back to the bare id when group info fails.
	if code, out := call(t, h, "GET", "/chat/123-456@g.us", ""); code != 200 || out["name"] != "123-456" || out["isGroup"] != true {
		t.Fatalf("chat %d %v", code, out)
	}

	// Labels: 403 while off; on: created once, then applied; remove skips the label being added.
	if code, _ := call(t, h, "POST", "/label", `{"chatId":"1@s.whatsapp.net","add":"LEAD"}`); code != 403 {
		t.Fatalf("label off = %d", code)
	}
	s.labelsOn = true
	wa.sent = nil
	call(t, h, "POST", "/label", `{"chatId":"1@s.whatsapp.net","add":"LEAD"}`)
	call(t, h, "POST", "/label", `{"chatId":"1@s.whatsapp.net","add":"PROSPECT","remove":["LEAD","PROSPECT"]}`)
	want := "mklabel|101|LEAD label|1@s.whatsapp.net|101|true label|1@s.whatsapp.net|101|false mklabel|102|PROSPECT label|1@s.whatsapp.net|102|true"
	if got := strings.Join(wa.sent, " "); got != want {
		t.Fatalf("labels:\n got %s\nwant %s", got, want)
	}
	if code, out := call(t, h, "GET", "/labels", ""); code != 200 || out["enabled"] != true || out["created"].(map[string]any)["PROSPECT"] != "102" {
		t.Fatalf("labels state %d %v", code, out)
	}
}

func TestBuildEventLocationContactReactionPoll(t *testing.T) {
	pn := types.NewJID("201000000000", types.DefaultUserServer)
	info := types.MessageInfo{MessageSource: types.MessageSource{Chat: pn, Sender: pn}, ID: "X"}
	for _, c := range []struct {
		msg        *waE2E.Message
		body, kind string
	}{
		{&waE2E.Message{LocationMessage: &waE2E.LocationMessage{DegreesLatitude: proto.Float64(30.0444), DegreesLongitude: proto.Float64(31.2357), Name: proto.String("Office")}},
			"[Location: Office 30.0444,31.2357]", "location"},
		{&waE2E.Message{ContactMessage: &waE2E.ContactMessage{Vcard: proto.String("BEGIN:VCARD\r\nFN:Mona\r\nTEL;type=CELL:+20 100\r\nEND:VCARD")}},
			"[Contact: Mona +20 100]", "contact"},
		{&waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Text: proto.String("👍"), Key: &waCommon.MessageKey{ID: proto.String("M9")}}},
			"[Reaction: 👍 to M9]", "reaction"},
		{&waE2E.Message{PollCreationMessageV3: &waE2E.PollCreationMessage{Name: proto.String("Lunch?"),
			Options: []*waE2E.PollCreationMessage_Option{{OptionName: proto.String("a")}, {OptionName: proto.String("b")}}}},
			"[Poll: Lunch? Options: a, b]", "poll"},
	} {
		ev, media, ok := buildEvent(&events.Message{Info: info, Message: c.msg}, nil)
		if !ok || media != nil || ev.Body != c.body || ev.MediaType != c.kind || ev.HasMedia {
			t.Errorf("%s: ok=%v body=%q type=%q", c.kind, ok, ev.Body, ev.MediaType)
		}
	}
}

func call(t *testing.T, h http.Handler, method, path, body string) (int, map[string]any) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestHTTPContract(t *testing.T) {
	wa := &fakeWA{state: "disconnected"}
	s := &Server{wa: wa, inbox: newTestInbox(t), scriptHash: "abcd", session: "/s", maxLen: 10, sendTimeout: time.Second, start: time.Now()}
	h := s.routes()

	if code, out := call(t, h, "GET", "/health", ""); code != 200 || out["scriptHash"] != "abcd" || out["status"] != "disconnected" || out["session"] != "/s" {
		t.Fatalf("health %d %v", code, out)
	}
	if code, _ := call(t, h, "POST", "/send", `{"chatId":"1@s.whatsapp.net","message":"x"}`); code != 503 {
		t.Fatalf("send while disconnected = %d, want 503", code)
	}
	wa.state = "connected"
	if code, _ := call(t, h, "POST", "/send", `{"chatId":"1@s.whatsapp.net"}`); code != 400 {
		t.Fatalf("send without message = %d, want 400", code)
	}
	code, out := call(t, h, "POST", "/send", `{"chatId":"1@s.whatsapp.net","message":"hello world again"}`)
	if code != 200 || out["success"] != true || out["chatId"] != "1@s.whatsapp.net" || len(out["messageIds"].([]any)) != 2 {
		t.Fatalf("send %d %v (sent %v)", code, out, wa.sent)
	}
	if code, out := call(t, h, "POST", "/requeue", `{"event":{"chatId":"9@lid","body":"b"}}`); code != 200 || out["queueLength"] != float64(1) {
		t.Fatalf("requeue %d %v", code, out)
	}
	req := httptest.NewRequest("GET", "/messages", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `"requeued":true`) {
		t.Fatalf("messages: %s", rec.Body.String())
	}
	if code, out := call(t, h, "POST", "/read", `{"key":{"remoteJid":"1@s.whatsapp.net","id":"X"}}`); code != 200 || out["marked"] != false {
		t.Fatalf("read with receipts off %d %v", code, out)
	}
}

func TestAllowAndIgnore(t *testing.T) {
	c := config{allowed: map[string]bool{"201000000001": true}, ignored: []string{"201111111111"}}
	if !allowed(c, "", "201000000001:3@s.whatsapp.net") || allowed(c, "999@lid") {
		t.Fatal("allowed")
	}
	if !ignored(c, "201111111111@s.whatsapp.net") || ignored(c, "201000000001@s.whatsapp.net") {
		t.Fatal("ignored")
	}
}
