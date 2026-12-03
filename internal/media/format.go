package media

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

// jpegQuality is high enough that a master cropped and scaled again shows
// no visible generation loss.
const jpegQuality = 90

type format int

const (
	formatJPEG format = iota + 1
	formatPNG
	formatWebP
)

// sniff detects the format from the content. http.DetectContentType does the
// matching, and the magic bytes are checked again so the allowlist doesn't
// depend on how the sniffing algorithm evolves.
func sniff(data []byte) (format, error) {
	switch http.DetectContentType(data) {
	case "image/jpeg":
		if bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}) {
			return formatJPEG, nil
		}
	case "image/png":
		if bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
			return formatPNG, nil
		}
	case "image/webp":
		if len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
			return formatWebP, nil
		}
	}
	return 0, ErrUnsupported
}

func (f format) decodeConfig(r io.Reader) (image.Config, error) {
	switch f {
	case formatJPEG:
		return jpeg.DecodeConfig(r)
	case formatPNG:
		return png.DecodeConfig(r)
	case formatWebP:
		return webp.DecodeConfig(r)
	}
	return image.Config{}, ErrUnsupported
}

func (f format) decode(r io.Reader) (image.Image, error) {
	switch f {
	case formatJPEG:
		return jpeg.Decode(r)
	case formatPNG:
		return png.Decode(r)
	case formatWebP:
		return webp.Decode(r)
	}
	return nil, ErrUnsupported
}

// encode writes img as JPEG when opaque is true and as PNG otherwise. Neither
// encoder writes any metadata.
func encode(img image.Image, opaque bool) (Image, error) {
	var buf bytes.Buffer
	out := Image{Width: img.Bounds().Dx(), Height: img.Bounds().Dy()}
	if opaque {
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
			return Image{}, fmt.Errorf("media: encode jpeg: %w", err)
		}
		out.ContentType, out.Ext = "image/jpeg", ".jpg"
	} else {
		if err := png.Encode(&buf, img); err != nil {
			return Image{}, fmt.Errorf("media: encode png: %w", err)
		}
		out.ContentType, out.Ext = "image/png", ".png"
	}
	out.Data = buf.Bytes()
	return out, nil
}

// isOpaque reports whether every pixel of img is fully opaque. All image types
// of the standard decoders have an Opaque method.
func isOpaque(img image.Image) bool {
	o, ok := img.(interface{ Opaque() bool })
	return ok && o.Opaque()
}

func subImage(img image.Image, r image.Rectangle) image.Image {
	if s, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	}); ok {
		return s.SubImage(r)
	}
	return img
}

// toRGBA copies img into an RGBA image whose bounds start at the origin.
func toRGBA(img image.Image) *image.RGBA {
	b := img.Bounds()
	if m, ok := img.(*image.RGBA); ok && b.Min == (image.Point{}) {
		return m
	}
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	return dst
}

// scale resizes the region r of src to a size×size square. Catmull-Rom
// filters properly when shrinking and stays sharp when enlarging.
func scale(src image.Image, r image.Rectangle, size int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, r, xdraw.Src, nil)
	return dst
}
