package tools

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
)

// maxGraphicsReadBytes bounds image payloads accepted into the conversation.
const maxGraphicsReadBytes = 8 << 20

// ReadGraphics loads an image file (PNG, JPEG, GIF, WebP, BMP) from the
// workspace so the model can inspect it visually. The image bytes are
// attached to the conversation as an inline data part; the textual Result
// summary describes what was attached.
func (w *Workspace) ReadGraphics(path string) Result {
	return w.ReadGraphicsContext(context.Background(), path)
}

func (w *Workspace) ReadGraphicsContext(ctx context.Context, path string) Result {
	if ctx == nil {
		ctx = context.Background()
	}
	if !w.AuthorizeContext(ctx, "read_graphics", path, false) || ctx.Err() != nil {
		return Result{Output: "PERMISSION_DENIED: read_graphics", OK: false}
	}
	p, err := w.safe(path)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	info, err := os.Stat(p)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if info.IsDir() {
		return Result{Output: "path is a directory, not a graphics file", OK: false}
	}
	if info.Size() > maxGraphicsReadBytes {
		return Result{Output: fmt.Sprintf("image exceeds %d byte limit (%d bytes)", maxGraphicsReadBytes, info.Size()), OK: false}
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	mime, format := sniffImageFormat(data)
	if mime == "" {
		return Result{Output: "unsupported image format; supported: PNG, JPEG, GIF, WebP, BMP", OK: false}
	}
	width, height := imageDimensions(data, format)
	dims := ""
	if width > 0 && height > 0 {
		dims = fmt.Sprintf(", %dx%d", width, height)
	}
	output := fmt.Sprintf("loaded %s (%s%s, %d bytes); the image is attached to this turn for visual inspection", rel(w.workspaceRoot(), p), strings.ToUpper(format), dims, len(data))
	if len(data) > 1<<20 || width > 2048 || height > 2048 {
		output += "; large image, consider a smaller screenshot to bound request payload size"
	}
	return Result{
		Output:    output,
		OK:        true,
		ImageData: data,
		ImageMime: mime,
	}
}

// sniffImageFormat detects supported raster image formats by magic bytes.
func sniffImageFormat(data []byte) (mime, format string) {
	switch {
	case len(data) >= 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n":
		return "image/png", "png"
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "image/jpeg", "jpeg"
	case len(data) >= 6 && string(data[:6]) == "GIF87a", len(data) >= 6 && string(data[:6]) == "GIF89a":
		return "image/gif", "gif"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp", "webp"
	case len(data) >= 2 && data[0] == 'B' && data[1] == 'M':
		return "image/bmp", "bmp"
	default:
		return "", ""
	}
}

// imageDimensions extracts pixel dimensions from the image header without
// decoding pixel data. Returns zeros when the header cannot be parsed.
func imageDimensions(data []byte, format string) (width, height int) {
	switch format {
	case "png":
		if len(data) >= 24 {
			return int(binary.BigEndian.Uint32(data[16:20])), int(binary.BigEndian.Uint32(data[20:24]))
		}
	case "gif":
		if len(data) >= 10 {
			return int(binary.LittleEndian.Uint16(data[6:8])), int(binary.LittleEndian.Uint16(data[8:10]))
		}
	case "bmp":
		if len(data) >= 26 {
			w := int(int32(binary.LittleEndian.Uint32(data[18:22])))
			h := int(int32(binary.LittleEndian.Uint32(data[22:26])))
			if h < 0 {
				h = -h
			}
			return w, h
		}
	case "jpeg":
		return jpegDimensions(data)
	case "webp":
		return webpDimensions(data)
	}
	return 0, 0
}

// jpegDimensions scans JPEG markers for a SOF frame header.
func jpegDimensions(data []byte) (width, height int) {
	offset := 2
	for offset+9 < len(data) {
		if data[offset] != 0xff {
			offset++
			continue
		}
		marker := data[offset+1]
		switch {
		case marker == 0xd8 || (marker >= 0xd0 && marker <= 0xd9):
			offset += 2
		case marker == 0xc0 || marker == 0xc1 || marker == 0xc2 || marker == 0xc3 ||
			marker == 0xc5 || marker == 0xc6 || marker == 0xc7 ||
			marker == 0xc9 || marker == 0xca || marker == 0xcb ||
			marker == 0xcd || marker == 0xce || marker == 0xcf:
			if offset+9 < len(data) {
				height = int(binary.BigEndian.Uint16(data[offset+5 : offset+7]))
				width = int(binary.BigEndian.Uint16(data[offset+7 : offset+9]))
			}
			return width, height
		default:
			if offset+3 < len(data) {
				segment := int(binary.BigEndian.Uint16(data[offset+2 : offset+4]))
				if segment <= 0 {
					return 0, 0
				}
				offset += 2 + segment
			} else {
				return 0, 0
			}
		}
	}
	return 0, 0
}

// webpDimensions reads dimensions from VP8, VP8L or VP8X chunk headers.
func webpDimensions(data []byte) (width, height int) {
	if len(data) < 30 {
		return 0, 0
	}
	switch string(data[12:16]) {
	case "VP8 ":
		if data[23] != 0x9d || data[24] != 0x01 || data[25] != 0x2a {
			return 0, 0
		}
		return int(binary.LittleEndian.Uint16(data[26:28]) & 0x3fff), int(binary.LittleEndian.Uint16(data[28:30]) & 0x3fff)
	case "VP8L":
		if data[20] != 0x2f {
			return 0, 0
		}
		bits := binary.LittleEndian.Uint32(data[21:25])
		return int(bits&0x3fff) + 1, int((bits>>14)&0x3fff) + 1
	case "VP8X":
		width := 1 + int(data[24]) + int(data[25])<<8 + int(data[26])<<16
		height := 1 + int(data[27]) + int(data[28])<<8 + int(data[29])<<16
		return width, height
	default:
		return 0, 0
	}
}
