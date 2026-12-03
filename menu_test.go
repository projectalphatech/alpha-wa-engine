package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestSendMenu(t *testing.T) {
	optout := filepath.Join(t.TempDir(), "optout.json")
	os.WriteFile(optout, []byte(`{"9@s.whatsapp.net":{"at":"x","chat":"9@s.whatsapp.net","replied":true}}`), 0o600)
	wa := &fakeWA{state: "connected"}
	rules := newRules(loadNora(func(k string) string { return map[string]string{"WHATSAPP_OPTOUT_FILE": optout}[k] }), "", wa)
	h := (&Server{wa: wa, inbox: newTestInbox(t), maxLen: 100, sendTimeout: time.Second, start: time.Now(), rules: rules}).routes()

	// poll: text first, then a single-choice poll.
	code, out := call(t, h, "POST", "/send-menu", `{"chatId":"1@s.whatsapp.net","text":"hi","title":"t","options":["a"," b "]}`)
	if code != 200 || out["messageId"] != "P1" || len(wa.sent) != 2 || wa.sent[0] != "1@s.whatsapp.net|hi" || wa.sent[1] != "poll|t|[a b]|1" {
		t.Fatalf("poll %d %v %v", code, out, wa.sent)
	}
	if code, _ := call(t, h, "POST", "/send-menu", `{"chatId":"1@s.whatsapp.net","style":"buttons","text":"hi","options":["a","b"]}`); code != 200 || wa.sent[2] != "menu|buttons|hi|اختار|[a b]" {
		t.Fatalf("buttons text %d %v", code, wa.sent)
	}
	if code, _ := call(t, h, "POST", "/send-menu", `{"chatId":"1@s.whatsapp.net","style":"buttons","options":["a","b"]}`); code != 200 || wa.sent[3] != "menu|buttons||اختار|[a b]" {
		t.Fatalf("buttons %d %v", code, wa.sent)
	}
	for _, bad := range []string{`{"chatId":"1@s.whatsapp.net","options":["a"]}`, `{"chatId":"1@s.whatsapp.net","style":"list","options":["a","b"]}`, `{"chatId":"1@s.whatsapp.net"}`} {
		if code, _ := call(t, h, "POST", "/send-menu", bad); code != 400 {
			t.Errorf("%s = %d", bad, code)
		}
	}
	if _, out := call(t, h, "POST", "/send-menu", `{"chatId":"9@s.whatsapp.net","style":"buttons","options":["a","b"]}`); out["error"] != "opted_out" || len(wa.sent) != 4 {
		t.Fatalf("opted out %v %v", out, wa.sent)
	}
}

func TestMenuReplies(t *testing.T) {
	pn, _ := types.ParseJID("201000000001@s.whatsapp.net")
	for _, c := range []struct {
		msg   *waE2E.Message
		style string
	}{
		{&waE2E.Message{ListResponseMessage: &waE2E.ListResponseMessage{Title: proto.String("موقع"),
			SingleSelectReply: &waE2E.ListResponseMessage_SingleSelectReply{SelectedRowID: proto.String("موقع")}}}, "list"},
		{&waE2E.Message{ButtonsResponseMessage: &waE2E.ButtonsResponseMessage{
			Response: &waE2E.ButtonsResponseMessage_SelectedDisplayText{SelectedDisplayText: "موقع"}, SelectedButtonID: proto.String("موقع")}}, "buttons"},
		{&waE2E.Message{InteractiveResponseMessage: &waE2E.InteractiveResponseMessage{
			Body: &waE2E.InteractiveResponseMessage_Body{Text: proto.String("x")},
			InteractiveResponseMessage: &waE2E.InteractiveResponseMessage_NativeFlowResponseMessage_{NativeFlowResponseMessage: &waE2E.InteractiveResponseMessage_NativeFlowResponseMessage{
				Name: proto.String("single_select"), ParamsJSON: proto.String(`{"id":"موقع"}`)}}}}, "native_flow"},
	} {
		v := &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: pn, Sender: pn}, ID: "R1", Timestamp: time.Unix(1764590000, 0)}, Message: c.msg}
		ev, _, ok := buildEvent(v, nil)
		mr, _ := ev.NativeMetadata["menuReply"].(map[string]any)
		if !ok || ev.Body != "موقع" || ev.NativeType != "conversation" || ev.MediaType != "" || mr["style"] != c.style || mr["id"] != "موقع" {
			t.Errorf("%s: ok=%v %+v", c.style, ok, ev)
		}
	}
}

func TestKeycapMenu(t *testing.T) {
	msg := "أهلاً 👋\nابعتلي رقم اللي يهمك 👇\n‏1️⃣ موقع\n‏2️⃣ موظفة واتساب ذكية\n‏3️⃣ برنامج يرتّب شغلك\nأو اكتبلي طلبك"
	intro, opts := keycapMenu(msg)
	if intro != "أهلاً 👋\nابعتلي رقم اللي يهمك 👇\nأو اكتبلي طلبك" || len(opts) != 3 || opts[0] != "موقع" || opts[2] != "برنامج يرتّب شغلك" {
		t.Fatalf("got %q %q", intro, opts)
	}
	for _, no := range []string{"1️⃣ one line only", "1️⃣ a\n3️⃣ c", "2️⃣ a\n3️⃣ b", "1) a\n2) b", "hi"} {
		if _, o := keycapMenu(no); o != nil {
			t.Errorf("%q = %q", no, o)
		}
	}

	// /send with WHATSAPP_MENU on: the menu goes as one button message; HQ and plain text stay text.
	wa := &fakeWA{state: "connected"}
	rules := newRules(loadNora(func(k string) string { return map[string]string{"WHATSAPP_HQ_CHAT": "5@s.whatsapp.net"}[k] }), "", wa)
	h := (&Server{wa: wa, inbox: newTestInbox(t), maxLen: 4096, sendTimeout: time.Second, start: time.Now(), rules: rules, menuButtons: true}).routes()
	body := `{"chatId":"1@s.whatsapp.net","message":"pick\n1️⃣ a\n2️⃣ b"}`
	if _, out := call(t, h, "POST", "/send", body); out["menu"] != true || wa.sent[0] != "menu|buttons|pick||[a b]" {
		t.Fatalf("menu send %v %v", out, wa.sent)
	}
	call(t, h, "POST", "/send", `{"chatId":"5@s.whatsapp.net","message":"pick\n1️⃣ a\n2️⃣ b"}`)
	call(t, h, "POST", "/send", `{"chatId":"1@s.whatsapp.net","message":"no menu"}`)
	if len(wa.sent) != 3 || wa.sent[1] != "5@s.whatsapp.net|pick\n1️⃣ a\n2️⃣ b" || wa.sent[2] != "1@s.whatsapp.net|no menu" {
		t.Fatalf("text sends %q", wa.sent)
	}
}
