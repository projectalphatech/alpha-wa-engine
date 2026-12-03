package main

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// BridgeEvent is the inbound event Hermes polls from /messages. Field names and
// null/empty defaults copy extractBridgeEvent in bridge/bridge_helpers.js.
type BridgeEvent struct {
	MessageID         string         `json:"messageId"`
	ChatID            string         `json:"chatId"`
	SenderID          string         `json:"senderId"`
	SenderName        string         `json:"senderName"`
	ChatName          string         `json:"chatName"`
	IsGroup           bool           `json:"isGroup"`
	Body              string         `json:"body"`
	HasMedia          bool           `json:"hasMedia"`
	MediaType         string         `json:"mediaType"`
	Mime              string         `json:"mime"`
	FileName          string         `json:"fileName"`
	NativeType        string         `json:"nativeType"`
	NativeMetadata    map[string]any `json:"nativeMetadata"`
	MediaURLs         []string       `json:"mediaUrls"`
	MentionedIDs      []string       `json:"mentionedIds"`
	QuotedMessageID   *string        `json:"quotedMessageId"`
	QuotedParticipant *string        `json:"quotedParticipant"`
	QuotedRemoteJid   *string        `json:"quotedRemoteJid"`
	QuotedText        string         `json:"quotedText"`
	QuotedMediaURLs   []string       `json:"quotedMediaUrls"`
	QuotedMediaType   string         `json:"quotedMediaType"`
	HasQuotedMessage  bool           `json:"hasQuotedMessage"`
	BotIDs            []string       `json:"botIds"`
	ReadReceiptKey    ReceiptKey     `json:"readReceiptKey"`
	Timestamp         int64          `json:"timestamp"`
	FromOwner         bool           `json:"fromOwner"`
	AdContext         *AdContext     `json:"adContext,omitempty"`
	Requeued          bool           `json:"requeued,omitempty"`
	paused            bool           // chat is under human takeover: not handed out
}

type ReceiptKey struct {
	RemoteJid   string `json:"remoteJid"`
	ID          string `json:"id"`
	Participant string `json:"participant"`
	FromMe      bool   `json:"fromMe"`
}

type AdContext struct {
	Title      string `json:"title"`
	Body       string `json:"body"`
	SourceURL  string `json:"sourceUrl"`
	SourceID   string `json:"sourceId"`
	SourceType string `json:"sourceType"`
	CtwaClid   string `json:"ctwaClid"`
}

// MediaRef says which media to download for an event; the caller saves it and fills MediaURLs.
type MediaRef struct {
	Msg      interface{}
	Dir      string // "image" | "document" | "audio" (cache dir key)
	Prefix   string
	Ext      string
	FileName string
}

var deviceSuffix = regexp.MustCompile(`:\d+(@|$)`)

// normalizeID drops the device part (`123:5@lid` -> `123@lid`), like normalizeWhatsAppId in bridge_helpers.js.
func normalizeID(s string) string { return deviceSuffix.ReplaceAllString(s, "$1") }

func jidStr(j types.JID) string {
	if j.IsEmpty() {
		return ""
	}
	return normalizeID(j.String())
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// buildEvent turns a whatsmeow message into the bridge event. ok=false means the
// message has no content the bridge forwards (protocol noise, unsupported type).
func buildEvent(v *events.Message, botIDs []string) (ev BridgeEvent, media *MediaRef, ok bool) {
	info := v.Info
	chatID := jidStr(info.Chat)
	senderID := jidStr(info.Sender)
	if senderID == "" {
		senderID = chatID
	}
	// Same as bridge.js: prefer the phone-number twin of a LID sender, so Hermes keys one session per person.
	if alt := jidStr(info.SenderAlt); strings.HasSuffix(alt, "@s.whatsapp.net") {
		senderID = alt
	}
	senderNumber := strings.SplitN(senderID, "@", 2)[0]
	name := info.PushName
	if name == "" {
		name = senderNumber
	}
	chatName := name
	if info.IsGroup {
		chatName = strings.SplitN(chatID, "@", 2)[0]
	}

	ev = BridgeEvent{
		MessageID:       info.ID,
		ChatID:          chatID,
		SenderID:        senderID,
		SenderName:      name,
		ChatName:        chatName,
		IsGroup:         info.IsGroup,
		NativeMetadata:  map[string]any{},
		MediaURLs:       []string{},
		MentionedIDs:    []string{},
		QuotedMediaURLs: []string{},
		BotIDs:          botIDs,
		ReadReceiptKey: ReceiptKey{
			RemoteJid:   chatID,
			ID:          info.ID,
			Participant: jidStr(info.Sender),
			FromMe:      info.IsFromMe,
		},
		Timestamp: info.Timestamp.Unix(),
	}
	if ev.ReadReceiptKey.Participant == "" {
		ev.ReadReceiptKey.Participant = senderID
	}

	m := v.Message
	if m == nil {
		return ev, nil, false
	}
	var ci *waE2E.ContextInfo
	switch {
	case m.GetConversation() != "":
		ev.Body, ev.NativeType = m.GetConversation(), "conversation"
	case m.GetExtendedTextMessage().GetText() != "":
		x := m.GetExtendedTextMessage()
		ev.Body, ev.NativeType, ci = x.GetText(), "extendedTextMessage", x.GetContextInfo()
	case m.GetImageMessage() != nil:
		x := m.GetImageMessage()
		ev.Body, ev.HasMedia, ev.MediaType, ev.NativeType = x.GetCaption(), true, "image", "imageMessage"
		ev.Mime, ci = orDefault(x.GetMimetype(), "image/jpeg"), x.GetContextInfo()
		media = &MediaRef{Msg: x, Dir: "image", Prefix: "img", Ext: extFor(ev.Mime, ".jpg")}
	case m.GetVideoMessage() != nil:
		x := m.GetVideoMessage()
		ev.Body, ev.HasMedia, ev.MediaType, ev.NativeType = x.GetCaption(), true, "video", "videoMessage"
		if x.GetGifPlayback() {
			ev.MediaType = "gif"
		}
		ev.Mime, ci = orDefault(x.GetMimetype(), "video/mp4"), x.GetContextInfo()
		ev.NativeMetadata["video"] = map[string]any{"gifPlayback": x.GetGifPlayback()}
		media = &MediaRef{Msg: x, Dir: "document", Prefix: "vid", Ext: extFor(ev.Mime, ".mp4")}
	case m.GetAudioMessage() != nil:
		x := m.GetAudioMessage()
		ev.HasMedia, ev.MediaType, ev.NativeType = true, "audio", "audioMessage"
		if x.GetPTT() {
			ev.MediaType = "ptt"
		}
		ev.Mime, ci = orDefault(x.GetMimetype(), "audio/ogg"), x.GetContextInfo()
		ev.NativeMetadata["audio"] = map[string]any{"ptt": x.GetPTT()}
		media = &MediaRef{Msg: x, Dir: "audio", Prefix: "aud", Ext: extFor(ev.Mime, ".ogg")}
	case m.GetDocumentMessage() != nil:
		x := m.GetDocumentMessage()
		ev.Body, ev.HasMedia, ev.MediaType, ev.NativeType = x.GetCaption(), true, "document", "documentMessage"
		ev.Mime, ci = orDefault(x.GetMimetype(), "application/octet-stream"), x.GetContextInfo()
		ev.FileName = orDefault(x.GetFileName(), "document")
		media = &MediaRef{Msg: x, Dir: "document", Prefix: "doc", Ext: extFor(ev.Mime, ".bin"), FileName: ev.FileName}
	case m.GetStickerMessage() != nil:
		x := m.GetStickerMessage()
		ev.Body, ev.HasMedia, ev.MediaType, ev.NativeType = "[Sticker]", true, "sticker", "stickerMessage"
		ev.Mime, ci = orDefault(x.GetMimetype(), "image/webp"), x.GetContextInfo()
		ev.NativeMetadata["sticker"] = map[string]any{"animated": x.GetIsAnimated(), "mimetype": ev.Mime}
		media = &MediaRef{Msg: x, Dir: "image", Prefix: "sticker", Ext: ".webp"}
	case m.GetLocationMessage() != nil || m.GetLiveLocationMessage() != nil:
		live := m.GetLiveLocationMessage() != nil
		var name, addr string
		var lat, lng float64
		if live {
			x := m.GetLiveLocationMessage()
			lat, lng, ci = x.GetDegreesLatitude(), x.GetDegreesLongitude(), x.GetContextInfo()
			ev.MediaType, ev.NativeType = "live_location", "liveLocationMessage"
		} else {
			x := m.GetLocationMessage()
			name, addr, lat, lng, ci = x.GetName(), x.GetAddress(), x.GetDegreesLatitude(), x.GetDegreesLongitude(), x.GetContextInfo()
			ev.MediaType, ev.NativeType = "location", "locationMessage"
		}
		ev.Body = formatLocation(name, addr, lat, lng, live)
		ev.NativeMetadata["location"] = map[string]any{"name": name, "address": addr, "latitude": lat, "longitude": lng, "isLive": live}
	case m.GetContactMessage() != nil:
		x := m.GetContactMessage()
		ev.MediaType, ev.NativeType, ci = "contact", "contactMessage", x.GetContextInfo()
		ev.Body = formatContact(x.GetDisplayName(), x.GetVcard())
		ev.NativeMetadata["contact"] = map[string]any{"displayName": x.GetDisplayName(), "vcard": x.GetVcard()}
	case m.GetContactsArrayMessage() != nil:
		x := m.GetContactsArrayMessage()
		ev.MediaType, ev.NativeType, ci = "contacts", "contactsArrayMessage", x.GetContextInfo()
		names, list := []string{}, []map[string]any{}
		for _, c := range x.GetContacts() {
			if c.GetDisplayName() != "" {
				names = append(names, c.GetDisplayName())
			}
			list = append(list, map[string]any{"displayName": c.GetDisplayName(), "vcard": c.GetVcard()})
		}
		label := strings.Join(names, ", ")
		if label == "" {
			label = strconv.Itoa(len(list))
		}
		ev.Body = "[Contacts: " + label + "]"
		ev.NativeMetadata["contacts"] = list
	case m.GetReactionMessage() != nil:
		x := m.GetReactionMessage()
		ev.MediaType, ev.NativeType = "reaction", "reactionMessage"
		target := x.GetKey().GetID()
		ev.Body = "[Reaction: " + x.GetText()
		if target != "" {
			ev.Body += " to " + target
		}
		ev.Body += "]"
		ev.NativeMetadata["reaction"] = map[string]any{"text": x.GetText(), "messageId": target,
			"remoteJid": normalizeID(x.GetKey().GetRemoteJID()), "participant": normalizeID(x.GetKey().GetParticipant())}
	case m.GetPollCreationMessage() != nil || m.GetPollCreationMessageV2() != nil || m.GetPollCreationMessageV3() != nil:
		x, nt := m.GetPollCreationMessage(), "pollCreationMessage"
		if m.GetPollCreationMessageV2() != nil {
			x, nt = m.GetPollCreationMessageV2(), "pollCreationMessageV2"
		} else if m.GetPollCreationMessageV3() != nil {
			x, nt = m.GetPollCreationMessageV3(), "pollCreationMessageV3"
		}
		opts := []string{}
		for _, o := range x.GetOptions() {
			if o.GetOptionName() != "" {
				opts = append(opts, o.GetOptionName())
			}
		}
		ev.MediaType, ev.NativeType, ci = "poll", nt, x.GetContextInfo()
		ev.Body = "[Poll: " + orDefault(x.GetName(), "poll")
		if len(opts) > 0 {
			ev.Body += " Options: " + strings.Join(opts, ", ")
		}
		ev.Body += "]"
		ev.NativeMetadata["poll"] = map[string]any{"question": x.GetName(), "options": opts,
			"selectableCount": max(1, int(x.GetSelectableOptionsCount()))}
	case m.GetListResponseMessage() != nil:
		x := m.GetListResponseMessage()
		ci = x.GetContextInfo()
		menuReply(&ev, "list", x.GetSingleSelectReply().GetSelectedRowID(), x.GetTitle())
	case m.GetButtonsResponseMessage() != nil:
		x := m.GetButtonsResponseMessage()
		ci = x.GetContextInfo()
		menuReply(&ev, "buttons", x.GetSelectedButtonID(), x.GetSelectedDisplayText())
	case m.GetInteractiveResponseMessage() != nil:
		x := m.GetInteractiveResponseMessage()
		var p struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal([]byte(x.GetNativeFlowResponseMessage().GetParamsJSON()), &p)
		ci = x.GetContextInfo()
		menuReply(&ev, "native_flow", p.ID, orDefault(p.ID, x.GetBody().GetText()))
	case m.GetPollUpdateMessage() != nil:
		// The caller decrypts the vote (needs the client) and fills the option names.
		target := m.GetPollUpdateMessage().GetPollCreationMessageKey().GetID()
		ev.MediaType, ev.NativeType = "poll_update", "pollUpdateMessage"
		ev.Body = "[Poll update]"
		if target != "" {
			ev.Body = "[Poll update: " + target + "]"
		}
		ev.NativeMetadata["pollUpdate"] = map[string]any{"pollId": target}
	default:
		return ev, nil, false
	}

	if ci != nil {
		seen := map[string]bool{}
		for _, j := range ci.GetMentionedJID() {
			if n := normalizeID(j); n != "" && !seen[n] {
				seen[n] = true
				ev.MentionedIDs = append(ev.MentionedIDs, n)
			}
		}
		ev.QuotedMessageID = strPtr(ci.GetStanzaID())
		ev.QuotedParticipant = strPtr(normalizeID(ci.GetParticipant()))
		ev.QuotedRemoteJid = strPtr(normalizeID(ci.GetRemoteJID()))
		if q := ci.GetQuotedMessage(); q != nil {
			ev.HasQuotedMessage = true
			ev.QuotedText = orDefault(q.GetConversation(), q.GetExtendedTextMessage().GetText())
			// A reply to our photo/video/file carries its caption, which is often what the client means.
			switch {
			case q.GetImageMessage() != nil:
				ev.QuotedMediaType = "image"
				ev.QuotedText = orDefault(ev.QuotedText, q.GetImageMessage().GetCaption())
			case q.GetVideoMessage() != nil:
				ev.QuotedMediaType = "video"
				ev.QuotedText = orDefault(ev.QuotedText, q.GetVideoMessage().GetCaption())
			case q.GetDocumentMessage() != nil:
				ev.QuotedMediaType = "document"
				ev.QuotedText = orDefault(ev.QuotedText, q.GetDocumentMessage().GetCaption())
			}
		}
		if ad := ci.GetExternalAdReply(); ad != nil {
			ev.AdContext = &AdContext{
				Title: ad.GetTitle(), Body: ad.GetBody(), SourceURL: ad.GetSourceURL(),
				SourceID: ad.GetSourceID(), SourceType: ad.GetSourceType(), CtwaClid: ad.GetCtwaClid(),
			}
		}
	}
	if ev.HasMedia && ev.Body == "" {
		ev.Body = "[" + ev.MediaType + " received]"
	}
	return ev, media, true
}

var (
	vcardFN  = regexp.MustCompile(`FN:([^\r\n]+)`)
	vcardTEL = regexp.MustCompile(`TEL[^:]*:([^\r\n]+)`)
)

// formatLocation and formatContact copy the bridge_helpers.js text the agent sees.
func formatLocation(name, addr string, lat, lng float64, live bool) string {
	kind := "Location"
	if live {
		kind = "Live location"
	}
	parts := []string{}
	if n := orDefault(name, addr); n != "" {
		parts = append(parts, n)
	}
	parts = append(parts, strconv.FormatFloat(lat, 'f', -1, 64)+","+strconv.FormatFloat(lng, 'f', -1, 64))
	return "[" + kind + ": " + strings.Join(parts, " ") + "]"
}

func formatContact(display, vcard string) string {
	name := display
	if name == "" {
		if m := vcardFN.FindStringSubmatch(vcard); m != nil {
			name = m[1]
		}
	}
	parts := []string{orDefault(name, "unknown")}
	if m := vcardTEL.FindStringSubmatch(vcard); m != nil {
		parts = append(parts, m[1])
	}
	return "[Contact: " + strings.Join(parts, " ") + "]"
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func extFor(mime, fallback string) string {
	switch strings.SplitN(mime, ";", 2)[0] {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	case "video/mp4":
		return ".mp4"
	case "audio/ogg":
		return ".ogg"
	case "audio/mpeg":
		return ".mp3"
	case "audio/mp4":
		return ".m4a"
	case "application/pdf":
		return ".pdf"
	}
	return fallback
}
