package main

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"

	qrcode "github.com/skip2/go-qrcode"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

//go:embed assets/pa-logo.jpg
var paLogoJPG []byte

var (
	cardNavy = color.RGBA{0x05, 0x08, 0x0f, 0xff}
	cardGray = color.RGBA{0x9a, 0xa4, 0xb2, 0xff}
	// Regions of the 1024px logo: the whole lockup, and the A mark alone.
	logoLockup = image.Rect(60, 195, 965, 775)
	logoMark   = image.Rect(250, 205, 780, 655)
)

// writeQRCard writes the link QR as a Project Alpha card: logo on top, the code on a
// white panel with a small A badge in the middle, and how-to text under it.
func writeQRCard(code, path string) error {
	img, err := qrCard(code)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return err
	}
	// Temp file + rename: the dashboard may read qr.png while a new code is written.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".qr-*.png")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	tmp.Close()
	return os.Rename(tmp.Name(), path)
}

func qrCard(code string) (*image.RGBA, error) {
	const w, h, qrSize = 720, 960, 560
	logo, err := jpeg.Decode(bytes.NewReader(paLogoJPG))
	if err != nil {
		return nil, err
	}
	q, err := qrcode.New(code, qrcode.High) // 30% recovery: the badge covers under 2%
	if err != nil {
		return nil, err
	}
	card := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(card, card.Bounds(), &image.Uniform{cardNavy}, image.Point{}, draw.Src)

	// Logo lockup, 420px wide, centred on top.
	lw := 420
	lh := lw * logoLockup.Dy() / logoLockup.Dx()
	fit(card, logo, logoLockup, image.Rect((w-lw)/2, 20, (w+lw)/2, 20+lh))

	// QR (its own 4-module white border is the quiet zone) on a rounded white panel.
	top := 310
	panel := image.Rect((w-qrSize)/2-10, top-10, (w+qrSize)/2+10, top+qrSize+10)
	fillRounded(card, panel, 28, color.White)
	qrImg := q.Image(qrSize)
	qr := image.Rect((w-qrSize)/2, top, (w+qrSize)/2, top+qrSize)
	draw.Draw(card, qr, qrImg, qrImg.Bounds().Min, draw.Src)

	// Small badge: white ring, navy tile, A mark. ~12% of the code width.
	cx, cy := w/2, top+qrSize/2
	b := qrSize * 12 / 100
	fillRounded(card, image.Rect(cx-b/2-6, cy-b/2-6, cx+b/2+6, cy+b/2+6), 14, color.White)
	fillRounded(card, image.Rect(cx-b/2, cy-b/2, cx+b/2, cy+b/2), 10, cardNavy)
	mw := b - 12
	mh := mw * logoMark.Dy() / logoMark.Dx()
	fit(card, logo, logoMark, image.Rect(cx-mw/2, cy-mh/2, cx-mw/2+mw, cy-mh/2+mh))

	// How to scan.
	f, err := opentype.Parse(goregular.TTF)
	if err != nil {
		return nil, err
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: 24, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return nil, err
	}
	defer face.Close()
	text := "WhatsApp  >  Linked devices  >  Link a device"
	d := &font.Drawer{Dst: card, Src: &image.Uniform{cardGray}, Face: face}
	d.Dot = fixed.P((w-d.MeasureString(text).Round())/2, panel.Max.Y+46)
	d.DrawString(text)
	return card, nil
}

func fit(dst *image.RGBA, src image.Image, from, to image.Rectangle) {
	xdraw.CatmullRom.Scale(dst, to, src, from, xdraw.Over, nil)
}

// fillRounded paints r with corners of radius rad.
func fillRounded(img *image.RGBA, r image.Rectangle, rad int, c color.Color) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			dx, dy := 0, 0
			if x < r.Min.X+rad {
				dx = r.Min.X + rad - x
			} else if x >= r.Max.X-rad {
				dx = x - (r.Max.X - rad - 1)
			}
			if y < r.Min.Y+rad {
				dy = r.Min.Y + rad - y
			} else if y >= r.Max.Y-rad {
				dy = y - (r.Max.Y - rad - 1)
			}
			if dx*dx+dy*dy <= rad*rad {
				img.Set(x, y, c)
			}
		}
	}
}
