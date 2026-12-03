package media

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

var (
	red         = color.RGBA{255, 0, 0, 255}
	green       = color.RGBA{0, 255, 0, 255}
	blue        = color.RGBA{0, 0, 255, 255}
	white       = color.RGBA{255, 255, 255, 255}
	transparent = color.RGBA{}
)

// secret stands in for GPS coordinates and other private EXIF data.
const secret = "GPS 48.858370N 2.294481E"

// quadrants returns a w×h image with red, green, blue and white quarters,
// top-left, top-right, bottom-left and bottom-right.
func quadrants(w, h int) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	fill(m, image.Rect(0, 0, w/2, h/2), red)
	fill(m, image.Rect(w/2, 0, w, h/2), green)
	fill(m, image.Rect(0, h/2, w/2, h), blue)
	fill(m, image.Rect(w/2, h/2, w, h), white)
	return m
}

func fill(m draw.Image, r image.Rectangle, c color.Color) {
	draw.Draw(m, r, image.NewUniform(c), image.Point{}, draw.Src)
}

func encodeJPEG(t testing.TB, m image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, m, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func encodePNG(t testing.TB, m image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, m); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// tiff builds EXIF data with an ImageDescription that holds secret, followed
// by the orientation tag, in the given byte order.
// byteOrder can both read and append, as binary.LittleEndian and BigEndian do.
type byteOrder interface {
	binary.ByteOrder
	binary.AppendByteOrder
}

func tiff(bo byteOrder, orientation uint16) []byte {
	var b []byte
	if bo == binary.LittleEndian {
		b = append(b, "II"...)
	} else {
		b = append(b, "MM"...)
	}
	b = bo.AppendUint16(b, 42)
	b = bo.AppendUint32(b, 8) // IFD0 offset
	b = bo.AppendUint16(b, 2) // entry count
	textOff := uint32(8 + 2 + 2*12 + 4)
	// ImageDescription, ASCII, stored after the IFD.
	b = bo.AppendUint16(b, 0x010E)
	b = bo.AppendUint16(b, 2)
	b = bo.AppendUint32(b, uint32(len(secret)+1))
	b = bo.AppendUint32(b, textOff)
	// Orientation, SHORT, value in the first two bytes of the value field.
	b = bo.AppendUint16(b, 0x0112)
	b = bo.AppendUint16(b, 3)
	b = bo.AppendUint32(b, 1)
	b = bo.AppendUint16(b, orientation)
	b = bo.AppendUint16(b, 0)
	b = bo.AppendUint32(b, 0) // no next IFD
	b = append(b, secret...)
	return append(b, 0)
}

// withAPP1 inserts an Exif APP1 segment right after the SOI marker.
func withAPP1(jpg, exif []byte) []byte {
	seg := append([]byte("Exif\x00\x00"), exif...)
	out := append([]byte{}, jpg[:2]...)
	out = append(out, 0xFF, 0xE1)
	out = binary.BigEndian.AppendUint16(out, uint16(len(seg)+2))
	out = append(out, seg...)
	return append(out, jpg[2:]...)
}

// pngChunk returns a PNG chunk with a correct CRC.
func pngChunk(typ string, body []byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(len(body)))
	b = append(b, typ...)
	b = append(b, body...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(b[4:]))
}

// withPNGChunk inserts a chunk right after IHDR.
func withPNGChunk(p []byte, typ string, body []byte) []byte {
	const ihdrEnd = 8 + 8 + 13 + 4
	out := append([]byte{}, p[:ihdrEnd]...)
	out = append(out, pngChunk(typ, body)...)
	return append(out, p[ihdrEnd:]...)
}

// pngHeader returns a PNG signature and IHDR for an 8-bit RGBA image, with
// nothing after it.
func pngHeader(w, h uint32) []byte {
	ihdr := binary.BigEndian.AppendUint32(nil, w)
	ihdr = binary.BigEndian.AppendUint32(ihdr, h)
	ihdr = append(ihdr, 8, 6, 0, 0, 0)
	return append([]byte("\x89PNG\r\n\x1a\n"), pngChunk("IHDR", ihdr)...)
}

// riffChunk returns a RIFF chunk, padded to an even size.
func riffChunk(id string, body []byte) []byte {
	b := append([]byte(id), binary.LittleEndian.AppendUint32(nil, uint32(len(body)))...)
	b = append(b, body...)
	if len(body)%2 == 1 {
		b = append(b, 0)
	}
	return b
}

// webpFile wraps chunks into a RIFF WEBP container.
func webpFile(chunks ...[]byte) []byte {
	body := []byte("WEBP")
	for _, c := range chunks {
		body = append(body, c...)
	}
	return append(append([]byte("RIFF"), binary.LittleEndian.AppendUint32(nil, uint32(len(body)))...), body...)
}

// vp8x returns a VP8X chunk with the given flags and canvas size.
func vp8x(flags byte, w, h int) []byte {
	b := []byte{flags, 0, 0, 0}
	b = append(b, byte(w-1), byte((w-1)>>8), byte((w-1)>>16))
	b = append(b, byte(h-1), byte((h-1)>>8), byte((h-1)>>16))
	return riffChunk("VP8X", b)
}

func readFixture(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func decode(t testing.TB, im Image) image.Image {
	t.Helper()
	var (
		m   image.Image
		err error
	)
	switch im.ContentType {
	case "image/jpeg":
		m, err = jpeg.Decode(bytes.NewReader(im.Data))
	case "image/png":
		m, err = png.Decode(bytes.NewReader(im.Data))
	default:
		t.Fatalf("content type %q", im.ContentType)
	}
	if err != nil {
		t.Fatal(err)
	}
	if b := m.Bounds(); b.Dx() != im.Width || b.Dy() != im.Height {
		t.Fatalf("decoded %v, Image says %d×%d", b, im.Width, im.Height)
	}
	return m
}

// near reports whether two colors match within a tolerance for JPEG loss.
func near(a, b color.Color) bool {
	const tol = 40 << 8
	ar, ag, ab, aa := a.RGBA()
	br, bg, bb, ba := b.RGBA()
	d := func(x, y uint32) bool { return x-y < tol || y-x < tol }
	return d(ar, br) && d(ag, bg) && d(ab, bb) && d(aa, ba)
}
