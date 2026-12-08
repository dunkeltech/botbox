// SPDX-License-Identifier: AGPL-3.0-only

package secrets_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/secrets"
)

func generateServiceAccountJSON(t *testing.T, bits int, pkcs1 bool, mutate func(map[string]any)) []byte {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatal(err)
	}
	var der []byte
	var pemType string
	if pkcs1 {
		der = x509.MarshalPKCS1PrivateKey(key)
		pemType = "RSA PRIVATE KEY"
	} else {
		der, err = x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		pemType = "PRIVATE KEY"
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: pemType, Bytes: der})
	doc := map[string]any{
		"type":           "service_account",
		"project_id":     "fixture-project-123",
		"private_key_id": "key-id-fixture-001",
		"private_key":    string(pemBytes),
		"client_email":   "botbox-sa@fixture-project-123.iam.gserviceaccount.com",
		"token_uri":      secrets.GoogleCloudTokenURI,
	}
	if mutate != nil {
		mutate(doc)
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestParseAndCanonicalizeGoogleCloudServiceAccount(t *testing.T) {
	t.Parallel()

	for _, pkcs1 := range []bool{false, true} {
		raw := generateServiceAccountJSON(t, 2048, pkcs1, nil)
		canonical, sa, err := secrets.CanonicalizeGoogleCloudServiceAccount(raw)
		if err != nil {
			t.Fatalf("pkcs1=%v unexpected error: %v", pkcs1, err)
		}
		if strings.ContainsAny(string(canonical), "\r\n") {
			t.Fatalf("canonicalized JSON still contains raw newlines: %q", string(canonical))
		}
		if sa.ClientEmail != "botbox-sa@fixture-project-123.iam.gserviceaccount.com" {
			t.Fatalf("unexpected client_email: %q", sa.ClientEmail)
		}
		mask := secrets.MaskGoogleCloudServiceAccount(sa)
		if !strings.Contains(mask, "fixture-project-123.iam.gserviceaccount.com") || strings.Contains(mask, "PRIVATE KEY") {
			t.Fatalf("unexpected mask: %q", mask)
		}
		matches := secrets.ExtractSecretMatchValues(secrets.SecretAuthKindGoogleCloudSA, canonical)
		if len(matches) < 3 {
			t.Fatalf("expected private_key, body, and key ID in match values, got %d", len(matches))
		}
	}
}

func TestParseGoogleCloudServiceAccountRejectsInvalidInputs(t *testing.T) {
	t.Parallel()

	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecDER, err := x509.MarshalPKCS8PrivateKey(ecKey)
	if err != nil {
		t.Fatal(err)
	}
	ecPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: ecDER}))

	cases := []struct {
		name string
		raw  []byte
	}{
		{"empty", []byte("")},
		{"not json", []byte("not-json")},
		{"nul byte", append(generateServiceAccountJSON(t, 2048, false, nil), 0)},
		{"wrong type", generateServiceAccountJSON(t, 2048, false, func(m map[string]any) { m["type"] = "authorized_user" })},
		{"bad email", generateServiceAccountJSON(t, 2048, false, func(m map[string]any) { m["client_email"] = "not-an-email" })},
		{"missing key id", generateServiceAccountJSON(t, 2048, false, func(m map[string]any) { m["private_key_id"] = "" })},
		{"ssrf token_uri", generateServiceAccountJSON(t, 2048, false, func(m map[string]any) { m["token_uri"] = "https://attacker.example/token" })},
		{"bad pem", generateServiceAccountJSON(t, 2048, false, func(m map[string]any) { m["private_key"] = "not-a-pem" })},
		{"non-rsa key", generateServiceAccountJSON(t, 2048, false, func(m map[string]any) { m["private_key"] = ecPEM })},
		{"weak 1024-bit rsa", generateServiceAccountJSON(t, 1024, false, nil)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := secrets.ParseGoogleCloudServiceAccount(tc.raw); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}
