// SPDX-License-Identifier: AGPL-3.0-only

package llmproxy

import (
	"net/http"
	"time"
)

// NewGoogleCloudTokenExchangerForTest exposes custom endpoint/client/clock injection for unit tests.
func NewGoogleCloudTokenExchangerForTest(tokenURL string, client *http.Client, now func() time.Time) *GoogleCloudTokenExchanger {
	return newGoogleCloudTokenExchanger(tokenURL, client, now)
}
