package main

// Link cards: a /send with a URL goes out with the page's og: title, description and a small
// thumbnail, so delivery and portfolio links show as a big preview. Opt-in: WHATSAPP_LINK_PREVIEW=1.

import (
	"bytes"
	"context"
	"errors"
	"html"
	"image"
	"image/jpeg"
	_ "image/png" // og:image is usually JPEG or PNG; others get a card without a picture
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const (
	previewTimeout = 3 * time.Second // page and image together; past it the text goes plain
	thumbMax       = 192             // px, longest side
)

var (
	urlRE    = regexp.MustCompile(`https?://[^\s<>"'*]+`)
	metaTag  = regexp.MustCompile(`(?is)<meta\s[^>]*>`)
	attrRE   = regexp.MustCompile(`(?is)(property|name|content)\s*=\s*("[^"]*"|'[^']*')`)
	titleTag = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
)

var _, cgnat, _ = net.ParseCIDR("100.64.0.0/10") // Tailscale and carrier NAT: private too

type LinkPreview struct {
	URL, Title, Description string
	Thumb                   []byte // JPEG; nil = card without a picture
}

// previewHTTP never connects to loopback, private or link-local addresses: message text is not
// trusted to point the engine at the VPS's own services.
var previewHTTP = &http.Client{Transport: &http.Transport{DialContext: (&net.Dialer{
	Timeout: previewTimeout,
	Control: func(_, address string, _ syscall.RawConn) error {
		host, _, _ := net.SplitHostPort(address)
		ip := net.ParseIP(host)
		if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast() || cgnat.Contains(ip) {
			return errors.New("address not allowed")
		}
		return nil
	},
}).DialContext}}

func firstURL(text string) string {
	return strings.TrimRight(urlRE.FindString(text), ".,!?;:)]}")
}

// fetchPreview returns nil when the page has no title or cannot be read in time.
func fetchPreview(ctx context.Context, link string) *LinkPreview {
	ctx, cancel := context.WithTimeout(ctx, previewTimeout)
	defer cancel()
	body, ok := get(ctx, link, 512<<10, "text/html")
	if !ok {
		return nil
	}
	og := map[string]string{}
	for _, tag := range metaTag.FindAllString(string(body), 200) {
		var key, val string
		for _, a := range attrRE.FindAllStringSubmatch(tag, -1) {
			v := html.UnescapeString(strings.TrimSpace(a[2][1 : len(a[2])-1]))
			if strings.EqualFold(a[1], "content") {
				val = v
			} else {
				key = strings.ToLower(v)
			}
		}
		if _, seen := og[key]; key != "" && !seen {
			og[key] = val
		}
	}
	p := &LinkPreview{URL: link, Title: orDefault(og["og:title"], og["twitter:title"]), Description: orDefault(og["og:description"], og["description"])}
	if p.Title == "" {
		if m := titleTag.FindSubmatch(body); m != nil {
			p.Title = strings.TrimSpace(html.UnescapeString(string(m[1])))
		}
	}
	if p.Title == "" {
		return nil
	}
	if img := og["og:image"]; strings.HasPrefix(img, "https://") || strings.HasPrefix(img, "http://") {
		if b, ok := get(ctx, img, 5<<20, "image/"); ok {
			p.Thumb = thumbnail(b)
		}
	}
	return p
}

func get(ctx context.Context, link string, limit int64, wantType string) ([]byte, bool) {
	req, err := http.NewRequestWithContext(ctx, "GET", link, nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; link preview)")
	res, err := previewHTTP.Do(req)
	if err != nil {
		return nil, false
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 || !strings.HasPrefix(res.Header.Get("Content-Type"), wantType) {
		return nil, false
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit))
	return b, err == nil
}

// thumbnail scales an image down (nearest neighbour, good enough at this size) to a small JPEG.
func thumbnail(b []byte) []byte {
	src, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	sb := src.Bounds()
	w, h := sb.Dx(), sb.Dy()
	if w == 0 || h == 0 {
		return nil
	}
	scale := min(1, float64(thumbMax)/float64(max(w, h)))
	tw, th := max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	for y := range th {
		for x := range tw {
			dst.Set(x, y, src.At(sb.Min.X+x*w/tw, sb.Min.Y+y*h/th))
		}
	}
	var out bytes.Buffer
	if jpeg.Encode(&out, dst, &jpeg.Options{Quality: 70}) != nil {
		return nil
	}
	return out.Bytes()
}
