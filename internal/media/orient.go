package media

import "image"

// orient returns src transformed for display according to EXIF orientation o.
// src must have its bounds at the origin.
//
// For an output pixel (x, y), the source pixel is (sx, sy) with
//
//	1: (x, y)          identity
//	2: (W-1-x, y)      mirror horizontally
//	3: (W-1-x, H-1-y)  rotate 180°
//	4: (x, H-1-y)      mirror vertically
//	5: (y, x)          transpose
//	6: (y, H-1-x)      rotate 90° clockwise
//	7: (W-1-y, H-1-x)  transverse
//	8: (W-1-y, x)      rotate 90° counter-clockwise
//
// where W×H is the source size. Orientations 5 to 8 swap width and height.
func orient(src *image.RGBA, o int) *image.RGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	// sx = x0 + ax*x + bx*y and sy = y0 + ay*x + by*y.
	var x0, ax, bx, y0, ay, by int
	switch o {
	case 2:
		x0, ax, by = w-1, -1, 1
	case 3:
		x0, ax, y0, by = w-1, -1, h-1, -1
	case 4:
		ax, y0, by = 1, h-1, -1
	case 5:
		bx, ay = 1, 1
	case 6:
		bx, y0, ay = 1, h-1, -1
	case 7:
		x0, bx, y0, ay = w-1, -1, h-1, -1
	case 8:
		x0, bx, ay = w-1, -1, 1
	default:
		return src
	}
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))

	// Walk the source with byte steps instead of computing every offset.
	stepX := ax*4 + ay*src.Stride
	stepY := bx*4 + by*src.Stride
	row := x0*4 + y0*src.Stride
	for y := range dh {
		s := row
		d := dst.Pix[y*dst.Stride : y*dst.Stride+dw*4]
		for x := 0; x < len(d); x += 4 {
			copy(d[x:x+4], src.Pix[s:s+4])
			s += stepX
		}
		row += stepY
	}
	return dst
}
