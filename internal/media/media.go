// Package media turns uploaded profile images into safe, re-encoded files.
//
// Normalize checks an upload and re-encodes it as the "master": the full
// image with its EXIF orientation applied and all metadata removed. Variants
// cuts a square crop out of a master and scales it to the avatar, thumbnail
// and preview sizes. Output is JPEG for opaque images and PNG otherwise. The
// original upload is never needed again after Normalize.
package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
)

// The errors map to the API error codes of the avatar endpoints.
var (
	ErrUnsupported = errors.New("unsupported_image")
	ErrTooLarge    = errors.New("image_too_large")
	ErrDimensions  = errors.New("image_dimensions_too_large")
	ErrBadCrop     = errors.New("invalid crop")
)

// Variant names, as used in the API and as keys of the Variants result.
const (
	VariantAvatar    = "avatar"
	VariantThumbnail = "thumbnail"
	VariantPreview   = "preview"
	VariantMaster    = "master"
)

// MinSide is the smallest accepted width or height of an upload, and the
// smallest crop size. It matches the minimum of CropRequest.size in the API,
// so every accepted image can be cropped.
const MinSide = 32

// variantSizes is ordered largest first; see Variants.
var variantSizes = []struct {
	name string
	size int
}{
	{VariantPreview, 420},
	{VariantThumbnail, 200},
	{VariantAvatar, 120},
}

// Limits bound what Normalize accepts. A zero field means its default.
type Limits struct {
	MaxBytes  int64
	MaxPixels int
	MaxSide   int
}

// DefaultLimits returns 5 MB, 16 megapixels and 8000 px on a side.
func DefaultLimits() Limits {
	return Limits{MaxBytes: 5 << 20, MaxPixels: 16_000_000, MaxSide: 8000}
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits()
	if l.MaxBytes <= 0 {
		l.MaxBytes = d.MaxBytes
	}
	if l.MaxPixels <= 0 {
		l.MaxPixels = d.MaxPixels
	}
	if l.MaxSide <= 0 {
		l.MaxSide = d.MaxSide
	}
	return l
}

// Image is a re-encoded image. ContentType is image/jpeg or image/png, and
// Ext is the matching file extension with its dot.
type Image struct {
	Data        []byte
	ContentType string
	Ext         string
	Width       int
	Height      int
}

// Crop is a square region of the master, in master pixels.
type Crop struct {
	X, Y, Size int
}

// Decoding, resizing and encoding are CPU and memory heavy: a hostile 16 MP
// 16-bit PNG needs about 250 MB while it is decoded and oriented. One image
// at a time keeps that the peak on a small home server (profile photos are
// rare), and a burst of uploads can't starve the API.
var slots = make(chan struct{}, 1)

func acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func release() { <-slots }

// Normalize reads an upload of at most lim.MaxBytes from r and returns the
// master. It detects the type from the bytes, checks the dimensions before
// decoding, applies the EXIF orientation and re-encodes the image, which
// drops all metadata.
func Normalize(ctx context.Context, r io.Reader, lim Limits) (Image, error) {
	lim = lim.withDefaults()
	data, err := readLimited(r, lim.MaxBytes)
	if err != nil {
		return Image{}, err
	}
	f, err := sniff(data)
	if err != nil {
		return Image{}, err
	}
	if err := checkConfig(f, data, lim); err != nil {
		return Image{}, err
	}
	if f == formatWebP && webpAnimated(data) {
		return Image{}, fmt.Errorf("%w: animated WebP", ErrUnsupported)
	}

	if err := acquire(ctx); err != nil {
		return Image{}, err
	}
	defer release()

	img, err := f.decode(bytes.NewReader(data))
	if err != nil {
		return Image{}, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	if o := orientation(f, data); o > 1 {
		img = orient(toRGBA(img), o)
	}
	if err := ctx.Err(); err != nil {
		return Image{}, err
	}
	return encode(img, isOpaque(img))
}

// Variants crops a master made by Normalize and returns the avatar,
// thumbnail and preview squares, keyed by variant name. Crops smaller than a
// variant are scaled up, so every variant has its exact size. All variants
// share one format: JPEG when the crop is opaque, PNG otherwise.
func Variants(ctx context.Context, master []byte, c Crop) (map[string]Image, error) {
	f, err := sniff(master)
	if err != nil {
		return nil, err
	}
	if err := checkConfig(f, master, DefaultLimits()); err != nil {
		return nil, err
	}

	if err := acquire(ctx); err != nil {
		return nil, err
	}
	defer release()

	src, err := f.decode(bytes.NewReader(master))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	rect, err := cropRect(src.Bounds(), c)
	if err != nil {
		return nil, err
	}
	opaque := isOpaque(subImage(src, rect))

	// Once a crop has been shrunk to the preview, the smaller sizes are made
	// from the preview. That is much faster for a large crop and looks the same.
	out := make(map[string]Image, len(variantSizes))
	for _, v := range variantSizes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dst := scale(src, rect, v.size)
		if rect.Dx() > v.size {
			src, rect = dst, dst.Bounds()
		}
		im, err := encode(dst, opaque)
		if err != nil {
			return nil, err
		}
		out[v.name] = im
	}
	return out, nil
}

// readLimited reads all of r, or fails with ErrTooLarge after limit bytes.
func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return nil, ErrTooLarge
	}
	if err != nil {
		return nil, fmt.Errorf("media: read upload: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, ErrTooLarge
	}
	return data, nil
}

// checkConfig reads only the image header, so a small file that claims huge
// dimensions is refused before any pixel memory is allocated.
func checkConfig(f format, data []byte, lim Limits) error {
	cfg, err := f.decodeConfig(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	w, h := cfg.Width, cfg.Height
	if w <= 0 || h <= 0 {
		return fmt.Errorf("%w: empty image", ErrUnsupported)
	}
	if w > lim.MaxSide || h > lim.MaxSide || int64(w)*int64(h) > int64(lim.MaxPixels) {
		return ErrDimensions
	}
	if w < MinSide || h < MinSide {
		return fmt.Errorf("%w: smaller than %d px", ErrUnsupported, MinSide)
	}
	return nil
}

// cropRect checks c against the image bounds b and returns the region.
func cropRect(b image.Rectangle, c Crop) (image.Rectangle, error) {
	if c.X < 0 || c.Y < 0 || c.Size < MinSide ||
		c.X > b.Dx()-c.Size || c.Y > b.Dy()-c.Size {
		return image.Rectangle{}, ErrBadCrop
	}
	return image.Rect(c.X, c.Y, c.X+c.Size, c.Y+c.Size).Add(b.Min), nil
}
