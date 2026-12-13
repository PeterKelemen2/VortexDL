package media

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"io"
	"math"
	"slices"

	xdraw "golang.org/x/image/draw"
)

// PaletteSize is the most colours Palette returns.
const PaletteSize = 4

// paletteLimits bound the images Palette decodes. Thumbnails are small; a
// larger file is refused rather than decoded.
var paletteLimits = Limits{MaxBytes: 4 << 20, MaxPixels: 12_000_000, MaxSide: 6000}

const (
	// paletteSample is the side of the square the image is shrunk to fit
	// before its colours are counted.
	paletteSample = 64
	// paletteBoxes is how many boxes the median cut makes before similar
	// colours are merged.
	paletteBoxes = 12
	// paletteMinDistance is the CIE76 colour difference under which two
	// colours count as the same.
	paletteMinDistance = 14
	// paletteMinShare drops colours that cover less of the image, such as
	// the blend along an edge.
	paletteMinShare = 0.03
	// extremeWeight lowers the rank of near-black and near-white colours,
	// so they lead the palette only when they cover most of the image.
	extremeWeight = 0.25
)

// Palette reads a JPEG, PNG or WebP image of at most 4 MB from r and returns
// up to PaletteSize distinct colours as "#rrggbb", the most representative
// first. Near-black and near-white rank lower unless they cover most of the
// image. The result is never nil; a fully transparent image has no colours.
// The same image always gives the same palette.
func Palette(ctx context.Context, r io.Reader) ([]string, error) {
	palette, _, err := cover(ctx, r, false)
	return palette, err
}

// Cover reads a thumbnail like Palette and returns its palette and a small
// JPEG copy of it, at most CoverWidth×CoverHeight with its aspect ratio
// kept. The copy is re-encoded, so it carries no metadata.
func Cover(ctx context.Context, r io.Reader) ([]string, Image, error) {
	return cover(ctx, r, true)
}

func cover(ctx context.Context, r io.Reader, withImage bool) ([]string, Image, error) {
	lim := paletteLimits
	data, err := readLimited(r, lim.MaxBytes)
	if err != nil {
		return nil, Image{}, err
	}
	f, err := sniff(data)
	if err != nil {
		return nil, Image{}, err
	}
	if err := checkConfig(f, data, lim); err != nil {
		return nil, Image{}, err
	}
	if f == formatWebP && webpAnimated(data) {
		return nil, Image{}, fmt.Errorf("%w: animated WebP", ErrUnsupported)
	}
	if err := acquire(ctx); err != nil {
		return nil, Image{}, err
	}
	defer release()
	img, err := f.decode(bytes.NewReader(data))
	if err != nil {
		return nil, Image{}, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	palette := paletteOf(samplePixels(img))
	if !withImage {
		return palette, Image{}, nil
	}
	small, err := coverImage(img)
	return palette, small, err
}

// The largest size of the copy Cover returns: twice the size the job list
// shows it at, for high-density screens.
const (
	CoverWidth  = 320
	CoverHeight = 320
)

// coverQuality is enough for a picture shown at half its size.
const coverQuality = 80

func coverImage(img image.Image) (Image, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return Image{}, ErrUnsupported
	}
	scale := min(1, float64(CoverWidth)/float64(w), float64(CoverHeight)/float64(h))
	dw, dh := max(1, int(math.Round(float64(w)*scale))), max(1, int(math.Round(float64(h)*scale)))
	// JPEG has no alpha: transparent parts become white, not black.
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, xdraw.Over, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: coverQuality}); err != nil {
		return Image{}, fmt.Errorf("media: encode jpeg: %w", err)
	}
	return Image{Data: buf.Bytes(), ContentType: "image/jpeg", Ext: ".jpg", Width: dw, Height: dh}, nil
}

type rgb struct{ r, g, b uint8 }

func (c rgb) hex() string { return fmt.Sprintf("#%02x%02x%02x", c.r, c.g, c.b) }

// samplePixels shrinks img to fit a paletteSample square and returns its
// mostly opaque pixels.
func samplePixels(img image.Image) []rgb {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if s := max(w, h); s > paletteSample {
		w = max(1, int(math.Round(float64(w)*paletteSample/float64(s))))
		h = max(1, int(math.Round(float64(h)*paletteSample/float64(s))))
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), img, b, xdraw.Src, nil)
	px := make([]rgb, 0, w*h)
	for i := 0; i+3 < len(dst.Pix); i += 4 {
		a := uint32(dst.Pix[i+3])
		if a < 128 {
			continue
		}
		// RGBA is premultiplied.
		un := func(v uint8) uint8 { return uint8(min(uint32(v)*255/a, 255)) }
		px = append(px, rgb{un(dst.Pix[i]), un(dst.Pix[i+1]), un(dst.Pix[i+2])})
	}
	return px
}

// cluster is a colour and the number of pixels it stands for.
type cluster struct {
	c   rgb
	lab [3]float64
	n   int
}

// paletteOf picks the palette from the sampled pixels: a median cut, then
// similar colours merged, then ranked by how much of the image they cover.
func paletteOf(px []rgb) []string {
	out := []string{}
	if len(px) == 0 {
		return out
	}
	var merged []cluster
	for _, c := range medianCut(px, paletteBoxes) {
		if i := slices.IndexFunc(merged, func(m cluster) bool { return deltaE(m.lab, c.lab) < paletteMinDistance }); i >= 0 {
			m := &merged[i]
			m.c = mix(m.c, m.n, c.c, c.n)
			m.n += c.n
			m.lab = toLab(m.c)
			continue
		}
		merged = append(merged, c)
	}

	weight := func(c cluster) float64 {
		if extreme(c.lab) {
			return float64(c.n) * extremeWeight
		}
		return float64(c.n)
	}
	slices.SortStableFunc(merged, func(a, b cluster) int {
		if wa, wb := weight(a), weight(b); wa != wb {
			if wa > wb {
				return -1
			}
			return 1
		}
		return compareRGB(a.c, b.c)
	})
	var picked []cluster
	for i, c := range merged {
		if len(picked) == PaletteSize {
			break
		}
		if i > 0 && float64(c.n) < float64(len(px))*paletteMinShare {
			continue
		}
		if slices.ContainsFunc(picked, func(p cluster) bool { return deltaE(p.lab, c.lab) < paletteMinDistance }) {
			continue
		}
		picked = append(picked, c)
		out = append(out, c.c.hex())
	}
	return out
}

// medianCut splits the pixels into at most n boxes, largest first, and
// returns each box's average colour. It reorders px.
func medianCut(px []rgb, n int) []cluster {
	boxes := [][]rgb{px}
	for len(boxes) < n {
		best, bestCh, bestScore := -1, 0, 0
		for i, b := range boxes {
			ch, rng := widestChannel(b)
			// Large boxes with a wide spread are split first.
			if score := rng * len(b); rng > 0 && score > bestScore {
				best, bestCh, bestScore = i, ch, score
			}
		}
		if best < 0 {
			break // every box holds one colour
		}
		b := boxes[best]
		slices.SortFunc(b, func(x, y rgb) int {
			if d := int(channel(x, bestCh)) - int(channel(y, bestCh)); d != 0 {
				return d
			}
			return compareRGB(x, y)
		})
		mid := len(b) / 2
		boxes[best] = b[:mid]
		boxes = slices.Insert(boxes, best+1, b[mid:])
	}
	out := make([]cluster, 0, len(boxes))
	for _, b := range boxes {
		var r, g, bl int
		for _, p := range b {
			r, g, bl = r+int(p.r), g+int(p.g), bl+int(p.b)
		}
		k := len(b)
		c := rgb{uint8((r + k/2) / k), uint8((g + k/2) / k), uint8((bl + k/2) / k)}
		out = append(out, cluster{c: c, lab: toLab(c), n: k})
	}
	// Largest first, so merging keeps the colour of the bigger area.
	slices.SortStableFunc(out, func(a, b cluster) int {
		if a.n != b.n {
			return b.n - a.n
		}
		return compareRGB(a.c, b.c)
	})
	return out
}

func channel(c rgb, ch int) uint8 {
	switch ch {
	case 0:
		return c.r
	case 1:
		return c.g
	}
	return c.b
}

// widestChannel returns the channel with the largest range in px, and the
// range.
func widestChannel(px []rgb) (int, int) {
	lo, hi := [3]int{255, 255, 255}, [3]int{}
	for _, p := range px {
		for ch, v := range [3]uint8{p.r, p.g, p.b} {
			lo[ch], hi[ch] = min(lo[ch], int(v)), max(hi[ch], int(v))
		}
	}
	best, rng := 0, -1
	for ch := range 3 {
		if d := hi[ch] - lo[ch]; d > rng {
			best, rng = ch, d
		}
	}
	return best, rng
}

func compareRGB(a, b rgb) int {
	return (int(a.r)<<16 | int(a.g)<<8 | int(a.b)) - (int(b.r)<<16 | int(b.g)<<8 | int(b.b))
}

// mix returns the average of a and b, weighted by their pixel counts.
func mix(a rgb, na int, b rgb, nb int) rgb {
	t := na + nb
	f := func(x, y uint8) uint8 { return uint8((int(x)*na + int(y)*nb + t/2) / t) }
	return rgb{f(a.r, b.r), f(a.g, b.g), f(a.b, b.b)}
}

// extreme reports a near-black or near-white (barely tinted) colour.
func extreme(lab [3]float64) bool {
	return lab[0] < 10 || (lab[0] > 94 && math.Hypot(lab[1], lab[2]) < 8)
}

// toLab converts an sRGB colour to CIE L*a*b* (D65).
func toLab(c rgb) [3]float64 {
	lin := func(v uint8) float64 {
		s := float64(v) / 255
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	r, g, b := lin(c.r), lin(c.g), lin(c.b)
	x := (0.4124*r + 0.3576*g + 0.1805*b) / 0.95047
	y := 0.2126*r + 0.7152*g + 0.0722*b
	z := (0.0193*r + 0.1192*g + 0.9505*b) / 1.08883
	f := func(t float64) float64 {
		if t > 216.0/24389 {
			return math.Cbrt(t)
		}
		return (24389.0/27*t + 16) / 116
	}
	fx, fy, fz := f(x), f(y), f(z)
	return [3]float64{116*fy - 16, 500 * (fx - fy), 200 * (fy - fz)}
}

// deltaE is the CIE76 colour difference.
func deltaE(a, b [3]float64) float64 {
	return math.Sqrt((a[0]-b[0])*(a[0]-b[0]) + (a[1]-b[1])*(a[1]-b[1]) + (a[2]-b[2])*(a[2]-b[2]))
}
