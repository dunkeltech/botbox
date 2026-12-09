// SPDX-License-Identifier: AGPL-3.0-only

package contextprofile

import (
	"bytes"
	"encoding/base64"
	"image"
	"math"
	"strings"

	// Decoders for the formats CLIs send as screenshots and attachments.
	// DecodeConfig reads only the header, never the pixels.
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
)

type imageFamily int

const (
	anthropicImages imageFamily = iota
	openAIImages
	geminiImages
)

// Header bytes needed to read dimensions. PNG and GIF need a few dozen;
// JPEG stores them after EXIF data, which is usually much smaller than this.
const imageHeaderBase64 = 64 << 10

// Dimensions above this are treated as unreadable. Real screenshots are far
// smaller, and the bound keeps the token arithmetic away from overflow.
const maxImageEdge = 1 << 16

// imageInput describes one image or file in a request.
type imageInput struct {
	// data is base64 content; empty for remote URLs and uploaded file IDs.
	data   string
	detail string
	// file is true for non-image attachments such as PDFs and audio.
	file bool
}

// addImage counts an input and returns its estimated tokens, or 0 when the
// cost cannot be estimated.
func (b *builder) addImage(input imageInput) int64 {
	b.profile.Images.Count++
	b.add(CategoryImages, int64(len(input.data)))
	if input.file || input.data == "" {
		b.profile.Images.Unestimated++
		return 0
	}
	width, height, ok := imageDimensions(input.data)
	if !ok {
		b.profile.Images.Unestimated++
		return 0
	}
	var tokens int64
	switch b.images {
	case anthropicImages:
		tokens = anthropicImageTokens(width, height)
	case openAIImages:
		tokens = openAIImageTokens(width, height, input.detail)
	case geminiImages:
		tokens = geminiImageTokens(width, height)
	}
	b.profile.Images.EstimatedTokens += tokens
	return tokens
}

// dataURL splits a data: URL into its media type and base64 payload.
func dataURL(url string) (mediaType, data string, ok bool) {
	rest, found := strings.CutPrefix(url, "data:")
	if !found {
		return "", "", false
	}
	header, payload, found := strings.Cut(rest, ",")
	if !found || !strings.HasSuffix(header, ";base64") {
		return "", "", false
	}
	return strings.TrimSuffix(header, ";base64"), payload, true
}

func imageDimensions(data string) (int64, int64, bool) {
	prefix := data
	if len(prefix) > imageHeaderBase64 {
		prefix = prefix[:imageHeaderBase64]
	}
	prefix = prefix[:len(prefix)-len(prefix)%4]
	decoded, err := base64.StdEncoding.DecodeString(prefix)
	if err != nil {
		return 0, 0, false
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(decoded))
	if err != nil || config.Width <= 0 || config.Height <= 0 || config.Width > maxImageEdge || config.Height > maxImageEdge {
		return 0, 0, false
	}
	return int64(config.Width), int64(config.Height), true
}

// fit scales dimensions down, keeping the aspect ratio, until both fit.
func fit(width, height int64, maxWidth, maxHeight float64) (float64, float64) {
	w, h := float64(width), float64(height)
	if scale := math.Min(maxWidth/w, maxHeight/h); scale < 1 {
		w, h = math.Max(1, math.Round(w*scale)), math.Max(1, math.Round(h*scale))
	}
	return w, h
}

// anthropicImageTokens follows Anthropic's vision guide: images are resized
// to a long edge of 1568 px and about 1.15 megapixels, and cost one token per
// 750 pixels.
func anthropicImageTokens(width, height int64) int64 {
	w, h := fit(width, height, 1568, 1568)
	const maxPixels = 1_150_000
	if w*h > maxPixels {
		scale := math.Sqrt(maxPixels / (w * h))
		w, h = math.Floor(w*scale), math.Floor(h*scale)
	}
	return int64(math.Ceil(w * h / 750))
}

// openAIImageTokens follows OpenAI's tile rule for high detail: fit into
// 2048x2048, scale the short side to 768, then 170 tokens per 512 px tile
// plus a base of 85. Low detail costs the base only.
func openAIImageTokens(width, height int64, detail string) int64 {
	if detail == "low" {
		return 85
	}
	w, h := fit(width, height, 2048, 2048)
	if short := math.Min(w, h); short > 768 {
		scale := 768 / short
		w, h = math.Round(w*scale), math.Round(h*scale)
	}
	tiles := math.Ceil(w/512) * math.Ceil(h/512)
	return int64(85 + 170*tiles)
}

// geminiImageTokens follows Gemini's rule: 258 tokens for images up to
// 384 px on both edges, otherwise 258 tokens per 768x768 tile.
func geminiImageTokens(width, height int64) int64 {
	if width <= 384 && height <= 384 {
		return 258
	}
	tiles := math.Ceil(float64(width)/768) * math.Ceil(float64(height)/768)
	return int64(258 * tiles)
}
