package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/webp"
)

func normalize(t testing.TB, data []byte) Image {
	t.Helper()
	im, err := Normalize(context.Background(), bytes.NewReader(data), DefaultLimits())
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	return im
}

func TestNormalizeJPEG(t *testing.T) {
	im := normalize(t, encodeJPEG(t, quadrants(64, 48)))
	if im.ContentType != "image/jpeg" || im.Ext != ".jpg" || im.Width != 64 || im.Height != 48 {
		t.Fatalf("got %s %s %d×%d", im.ContentType, im.Ext, im.Width, im.Height)
	}
	m := decode(t, im)
	if !near(m.At(10, 10), red) || !near(m.At(50, 40), white) {
		t.Fatal("pixels changed")
	}
}

func TestNormalizeOpaquePNGBecomesJPEG(t *testing.T) {
	im := normalize(t, encodePNG(t, quadrants(64, 48)))
	if im.ContentType != "image/jpeg" || im.Ext != ".jpg" {
		t.Fatalf("got %s", im.ContentType)
	}
	if m := decode(t, im); !near(m.At(50, 10), green) {
		t.Fatal("pixels changed")
	}
}

func TestNormalizeTransparentPNGStaysPNG(t *testing.T) {
	src := quadrants(64, 48)
	src.Set(0, 0, color.NRGBA{10, 20, 30, 128})
	in := encodePNG(t, src)
	ref, err := png.Decode(bytes.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	im := normalize(t, in)
	if im.ContentType != "image/png" || im.Ext != ".png" {
		t.Fatalf("got %s", im.ContentType)
	}
	// PNG is lossless, so the master must hold exactly the uploaded pixels.
	m := decode(t, im)
	for _, p := range []image.Point{{0, 0}, {1, 0}, {63, 47}} {
		if got, want := m.At(p.X, p.Y), ref.At(p.X, p.Y); got != want {
			t.Fatalf("pixel %v = %v, want %v", p, got, want)
		}
	}
}

func TestNormalizeWebP(t *testing.T) {
	tests := []struct {
		file string
		ct   string
	}{
		{"blue-purple-pink.lossy.webp", "image/jpeg"},
		{"gopher-doc.1bpp.lossless.webp", "image/jpeg"},
		{"gopher-doc.with-alpha.lossless.webp", "image/png"},
		{"yellow_rose.lossy-with-alpha.webp", "image/png"},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			data := readFixture(t, tt.file)
			cfg, err := webp.DecodeConfig(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			im := normalize(t, data)
			if im.ContentType != tt.ct || im.Width != cfg.Width || im.Height != cfg.Height {
				t.Fatalf("got %s %d×%d, want %s %d×%d", im.ContentType, im.Width, im.Height, tt.ct, cfg.Width, cfg.Height)
			}
			decode(t, im)
		})
	}
}

// Each orientation must produce the layout the EXIF specification describes.
// The source has red, green, blue and white quarters (TL, TR, BL, BR).
var orientationLayouts = map[int][4]color.RGBA{
	1: {red, green, blue, white},
	2: {green, red, white, blue},
	3: {white, blue, green, red},
	4: {blue, white, red, green},
	5: {red, blue, green, white},
	6: {blue, red, white, green},
	7: {white, green, blue, red},
	8: {green, white, red, blue},
}

func checkLayout(t *testing.T, m image.Image, o int) {
	t.Helper()
	b := m.Bounds()
	w, h := 64, 48
	if o >= 5 {
		w, h = h, w
	}
	if b.Dx() != w || b.Dy() != h {
		t.Fatalf("size %v, want %d×%d", b.Size(), w, h)
	}
	pts := []image.Point{{w / 4, h / 4}, {3 * w / 4, h / 4}, {w / 4, 3 * h / 4}, {3 * w / 4, 3 * h / 4}}
	for i, p := range pts {
		if want := orientationLayouts[o][i]; !near(m.At(p.X, p.Y), want) {
			t.Fatalf("quarter %d = %v, want %v", i, m.At(p.X, p.Y), want)
		}
	}
}

func TestJPEGOrientation(t *testing.T) {
	plain := encodeJPEG(t, quadrants(64, 48))
	for o := 1; o <= 8; o++ {
		for _, bo := range []byteOrder{binary.LittleEndian, binary.BigEndian} {
			t.Run(fmt.Sprintf("%v/%d", bo, o), func(t *testing.T) {
				im := normalize(t, withAPP1(plain, tiff(bo, uint16(o))))
				checkLayout(t, decode(t, im), o)
			})
		}
	}
}

func TestPNGOrientation(t *testing.T) {
	src := quadrants(64, 48)
	src.Set(0, 0, transparent) // Keep the output PNG, so it is lossless.
	plain := encodePNG(t, src)
	for o := 1; o <= 8; o++ {
		im := normalize(t, withPNGChunk(plain, "eXIf", tiff(binary.BigEndian, uint16(o))))
		if im.ContentType != "image/png" {
			t.Fatalf("orientation %d: %s", o, im.ContentType)
		}
		checkLayout(t, decode(t, im), o)
		if bytes.Contains(im.Data, []byte("eXIf")) || bytes.Contains(im.Data, []byte(secret)) {
			t.Fatalf("orientation %d: metadata kept", o)
		}
	}
}

func TestWebPOrientation(t *testing.T) {
	data := readFixture(t, "gopher-doc.1bpp.lossless.webp")
	vp8l := webpChunk(data, "VP8L")
	if vp8l == nil {
		t.Fatal("fixture has no VP8L chunk")
	}
	const w, h = 75, 100
	const exifBit = 1 << 3
	rotated := webpFile(vp8x(exifBit, w, h), riffChunk("VP8L", vp8l), riffChunk("EXIF", tiff(binary.LittleEndian, 6)))

	plain := decode(t, normalize(t, data))
	im := normalize(t, rotated)
	if im.Width != h || im.Height != w {
		t.Fatalf("got %d×%d, want %d×%d", im.Width, im.Height, h, w)
	}
	m := decode(t, im)
	// Rotated 90° clockwise: output (x, y) comes from source (y, H-1-x).
	for _, p := range []image.Point{{0, 0}, {10, 60}, {99, 74}, {50, 30}} {
		if !near(m.At(p.X, p.Y), plain.At(p.Y, h-1-p.X)) {
			t.Fatalf("pixel %v differs from the rotated source", p)
		}
	}
	if bytes.Contains(im.Data, []byte(secret)) {
		t.Fatal("metadata kept")
	}
}

func TestMetadataStripped(t *testing.T) {
	in := withAPP1(encodeJPEG(t, quadrants(64, 48)), tiff(binary.BigEndian, 1))
	if !bytes.Contains(in, []byte(secret)) || jpegExif(in) == nil {
		t.Fatal("test input has no EXIF")
	}
	im := normalize(t, in)
	if jpegExif(im.Data) != nil || bytes.Contains(im.Data, []byte("Exif")) || bytes.Contains(im.Data, []byte(secret)) {
		t.Fatal("master keeps EXIF data")
	}
	for i := 2; i+1 < len(im.Data) && im.Data[i+1] != 0xDA; {
		if im.Data[i+1] >= 0xE0 && im.Data[i+1] <= 0xEF {
			t.Fatalf("master has APP%d segment", im.Data[i+1]-0xE0)
		}
		i += 2 + int(binary.BigEndian.Uint16(im.Data[i+2:]))
	}
}

func TestTooLarge(t *testing.T) {
	data := encodePNG(t, quadrants(64, 48))
	lim := Limits{MaxBytes: int64(len(data)) - 1}
	_, err := Normalize(context.Background(), bytes.NewReader(data), lim)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("got %v", err)
	}
	lim.MaxBytes = int64(len(data))
	if _, err := Normalize(context.Background(), bytes.NewReader(data), lim); err != nil {
		t.Fatalf("exact size: %v", err)
	}
}

func TestTooLargeFromMaxBytesReader(t *testing.T) {
	data := encodePNG(t, quadrants(64, 48))
	r := http.MaxBytesReader(httptest.NewRecorder(), ioNopCloser{bytes.NewReader(data)}, 10)
	if _, err := Normalize(context.Background(), r, DefaultLimits()); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("got %v", err)
	}
}

type ioNopCloser struct{ *bytes.Reader }

func (ioNopCloser) Close() error { return nil }

func TestDimensionsCheckedBeforeDecode(t *testing.T) {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	before := ms.TotalAlloc
	_, err := Normalize(context.Background(), bytes.NewReader(pngHeader(10000, 10000)), DefaultLimits())
	if !errors.Is(err, ErrDimensions) {
		t.Fatalf("got %v", err)
	}
	runtime.ReadMemStats(&ms)
	if d := ms.TotalAlloc - before; d > 1<<20 {
		t.Fatalf("allocated %d bytes", d)
	}
}

func TestDimensions(t *testing.T) {
	jpg := encodeJPEG(t, quadrants(64, 48))
	sof := bytes.Index(jpg, []byte{0xFF, 0xC0})
	hugeJPEG := append([]byte{}, jpg...)
	binary.BigEndian.PutUint16(hugeJPEG[sof+5:], 9000) // height
	binary.BigEndian.PutUint16(hugeJPEG[sof+7:], 100)  // width

	vp8 := webpChunk(readFixture(t, "blue-purple-pink.lossy.webp"), "VP8 ")
	hugeWebP := webpFile(vp8x(0, 5000, 5000), riffChunk("VP8 ", vp8))

	tests := map[string][]byte{
		"png side":    pngHeader(8001, 100),
		"png pixels":  pngHeader(5000, 4000),
		"jpeg side":   hugeJPEG,
		"webp pixels": hugeWebP,
	}
	for name, data := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Normalize(context.Background(), bytes.NewReader(data), DefaultLimits())
			if !errors.Is(err, ErrDimensions) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestUnsupported(t *testing.T) {
	var g bytes.Buffer
	if err := gif.Encode(&g, quadrants(64, 48), nil); err != nil {
		t.Fatal(err)
	}
	tests := map[string][]byte{
		"empty":     nil,
		"text":      []byte("hello, world"),
		"html":      []byte("<!DOCTYPE html><html><body><img src=x></body></html>"),
		"svg":       []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64"></svg>`),
		"gif":       g.Bytes(),
		"zero size": pngHeader(0, 0),
		"too small": encodePNG(t, quadrants(16, 64)),
		"animated webp": webpFile(vp8x(1<<1, 64, 64), riffChunk("ANIM", make([]byte, 6)),
			riffChunk("ANMF", make([]byte, 16))),
		"fake jpeg": append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, strings.Repeat("x", 100)...),
	}
	for name, data := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Normalize(context.Background(), bytes.NewReader(data), DefaultLimits())
			if !errors.Is(err, ErrUnsupported) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestTruncated(t *testing.T) {
	inputs := map[string][]byte{
		"jpeg": encodeJPEG(t, quadrants(64, 48)),
		"png":  encodePNG(t, quadrants(64, 48)),
		"webp": readFixture(t, "blue-purple-pink.lossy.webp"),
	}
	for name, data := range inputs {
		t.Run(name, func(t *testing.T) {
			// Every prefix must fail cleanly; none may panic.
			for n := 0; n < len(data)-2; n++ {
				_, err := Normalize(context.Background(), bytes.NewReader(data[:n]), DefaultLimits())
				if err == nil {
					t.Fatalf("prefix of %d/%d bytes accepted", n, len(data))
				}
			}
		})
	}
}

func master(t *testing.T, m image.Image) []byte {
	t.Helper()
	return normalize(t, encodePNG(t, m)).Data
}

func TestVariants(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 100, 80))
	fill(src, image.Rect(0, 0, 50, 80), red)
	fill(src, image.Rect(50, 0, 100, 80), blue)
	data := master(t, src)

	tests := []struct {
		crop Crop
		want color.RGBA
	}{
		{Crop{X: 0, Y: 0, Size: 40}, red},    // upscaled
		{Crop{X: 55, Y: 30, Size: 45}, blue}, // touches the right edge
	}
	for _, tt := range tests {
		out, err := Variants(context.Background(), data, tt.crop)
		if err != nil {
			t.Fatal(err)
		}
		sizes := map[string]int{VariantAvatar: 120, VariantThumbnail: 200, VariantPreview: 420}
		if len(out) != len(sizes) {
			t.Fatalf("got %d variants", len(out))
		}
		for name, size := range sizes {
			im, ok := out[name]
			if !ok {
				t.Fatalf("no %s", name)
			}
			if im.Width != size || im.Height != size || im.ContentType != "image/jpeg" || im.Ext != ".jpg" {
				t.Fatalf("%s: %s %d×%d", name, im.ContentType, im.Width, im.Height)
			}
			m := decode(t, im)
			if !near(m.At(size/2, size/2), tt.want) || !near(m.At(1, size-2), tt.want) {
				t.Fatalf("%s: wrong content", name)
			}
		}
	}
}

func TestVariantsTransparency(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 100, 100))
	fill(src, image.Rect(0, 0, 50, 100), green)
	data := master(t, src) // The right half is transparent.

	out, err := Variants(context.Background(), data, Crop{X: 50, Y: 0, Size: 50})
	if err != nil {
		t.Fatal(err)
	}
	for name, im := range out {
		if im.ContentType != "image/png" || im.Ext != ".png" {
			t.Fatalf("%s: %s", name, im.ContentType)
		}
		if _, _, _, a := decode(t, im).At(10, 10).RGBA(); a != 0 {
			t.Fatalf("%s: not transparent", name)
		}
	}

	out, err = Variants(context.Background(), data, Crop{X: 0, Y: 0, Size: 50})
	if err != nil {
		t.Fatal(err)
	}
	for name, im := range out {
		if im.ContentType != "image/jpeg" {
			t.Fatalf("opaque crop %s: %s", name, im.ContentType)
		}
	}
}

func TestBadCrop(t *testing.T) {
	data := master(t, quadrants(100, 80))
	for _, c := range []Crop{
		{X: -1, Y: 0, Size: 50},
		{X: 0, Y: -1, Size: 50},
		{X: 0, Y: 0, Size: 0},
		{X: 0, Y: 0, Size: -50},
		{X: 0, Y: 0, Size: MinSide - 1},
		{X: 51, Y: 0, Size: 50},
		{X: 0, Y: 31, Size: 50},
		{X: 0, Y: 0, Size: 81},
		{X: math.MaxInt, Y: 0, Size: 50},
		{X: 0, Y: 0, Size: math.MaxInt},
		{X: math.MaxInt - 10, Y: math.MaxInt - 10, Size: 50},
	} {
		if _, err := Variants(context.Background(), data, c); !errors.Is(err, ErrBadCrop) {
			t.Fatalf("%+v: got %v", c, err)
		}
	}
	if _, err := Variants(context.Background(), data, Crop{X: 20, Y: 0, Size: 80}); err != nil {
		t.Fatalf("full-height crop: %v", err)
	}
}

func TestVariantsRejectsGarbage(t *testing.T) {
	if _, err := Variants(context.Background(), []byte("not an image"), Crop{Size: 50}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("got %v", err)
	}
}

func TestCanceledWhileSlotsBusy(t *testing.T) {
	for range cap(slots) {
		slots <- struct{}{}
	}
	defer func() {
		for range cap(slots) {
			<-slots
		}
	}()
	data := encodePNG(t, quadrants(64, 48))

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Normalize(ctx, bytes.NewReader(data), DefaultLimits())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %v", d)
	}

	canceled, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if _, err := Variants(canceled, data, Crop{Size: 40}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Variants: got %v", err)
	}
}

func TestOrientPixels(t *testing.T) {
	// The source is 3×2: a b c / d e f, with a..f stored in the red channel.
	src := image.NewRGBA(image.Rect(0, 0, 3, 2))
	for i := range 6 {
		src.Set(i%3, i/3, color.RGBA{uint8('a' + i), 0, 0, 255})
	}
	want := map[int][]string{
		1: {"abc", "def"},
		2: {"cba", "fed"},
		3: {"fed", "cba"},
		4: {"def", "abc"},
		5: {"ad", "be", "cf"},
		6: {"da", "eb", "fc"},
		7: {"fc", "eb", "da"},
		8: {"cf", "be", "ad"},
	}
	for o, rows := range want {
		m := orient(src, o)
		var got []string
		for y := range m.Bounds().Dy() {
			var row []byte
			for x := range m.Bounds().Dx() {
				row = append(row, m.RGBAAt(x, y).R)
			}
			got = append(got, string(row))
		}
		if strings.Join(got, "/") != strings.Join(rows, "/") {
			t.Errorf("orientation %d: got %v, want %v", o, got, rows)
		}
	}
}
