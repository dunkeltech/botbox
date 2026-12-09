// SPDX-License-Identifier: AGPL-3.0-only

package llmproxy_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
)

func testServiceAccount(t *testing.T, keyID string) (string, *rsa.PublicKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{
		"type":           "service_account",
		"project_id":     "fixture-project-123",
		"private_key_id": keyID,
		"private_key":    string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		"client_email":   "botbox-sa@fixture-project-123.iam.gserviceaccount.com",
		"token_uri":      llmproxy.GoogleCloudTokenURI,
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw), &key.PublicKey
}

func TestGoogleCloudTokenExchangerSignsVerifiesCachesAndRotates(t *testing.T) {
	t.Parallel()

	sa1, pub1 := testServiceAccount(t, "kid-1")
	sa2, _ := testServiceAccount(t, "kid-2")
	var calls atomic.Int32
	currentNow := time.Unix(1_700_000_000, 0).UTC()
	var mu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		vals, err := url.ParseQuery(string(body))
		if err != nil {
			t.Fatal(err)
		}
		if vals.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
			t.Fatalf("unexpected grant_type %q", vals.Get("grant_type"))
		}
		parts := strings.Split(vals.Get("assertion"), ".")
		if len(parts) != 3 {
			t.Fatalf("invalid jwt parts: %d", len(parts))
		}
		if n == 1 {
			sig, decErr := base64.RawURLEncoding.DecodeString(parts[2])
			if decErr != nil {
				t.Fatal(decErr)
			}
			digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
			if verifyErr := rsa.VerifyPKCS1v15(pub1, crypto.SHA256, digest[:], sig); verifyErr != nil {
				t.Fatalf("JWT signature invalid: %v", verifyErr)
			}
			claimsRaw, _ := base64.RawURLEncoding.DecodeString(parts[1])
			var claims map[string]any
			if json.Unmarshal(claimsRaw, &claims) != nil ||
				claims["iss"] != "botbox-sa@fixture-project-123.iam.gserviceaccount.com" ||
				claims["aud"] != llmproxy.GoogleCloudTokenURI ||
				claims["scope"] != "https://www.googleapis.com/auth/cloud-platform" {
				t.Fatalf("unexpected JWT claims: %s", claimsRaw)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "ya29.fixture-token-" + string(rune('0'+n)),
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	}))
	defer srv.Close()

	exchanger := llmproxy.NewGoogleCloudTokenExchangerForTest(srv.URL, srv.Client(), func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return currentNow
	})

	// Concurrent requests share one exchange call.
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			tok, err := exchanger.Exchange(context.Background(), sa1)
			if err != nil || tok != "ya29.fixture-token-1" { //nolint:gosec // synthetic test token
				t.Errorf("concurrent exchange got %q, %v", tok, err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}

	// Advancing within 5 minutes of expiry triggers proactive refresh.
	mu.Lock()
	currentNow = currentNow.Add(56 * time.Minute)
	mu.Unlock()
	tok, err := exchanger.Exchange(context.Background(), sa1)
	if err != nil || tok != "ya29.fixture-token-2" || calls.Load() != 2 { //nolint:gosec // synthetic test token
		t.Fatalf("refresh got %q, calls=%d, err=%v", tok, calls.Load(), err)
	}

	// Secret rotation misses the fingerprint cache immediately.
	tok, err = exchanger.Exchange(context.Background(), sa2)
	if err != nil || tok != "ya29.fixture-token-3" || calls.Load() != 3 { //nolint:gosec // synthetic test token
		t.Fatalf("rotation got %q, calls=%d, err=%v", tok, calls.Load(), err)
	}
}

func TestGoogleCloudTokenExchangerNegativeAndNoLeak(t *testing.T) {
	t.Parallel()

	sa, _ := testServiceAccount(t, "kid-neg")
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"http 401", http.StatusUnauthorized, `{"error":"invalid_grant","private_detail":"` + sa + `"}`},
		{"http 500", http.StatusInternalServerError, `upstream failure`},
		{"bad json", http.StatusOK, `not-json`},
		{"wrong token type", http.StatusOK, `{"access_token":"tok","token_type":"MAC","expires_in":3600}`},
		{"zero ttl", http.StatusOK, `{"access_token":"tok","token_type":"Bearer","expires_in":0}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			ex := llmproxy.NewGoogleCloudTokenExchangerForTest(srv.URL, srv.Client(), time.Now)
			_, err := ex.Exchange(context.Background(), sa)
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if strings.Contains(err.Error(), "PRIVATE KEY") || strings.Contains(err.Error(), "invalid_grant") {
				t.Fatalf("error leaked private details: %v", err)
			}
		})
	}
}

// The egress worker runs in a VM whose monotonic clock stops while the host
// sleeps. A cached expiry with a monotonic reading then outlives the real
// token, and Vertex rejects every request with 401 until the process restarts.
func TestGoogleCloudTokenExchangerCachesWallClockExpiry(t *testing.T) {
	t.Parallel()

	sa, _ := testServiceAccount(t, "kid-wall")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "ya29.fixture-wall", "token_type": "Bearer", "expires_in": 3600}) //nolint:gosec // synthetic test token
	}))
	defer srv.Close()

	// time.Now carries a monotonic reading, as in production.
	exchanger := llmproxy.NewGoogleCloudTokenExchangerForTest(srv.URL, srv.Client(), time.Now)
	if _, err := exchanger.Exchange(context.Background(), sa); err != nil {
		t.Fatal(err)
	}
	cached, monotonic := llmproxy.GoogleCloudTokenExpiryHasMonotonicClock(exchanger, sa)
	if !cached || monotonic {
		t.Fatalf("cached=%v monotonic=%v, want a cached wall-clock expiry", cached, monotonic)
	}
}

func TestGoogleCloudTokenExchangerInvalidate(t *testing.T) {
	t.Parallel()

	sa, _ := testServiceAccount(t, "kid-invalidate")
	other, _ := testServiceAccount(t, "kid-other")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "ya29.fixture-inv-" + string(rune('0'+n)), "token_type": "Bearer", "expires_in": 3600})
	}))
	defer srv.Close()
	exchanger := llmproxy.NewGoogleCloudTokenExchangerForTest(srv.URL, srv.Client(), time.Now)

	first, err := exchanger.Exchange(context.Background(), sa)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, sa, token string
	}{
		{"other key", other, first},
		{"stale token", sa, "ya29.older-token"},
		{"empty token", sa, ""},
		{"invalid key", "{not json", first},
	} {
		exchanger.Invalidate(tc.sa, tc.token)
		if tok, _ := exchanger.Exchange(context.Background(), sa); tok != first || calls.Load() != 1 {
			t.Fatalf("%s: dropped the cached token (got %q, calls=%d)", tc.name, tok, calls.Load())
		}
	}

	exchanger.Invalidate(sa, first)
	tok, err := exchanger.Exchange(context.Background(), sa)
	if err != nil || tok == first || calls.Load() != 2 {
		t.Fatalf("after invalidate got %q, calls=%d, err=%v", tok, calls.Load(), err)
	}
}
