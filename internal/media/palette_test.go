package media

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"regexp"
	"slices"
	"testing"
)

func palette(t *testing.T, data []byte) []string {
	t.Helper()
	p, err := Palette(context.Background(), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// split returns a w×h image whose left part (frac of the width) is a and
// the rest b.
func split(w, h int, frac float64, a, b color.Color) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	x := int(float64(w) * frac)
	fill(m, image.Rect(0, 0, x, h), a)
	fill(m, image.Rect(x, 0, w, h), b)
	return m
}

func hexRGB(t *testing.T, s string) color.RGBA {
	t.Helper()
	var c color.RGBA
	for i, p := range []*uint8{&c.R, &c.G, &c.B} {
		var v int
		for _, ch := range s[1+2*i : 3+2*i] {
			v = v*16 + int(bytes.IndexRune([]byte("0123456789abcdef"), ch))
		}
		*p = uint8(v)
	}
	c.A = 255
	return c
}

// nearHex reports whether the colour s is within tol of c on every channel.
func nearHex(t *testing.T, s string, c color.RGBA, tol int) bool {
	t.Helper()
	got := hexRGB(t, s)
	d := func(a, b uint8) int { return max(int(a)-int(b), int(b)-int(a)) }
	return d(got.R, c.R) <= tol && d(got.G, c.G) <= tol && d(got.B, c.B) <= tol
}

var hexColour = regexp.MustCompile(`^#[0-9a-f]{6}$`)

func TestPaletteTwoColours(t *testing.T) {
	brick, navy := color.RGBA{0xc8, 0x3c, 0x28, 255}, color.RGBA{0x28, 0x50, 0xb4, 255}
	got := palette(t, encodePNG(t, split(32, 32, 0.75, brick, navy)))
	if !slices.Equal(got, []string{"#c83c28", "#2850b4"}) {
		t.Fatalf("palette = %v, want the larger colour first", got)
	}
	// A large thumbnail is shrunk first; the colours survive.
	got = palette(t, encodePNG(t, split(1280, 720, 0.75, brick, navy)))
	if len(got) != 2 || !nearHex(t, got[0], brick, 2) || !nearHex(t, got[1], navy, 2) {
		t.Fatalf("1280×720: %v", got)
	}
}

func TestPaletteJPEGQuadrants(t *testing.T) {
	got := palette(t, encodeJPEG(t, quadrants(128, 96)))
	if len(got) != 4 {
		t.Fatalf("palette = %v, want 4 colours", got)
	}
	// White covers as much as the others but is nearly colourless, so it
	// comes last.
	if !nearHex(t, got[3], white, 12) {
		t.Fatalf("last colour %s, want white: %v", got[3], got)
	}
	for _, want := range []color.RGBA{red, green, blue} {
		if !slices.ContainsFunc(got[:3], func(s string) bool { return nearHex(t, s, want, 24) }) {
			t.Errorf("no colour near %v in %v", want, got)
		}
	}
}

func TestPaletteBlackAndWhite(t *testing.T) {
	black, teal := color.RGBA{4, 4, 4, 255}, color.RGBA{0x20, 0x90, 0x90, 255}
	// Half black: the colour leads.
	if got := palette(t, encodePNG(t, split(64, 64, 0.5, black, teal))); !slices.Equal(got, []string{"#209090", "#040404"}) {
		t.Fatalf("half black: %v", got)
	}
	// Mostly black: black leads.
	if got := palette(t, encodePNG(t, split(100, 40, 0.9, black, teal))); len(got) != 2 || got[0] != "#040404" {
		t.Fatalf("mostly black: %v", got)
	}
	// Black and white only: by area.
	if got := palette(t, encodePNG(t, split(64, 64, 0.25, black, white))); !slices.Equal(got, []string{"#ffffff", "#040404"}) {
		t.Fatalf("black and white: %v", got)
	}
}

func TestPaletteMergesNearDuplicates(t *testing.T) {
	m := split(64, 64, 0.5, color.RGBA{0x80, 0x80, 0x80, 255}, color.RGBA{0x84, 0x82, 0x83, 255})
	if got := palette(t, encodePNG(t, m)); len(got) != 1 || !nearHex(t, got[0], color.RGBA{0x82, 0x81, 0x82, 255}, 2) {
		t.Fatalf("near duplicates: %v", got)
	}
	// A gradient gives at most PaletteSize clearly different colours.
	g := image.NewRGBA(image.Rect(0, 0, 200, 50))
	for x := range 200 {
		fill(g, image.Rect(x, 0, x+1, 50), color.RGBA{uint8(x), uint8(255 - x), 128, 255})
	}
	got := palette(t, encodePNG(t, g))
	if len(got) < 2 || len(got) > PaletteSize {
		t.Fatalf("gradient: %v", got)
	}
	for _, s := range got {
		if !hexColour.MatchString(s) {
			t.Fatalf("colour %q", s)
		}
	}
	if again := palette(t, encodePNG(t, g)); !slices.Equal(got, again) {
		t.Fatalf("not deterministic: %v then %v", got, again)
	}
}

func TestPaletteWebP(t *testing.T) {
	data := readFixture(t, "blue-purple-pink.lossy.webp")
	got := palette(t, data)
	if len(got) == 0 || len(got) > PaletteSize {
		t.Fatalf("palette = %v", got)
	}
	for _, s := range got {
		if !hexColour.MatchString(s) {
			t.Fatalf("colour %q", s)
		}
	}
	if again := palette(t, data); !slices.Equal(got, again) {
		t.Fatalf("not deterministic: %v then %v", got, again)
	}
}

func TestPaletteTransparent(t *testing.T) {
	m := image.NewRGBA(image.Rect(0, 0, 40, 40))
	fill(m, m.Bounds(), transparent)
	got := palette(t, encodePNG(t, m))
	if got == nil || len(got) != 0 {
		t.Fatalf("transparent image: %#v, want an empty list", got)
	}
}

func TestPaletteRejects(t *testing.T) {
	ctx := context.Background()
	if _, err := Palette(ctx, bytes.NewReader([]byte("not an image at all"))); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("garbage: %v", err)
	}
	big := append(encodePNG(t, quadrants(64, 64)), make([]byte, 4<<20)...)
	if _, err := Palette(ctx, bytes.NewReader(big)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over 4 MB: %v", err)
	}
	if _, err := Palette(ctx, bytes.NewReader(encodePNG(t, quadrants(7000, 32)))); !errors.Is(err, ErrDimensions) {
		t.Fatalf("too wide: %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Palette(canceled, bytes.NewReader(encodePNG(t, quadrants(64, 64)))); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
}

func TestCover(t *testing.T) {
	brick, navy := color.RGBA{0xc8, 0x3c, 0x28, 255}, color.RGBA{0x28, 0x50, 0xb4, 255}
	for _, tc := range []struct {
		w, h, wantW, wantH int
	}{
		{1280, 720, 320, 180},  // a video thumbnail
		{1000, 1000, 320, 320}, // an album cover
		{720, 1280, 180, 320},  // a vertical video
		{160, 90, 160, 90},     // never enlarged
	} {
		p, img, err := Cover(context.Background(), bytes.NewReader(encodePNG(t, split(tc.w, tc.h, 0.75, brick, navy))))
		if err != nil {
			t.Fatal(err)
		}
		if len(p) != 2 || img.ContentType != "image/jpeg" || img.Width != tc.wantW || img.Height != tc.wantH {
			t.Fatalf("%d×%d: palette %v, %s %d×%d", tc.w, tc.h, p, img.ContentType, img.Width, img.Height)
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(img.Data))
		if err != nil || format != "jpeg" || cfg.Width != tc.wantW || cfg.Height != tc.wantH {
			t.Fatalf("%d×%d: decoded %v %s %v", tc.w, tc.h, cfg, format, err)
		}
	}
	if _, _, err := Cover(context.Background(), bytes.NewReader([]byte("not an image"))); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("garbage: %v", err)
	}
}
