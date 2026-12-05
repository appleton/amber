package acpnav

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"io"

	"golang.org/x/image/riff"
	"golang.org/x/image/webp"
)

// An ICO directory points at PNG images or device-independent bitmaps. Check
// each frame so a browser can select any size without encountering bad data.
func validProjectICO(data []byte) bool {
	if len(data) < 6 {
		return false
	}
	const entrySize = 16
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	imagesStart := 6 + count*entrySize
	if count == 0 || imagesStart > len(data) {
		return false
	}
	for i := 6; i < imagesStart; i += entrySize {
		entry := data[i : i+entrySize]
		size := int(binary.LittleEndian.Uint32(entry[8:12]))
		offset := int(binary.LittleEndian.Uint32(entry[12:16]))
		if offset < imagesStart || offset > len(data) || size <= 0 || size > len(data)-offset {
			return false
		}
		frame := data[offset : offset+size]
		if bytes.HasPrefix(frame, []byte("\x89PNG\r\n\x1a\n")) {
			config, err := png.DecodeConfig(bytes.NewReader(frame))
			if err != nil || config.Width > 256 || config.Height > 256 {
				return false
			}
			if _, err := png.Decode(bytes.NewReader(frame)); err != nil {
				return false
			}
		} else if !validICOBitmap(frame) {
			return false
		}
	}
	return true
}

func validICOBitmap(frame []byte) bool {
	if len(frame) < 12 {
		return false
	}
	header := int(binary.LittleEndian.Uint32(frame[:4]))
	var width, height, planes, bits, palette, masks, compression int
	paletteEntrySize := 4
	switch {
	case header == 12:
		width = int(binary.LittleEndian.Uint16(frame[4:6]))
		height = int(binary.LittleEndian.Uint16(frame[6:8]))
		planes = int(binary.LittleEndian.Uint16(frame[8:10]))
		bits = int(binary.LittleEndian.Uint16(frame[10:12]))
		paletteEntrySize = 3
	case header >= 40 && header <= len(frame):
		width = int(binary.LittleEndian.Uint32(frame[4:8]))
		height = int(binary.LittleEndian.Uint32(frame[8:12]))
		planes = int(binary.LittleEndian.Uint16(frame[12:14]))
		bits = int(binary.LittleEndian.Uint16(frame[14:16]))
		compression = int(binary.LittleEndian.Uint32(frame[16:20]))
		palette = int(binary.LittleEndian.Uint32(frame[32:36]))
		if header == 40 && compression == 3 {
			masks = 12
		} else if header == 40 && compression == 6 {
			masks = 16
		}
	default:
		return false
	}
	if width < 1 || width > 256 || height < 2 || height > 512 || height%2 != 0 || planes != 1 {
		return false
	}
	switch bits {
	case 1, 4, 8, 16, 24, 32:
	default:
		return false
	}
	if compression != 0 && compression != 3 && compression != 6 {
		return false
	}
	if bits <= 8 && palette == 0 {
		palette = 1 << bits
	}
	stride := (width*bits + 31) / 32 * 4
	rows := height / 2 // The stored height includes the image and its AND mask.
	size := header + masks + palette*paletteEntrySize + rows*stride
	if bits != 32 {
		size += rows * ((width + 31) / 32 * 4)
	}
	return size <= len(frame)
}

func validProjectWebP(data []byte) bool {
	if len(data) < 12 || int(binary.LittleEndian.Uint32(data[4:8])) != len(data)-8 {
		return false
	}
	_, file, err := riff.NewReader(bytes.NewReader(data))
	if err != nil {
		return false
	}
	animated := len(data) >= 30 && string(data[12:16]) == "VP8X" && data[20]&0x02 != 0
	var canvas image.Point
	frames := 0
	for {
		chunk, length, contents, err := file.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return false
		}
		switch string(chunk[:]) {
		case "VP8X":
			var header [10]byte
			if _, err := io.ReadFull(contents, header[:]); err != nil || length != 10 {
				return false
			}
			canvas = webPSize(header[4:])
			if canvas.X > 2048 || canvas.Y > 2048 {
				return false
			}
		case "ANMF":
			frame, err := io.ReadAll(contents)
			if err != nil || !animated || !validAnimatedWebPFrame(frame, canvas) {
				return false
			}
			frames++
		}
	}
	if animated {
		return frames > 0
	}
	return decodeProjectWebP(data)
}

func validAnimatedWebPFrame(frame []byte, canvas image.Point) bool {
	const frameHeaderSize = 16
	if len(frame) < frameHeaderSize+8 {
		return false
	}
	// Animation offsets encode half the pixel coordinates.
	origin := image.Pt(2*webPUint24(frame[:3]), 2*webPUint24(frame[3:6]))
	end := origin.Add(webPSize(frame[6:12]))
	if end.X > canvas.X || end.Y > canvas.Y {
		return false
	}
	// Wrap the frame's image chunks as a standalone WebP for the same decoder.
	payload := frame[frameHeaderSize:]
	still := make([]byte, 30, 30+len(payload))
	copy(still, "RIFF\x00\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00")
	binary.LittleEndian.PutUint32(still[4:8], uint32(len(still)+len(payload)-8))
	if string(payload[:4]) == "ALPH" {
		still[20] = 0x10
	}
	copy(still[24:30], frame[6:12])
	return decodeProjectWebP(append(still, payload...))
}

func webPSize(size []byte) image.Point {
	// A WebP extended header encodes width minus one and height minus one
	// as separate little-endian 24-bit fields.
	return image.Pt(webPUint24(size[:3])+1, webPUint24(size[3:])+1)
}

func webPUint24(data []byte) int {
	return int(data[0]) | int(data[1])<<8 | int(data[2])<<16
}

func decodeProjectWebP(data []byte) bool {
	config, err := webp.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 2048 || config.Height > 2048 {
		return false
	}
	_, err = webp.Decode(bytes.NewReader(data))
	return err == nil
}
