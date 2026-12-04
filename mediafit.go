package main

// Fit outgoing media to what WhatsApp shows well (the way the phone app and the Cloud API
// servers do it): a small preview, width/height/length, H.264 video, images <= 1600 px,
// size limits. Also fetches media from a URL or base64 instead of a host file.

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Per-kind caps after conversion. Cloud API caps are lower (5/16/16/100 MB); linked devices
// take more, and the phone app sends videos well over 16 MB.
var mediaLimit = map[string]int{"image": 5 << 20, "video": 64 << 20, "audio": 64 << 20, "document": 100 << 20, "sticker": 500 << 10}

type tooBigErr struct {
	kind         string
	size, maxLen int
}

func (e tooBigErr) Error() string {
	msg := fmt.Sprintf("file too large for WhatsApp %s (%.1f MB > %.1f MB)", e.kind, float64(e.size)/(1<<20), float64(e.maxLen)/(1<<20))
	if e.kind != "document" {
		msg += "; send as document"
	}
	return msg
}

const (
	imageMaxSide   = 1600
	imageMaxPixels = 40_000_000
)

// fitImage returns the image to send (shrunk to a JPEG when over 5 MB or 1600 px), its
// preview and its size. An image Go can't decode goes as is, without a preview.
func fitImage(data []byte) (out, thumb []byte, w, h uint32, mimeOut string) {
	// A tiny file can claim 50000x50000 px; decoding it would eat GBs and take down every number.
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil || cfg.Width*cfg.Height > imageMaxPixels {
		return data, nil, 0, 0, ""
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data, nil, 0, 0, ""
	}
	b := src.Bounds()
	out = data
	if len(data) > mediaLimit["image"] || max(b.Dx(), b.Dy()) > imageMaxSide {
		out, mimeOut = scaleJPEG(src, imageMaxSide, 80), "image/jpeg"
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(out)); err == nil {
			b = image.Rect(0, 0, cfg.Width, cfg.Height)
		}
	}
	return out, scaleJPEG(src, 100, 60), uint32(b.Dx()), uint32(b.Dy()), mimeOut
}

// scaleJPEG fits src in maxSide px on a white background (transparent PNGs stay readable).
func scaleJPEG(src image.Image, maxSide, quality int) []byte {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if m := max(w, h); m > maxSide {
		w, h = w*maxSide/m, h*maxSide/m
	}
	dst := image.NewRGBA(image.Rect(0, 0, max(w, 1), max(h, 1)))
	xdraw.Draw(dst, dst.Bounds(), image.White, image.Point{}, xdraw.Src)
	xdraw.BiLinear.Scale(dst, dst.Bounds(), src, b, xdraw.Over, nil)
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality})
	return buf.Bytes()
}

type mediaInfo struct {
	thumb      []byte
	w, h, secs uint32
	videoCodec string
}

var (
	probeDur   = regexp.MustCompile(`Duration: (\d+):(\d+):(\d+(?:\.\d+)?)`)
	probeVideo = regexp.MustCompile(`Video: (\w+)[^\n]*?, (\d{2,5})x(\d{2,5})`)
)

// parseProbe reads length, size and video codec from ffmpeg -i stderr.
func parseProbe(stderr string) (mi mediaInfo) {
	if m := probeDur.FindStringSubmatch(stderr); m != nil {
		hh, _ := strconv.Atoi(m[1])
		mm, _ := strconv.Atoi(m[2])
		ss, _ := strconv.ParseFloat(m[3], 64)
		mi.secs = uint32(float64(hh*3600+mm*60) + ss + 0.5)
	}
	if m := probeVideo.FindStringSubmatch(stderr); m != nil {
		w, _ := strconv.Atoi(m[2])
		h, _ := strconv.Atoi(m[3])
		mi.videoCodec, mi.w, mi.h = m[1], uint32(w), uint32(h)
	}
	return mi
}

// probe runs ffmpeg once for a 100 px preview frame plus length/size/codec. Best effort:
// audio-only files still give a length.
func probe(path string) mediaInfo {
	thumb, stderr, err := ffmpegRun(30*time.Second, path, ".jpg", "-frames:v", "1", "-vf", "scale=100:-2", "-q:v", "5")
	mi := parseProbe(stderr)
	if err == nil {
		mi.thumb = thumb
		// ffmpeg rotates the frame for phone videos but stderr gives the stored size: follow the frame.
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(thumb)); err == nil && (cfg.Height > cfg.Width) != (mi.h > mi.w) && mi.w != mi.h {
			mi.w, mi.h = mi.h, mi.w
		}
	}
	return mi
}

const mediaFetchMax = 100 << 20

// mediaDialCheck refuses private addresses so a url can't reach the engine or the VPS LAN.
var mediaDialCheck = publicAddr // cgnat lives in linkcard.go

func publicAddr(addr string) error {
	host, _, _ := net.SplitHostPort(addr)
	ip := net.ParseIP(host)
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() || cgnat.Contains(ip) {
		return fmt.Errorf("url points to a blocked address %s", host)
	}
	return nil
}

var mediaClient = &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{
	DialContext: (&net.Dialer{Timeout: 10 * time.Second, Control: func(_, addr string, _ syscall.RawConn) error {
		return mediaDialCheck(addr)
	}}).DialContext,
}}

// fetchMedia saves url or base64 media (optionally a data: URI) to a temp file. name is the
// file name to show for documents (from fileName or the url), "" when unknown.
func fetchMedia(ctx context.Context, rawURL, b64, fileName string) (path, name string, err error) {
	var data []byte
	ctype := ""
	if b64 != "" {
		if head, rest, ok := strings.Cut(b64, ","); ok && strings.HasPrefix(head, "data:") {
			ctype, b64 = strings.TrimSuffix(strings.TrimPrefix(head, "data:"), ";base64"), rest
		}
		if data, err = base64.StdEncoding.DecodeString(strings.TrimSpace(b64)); err != nil {
			return "", "", fmt.Errorf("bad base64: %v", err)
		}
	} else {
		u, perr := url.Parse(rawURL)
		if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", "", errors.New("url must be http(s)://...")
		}
		if base := pathpkg.Base(u.Path); base != "/" && base != "." {
			name = base
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		resp, derr := mediaClient.Do(req)
		if derr != nil {
			return "", "", fmt.Errorf("download failed: %v", derr)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return "", "", fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
		}
		if data, err = io.ReadAll(io.LimitReader(resp.Body, mediaFetchMax+1)); err != nil {
			return "", "", fmt.Errorf("download failed: %v", err)
		}
		if len(data) > mediaFetchMax {
			return "", "", fmt.Errorf("download larger than %d MB", mediaFetchMax>>20)
		}
		ctype = resp.Header.Get("Content-Type")
	}
	name = orDefault(fileName, name)
	ext := filepath.Ext(name)
	if ext == "" {
		mt, _, _ := mime.ParseMediaType(ctype)
		if mt == "" || mt == "application/octet-stream" || mt == "text/plain" {
			mt, _, _ = mime.ParseMediaType(http.DetectContentType(data))
		}
		ext = extFor(mt, "") // known types first: mime.ExtensionsByType sorts .jfif before .jpg
		if exts, _ := mime.ExtensionsByType(mt); ext == "" && len(exts) > 0 {
			ext = exts[0]
		}
	}
	f, err := os.CreateTemp("", "alpha_wa_in_*"+ext)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		os.Remove(f.Name())
		return "", "", err
	}
	return f.Name(), name, nil
}
