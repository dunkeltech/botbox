// SPDX-License-Identifier: AGPL-3.0-only

package secrets

import (
	"bytes"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
)

const (
	// SecretAuthKindGoogleCloudSA marks a bot/workspace secret storing a Google Cloud Service Account JSON key.
	//nolint:gosec // auth kind identifier constant, not a credential
	SecretAuthKindGoogleCloudSA = llmproxy.AuthKindGoogleCloudSA
	// GoogleCloudSecretName is the reserved secret name for Google Cloud pay-per-use Service Account credentials.
	//nolint:gosec // secret name constant, not a credential
	GoogleCloudSecretName = "llm-google-cloud"
	// GoogleCloudTokenURI is the only OAuth2 token endpoint accepted for Google Cloud Service Accounts.
	//nolint:gosec // endpoint URL constant, not a credential
	GoogleCloudTokenURI = llmproxy.GoogleCloudTokenURI
	// GoogleCloudUpstreamHost is the Vertex AI host inspected for google-cloud bots.
	GoogleCloudUpstreamHost = llmproxy.GoogleCloudUpstreamHost
)

// GoogleCloudServiceAccount holds the validated fields of a Google Cloud Service Account JSON key.
type GoogleCloudServiceAccount = llmproxy.GoogleCloudServiceAccount

// ParseGoogleCloudServiceAccount validates a Google Cloud Service Account JSON payload
// and returns the parsed metadata plus its RSA private key.
func ParseGoogleCloudServiceAccount(raw []byte) (GoogleCloudServiceAccount, *rsa.PrivateKey, error) {
	return llmproxy.ParseGoogleCloudServiceAccount(raw)
}

// CanonicalizeGoogleCloudServiceAccount validates a Service Account JSON key and
// compacts it into single-line JSON for encrypted storage.
func CanonicalizeGoogleCloudServiceAccount(raw []byte) ([]byte, GoogleCloudServiceAccount, error) {
	sa, _, err := llmproxy.ParseGoogleCloudServiceAccount(raw)
	if err != nil {
		return nil, GoogleCloudServiceAccount{}, err
	}
	var compacted bytes.Buffer
	if err := json.Compact(&compacted, bytes.TrimSpace(raw)); err != nil {
		return nil, GoogleCloudServiceAccount{}, errors.New("invalid Google Cloud service account key")
	}
	return compacted.Bytes(), sa, nil
}

// MaskGoogleCloudServiceAccount formats a non-sensitive preview from the service account email.
func MaskGoogleCloudServiceAccount(sa GoogleCloudServiceAccount) string {
	local, domain, ok := strings.Cut(sa.ClientEmail, "@")
	if !ok || local == "" {
		return "sa:****"
	}
	prefix := local
	if len(prefix) > 4 {
		prefix = prefix[:4]
	}
	return prefix + "...@" + domain
}

func extractGoogleCloudSAMatchValues(plaintext []byte) []string {
	var sa GoogleCloudServiceAccount
	if json.Unmarshal(plaintext, &sa) != nil {
		return []string{string(plaintext)}
	}
	seen := make(map[string]bool)
	var values []string
	add := func(s string) {
		if len(s) >= 8 && !seen[s] {
			seen[s] = true
			values = append(values, s)
		}
	}
	add(sa.PrivateKey)
	add(sa.PrivateKeyID)
	var body strings.Builder
	for _, line := range strings.Split(strings.ReplaceAll(sa.PrivateKey, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "-----") {
			continue
		}
		body.WriteString(trimmed)
	}
	add(body.String())
	add(string(plaintext))
	return values
}
