package main

// WHATSAPP_REJECT_CALLS=1: decline voice/video calls, optionally answer with WHATSAPP_CALL_REPLY,
// and put a "[call]" event in the inbox so the bot knows the client tried to call.

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"go.mau.fi/whatsmeow/types/events"
)

func (s *Session) onCall(v *events.CallOffer) {
	from := jidStr(v.From)
	if !v.GroupJID.IsEmpty() || !callAllowed(s.c, from, jidStr(v.CallCreatorAlt), v.Timestamp, time.Now()) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.cli.RejectCall(ctx, v.From, v.CallID); err != nil {
		log.Printf("%s: reject call: %v", s.c.name, err)
	}
	ev := callEvent(from, v.CallID, v.Timestamp)
	if err := s.inbox.Push(ev); err != nil {
		log.Printf("%s: call event: %v", s.c.name, err)
	}
	s.emit("call", map[string]any{"chatId": from, "callId": v.CallID, "rejected": true, "at": v.Timestamp.UnixMilli()})
	if s.c.callReply != "" { // through /send, so opt-out, ban guard and send rules apply
		b, _ := json.Marshal(map[string]string{"chatId": from, "message": s.c.callReply})
		if code, res := replay(s.routes, "/send", string(b)); code != 200 {
			log.Printf("%s: call reply: %d %s", s.c.name, code, res)
		}
	}
}

// callAllowed applies the same inbound gates as messages: ignore list, max age, bot mode and allowlist.
func callAllowed(c config, from, alt string, at, now time.Time) bool {
	switch {
	case !c.rejectCalls || c.mode != "bot" || ignored(c, from, alt):
		return false
	case c.maxMsgAge > 0 && now.Sub(at) > c.maxMsgAge:
		return false
	}
	return c.allowAll || c.dmPairing || allowed(c, from, alt)
}

func callEvent(from, callID string, at time.Time) BridgeEvent {
	return BridgeEvent{MessageID: "call-" + callID, ChatID: from, SenderID: from, Body: "[call]",
		NativeType: "call", NativeMetadata: map[string]any{"callId": callID, "rejected": true},
		MediaURLs: []string{}, MentionedIDs: []string{}, QuotedMediaURLs: []string{}, BotIDs: []string{},
		Timestamp: at.Unix()}
}
