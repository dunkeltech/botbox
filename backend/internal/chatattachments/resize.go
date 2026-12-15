// SPDX-License-Identifier: AGPL-3.0-only

package chatattachments

import (
	"bytes"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"

	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

// PrepareForLLM returns an image payload safe for LLM vision APIs while leaving
// stored originals untouched. Images already within MaxLLMImageRawBytes and
// MaxLLMImageEdge are returned as-is.
func PrepareForLLM(data []byte, _ string) ([]byte, string, error) {
	info, err := DetectAndInspect(data)
	if err != nil {
		return nil, "", err
	}
	longEdge := max(info.Width, info.Height)
	if len(data) <= MaxLLMImageRawBytes && (longEdge <= MaxLLMImageEdge || info.MIME == "image/gif") {
		return data, info.MIME, nil
	}

	img, err := decodeImage(data, info.MIME)
	if err != nil {
		return nil, "", ErrInvalidImage
	}

	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	targetW, targetH := fitDimensions(w, h, MaxLLMImageEdge)
	resized := scaleImage(img, targetW, targetH)

	// Encode candidates and shrink dimensions further if a dense image still
	// exceeds MaxLLMImageRawBytes.
	for attempt := range 4 {
		encoded, outMIME, encErr := encodeBest(resized, info.MIME)
		if encErr != nil {
			return nil, "", encErr
		}
		if len(encoded) <= MaxLLMImageRawBytes {
			return encoded, outMIME, nil
		}
		if attempt == 3 {
			break
		}
		scale := math.Sqrt(float64(MaxLLMImageRawBytes) / float64(len(encoded)) * 0.85)
		nextW := max(1, int(math.Floor(float64(targetW)*scale)))
		nextH := max(1, int(math.Floor(float64(targetH)*scale)))
		if nextW >= targetW && nextH >= targetH {
			nextW = max(1, targetW*3/4)
			nextH = max(1, targetH*3/4)
		}
		targetW, targetH = nextW, nextH
		resized = scaleImage(img, targetW, targetH)
	}
	return nil, "", ErrTooLarge
}

func decodeImage(data []byte, mimeType string) (image.Image, error) {
	switch mimeType {
	case "image/png":
		return png.Decode(bytes.NewReader(data))
	case "image/jpeg":
		return jpeg.Decode(bytes.NewReader(data))
	case "image/gif":
		return gif.Decode(bytes.NewReader(data))
	case "image/webp":
		return webp.Decode(bytes.NewReader(data))
	default:
		return nil, ErrUnsupportedType
	}
}

func fitDimensions(w, h, maxEdge int) (int, int) {
	if w <= maxEdge && h <= maxEdge {
		return w, h
	}
	if w >= h {
		return maxEdge, max(1, int(math.Round(float64(h)*float64(maxEdge)/float64(w))))
	}
	return max(1, int(math.Round(float64(w)*float64(maxEdge)/float64(h)))), maxEdge
}

func scaleImage(src image.Image, w, h int) image.Image {
	srcBounds := src.Bounds()
	if srcBounds.Dx() == w && srcBounds.Dy() == h {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.BiLinear.Scale(dst, dst.Bounds(), src, srcBounds, draw.Over, nil)
	return dst
}

func encodeBest(img image.Image, origMIME string) ([]byte, string, error) {
	// Keep PNG if lossless encoding stays compact (e.g. UI screenshots with flat regions).
	if origMIME == "image/png" || origMIME == "image/gif" {
		var pngBuf bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		if err := enc.Encode(&pngBuf, img); err == nil && pngBuf.Len() <= MaxLLMImageRawBytes {
			return pngBuf.Bytes(), "image/png", nil
		}
	}
	for _, quality := range []int{85, 75, 65} {
		var jpgBuf bytes.Buffer
		if err := jpeg.Encode(&jpgBuf, img, &jpeg.Options{Quality: quality}); err != nil {
			return nil, "", err
		}
		if jpgBuf.Len() <= MaxLLMImageRawBytes || quality == 65 {
			return jpgBuf.Bytes(), "image/jpeg", nil
		}
	}
	return nil, "", ErrTooLarge
}
