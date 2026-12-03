package main

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/makiuchi-d/gozxing"
	zqr "github.com/makiuchi-d/gozxing/qrcode"
)

// The branded card must still scan back to the exact pairing string.
func TestQRCardScans(t *testing.T) {
	// Real pairing strings are ref,pubkey,identity,adv: ~160 chars of base64.
	code := "2@" + strings.Repeat("AbCdEfGhIjKlMnOpQrStUvWxYz0123456789+/", 2) + "," +
		strings.Repeat("Zm9vYmFyYmF6cXV4", 3) + "=," + strings.Repeat("cXV4YmF6YmFyZm9v", 3) + "=,AQ=="
	path := filepath.Join(t.TempDir(), "qr.png")
	if err := writeQRCard(code, path); err != nil {
		t.Fatal(err)
	}
	if out := os.Getenv("QR_SAMPLE"); out != "" { // QR_SAMPLE=path writes a copy to look at
		b, _ := os.ReadFile(path)
		os.WriteFile(out, b, 0o644)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 720 || b.Dy() != 960 {
		t.Fatalf("size %v", b)
	}
	bmp, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		t.Fatal(err)
	}
	res, err := zqr.NewQRCodeReader().Decode(bmp, nil)
	if err != nil {
		t.Fatalf("card does not scan: %v", err)
	}
	if res.GetText() != code {
		t.Fatalf("decoded %q", res.GetText())
	}
}
