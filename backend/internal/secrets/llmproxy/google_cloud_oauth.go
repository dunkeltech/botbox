// SPDX-License-Identifier: AGPL-3.0-only

package llmproxy

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// GoogleCloudTokenURI is the only OAuth2 token endpoint accepted for Google Cloud Service Accounts.
	//nolint:gosec // endpoint URL constant, not a credential
	GoogleCloudTokenURI = "https://oauth2.googleapis.com/token"
	// GoogleCloudUpstreamHost is the Vertex AI host inspected for google-cloud bots.
	GoogleCloudUpstreamHost = "aiplatform.googleapis.com"

	maxServiceAccountJSONBytes = 65536
	minRSAPrivateKeyBits       = 2048
	googleCloudScope           = "https://www.googleapis.com/auth/cloud-platform"
	googleCloudTokenMaxBytes   = 64 << 10
	googleCloudRefreshLead     = 5 * time.Minute
	googleCloudAssertionTTL    = time.Hour
)

// GoogleCloudServiceAccount holds the validated fields of a Google Cloud Service Account JSON key.
type GoogleCloudServiceAccount struct {
	Type         string `json:"type"`
	ProjectID    string `json:"project_id,omitempty"`
	PrivateKeyID string `json:"private_key_id"`
	PrivateKey   string `json:"private_key"`
	ClientEmail  string `json:"client_email"`
	ClientID     string `json:"client_id,omitempty"`
	AuthURI      string `json:"auth_uri,omitempty"`
	TokenURI     string `json:"token_uri,omitempty"`
}

// ParseGoogleCloudServiceAccount validates a Google Cloud Service Account JSON payload
// and returns the parsed metadata plus its RSA private key.
func ParseGoogleCloudServiceAccount(raw []byte) (GoogleCloudServiceAccount, *rsa.PrivateKey, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || len(trimmed) > maxServiceAccountJSONBytes {
		return GoogleCloudServiceAccount{}, nil, errors.New("invalid Google Cloud service account key")
	}
	if bytes.IndexByte(trimmed, 0) >= 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return GoogleCloudServiceAccount{}, nil, errors.New("invalid Google Cloud service account key")
	}
	var sa GoogleCloudServiceAccount
	if err := json.Unmarshal(trimmed, &sa); err != nil {
		return GoogleCloudServiceAccount{}, nil, errors.New("invalid Google Cloud service account key")
	}
	if sa.Type != "service_account" || !validServiceAccountEmail(sa.ClientEmail) || strings.TrimSpace(sa.PrivateKeyID) == "" {
		return GoogleCloudServiceAccount{}, nil, errors.New("invalid Google Cloud service account metadata")
	}
	if strings.TrimSpace(sa.TokenURI) != "" && sa.TokenURI != GoogleCloudTokenURI {
		return GoogleCloudServiceAccount{}, nil, errors.New("unsupported Google Cloud token endpoint")
	}
	block, rest := pem.Decode([]byte(sa.PrivateKey))
	if block == nil || len(bytes.TrimSpace(rest)) != 0 {
		return GoogleCloudServiceAccount{}, nil, errors.New("invalid Google Cloud service account private key")
	}
	rsaKey, err := parseRSAPrivateKey(block.Bytes)
	if err != nil || rsaKey.N.BitLen() < minRSAPrivateKeyBits {
		return GoogleCloudServiceAccount{}, nil, errors.New("invalid Google Cloud service account private key")
	}
	return sa, rsaKey, nil
}

func validServiceAccountEmail(email string) bool {
	if email == "" || len(email) > 320 || strings.ContainsAny(email, " \t\r\n") {
		return false
	}
	local, domain, ok := strings.Cut(email, "@")
	return ok && local != "" && strings.Contains(domain, ".")
}

func parseRSAPrivateKey(der []byte) (*rsa.PrivateKey, error) {
	if key, err := x509.ParsePKCS8PrivateKey(der); err == nil {
		if rsaKey, ok := key.(*rsa.PrivateKey); ok {
			return rsaKey, nil
		}
		return nil, errors.New("service account key is not RSA")
	}
	return x509.ParsePKCS1PrivateKey(der)
}

type cachedGoogleCloudToken struct {
	accessToken string
	expiresAt   time.Time
}

// GoogleCloudTokenExchanger signs RS256 JWT assertions for validated Service Account
// JSON keys and caches short-lived OAuth2 access tokens per key fingerprint.
type GoogleCloudTokenExchanger struct {
	tokenURL string
	client   *http.Client
	now      func() time.Time

	mu     sync.Mutex
	tokens map[[32]byte]cachedGoogleCloudToken
}

// NewGoogleCloudTokenExchanger constructs an exchanger pinned to Google's OAuth2
// token endpoint using NewSafeHTTPClient.
func NewGoogleCloudTokenExchanger() *GoogleCloudTokenExchanger {
	return newGoogleCloudTokenExchanger(GoogleCloudTokenURI, NewSafeHTTPClient(net.DefaultResolver, 15*time.Second), time.Now)
}

func newGoogleCloudTokenExchanger(tokenURL string, client *http.Client, now func() time.Time) *GoogleCloudTokenExchanger {
	if client == nil {
		client = NewSafeHTTPClient(net.DefaultResolver, 15*time.Second)
	}
	if now == nil {
		now = time.Now
	}
	return &GoogleCloudTokenExchanger{
		tokenURL: tokenURL,
		client:   client,
		now:      now,
		tokens:   make(map[[32]byte]cachedGoogleCloudToken),
	}
}

// Exchange returns a valid OAuth2 Bearer access token for the given Service Account JSON.
func (e *GoogleCloudTokenExchanger) Exchange(ctx context.Context, serviceAccountJSON string) (string, error) {
	raw := []byte(serviceAccountJSON)
	sa, key, err := ParseGoogleCloudServiceAccount(raw)
	if err != nil {
		return "", errors.New("invalid Google Cloud service account credential")
	}
	fingerprint := sha256.Sum256(raw)

	e.mu.Lock()
	defer e.mu.Unlock()

	// Round(0) drops the monotonic clock reading so expiry is compared on
	// wall time, which is what Google checks. In a Docker VM the monotonic
	// clock stops while the host sleeps; with it, a token that expired
	// overnight still looked valid and every request got a 401.
	now := e.now().Round(0)
	if cached, ok := e.tokens[fingerprint]; ok && cached.accessToken != "" && now.Add(googleCloudRefreshLead).Before(cached.expiresAt) {
		return cached.accessToken, nil
	}

	assertion, err := signGoogleCloudJWT(sa, key, now)
	if err != nil {
		return "", errors.New("google cloud assertion signing failed")
	}
	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {assertion},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", errors.New("google cloud token request failed")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := e.client.Do(req) //nolint:gosec // tokenURL is fixed to Google OAuth2 endpoint (or test fixture)
	if err != nil {
		return "", errors.New("google cloud token service unavailable")
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, googleCloudTokenMaxBytes+1))
	if err != nil || len(body) > googleCloudTokenMaxBytes || resp.StatusCode != http.StatusOK {
		return "", errors.New("google cloud token exchange rejected")
	}
	var tokenResp struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if json.Unmarshal(body, &tokenResp) != nil ||
		tokenResp.AccessToken == "" || len(tokenResp.AccessToken) > 8192 ||
		strings.ContainsAny(tokenResp.AccessToken, " \t\r\n") ||
		!strings.EqualFold(tokenResp.TokenType, "Bearer") ||
		tokenResp.ExpiresIn < 1 || tokenResp.ExpiresIn > 31*24*3600 {
		return "", errors.New("invalid Google Cloud token response")
	}
	expiresAt := now.Add(time.Duration(tokenResp.ExpiresIn) * time.Second)
	e.tokens[fingerprint] = cachedGoogleCloudToken{accessToken: tokenResp.AccessToken, expiresAt: expiresAt}
	return tokenResp.AccessToken, nil
}

// Invalidate drops the cached access token for serviceAccountJSON when it is
// still rejectedToken. A token cached by a concurrent refresh stays in place.
func (e *GoogleCloudTokenExchanger) Invalidate(serviceAccountJSON, rejectedToken string) {
	if rejectedToken == "" {
		return
	}
	fingerprint := sha256.Sum256([]byte(serviceAccountJSON))
	e.mu.Lock()
	defer e.mu.Unlock()
	if cached, ok := e.tokens[fingerprint]; ok && cached.accessToken == rejectedToken {
		delete(e.tokens, fingerprint)
	}
}

func signGoogleCloudJWT(sa GoogleCloudServiceAccount, key *rsa.PrivateKey, now time.Time) (string, error) {
	header, err := json.Marshal(map[string]string{
		"alg": "RS256",
		"typ": "JWT",
		"kid": sa.PrivateKeyID,
	})
	if err != nil {
		return "", err
	}
	iat := now.Unix()
	claims, err := json.Marshal(map[string]any{
		"iss":   sa.ClientEmail,
		"sub":   sa.ClientEmail,
		"aud":   GoogleCloudTokenURI,
		"scope": googleCloudScope,
		"iat":   iat,
		"exp":   iat + int64(googleCloudAssertionTTL/time.Second),
	})
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}
