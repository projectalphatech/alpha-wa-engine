package main

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWaveform(t *testing.T) {
	pcm := make([]byte, 2*16000) // 2 s at 8 kHz: quiet first half, loud second half
	for i := range 16000 {
		v := int16(1000)
		if i >= 8000 {
			v = -20000
		}
		pcm[2*i], pcm[2*i+1] = byte(uint16(v)), byte(uint16(v)>>8)
	}
	secs, wave := waveform(pcm, 8000)
	if secs != 2 || len(wave) != 64 || wave[0] != 5 || wave[63] != 100 {
		t.Fatalf("secs %d wave %v", secs, wave)
	}
	if s, w := waveform(nil, 8000); s != 0 || w != nil {
		t.Fatal("empty audio")
	}
}

func TestVoiceNoteFromMP3(t *testing.T) {
	if _, err := exec.LookPath(ffmpegPath); err != nil {
		t.Skip("no ffmpeg")
	}
	mp3 := filepath.Join(t.TempDir(), "v.mp3")
	if b, err := exec.Command(ffmpegPath, "-f", "lavfi", "-i", "sine=frequency=440:duration=3", mp3).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot make a test file: %s", b)
	}
	o, err := prepareMedia(mp3, mediaOpts{Type: "audio"})
	if err != nil || !o.PTT || o.Mime != "audio/ogg; codecs=opus" || o.Seconds != 3 || len(o.Waveform) != 64 {
		t.Fatalf("%v ptt=%v mime=%q secs=%d wave=%d", err, o.PTT, o.Mime, o.Seconds, len(o.Waveform))
	}
}
