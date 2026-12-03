package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"
)

func FuzzEXIF(f *testing.F) {
	f.Add(tiff(binary.LittleEndian, 6))
	f.Add(tiff(binary.BigEndian, 8))
	f.Add(withAPP1(encodeJPEG(f, quadrants(64, 48)), tiff(binary.BigEndian, 3)))
	f.Add(withPNGChunk(encodePNG(f, quadrants(64, 48)), "eXIf", tiff(binary.LittleEndian, 5)))
	f.Add(webpFile(vp8x(1<<3, 64, 64), riffChunk("EXIF", tiff(binary.LittleEndian, 7))))
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, fm := range []format{formatJPEG, formatPNG, formatWebP} {
			if o := orientation(fm, data); o < 1 || o > 8 {
				t.Fatalf("orientation %d", o)
			}
		}
		if o := tiffOrientation(data); o < 1 || o > 8 {
			t.Fatalf("orientation %d", o)
		}
		webpAnimated(data)
	})
}

func FuzzNormalize(f *testing.F) {
	f.Add(encodeJPEG(f, quadrants(64, 48)))
	f.Add(withAPP1(encodeJPEG(f, quadrants(40, 32)), tiff(binary.BigEndian, 6)))
	f.Add(encodePNG(f, quadrants(48, 40)))
	f.Add(readFixture(f, "gopher-doc.1bpp.lossless.webp"))
	f.Add(readFixture(f, "blue-purple-pink.lossy.webp"))
	// Small limits keep each run fast; the limits are part of what is tested.
	lim := Limits{MaxBytes: 1 << 20, MaxPixels: 1 << 20, MaxSide: 2048}
	f.Fuzz(func(t *testing.T, data []byte) {
		im, err := Normalize(context.Background(), bytes.NewReader(data), lim)
		if err != nil {
			if !errors.Is(err, ErrUnsupported) && !errors.Is(err, ErrDimensions) && !errors.Is(err, ErrTooLarge) {
				t.Fatalf("unexpected error kind: %v", err)
			}
			return
		}
		if im.Width < MinSide || im.Height < MinSide || im.Width > lim.MaxSide || im.Height > lim.MaxSide {
			t.Fatalf("accepted %d×%d", im.Width, im.Height)
		}
		decode(t, im)
	})
}
