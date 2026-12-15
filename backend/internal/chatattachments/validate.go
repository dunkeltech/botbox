// SPDX-License-Identifier: AGPL-3.0-only

// Package chatattachments validates, inspects, downscales, and stores image attachments for chats.
package chatattachments

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/image/webp"
)

const (
	// MaxAttachmentBytes bounds individual image attachments to 5 MiB.
	MaxAttachmentBytes = 5 << 20
	// MaxAttachmentsPerMessage bounds images attached to a single message or bot turn.
	MaxAttachmentsPerMessage = 4
	// MaxImageEdge bounds decoded image width and height to prevent pixel-flood exhaustion.
	MaxImageEdge = 16384
	// MaxLLMImageRawBytes keeps base64-encoded image blocks under 4.7 MiB for provider APIs.
	MaxLLMImageRawBytes = 3_500_000
	// MaxLLMImageEdge caps the long edge of downscaled LLM copies while preserving aspect ratio.
	MaxLLMImageEdge = 2048
	// StagedRelDir is the fixed subdirectory inside /home/bot where turn images are staged.
	StagedRelDir = ".botbox/attachments"
)

var (
	// ErrTooLarge indicates an attachment exceeded MaxAttachmentBytes.
	ErrTooLarge = errors.New("image exceeds maximum allowed size")
	// ErrEmpty indicates an empty payload.
	ErrEmpty = errors.New("image payload is empty")
	// ErrUnsupportedType indicates the payload magic bytes do not match PNG, JPEG, WebP, or GIF.
	ErrUnsupportedType = errors.New("unsupported image format; only PNG, JPEG, WebP, and GIF are allowed")
	// ErrInvalidImage indicates corrupted headers or out-of-range dimensions.
	ErrInvalidImage = errors.New("invalid or corrupted image")
)

// Info describes a validated image payload.
type Info struct {
	MIME      string
	Ext       string
	Width     int32
	Height    int32
	SizeBytes int32
	SHA256    [32]byte
}

// DetectAndInspect validates magic bytes, size bounds, and image dimensions.
// It never trusts client-supplied Content-Type headers or filename extensions.
func DetectAndInspect(data []byte) (Info, error) {
	if len(data) == 0 {
		return Info{}, ErrEmpty
	}
	if len(data) > MaxAttachmentBytes {
		return Info{}, ErrTooLarge
	}
	mimeType, ext, ok := detectMIME(data)
	if !ok {
		return Info{}, ErrUnsupportedType
	}
	var cfg image.Config
	var err error
	if mimeType == "image/webp" {
		cfg, err = webp.DecodeConfig(bytes.NewReader(data))
	} else {
		cfg, _, err = image.DecodeConfig(bytes.NewReader(data))
	}
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxImageEdge || cfg.Height > MaxImageEdge {
		return Info{}, ErrInvalidImage
	}
	// Reject decompression bombs (e.g. a 16384x16384 1-bit image would allocate >1 GiB when decoded).
	if int64(cfg.Width)*int64(cfg.Height) > 64_000_000 {
		return Info{}, ErrInvalidImage
	}
	return Info{
		MIME:      mimeType,
		Ext:       ext,
		Width:     int32(cfg.Width),  // #nosec G115 -- bounded by MaxImageEdge
		Height:    int32(cfg.Height), // #nosec G115 -- bounded by MaxImageEdge
		SizeBytes: int32(len(data)),  // #nosec G115 -- bounded by MaxAttachmentBytes
		SHA256:    sha256.Sum256(data),
	}, nil
}

func detectMIME(data []byte) (mimeType, ext string, ok bool) {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png", ".png", true
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "image/jpeg", ".jpg", true
	case len(data) >= 12 && bytes.Equal(data[0:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp", ".webp", true
	case len(data) >= 6 && (bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a"))):
		return "image/gif", ".gif", true
	default:
		return "", "", false
	}
}

// ExtensionForMIME returns the canonical file extension for a supported image MIME type.
func ExtensionForMIME(mimeType string) string {
	switch mimeType {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	default:
		return ""
	}
}

// StagedFilename returns the deterministic sandbox filename for an attachment ID.
// User-supplied filenames never determine paths inside /home/bot.
func StagedFilename(id uuid.UUID, mimeType string) string {
	ext := ExtensionForMIME(mimeType)
	if ext == "" {
		ext = ".img"
	}
	return id.String() + ext
}

// SanitizeFilename produces a safe display filename clamped to 120 runes.
func SanitizeFilename(raw, fallbackExt string) string {
	base := filepath.Base(strings.ReplaceAll(raw, "\\", "/"))
	var b strings.Builder
	count := 0
	for _, r := range base {
		if r == 0 || unicode.IsControl(r) || r == '/' || r == '\\' {
			continue
		}
		if count >= 120 {
			break
		}
		b.WriteRune(r)
		count++
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		if fallbackExt == "" || !strings.HasPrefix(fallbackExt, ".") {
			fallbackExt = ".png"
		}
		return "image" + fallbackExt
	}
	if !utf8.ValidString(cleaned) {
		return "image" + fallbackExt
	}
	return cleaned
}
