package main

// Media, poll, location, edit, chat info and label routes. Request/response JSON and
// status codes copy bridge/bridge.js so Hermes and the NORA scripts work unchanged.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (s *Server) edit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChatID    string `json:"chatId"`
		MessageID string `json:"messageId"`
		Message   string `json:"message"`
	}
	ok := readBody(r, &body)
	if !s.connected(w, "Not connected to WhatsApp") {
		return
	}
	if !ok || body.ChatID == "" || body.MessageID == "" || body.Message == "" {
		writeJSON(w, 400, map[string]any{"error": "chatId, messageId, and message are required"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.sendTimeout)
	defer cancel()
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	chunks := splitMessage(body.Message, s.maxLen)
	if err := s.wa.Edit(ctx, body.ChatID, body.MessageID, chunks[0]); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	ids := []string{} // like bridge.js: only the extra chunks sent as new messages
	for i, c := range chunks[1:] {
		id, err := s.wa.SendText(ctx, body.ChatID, c, "")
		if err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		ids = append(ids, id)
		if i < len(chunks)-2 {
			time.Sleep(s.chunkDelay)
		}
	}
	writeJSON(w, 200, map[string]any{"success": true, "messageIds": ids})
}

// inferMediaType copies bridge_helpers.js inferMediaType.
func inferMediaType(ext string) string {
	switch ext {
	case "jpg", "jpeg", "png", "webp", "gif":
		return "image"
	case "mp4", "mov", "avi", "mkv", "3gp":
		return "video"
	case "ogg", "opus", "mp3", "wav", "m4a":
		return "audio"
	}
	return "document"
}

var ffmpegPath = "ffmpeg"

// ffmpeg converts in to a temp file with the given args and returns its bytes.
func ffmpeg(in, outExt string, args ...string) ([]byte, error) {
	b, _, err := ffmpegRun(30*time.Second, in, outExt, args...)
	return b, err
}

// ffmpegRun is ffmpeg with a timeout that also returns stderr (probe reads it even on failure).
func ffmpegRun(timeout time.Duration, in, outExt string, args ...string) ([]byte, string, error) {
	rnd := make([]byte, 6)
	_, _ = rand.Read(rnd)
	out := filepath.Join(os.TempDir(), "alpha_wa_"+hex.EncodeToString(rnd)+outExt)
	defer os.Remove(out)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	full := append(append([]string{"-y", "-i", in}, args...), out)
	b, err := exec.CommandContext(ctx, ffmpegPath, full...).CombinedOutput()
	if err != nil {
		return nil, string(b), fmt.Errorf("%v: %s", err, lastLine(string(b)))
	}
	data, err := os.ReadFile(out)
	return data, string(b), err
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}

func mimeFor(ext, fallback string) string {
	if m := mime.TypeByExtension("." + ext); m != "" {
		return m
	}
	return fallback
}

var errNotMedia = errors.New("file content is text, not media")

// mediaOpts are the /send-media fields that shape the message.
type mediaOpts struct {
	Type, Caption, FileName, ReplyTo string
	Voice                            *bool // audio: nil/true = voice note (bridge.js default), false = music file
	Untrusted                        bool  // bytes came from a url/base64, not a host file
}

// Audio formats WhatsApp plays as a file; others are converted to mp3.
var playableAudio = map[string]string{"mp3": "audio/mpeg", "m4a": "audio/mp4", "aac": "audio/aac", "ogg": "audio/ogg", "opus": "audio/ogg", "amr": "audio/amr"}

// prepareMedia reads the file and builds the payload the way bridge.js /send-media does
// (gif -> mp4 with gifPlayback, audio -> ogg/opus voice note), plus what the phone app adds:
// previews, size, H.264 video, shrunk images, size limits.
func prepareMedia(path string, opt mediaOpts) (OutMedia, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return OutMedia{}, err
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	kind := opt.Type
	voice := opt.Voice == nil || *opt.Voice
	if kind == "voice" {
		kind, voice = "audio", true
	}
	if kind == "" {
		kind = inferMediaType(ext)
	}
	// ffmpeg picks the format from content, and a text playlist (HLS, ffconcat) can make it read
	// host files. Media is never text, so refuse text from a url/base64 before ffmpeg sees it.
	if opt.Untrusted && (kind == "video" || kind == "audio" || kind == "sticker" || ext == "gif") &&
		strings.HasPrefix(http.DetectContentType(data), "text/") {
		return OutMedia{}, errNotMedia
	}
	caption := opt.Caption
	o := OutMedia{Data: data, Kind: kind, Caption: caption, ReplyTo: opt.ReplyTo}
	switch kind {
	case "image":
		o.Mime = mimeFor(ext, "image/jpeg")
		if ext == "gif" {
			if mp4, err := ffmpeg(path, ".mp4", "-movflags", "faststart", "-pix_fmt", "yuv420p",
				"-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2"); err == nil {
				o = OutMedia{Data: mp4, Kind: "video", Mime: "video/mp4", Caption: caption, GIF: true, ReplyTo: opt.ReplyTo}
				mi := probe(path)
				o.Thumb, o.Width, o.Height, o.Seconds = mi.thumb, mi.w, mi.h, mi.secs
			} else {
				log.Printf("gif conversion failed, sending as image/gif: %v", err)
			}
			break
		}
		var m string
		o.Data, o.Thumb, o.Width, o.Height, m = fitImage(data)
		o.Mime = orDefault(m, o.Mime)
	case "sticker":
		o.Caption, o.Mime = "", "image/webp"
		if ext != "webp" {
			webp, err := ffmpeg(path, ".webp", "-vf",
				"scale=512:512:force_original_aspect_ratio=decrease,format=rgba,pad=512:512:-1:-1:color=0x00000000",
				"-frames:v", "1", "-c:v", "libwebp")
			if err != nil {
				return OutMedia{}, fmt.Errorf("sticker needs ffmpeg with libwebp: %v", err)
			}
			o.Data = webp
		}
	case "video":
		o.Mime = mimeFor(ext, "video/mp4")
		mi := probe(path)
		o.Thumb, o.Width, o.Height, o.Seconds = mi.thumb, mi.w, mi.h, mi.secs
		// iPhones only play H.264 mp4: re-encode mkv/avi/mov and HEVC.
		if ext != "mp4" || (mi.videoCodec != "" && mi.videoCodec != "h264") {
			if mp4, _, err := ffmpegRun(120*time.Second, path, ".mp4", "-c:v", "libx264", "-preset", "veryfast", "-crf", "28",
				"-pix_fmt", "yuv420p", "-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2", "-c:a", "aac", "-movflags", "faststart"); err == nil {
				o.Data, o.Mime = mp4, "video/mp4"
			} else {
				log.Printf("video re-encode failed, sending original: %v", err)
			}
		}
	case "audio":
		o.Caption = ""
		if !voice {
			o.Mime = playableAudio[ext]
			if o.Mime == "" {
				if mp3, err := ffmpeg(path, ".mp3", "-c:a", "libmp3lame", "-b:a", "128k"); err == nil {
					o.Data, o.Mime = mp3, "audio/mpeg"
				} else {
					o.Mime = mimeFor(ext, "audio/mpeg")
					log.Printf("audio conversion failed, sending original: %v", err)
				}
			}
			o.Seconds = probe(path).secs
			break
		}
		if ext != "ogg" && ext != "opus" {
			if ogg, err := ffmpeg(path, ".ogg", "-ar", "48000", "-ac", "1", "-c:a", "libopus"); err == nil {
				o.Data, ext = ogg, "ogg"
			} else {
				log.Printf("ffmpeg conversion failed, sending original audio: %v", err)
			}
		}
		o.Mime, o.PTT = "audio/mpeg", false
		if ext == "ogg" || ext == "opus" {
			o.Mime, o.PTT = "audio/ogg; codecs=opus", true
			// Length and bars for the voice-note bubble; without them the phone shows 0:00 and a flat line.
			if pcm, err := ffmpeg(path, ".raw", "-f", "s16le", "-ac", "1", "-ar", "8000"); err == nil {
				o.Seconds, o.Waveform = waveform(pcm, 8000)
			} else {
				log.Printf("voice-note waveform skipped: %v", err)
			}
		}
	default:
		o.Kind = "document"
		o.Mime = mimeFor(ext, "application/octet-stream")
		o.FileName = orDefault(opt.FileName, filepath.Base(path))
	}
	if limit := mediaLimit[o.Kind]; len(o.Data) > limit {
		return OutMedia{}, tooBigErr{o.Kind, len(o.Data), limit}
	}
	return o, nil
}

// waveform turns mono s16le PCM into the 64 bars (0-100, loudest = 100) WhatsApp draws.
func waveform(pcm []byte, rate int) (uint32, []byte) {
	n := len(pcm) / 2
	if n == 0 {
		return 0, nil
	}
	peaks := make([]int, 64)
	top := 1
	for i := range n {
		v := int(int16(uint16(pcm[2*i]) | uint16(pcm[2*i+1])<<8))
		b := i * 64 / n
		peaks[b] = max(peaks[b], v, -v)
		top = max(top, peaks[b])
	}
	wave := make([]byte, 64)
	for i, p := range peaks {
		wave[i] = byte(p * 100 / top)
	}
	return uint32((n + rate - 1) / rate), wave
}

func (s *Server) sendMedia(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChatID    string `json:"chatId"`
		FilePath  string `json:"filePath"`
		URL       string `json:"url"`
		Base64    string `json:"base64"`
		MediaType string `json:"mediaType"`
		Caption   string `json:"caption"`
		FileName  string `json:"fileName"`
		ReplyTo   string `json:"replyTo"`
		Voice     *bool  `json:"voice"`
	}
	ok := readBody(r, &body)
	if s.optedOut(w, body.ChatID) {
		return
	}
	if isMeta(body.ChatID) {
		writeJSON(w, 400, map[string]any{"success": false, "error": "media not supported on Instagram/Messenger yet"})
		return
	}
	if !s.connected(w, "Not connected to WhatsApp") {
		return
	}
	sources := 0
	for _, v := range []string{body.FilePath, body.URL, body.Base64} {
		if v != "" {
			sources++
		}
	}
	if !ok || body.ChatID == "" || sources != 1 {
		writeJSON(w, 400, map[string]any{"error": "chatId and one of filePath, url or base64 are required"})
		return
	}
	path := body.FilePath
	if path == "" {
		p, name, err := fetchMedia(r.Context(), body.URL, body.Base64, body.FileName)
		if err != nil {
			writeJSON(w, 400, map[string]any{"error": err.Error()})
			return
		}
		defer os.Remove(p)
		path, body.FileName = p, name
	} else if _, err := os.Stat(path); err != nil {
		writeJSON(w, 404, map[string]any{"error": "File not found: " + path})
		return
	}
	m, err := prepareMedia(path, mediaOpts{Type: body.MediaType, Caption: body.Caption, FileName: body.FileName,
		ReplyTo: body.ReplyTo, Voice: body.Voice, Untrusted: body.FilePath == ""})
	if err != nil {
		code := 500
		if errors.As(err, new(tooBigErr)) {
			code = 413
		} else if errors.Is(err, errNotMedia) {
			code = 400
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	if s.guarded(w, r, body.ChatID) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.sendTimeout)
	defer cancel()
	// Upload before taking the lock, so one big file doesn't hold up every other send.
	if err := s.wa.UploadMedia(ctx, &m); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	id, err := s.wa.SendMedia(ctx, body.ChatID, m)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"success": true, "messageId": id})
}

// pollArgs copies bridge_helpers.js buildPollPayload validation.
func pollArgs(question string, options []any, selectable any) (string, []string, int, error) {
	q := strings.TrimSpace(question)
	opts := []string{}
	for _, o := range options {
		if t := strings.TrimSpace(fmt.Sprint(orNil(o))); t != "" {
			opts = append(opts, t)
		}
	}
	switch {
	case q == "":
		return "", nil, 0, errors.New("question is required")
	case len(opts) < 2:
		return "", nil, 0, errors.New("at least two poll options are required")
	case len(opts) > 12:
		return "", nil, 0, errors.New("at most 12 poll options are supported")
	}
	n, _ := num(selectable)
	count := max(1, min(int(n), len(opts)))
	return q, opts, count, nil
}

func orNil(v any) any {
	if v == nil {
		return ""
	}
	return v
}

// num reads a JSON number or numeric string, like JS Number().
func num(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	}
	return math.NaN(), false
}

func (s *Server) sendPoll(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChatID          string `json:"chatId"`
		Question        string `json:"question"`
		Options         []any  `json:"options"`
		SelectableCount any    `json:"selectableCount"`
	}
	ok := readBody(r, &body)
	if s.optedOut(w, body.ChatID) {
		return
	}
	if !s.connected(w, "Not connected to WhatsApp") {
		return
	}
	if !ok || body.ChatID == "" || body.Question == "" || body.Options == nil {
		writeJSON(w, 400, map[string]any{"error": "chatId, question, and options are required"})
		return
	}
	q, opts, n, err := pollArgs(body.Question, body.Options, body.SelectableCount)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	if s.guarded(w, r, body.ChatID) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.sendTimeout)
	defer cancel()
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	id, err := s.wa.SendPoll(ctx, body.ChatID, q, opts, n)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"success": true, "messageId": id})
}

func (s *Server) sendLocation(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChatID    string `json:"chatId"`
		Latitude  any    `json:"latitude"`
		Longitude any    `json:"longitude"`
		Name      string `json:"name"`
		Address   string `json:"address"`
	}
	ok := readBody(r, &body)
	if s.optedOut(w, body.ChatID) {
		return
	}
	if !s.connected(w, "Not connected to WhatsApp") {
		return
	}
	if !ok || body.ChatID == "" || body.Latitude == nil || body.Longitude == nil {
		writeJSON(w, 400, map[string]any{"error": "chatId, latitude, and longitude are required"})
		return
	}
	lat, ok1 := num(body.Latitude)
	lng, ok2 := num(body.Longitude)
	if !ok1 || !ok2 || math.IsNaN(lat) || math.IsNaN(lng) || math.IsInf(lat, 0) || math.IsInf(lng, 0) {
		writeJSON(w, 400, map[string]any{"error": "latitude and longitude must be numbers"})
		return
	}
	if lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		writeJSON(w, 400, map[string]any{"error": "latitude/longitude out of range"})
		return
	}
	if s.guarded(w, r, body.ChatID) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.sendTimeout)
	defer cancel()
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	id, err := s.wa.SendLocation(ctx, body.ChatID, lat, lng, body.Name, body.Address)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"success": true, "messageId": id})
}

func (s *Server) chatInfo(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	isGroup := strings.HasSuffix(id, "@g.us")
	if isGroup && s.wa.State() == "connected" {
		if name, parts, err := s.wa.GroupInfo(r.Context(), id); err == nil {
			writeJSON(w, 200, map[string]any{"name": name, "isGroup": true, "participants": parts})
			return
		}
	}
	writeJSON(w, 200, map[string]any{"name": strings.SplitN(id, "@", 2)[0], "isGroup": isGroup, "participants": []string{}})
}

// NORA chat labels: fixed ids and colors, same as bridge.js NORA_LABELS.
var noraLabels = map[string]struct {
	id    string
	color int32
}{"LEAD": {"101", 1}, "PROSPECT": {"102", 3}, "CLIENT": {"103", 5}, "LOST": {"104", 0}, "Needs Owner": {"105", 2}, "CALL NEEDED": {"106", 4}}

type labelState struct {
	Created map[string]string `json:"created"`
	Seen    map[string]any    `json:"seen"`
}

func (s *Server) loadLabels() labelState {
	st := labelState{Created: map[string]string{}, Seen: map[string]any{}}
	if b, err := os.ReadFile(s.labelsFile); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st.Created == nil {
		st.Created = map[string]string{}
	}
	if st.Seen == nil {
		st.Seen = map[string]any{}
	}
	return st
}

func (s *Server) labels(w http.ResponseWriter, r *http.Request) {
	s.labelMu.Lock()
	st := s.loadLabels()
	s.labelMu.Unlock()
	writeJSON(w, 200, map[string]any{"enabled": s.labelsOn, "created": st.Created, "seen": st.Seen})
}

func (s *Server) label(w http.ResponseWriter, r *http.Request) {
	if !s.labelsOn {
		writeJSON(w, 403, map[string]any{"error": "labels off (WHATSAPP_LABELS!=1)"})
		return
	}
	if !s.connected(w, "Not connected") {
		return
	}
	var body struct {
		ChatID string   `json:"chatId"`
		Add    string   `json:"add"`
		Remove []string `json:"remove"`
	}
	if !readBody(r, &body) || body.ChatID == "" {
		writeJSON(w, 400, map[string]any{"error": "chatId required"})
		return
	}
	s.labelMu.Lock()
	defer s.labelMu.Unlock()
	st := s.loadLabels()
	err := func() error {
		for _, n := range body.Remove {
			if id := st.Created[n]; n != body.Add && id != "" {
				if err := s.wa.LabelChat(r.Context(), body.ChatID, id, false); err != nil {
					return err
				}
			}
		}
		if body.Add == "" {
			return nil
		}
		def, ok := noraLabels[body.Add]
		if !ok {
			return fmt.Errorf("unknown label %s", body.Add)
		}
		if st.Created[body.Add] == "" {
			if err := s.wa.CreateLabel(r.Context(), def.id, body.Add, def.color); err != nil {
				return err
			}
			st.Created[body.Add] = def.id
			if b, err := json.MarshalIndent(st, "", " "); err == nil {
				_ = os.WriteFile(s.labelsFile, b, 0o600)
			}
		}
		return s.wa.LabelChat(r.Context(), body.ChatID, def.id, true)
	}()
	if err != nil {
		log.Printf("label failed: %v", err)
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"success": true})
}
