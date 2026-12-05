package pages

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"image"
	"image/color"
	"image/draw"
)

// ImagesPDF joins images into one PDF, a page each, in the order given
// (ADR-0009: the photos of one message are one file, which the splitter then
// cuts into documents). A JPEG goes in byte for byte; any other image is
// stored as its pixels, losslessly. A page is turned as the photo's EXIF
// orientation says and fitted to A4.
func ImagesPDF(images [][]byte) ([]byte, error) {
	if len(images) == 0 {
		return nil, fmt.Errorf("no images")
	}
	var objs [][]byte // object n is objs[n-1]; 1 the catalog, 2 the page tree
	objs = append(objs, []byte("<< /Type /Catalog /Pages 2 0 R >>"), nil)
	var kids bytes.Buffer
	for i, raw := range images {
		cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("image %d: %w", i+1, err)
		}
		w, h := cfg.Width, cfg.Height
		if w == 0 || h == 0 {
			return nil, fmt.Errorf("image %d: empty", i+1)
		}
		var img []byte // the image object
		o := 1
		space := "/DeviceRGB"
		if format == "jpeg" && (cfg.ColorModel == color.YCbCrModel || cfg.ColorModel == color.GrayModel) {
			if cfg.ColorModel == color.GrayModel {
				space = "/DeviceGray"
			}
			o = Orientation(raw)
			img = stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace %s /BitsPerComponent 8 /Filter /DCTDecode", w, h, space), raw)
		} else {
			src, _, err := image.Decode(bytes.NewReader(raw))
			if err != nil {
				return nil, fmt.Errorf("image %d: %w", i+1, err)
			}
			// Onto white: a transparent scan is a white page.
			flat := image.NewRGBA(image.Rect(0, 0, w, h))
			draw.Draw(flat, flat.Bounds(), image.White, image.Point{}, draw.Src)
			draw.Draw(flat, flat.Bounds(), src, src.Bounds().Min, draw.Over)
			var z bytes.Buffer
			zw := zlib.NewWriter(&z)
			row := make([]byte, w*3)
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					p := flat.Pix[y*flat.Stride+x*4:]
					row[x*3], row[x*3+1], row[x*3+2] = p[0], p[1], p[2]
				}
				zw.Write(row)
			}
			if err := zw.Close(); err != nil {
				return nil, err
			}
			img = stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode", w, h), z.Bytes())
		}
		// The page as it is looked at, fitted to A4 in its own orientation.
		dw, dh := float64(w), float64(h)
		if o >= 5 {
			dw, dh = dh, dw
		}
		boxW, boxH := 595.0, 842.0
		if dw > dh {
			boxW, boxH = boxH, boxW
		}
		s := min(boxW/dw, boxH/dh)
		pw, ph := dw*s, dh*s
		var cm string // maps the image's unit square onto the page
		switch o {
		case 2:
			cm = fmt.Sprintf("%.2f 0 0 %.2f %.2f 0", -pw, ph, pw)
		case 3:
			cm = fmt.Sprintf("%.2f 0 0 %.2f %.2f %.2f", -pw, -ph, pw, ph)
		case 4:
			cm = fmt.Sprintf("%.2f 0 0 %.2f 0 %.2f", pw, -ph, ph)
		case 5, 6: // a quarter turn clockwise (5 is its mirror, which phones do not write)
			cm = fmt.Sprintf("0 %.2f %.2f 0 0 %.2f", -ph, pw, ph)
		case 7, 8: // a quarter turn counter-clockwise
			cm = fmt.Sprintf("0 %.2f %.2f 0 %.2f 0", ph, -pw, pw)
		default:
			cm = fmt.Sprintf("%.2f 0 0 %.2f 0 0", pw, ph)
		}
		n := len(objs) + 1 // the page; then its content and its image
		fmt.Fprintf(&kids, "%d 0 R ", n)
		objs = append(objs,
			[]byte(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.2f %.2f] /Resources << /XObject << /Im %d 0 R >> >> /Contents %d 0 R >>", pw, ph, n+2, n+1)),
			stream("", []byte("q "+cm+" cm /Im Do Q")),
			img)
	}
	objs[1] = []byte(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", bytes.TrimSpace(kids.Bytes()), len(images)))

	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n%\xE2\xE3\xCF\xD3\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n", i+1)
		b.Write(o)
		b.WriteString("\nendobj\n")
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes(), nil
}

// stream is a PDF stream object with the given dictionary entries.
func stream(dict string, data []byte) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "<< %s /Length %d >>\nstream\n", dict, len(data))
	b.Write(data)
	b.WriteString("\nendstream")
	return b.Bytes()
}
