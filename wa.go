package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// meow adapts a whatsmeow client to the WA interface.
type meow struct {
	cli        *whatsmeow.Client
	state      atomic.Value // string
	sent       *idRing      // ids we sent, to drop their fromMe echoes
	polls      sync.Map     // poll message id -> []string options, to name inbound votes
	receipts   *Receipts    // delivery/read tracking of what we sent; nil = off
	history    *History     // message history; nil = off
	takeover   *takeover    // owner phone sends pause the bot; nil = off
	onTakeover func(chat string, until time.Time)
}

func (m *meow) State() string {
	if s, ok := m.state.Load().(string); ok {
		return s
	}
	return "connecting"
}

func parseChat(id string) (types.JID, error) {
	j, err := types.ParseJID(id)
	if err != nil || j.User == "" {
		return j, fmt.Errorf("bad chatId %q", id)
	}
	return j, nil
}

func (m *meow) send(ctx context.Context, chatID string, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (string, error) {
	to, err := parseChat(chatID)
	if err != nil {
		return "", err
	}
	resp, err := m.cli.SendMessage(ctx, to, msg, extra...)
	if err != nil {
		return "", err
	}
	m.sent.Add(resp.ID)
	m.receipts.Sent(resp.ID, chatID, time.Now())
	m.history.Out(resp.ID, chatID, msg, time.Now())
	return resp.ID, nil
}

func (m *meow) SendText(ctx context.Context, chatID, text, replyTo string) (string, error) {
	msg := &waE2E.Message{Conversation: proto.String(text)}
	if replyTo != "" {
		to, err := parseChat(chatID)
		if err != nil {
			return "", err
		}
		msg = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:        proto.String(text),
			ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String(replyTo), Participant: proto.String(to.String())},
		}}
	}
	return m.send(ctx, chatID, msg)
}

// SendLink sends text with a link card. The small inline thumbnail needs no upload.
func (m *meow) SendLink(ctx context.Context, chatID, text, replyTo string, p LinkPreview) (string, error) {
	et := &waE2E.ExtendedTextMessage{Text: proto.String(text), MatchedText: proto.String(p.URL),
		Title: optStr(p.Title), Description: optStr(p.Description), JPEGThumbnail: p.Thumb,
		PreviewType: waE2E.ExtendedTextMessage_NONE.Enum()}
	if replyTo != "" {
		to, err := parseChat(chatID)
		if err != nil {
			return "", err
		}
		et.ContextInfo = &waE2E.ContextInfo{StanzaID: proto.String(replyTo), Participant: proto.String(to.String())}
	}
	return m.send(ctx, chatID, &waE2E.Message{ExtendedTextMessage: et})
}

func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return proto.String(s)
}

func mediaKind(o *OutMedia) whatsmeow.MediaType {
	if k := map[string]whatsmeow.MediaType{"image": whatsmeow.MediaImage, "video": whatsmeow.MediaVideo,
		"audio": whatsmeow.MediaAudio, "sticker": whatsmeow.MediaImage}[o.Kind]; k != "" {
		return k
	}
	return whatsmeow.MediaDocument
}

func (m *meow) UploadMedia(ctx context.Context, o *OutMedia) error {
	up, err := m.cli.Upload(ctx, o.Data, mediaKind(o))
	if err != nil {
		return err
	}
	o.Up = &up
	return nil
}

func (m *meow) SendMedia(ctx context.Context, chatID string, o OutMedia) (string, error) {
	if o.Up == nil {
		if err := m.UploadMedia(ctx, &o); err != nil {
			return "", err
		}
	}
	up, kind := o.Up, mediaKind(&o)
	var ci *waE2E.ContextInfo
	if o.ReplyTo != "" {
		to, err := parseChat(chatID)
		if err != nil {
			return "", err
		}
		ci = &waE2E.ContextInfo{StanzaID: proto.String(o.ReplyTo), Participant: proto.String(to.String())}
	}
	n := proto.Uint64(up.FileLength)
	w, h := optU32(o.Width), optU32(o.Height)
	var msg *waE2E.Message
	switch {
	case o.Kind == "sticker":
		msg = &waE2E.Message{StickerMessage: &waE2E.StickerMessage{URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: n, Mimetype: &o.Mime,
			Width: proto.Uint32(512), Height: proto.Uint32(512), ContextInfo: ci}}
	case kind == whatsmeow.MediaImage:
		msg = &waE2E.Message{ImageMessage: &waE2E.ImageMessage{URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: n, Mimetype: &o.Mime, Caption: optStr(o.Caption),
			JPEGThumbnail: o.Thumb, Width: w, Height: h, ContextInfo: ci}}
	case kind == whatsmeow.MediaVideo:
		msg = &waE2E.Message{VideoMessage: &waE2E.VideoMessage{URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: n, Mimetype: &o.Mime, Caption: optStr(o.Caption),
			GifPlayback: proto.Bool(o.GIF), JPEGThumbnail: o.Thumb, Width: w, Height: h, Seconds: optU32(o.Seconds), ContextInfo: ci}}
	case kind == whatsmeow.MediaAudio:
		msg = &waE2E.Message{AudioMessage: &waE2E.AudioMessage{URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: n, Mimetype: &o.Mime, PTT: proto.Bool(o.PTT),
			Seconds: proto.Uint32(o.Seconds), Waveform: o.Waveform, ContextInfo: ci}}
	default:
		msg = &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: n, Mimetype: &o.Mime, Caption: optStr(o.Caption),
			FileName: &o.FileName, Title: &o.FileName, JPEGThumbnail: o.Thumb, ContextInfo: ci}}
	}
	return m.send(ctx, chatID, msg)
}

func optU32(v uint32) *uint32 {
	if v == 0 {
		return nil
	}
	return proto.Uint32(v)
}

func (m *meow) SendPoll(ctx context.Context, chatID, question string, options []string, selectable int) (string, error) {
	id, err := m.send(ctx, chatID, m.cli.BuildPollCreation(question, options, selectable))
	if err == nil {
		m.polls.Store(id, options)
	}
	return id, err
}

// SendMenu sends one native-flow quick_reply button per option. Button ids are the option
// text, so a tap maps back without state. Tested live 2026-12-03: quick_reply renders on the
// phone and Web and taps arrive; single_select, ListMessage and view-once did not load.
func (m *meow) SendMenu(ctx context.Context, chatID, style, text, title string, options []string) (string, error) {
	var buttons []*waE2E.InteractiveMessage_NativeFlowMessage_NativeFlowButton
	for _, o := range options {
		p, _ := json.Marshal(map[string]string{"display_text": o, "id": o})
		buttons = append(buttons, &waE2E.InteractiveMessage_NativeFlowMessage_NativeFlowButton{
			Name: proto.String("quick_reply"), ButtonParamsJSON: proto.String(string(p))})
	}
	var header *waE2E.InteractiveMessage_Header
	if title != "" {
		header = &waE2E.InteractiveMessage_Header{Title: proto.String(title), HasMediaAttachment: proto.Bool(false)}
	}
	msg := &waE2E.Message{InteractiveMessage: &waE2E.InteractiveMessage{
		Header: header,
		Body:   &waE2E.InteractiveMessage_Body{Text: proto.String(orDefault(text, orDefault(title, "👇")))},
		InteractiveMessage: &waE2E.InteractiveMessage_NativeFlowMessage_{NativeFlowMessage: &waE2E.InteractiveMessage_NativeFlowMessage{
			Buttons: buttons, MessageParamsJSON: proto.String("{}"), MessageVersion: proto.Int32(1)}}}}
	// <biz> shape from whatsmeow PR #1235 (measured to render; the bare node gets ack 479).
	decision := make([]byte, 20)
	_, _ = rand.Read(decision)
	biz := []waBinary.Node{{Tag: "biz",
		Attrs: waBinary.Attrs{"actual_actors": "2", "host_storage": "2", "privacy_mode_ts": strconv.FormatInt(time.Now().Unix(), 10)},
		Content: []waBinary.Node{
			{Tag: "interactive", Attrs: waBinary.Attrs{"type": "native_flow", "v": "1"},
				Content: []waBinary.Node{{Tag: "native_flow", Attrs: waBinary.Attrs{"v": "9", "name": "mixed"}}}},
			{Tag: "quality_control", Attrs: waBinary.Attrs{"decision_id": hex.EncodeToString(decision), "source_type": "third_party"},
				Content: []waBinary.Node{{Tag: "decision_source", Attrs: waBinary.Attrs{"value": "df"}}}},
		}}}
	return m.send(ctx, chatID, msg, whatsmeow.SendRequestExtra{AdditionalNodes: &biz})
}

func (m *meow) SendLocation(ctx context.Context, chatID string, lat, lng float64, name, address string) (string, error) {
	return m.send(ctx, chatID, &waE2E.Message{LocationMessage: &waE2E.LocationMessage{
		DegreesLatitude: proto.Float64(lat), DegreesLongitude: proto.Float64(lng), Name: optStr(name), Address: optStr(address)}})
}

func (m *meow) Edit(ctx context.Context, chatID, messageID, text string) error {
	to, err := parseChat(chatID)
	if err != nil {
		return err
	}
	_, err = m.cli.SendMessage(ctx, to, m.cli.BuildEdit(to, messageID, &waE2E.Message{Conversation: proto.String(text)}))
	return err
}

func (m *meow) React(ctx context.Context, chatID, messageID, sender, emoji string) error {
	to, err := parseChat(chatID)
	if err != nil {
		return err
	}
	from := types.EmptyJID
	if sender != "" {
		if from, err = parseChat(sender); err != nil {
			return err
		}
	}
	_, err = m.cli.SendMessage(ctx, to, m.cli.BuildReaction(to, from, messageID, emoji))
	return err
}

func (m *meow) Revoke(ctx context.Context, chatID, messageID string) error {
	to, err := parseChat(chatID)
	if err != nil {
		return err
	}
	_, err = m.cli.SendMessage(ctx, to, m.cli.BuildRevoke(to, types.EmptyJID, messageID))
	return err
}

func (m *meow) SendContact(ctx context.Context, chatID, name, phone string) (string, error) {
	return m.send(ctx, chatID, &waE2E.Message{ContactMessage: &waE2E.ContactMessage{
		DisplayName: proto.String(name), Vcard: proto.String(vcard(name, phone))}})
}

func (m *meow) GroupInfo(ctx context.Context, chatID string) (string, []string, error) {
	j, err := parseChat(chatID)
	if err != nil {
		return "", nil, err
	}
	g, err := m.cli.GetGroupInfo(ctx, j)
	if err != nil {
		return "", nil, err
	}
	ids := []string{}
	for _, p := range g.Participants {
		ids = append(ids, p.JID.String())
	}
	return g.Name, ids, nil
}

func (m *meow) CreateLabel(ctx context.Context, id, name string, color int32) error {
	return m.cli.SendAppState(ctx, appstate.BuildLabelEdit(id, name, color, false))
}

func (m *meow) LabelChat(ctx context.Context, chatID, labelID string, on bool) error {
	j, err := parseChat(chatID)
	if err != nil {
		return err
	}
	return m.cli.SendAppState(ctx, appstate.BuildLabelChat(j, labelID, on))
}

// pollVote decrypts an inbound vote and maps the option hashes back to names for polls this
// engine sent. ponytail: the id->options map is in memory; votes on polls sent before a restart
// come back as hex hashes.
func (m *meow) pollVote(ctx context.Context, v *events.Message) (pollID string, selected []string, err error) {
	vote, err := m.cli.DecryptPollVote(ctx, v)
	if err != nil {
		return "", nil, err
	}
	pollID = v.Message.GetPollUpdateMessage().GetPollCreationMessageKey().GetID()
	names := map[string]string{}
	if opts, ok := m.polls.Load(pollID); ok {
		for _, o := range opts.([]string) {
			h := sha256.Sum256([]byte(o))
			names[string(h[:])] = o
		}
	}
	for _, h := range vote.GetSelectedOptions() {
		if n, ok := names[string(h)]; ok {
			selected = append(selected, n)
		} else {
			selected = append(selected, hex.EncodeToString(h))
		}
	}
	return pollID, selected, nil
}

func (m *meow) Typing(ctx context.Context, chatID string) error {
	to, err := parseChat(chatID)
	if err != nil {
		return err
	}
	return m.cli.SendChatPresence(ctx, to, types.ChatPresenceComposing, types.ChatPresenceMediaText)
}

func (m *meow) MarkRead(ctx context.Context, k ReceiptKey) error {
	chat, err := parseChat(k.RemoteJid)
	if err != nil {
		return err
	}
	sender := chat
	if k.Participant != "" {
		if p, err := parseChat(k.Participant); err == nil {
			sender = p
		}
	}
	return m.cli.MarkRead(ctx, []types.MessageID{k.ID}, time.Now(), chat, sender)
}

func (m *meow) OnWhatsApp(ctx context.Context, phones []string) (map[string]OnWA, error) {
	q := make([]string, len(phones))
	for i, p := range phones {
		q[i] = "+" + p
	}
	res, err := m.cli.IsOnWhatsApp(ctx, q)
	if err != nil {
		return nil, err
	}
	out := map[string]OnWA{}
	for _, r := range res {
		num := digits(r.Query)
		o := OnWA{Exists: r.IsIn}
		if !r.JID.IsEmpty() {
			s := r.JID.String()
			o.JID = &s
		}
		out[num] = o
	}
	return out, nil
}

// idRing is a small bounded set of recent message ids (outbound_ids.js in the Node bridge).
type idRing struct {
	ch  chan string
	set map[string]bool
	mu  chan struct{}
}

func newIDRing(n int) *idRing {
	return &idRing{ch: make(chan string, n), set: map[string]bool{}, mu: make(chan struct{}, 1)}
}

func (r *idRing) Add(id string) {
	r.mu <- struct{}{}
	defer func() { <-r.mu }()
	if len(r.ch) == cap(r.ch) {
		delete(r.set, <-r.ch)
	}
	r.ch <- id
	r.set[id] = true
}

func (r *idRing) Has(id string) bool {
	r.mu <- struct{}{}
	defer func() { <-r.mu }()
	return r.set[id]
}

func bareUser(id string) string {
	return strings.SplitN(normalizeID(id), "@", 2)[0]
}
