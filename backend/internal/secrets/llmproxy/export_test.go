// SPDX-License-Identifier: AGPL-3.0-only

package llmproxy

import (
	"crypto/sha256"
	"net/http"
	"time"
)

// NewGoogleCloudTokenExchangerForTest exposes custom endpoint/client/clock injection for unit tests.
func NewGoogleCloudTokenExchangerForTest(tokenURL string, client *http.Client, now func() time.Time) *GoogleCloudTokenExchanger {
	return newGoogleCloudTokenExchanger(tokenURL, client, now)
}

// GoogleCloudTokenExpiryHasMonotonicClock reports whether the cached expiry for
// serviceAccountJSON carries a monotonic clock reading. Struct equality with
// Round(0) is the only way to observe that reading from outside package time.
func GoogleCloudTokenExpiryHasMonotonicClock(e *GoogleCloudTokenExchanger, serviceAccountJSON string) (cached, monotonic bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	entry, ok := e.tokens[sha256.Sum256([]byte(serviceAccountJSON))]
	if !ok {
		return false, false
	}
	return true, entry.expiresAt != entry.expiresAt.Round(0)
}
