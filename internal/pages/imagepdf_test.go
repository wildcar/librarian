package pages_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/wildcar/librarian/internal/pages"
)

// withOrientation puts an EXIF orientation tag into a JPEG.
func withOrientation(jpg []byte, o uint16) []byte {
	tiff := []byte("II*\x00\x08\x00\x00\x00\x01\x00")
	entry := make([]byte, 12)
	binary.LittleEndian.PutUint16(entry[0:], 0x0112)
	binary.LittleEndian.PutUint16(entry[2:], 3)
	binary.LittleEndian.PutUint32(entry[4:], 1)
	binary.LittleEndian.PutUint16(entry[8:], o)
	body := append([]byte("Exif\x00\x00"), append(append(tiff, entry...), 0, 0, 0, 0)...)
	seg := []byte{0xFF, 0xE1, byte((len(body) + 2) >> 8), byte(len(body) + 2)}
	return append(append(append([]byte{}, jpg[:2]...), append(seg, body...)...), jpg[2:]...)
}

func picture(t *testing.T, w, h int, asPNG bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 200, 255})
		}
	}
	var b bytes.Buffer
	var err error
	if asPNG {
		err = png.Encode(&b, img)
	} else {
		err = jpeg.Encode(&b, img, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestOrientation(t *testing.T) {
	jpg := picture(t, 40, 20, false)
	if o := pages.Orientation(jpg); o != 1 {
		t.Errorf("no EXIF: %d", o)
	}
	if o := pages.Orientation(withOrientation(jpg, 6)); o != 6 {
		t.Errorf("orientation 6 read as %d", o)
	}
	if o := pages.Orientation([]byte("not a jpeg")); o != 1 {
		t.Errorf("not a JPEG: %d", o)
	}
	// A photo taken with the phone upright is stored lying: it comes out upright.
	p := filepath.Join(t.TempDir(), "photo.jpg")
	if err := os.WriteFile(p, withOrientation(jpg, 6), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := pages.PrepareImage(p, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(out)); err != nil || cfg.Width != 20 || cfg.Height != 40 {
		t.Errorf("turned photo: %dx%d %v, want 20x40", cfg.Width, cfg.Height, err)
	}
}

func TestImagesPDF(t *testing.T) {
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		t.Skip("poppler tools are not installed")
	}
	jpg := picture(t, 300, 200, false)
	pdf, err := pages.ImagesPDF([][]byte{jpg, picture(t, 100, 150, true), withOrientation(jpg, 6)})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(pdf, jpg[2:]) {
		t.Error("the JPEG is not in the PDF byte for byte")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "photos.pdf")
	if err := os.WriteFile(file, pdf, 0o600); err != nil {
		t.Fatal(err)
	}
	imgs, err := pages.Poppler{}.Render(context.Background(), file, dir, 600)
	if err != nil || len(imgs) != 3 {
		t.Fatalf("render: %v, %v", imgs, err)
	}
	// Landscape, portrait, and the lying photo turned upright (portrait).
	for i, wantWide := range []bool{true, false, false} {
		f, err := os.Open(imgs[i])
		if err != nil {
			t.Fatal(err)
		}
		cfg, _, err := image.DecodeConfig(f)
		f.Close()
		if err != nil || (cfg.Width > cfg.Height) != wantWide {
			t.Errorf("page %d: %dx%d %v, want wide=%v", i+1, cfg.Width, cfg.Height, err, wantWide)
		}
	}
	if _, err := pages.ImagesPDF([][]byte{[]byte("not an image")}); err == nil {
		t.Error("a file that is not an image was accepted")
	}
}
