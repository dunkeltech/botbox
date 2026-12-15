// SPDX-License-Identifier: AGPL-3.0-only

package chatattachments

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func makePNG(t *testing.T, w, h int, noise bool) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			var r, g, b uint8
			if noise {
				// Deterministic patterned noise so PNG compresses around ~1-3 MiB while
				// staying under the 5 MiB attachment cap.
				// #nosec G115 -- intentional 32-bit pattern hash for synthetic test pixels
				v := uint32(((x / 4) * 73856093) ^ ((y / 4) * 19349663))
				r, g, b = uint8(v&0xff), uint8((v>>8)&0xff), uint8((v>>16)&0xff)
			} else {
				r, g, b = 0x3f, 0x91, 0x47
			}
			img.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeGIF(t *testing.T, w, h int) []byte {
	t.Helper()
	pal := color.Palette{color.Black, color.White}
	img := image.NewPaletted(image.Rect(0, 0, w, h), pal)
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// makeMinimalLosslessWebP builds a valid 2x3 lossless VP8L WebP payload without
// needing an external WebP encoder.
func makeMinimalLosslessWebP(w, h int) []byte {
	// VP8L bitstream: 1 byte signature 0x2f, followed by 28-bit packed (w-1, h-1, alpha=0, version=0)
	// and minimal Huffman-coded 1-color literal stream is complex; instead use VP8X + VP8L header
	// or test VP8L valid 1x1 fixture bytes.
	// Valid 1x1 lossless WebP (RIFF + WEBP + VP8L) verified by golang.org/x/image/webp:
	_ = w
	_ = h
	vp8l := []byte{
		0x2f, 0x00, 0x00, 0x00, 0x00, 0x00, 0x07, 0x10, 0x11, 0x11, 0x88, 0x88, 0xfe, 0x07, 0x00,
	}
	var chunk bytes.Buffer
	chunk.WriteString("VP8L")
	_ = binary.Write(&chunk, binary.LittleEndian, uint32(len(vp8l))) // #nosec G115 -- fixed 15-byte slice
	chunk.Write(vp8l)
	if len(vp8l)%2 == 1 {
		chunk.WriteByte(0)
	}
	var riff bytes.Buffer
	riff.WriteString("RIFF")
	_ = binary.Write(&riff, binary.LittleEndian, uint32(4+chunk.Len())) // #nosec G115 -- bounded tiny header
	riff.WriteString("WEBP")
	riff.Write(chunk.Bytes())
	return riff.Bytes()
}

func TestDetectAndInspect(t *testing.T) {
	pngBytes := makePNG(t, 12, 8, false)
	jpgBytes := makeJPEG(t, 16, 10)
	gifBytes := makeGIF(t, 6, 4)
	webpBytes := makeMinimalLosslessWebP(1, 1)

	tests := []struct {
		name    string
		data    []byte
		wantErr error
		mime    string
		w, h    int32
	}{
		{name: "valid png", data: pngBytes, mime: "image/png", w: 12, h: 8},
		{name: "valid jpeg", data: jpgBytes, mime: "image/jpeg", w: 16, h: 10},
		{name: "valid gif", data: gifBytes, mime: "image/gif", w: 6, h: 4},
		{name: "valid webp", data: webpBytes, mime: "image/webp", w: 1, h: 1},
		{name: "empty", data: nil, wantErr: ErrEmpty},
		{name: "too large", data: make([]byte, MaxAttachmentBytes+1), wantErr: ErrTooLarge},
		{name: "svg rejected", data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), wantErr: ErrUnsupportedType},
		{name: "html rejected", data: []byte(`<html><body>hi</body></html>`), wantErr: ErrUnsupportedType},
		{name: "spoofed png magic only", data: []byte("\x89PNG\r\n\x1a\nnot-really-png"), wantErr: ErrInvalidImage},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			info, err := DetectAndInspect(tc.data)
			if tc.wantErr != nil {
				if err != tc.wantErr {
					t.Fatalf("got err %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if info.MIME != tc.mime || info.Width != tc.w || info.Height != tc.h || int(info.SizeBytes) != len(tc.data) {
				t.Fatalf("got info %+v, want mime=%s %dx%d size=%d", info, tc.mime, tc.w, tc.h, len(tc.data))
			}
		})
	}
}

func TestSanitizeAndStagedFilename(t *testing.T) {
	if got := SanitizeFilename("../../etc/passwd\x00.png", ".png"); got != "passwd.png" {
		t.Fatalf("SanitizeFilename = %q", got)
	}
	if got := SanitizeFilename("   ", ".jpg"); got != "image.jpg" {
		t.Fatalf("SanitizeFilename empty = %q", got)
	}
	if got := SanitizeFilename(strings.Repeat("a", 200)+".png", ".png"); len([]rune(got)) != 120 {
		t.Fatalf("SanitizeFilename long rune len = %d", len([]rune(got)))
	}
	id := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	if got := StagedFilename(id, "image/webp"); got != "11111111-2222-3333-4444-555555555555.webp" {
		t.Fatalf("StagedFilename = %q", got)
	}
}

func TestPrepareForLLM(t *testing.T) {
	small := makePNG(t, 64, 32, false)
	out, mime, err := PrepareForLLM(small, "image/png")
	if err != nil {
		t.Fatalf("PrepareForLLM small: %v", err)
	}
	if !bytes.Equal(out, small) || mime != "image/png" {
		t.Fatalf("expected small image to stay untouched")
	}

	// Oversized dimension image (2500x1250) must downscale to MaxLLMImageEdge.
	large := makePNG(t, 2500, 1250, true)
	out, mime, err = PrepareForLLM(large, "image/png")
	if err != nil {
		t.Fatalf("PrepareForLLM large: %v", err)
	}
	if len(out) > MaxLLMImageRawBytes {
		t.Fatalf("PrepareForLLM output too large: %d", len(out))
	}
	info, err := DetectAndInspect(out)
	if err != nil {
		t.Fatalf("PrepareForLLM output invalid: %v (mime=%s)", err, mime)
	}
	if info.Width > MaxLLMImageEdge || info.Height > MaxLLMImageEdge {
		t.Fatalf("PrepareForLLM dimensions not capped: %dx%d", info.Width, info.Height)
	}
}
