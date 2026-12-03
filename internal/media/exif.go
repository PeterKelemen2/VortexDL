package media

import (
	"bytes"
	"encoding/binary"
)

// This file finds the EXIF orientation tag. Every read is bounds-checked, and
// anything unexpected means "no orientation" (1), never a panic.

const exifHeader = "Exif\x00\x00"

// orientation returns the EXIF orientation of an image, 1 to 8. It is 1 when
// the image has no EXIF data or the data is unusable.
func orientation(f format, data []byte) int {
	var tiff []byte
	switch f {
	case formatJPEG:
		tiff = jpegExif(data)
	case formatPNG:
		tiff = pngExif(data)
	case formatWebP:
		tiff = webpChunk(data, "EXIF")
	}
	// Some writers keep the JPEG "Exif\0\0" prefix in PNG and WebP chunks.
	tiff = bytes.TrimPrefix(tiff, []byte(exifHeader))
	return tiffOrientation(tiff)
}

// jpegExif returns the TIFF data of the first Exif APP1 segment.
func jpegExif(data []byte) []byte {
	i := 2 // Skip SOI.
	for i+4 <= len(data) {
		if data[i] != 0xFF {
			return nil
		}
		marker := data[i+1]
		switch {
		case marker == 0xFF: // Fill byte.
			i++
			continue
		case marker == 0x01 || marker >= 0xD0 && marker <= 0xD8: // No length.
			i += 2
			continue
		case marker == 0xD9 || marker == 0xDA: // EOI or start of scan.
			return nil
		}
		n := int(binary.BigEndian.Uint16(data[i+2:]))
		if n < 2 || i+2+n > len(data) {
			return nil
		}
		seg := data[i+4 : i+2+n]
		if marker == 0xE1 && bytes.HasPrefix(seg, []byte(exifHeader)) {
			return seg[len(exifHeader):]
		}
		i += 2 + n
	}
	return nil
}

// pngExif returns the contents of the eXIf chunk.
func pngExif(data []byte) []byte {
	i := 8 // Skip the signature.
	for i+8 <= len(data) {
		n := binary.BigEndian.Uint32(data[i:])
		typ := string(data[i+4 : i+8])
		if uint64(n) > uint64(len(data)-i-8) {
			return nil
		}
		body := data[i+8 : i+8+int(n)]
		switch typ {
		case "eXIf":
			return body
		case "IEND":
			return nil
		}
		i += 8 + int(n) + 4 // Length, type, body and CRC.
	}
	return nil
}

// webpChunk returns the body of the first RIFF chunk with the given ID.
func webpChunk(data []byte, id string) []byte {
	i := 12 // Skip "RIFF", the size and "WEBP".
	for i+8 <= len(data) {
		fourcc := string(data[i : i+4])
		n := binary.LittleEndian.Uint32(data[i+4:])
		if uint64(n) > uint64(len(data)-i-8) {
			return nil
		}
		if fourcc == id {
			return data[i+8 : i+8+int(n)]
		}
		i += 8 + int(n) + int(n&1) // Chunks are padded to an even size.
	}
	return nil
}

// webpAnimated reports whether a WebP file is animated. The decoder supports
// still images only.
func webpAnimated(data []byte) bool {
	const animationBit = 1 << 1
	if x := webpChunk(data, "VP8X"); len(x) > 0 && x[0]&animationBit != 0 {
		return true
	}
	return webpChunk(data, "ANIM") != nil || webpChunk(data, "ANMF") != nil
}

// tiffOrientation reads tag 0x0112 from IFD0 of TIFF-structured EXIF data.
func tiffOrientation(b []byte) int {
	if len(b) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(b[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	if bo.Uint16(b[2:]) != 42 {
		return 1
	}
	ifd := uint64(bo.Uint32(b[4:]))
	if ifd+2 > uint64(len(b)) {
		return 1
	}
	count := uint64(bo.Uint16(b[ifd:]))
	for k := range count {
		e := ifd + 2 + 12*k
		if e+12 > uint64(len(b)) {
			return 1
		}
		if bo.Uint16(b[e:]) != 0x0112 {
			continue
		}
		var v uint32
		switch bo.Uint16(b[e+2:]) {
		case 3: // SHORT
			v = uint32(bo.Uint16(b[e+8:]))
		case 4: // LONG
			v = bo.Uint32(b[e+8:])
		default:
			return 1
		}
		if v < 1 || v > 8 {
			return 1
		}
		return int(v)
	}
	return 1
}
