// SPDX-License-Identifier: AGPL-3.0-only

package contextprofile

import (
	"math"
	"sort"
)

// bytesPerToken is the usual ratio for English text and code. Providers
// tokenize differently, so a reported prompt total corrects it per request.
const bytesPerToken = 4

func rawTokens(size int64) float64 {
	return float64(size) / bytesPerToken
}

// Scale converts profile byte sizes into token estimates.
type Scale struct {
	factor float64
	// Reported is true when the estimates are scaled to the prompt size
	// the provider reported. Otherwise they are plain heuristics.
	Reported bool
}

// NewScale fits the byte heuristic to the provider's prompt total, so the
// breakdown adds up to the real context size. Image estimates take part in
// the fit, keeping their weight relative to text.
func NewScale(p Profile, reportedInput int64, reported bool) Scale {
	raw := rawTotal(p)
	if !reported || reportedInput <= 0 || raw <= 0 {
		return Scale{factor: 1}
	}
	return Scale{factor: float64(reportedInput) / raw, Reported: true}
}

func rawTotal(p Profile) float64 {
	var total float64
	for category, size := range p.Categories {
		if category != CategoryImages {
			total += rawTokens(size)
		}
	}
	return total + float64(p.Images.EstimatedTokens)
}

// Bytes estimates the tokens of text with the given size.
func (s Scale) Bytes(size int64) int64 {
	return int64(math.Round(rawTokens(size) * s.factor))
}

// Tokens rescales a token estimate, such as an image estimate.
func (s Scale) Tokens(tokens int64) int64 {
	return int64(math.Round(float64(tokens) * s.factor))
}

// CategoryEstimate is one row of a breakdown.
type CategoryEstimate struct {
	Category string
	Bytes    int64
	Tokens   int64
}

// Breakdown returns the non-empty categories in display order. With a
// reported total the tokens add up to it exactly; the rounding remainder goes
// to the largest fractions so no row shows more than it should.
func Breakdown(p Profile, s Scale, reportedInput int64) []CategoryEstimate {
	type row struct {
		CategoryEstimate
		exact float64
	}
	rows := make([]row, 0, len(Categories))
	for _, category := range Categories {
		size := p.Categories[category]
		raw := rawTokens(size)
		if category == CategoryImages {
			raw = float64(p.Images.EstimatedTokens)
		}
		if size == 0 && raw == 0 {
			continue
		}
		exact := raw * s.factor
		rows = append(rows, row{CategoryEstimate{Category: category, Bytes: size, Tokens: int64(math.Floor(exact))}, exact})
	}
	if s.Reported {
		var assigned int64
		for _, r := range rows {
			assigned += r.Tokens
		}
		order := make([]int, len(rows))
		for i := range order {
			order[i] = i
		}
		sort.SliceStable(order, func(a, b int) bool {
			return rows[order[a]].exact-math.Floor(rows[order[a]].exact) > rows[order[b]].exact-math.Floor(rows[order[b]].exact)
		})
		for i := 0; assigned < reportedInput && len(order) > 0; i = (i + 1) % len(order) {
			rows[order[i]].Tokens++
			assigned++
		}
	} else {
		for i := range rows {
			rows[i].Tokens = int64(math.Round(rows[i].exact))
		}
	}
	result := make([]CategoryEstimate, len(rows))
	for i, r := range rows {
		result[i] = r.CategoryEstimate
	}
	return result
}
