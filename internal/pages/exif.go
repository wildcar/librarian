package pages

import (
	"encoding/binary"
	"image"
)

// Orientation reads the EXIF orientation of a JPEG (1-8; 1 is upright, also
// returned when there is none): phones store a photo as the sensor saw it and
// say in this tag how to turn it.
func Orientation(jpg []byte) int {
	if len(jpg) < 4 || jpg[0] != 0xFF || jpg[1] != 0xD8 {
		return 1
	}
	for i := 2; i+4 <= len(jpg); {
		if jpg[i] != 0xFF {
			return 1
		}
		marker, size := jpg[i+1], int(binary.BigEndian.Uint16(jpg[i+2:]))
		if marker == 0xDA || size < 2 || i+2+size > len(jpg) { // image data, or a broken segment
			return 1
		}
		seg := jpg[i+4 : i+2+size]
		i += 2 + size
		if marker != 0xE1 || len(seg) < 14 || string(seg[:6]) != "Exif\x00\x00" {
			continue
		}
		tiff := seg[6:]
		var bo binary.ByteOrder = binary.BigEndian
		if string(tiff[:2]) == "II" {
			bo = binary.LittleEndian
		}
		off := int(bo.Uint32(tiff[4:]))
		if off+2 > len(tiff) {
			return 1
		}
		n := int(bo.Uint16(tiff[off:]))
		for e := off + 2; n > 0 && e+12 <= len(tiff); e, n = e+12, n-1 {
			if bo.Uint16(tiff[e:]) == 0x0112 {
				if o := int(bo.Uint16(tiff[e+8:])); o >= 1 && o <= 8 {
					return o
				}
				return 1
			}
		}
		return 1
	}
	return 1
}

// upright turns a grayscale image as its EXIF orientation says.
func upright(src *image.Gray, o int) *image.Gray {
	if o <= 1 || o > 8 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewGray(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch o {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			dst.Pix[dy*dst.Stride+dx] = src.Pix[y*src.Stride+x]
		}
	}
	return dst
}
