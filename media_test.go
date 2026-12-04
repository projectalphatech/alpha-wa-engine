package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mediaServer(t *testing.T) (*Server, *fakeWA, http.Handler) {
	wa := &fakeWA{state: "connected"}
	s := &Server{wa: wa, inbox: newTestInbox(t), maxLen: 100, sendTimeout: time.Second, start: time.Now()}
	wa.lock = &s.sendMu
	return s, wa, s.routes()
}

func sendMediaBody(t *testing.T, h http.Handler, body map[string]any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	return call(t, h, "POST", "/send-media", string(b))
}

func pngBytes(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := range w {
		img.Set(x, x%h, color.RGBA{200, 10, 10, 255})
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

func TestParseProbe(t *testing.T) {
	stderr := `Input #0, mov,mp4,m4a,3gp,3g2,mj2, from 'a.mov':
  Duration: 00:01:02.60, start: 0.000000, bitrate: 900 kb/s
  Stream #0:0[0x1](und): Video: hevc (Main) (hvc1 / 0x31637668), yuv420p(tv, bt709), 1920x1080, 800 kb/s, 30 fps
  Stream #0:1[0x2](und): Audio: aac (LC) (mp4a / 0x6134706D), 44100 Hz, stereo`
	mi := parseProbe(stderr)
	if mi.secs != 63 || mi.w != 1920 || mi.h != 1080 || mi.videoCodec != "hevc" {
		t.Fatalf("%+v", mi)
	}
	if mi := parseProbe("  Duration: 00:00:03.00, start: 0\n  Stream #0:0: Audio: mp3"); mi.secs != 3 || mi.videoCodec != "" {
		t.Fatalf("audio %+v", mi)
	}
}

func TestMediaBase64ImageFitReply(t *testing.T) {
	_, wa, h := mediaServer(t)
	// A 2000 px PNG is shrunk to a 1600 px JPEG with a preview; replyTo is kept; upload ran outside the lock.
	b64 := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes(2000, 1000))
	code, out := sendMediaBody(t, h, map[string]any{"chatId": "1@s.whatsapp.net", "base64": b64, "caption": "hi", "replyTo": "Q1"})
	if code != 200 || len(wa.media) != 1 || wa.uploads != 1 {
		t.Fatalf("%d %v uploads=%d", code, out, wa.uploads)
	}
	m := wa.media[0]
	if m.Kind != "image" || m.Mime != "image/jpeg" || m.Width != 1600 || m.Height != 800 || len(m.Thumb) == 0 || m.ReplyTo != "Q1" || m.Caption != "hi" {
		t.Fatalf("image %s %s %dx%d thumb=%d reply=%q", m.Kind, m.Mime, m.Width, m.Height, len(m.Thumb), m.ReplyTo)
	}
	// A small PNG goes as is, still with size and preview.
	code, _ = sendMediaBody(t, h, map[string]any{"chatId": "1@s.whatsapp.net", "base64": base64.StdEncoding.EncodeToString(pngBytes(40, 20))})
	if m := wa.media[1]; code != 200 || m.Mime != "image/png" || m.Width != 40 || len(m.Thumb) == 0 {
		t.Fatalf("small png %d %s %d", code, m.Mime, m.Width)
	}
}

func TestMediaSourcesAndLimits(t *testing.T) {
	_, wa, h := mediaServer(t)
	for _, body := range []map[string]any{
		{"chatId": "1@s.whatsapp.net"},
		{"chatId": "1@s.whatsapp.net", "url": "https://x/a.jpg", "base64": "AA=="},
	} {
		if code, _ := sendMediaBody(t, h, body); code != 400 {
			t.Fatalf("sources %v = %d", body, code)
		}
	}
	if code, out := sendMediaBody(t, h, map[string]any{"chatId": "1@s.whatsapp.net", "url": "http://127.0.0.1:1/a.jpg"}); code != 400 ||
		!strings.Contains(out["error"].(string), "blocked address") {
		t.Fatalf("loopback url %d %v", code, out)
	}
	// A playlist dressed as a video never reaches ffmpeg.
	m3u := base64.StdEncoding.EncodeToString([]byte("#EXTM3U\n#EXTINF:1,\n/etc/passwd\n"))
	if code, out := sendMediaBody(t, h, map[string]any{"chatId": "1@s.whatsapp.net", "base64": m3u, "fileName": "x.mp4"}); code != 400 {
		t.Fatalf("playlist %d %v", code, out)
	}
	// An image that claims 20000x20000 px is not decoded (sent as is, no preview).
	var hdr bytes.Buffer
	png.Encode(&hdr, image.NewGray(image.Rect(0, 0, 1, 1)))
	bomb := hdr.Bytes()
	bomb[16], bomb[17], bomb[18], bomb[19] = 0, 0, 0x4e, 0x20 // IHDR width 20000
	bomb[20], bomb[21], bomb[22], bomb[23] = 0, 0, 0x4e, 0x20 // height 20000
	if out, thumb, w, _, _ := fitImage(bomb); !bytes.Equal(out, bomb) || thumb != nil || w != 0 {
		t.Fatal("huge image was decoded")
	}
	if publicAddr("100.100.1.1:443") == nil || publicAddr("10.0.0.1:80") == nil || publicAddr("93.184.216.34:443") != nil {
		t.Fatal("dial guard")
	}
	big := filepath.Join(t.TempDir(), "s.webp")
	os.WriteFile(big, make([]byte, 600<<10), 0o600)
	if code, out := sendMediaBody(t, h, map[string]any{"chatId": "1@s.whatsapp.net", "filePath": big, "mediaType": "sticker"}); code != 413 {
		t.Fatalf("big sticker %d %v", code, out)
	}

	// url download: file name and type come from the url.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("%PDF-1.4 x")) }))
	defer srv.Close()
	old := mediaDialCheck
	mediaDialCheck = func(string) error { return nil }
	defer func() { mediaDialCheck = old }()
	code, out := sendMediaBody(t, h, map[string]any{"chatId": "1@s.whatsapp.net", "url": srv.URL + "/files/menu.pdf"})
	if m := wa.media[len(wa.media)-1]; code != 200 || m.Kind != "document" || m.FileName != "menu.pdf" || m.Mime != "application/pdf" {
		t.Fatalf("url pdf %d %v %+v", code, out, m.FileName)
	}
}

func TestVoiceVsAudioFile(t *testing.T) {
	if _, err := exec.LookPath(ffmpegPath); err != nil {
		t.Skip("no ffmpeg")
	}
	mp3 := filepath.Join(t.TempDir(), "song.mp3")
	if b, err := exec.Command(ffmpegPath, "-f", "lavfi", "-i", "sine=frequency=440:duration=2", mp3).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot make a test file: %s", b)
	}
	off := false
	if o, err := prepareMedia(mp3, mediaOpts{Type: "audio", Voice: &off}); err != nil || o.PTT || o.Mime != "audio/mpeg" || o.Seconds != 2 {
		t.Fatalf("music file %v ptt=%v mime=%q secs=%d", err, o.PTT, o.Mime, o.Seconds)
	}
	if o, err := prepareMedia(mp3, mediaOpts{Type: "voice"}); err != nil || o.Kind != "audio" || !o.PTT {
		t.Fatalf("voice %v kind=%s ptt=%v", err, o.Kind, o.PTT)
	}
}

func TestVideoReencodeAndPreview(t *testing.T) {
	if _, err := exec.LookPath(ffmpegPath); err != nil {
		t.Skip("no ffmpeg")
	}
	mkv := filepath.Join(t.TempDir(), "clip.mkv")
	if b, err := exec.Command(ffmpegPath, "-f", "lavfi", "-i", "testsrc=size=320x240:duration=2:rate=10", "-c:v", "mpeg4", mkv).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot make a test file: %s", b)
	}
	o, err := prepareMedia(mkv, mediaOpts{})
	if err != nil || o.Kind != "video" || o.Mime != "video/mp4" || o.Width != 320 || o.Height != 240 || o.Seconds != 2 || len(o.Thumb) == 0 {
		t.Fatalf("%v %s %s %dx%d %ds thumb=%d", err, o.Kind, o.Mime, o.Width, o.Height, o.Seconds, len(o.Thumb))
	}
	if mi := parseProbe(probeStderr(t, o.Data)); mi.videoCodec != "h264" {
		t.Fatalf("not re-encoded: %q", mi.videoCodec)
	}
}

func TestProbeRotatedVideo(t *testing.T) {
	if _, err := exec.LookPath(ffmpegPath); err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	src, rot := filepath.Join(dir, "a.mp4"), filepath.Join(dir, "r.mp4")
	if b, err := exec.Command(ffmpegPath, "-f", "lavfi", "-i", "testsrc=size=320x240:duration=1:rate=10", "-c:v", "libx264", src).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot make a test file: %s", b)
	}
	if b, err := exec.Command(ffmpegPath, "-display_rotation", "90", "-i", src, "-c", "copy", rot).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot rotate: %s", b)
	}
	if mi := probe(rot); mi.w != 240 || mi.h != 320 {
		t.Fatalf("rotated %dx%d", mi.w, mi.h)
	}
}

func probeStderr(t *testing.T, data []byte) string {
	p := filepath.Join(t.TempDir(), "out.mp4")
	os.WriteFile(p, data, 0o600)
	b, _ := exec.Command(ffmpegPath, "-i", p).CombinedOutput()
	return string(b)
}
