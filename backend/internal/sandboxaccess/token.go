// SPDX-License-Identifier: AGPL-3.0-only

package sandboxaccess

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/google/uuid"
)

// DeriveRelaySecret derives a domain-separated 32-byte HMAC secret from seed so
// deployments do not need a separate mandatory relay secret variable.
func DeriveRelaySecret(seed string) []byte {
	clean := strings.TrimSpace(seed)
	if clean == "" {
		return nil
	}
	mac := hmac.New(sha256.New, []byte("botbox-sandbox-relay-v1"))
	_, _ = mac.Write([]byte(clean))
	return mac.Sum(nil)
}

// BotRelayToken produces the per-bot authentication token held by a trusted
// egress worker when calling the API's internal sandbox relay.
func BotRelayToken(secret []byte, workspaceID, botID uuid.UUID) string {
	if len(secret) == 0 || workspaceID == uuid.Nil || botID == uuid.Nil {
		return ""
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(workspaceID.String()))
	_, _ = mac.Write([]byte(":"))
	_, _ = mac.Write([]byte(botID.String()))
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyBotRelayToken validates token against the expected per-bot HMAC in constant time.
func VerifyBotRelayToken(secret []byte, workspaceID, botID uuid.UUID, token string) bool {
	expected := BotRelayToken(secret, workspaceID, botID)
	if expected == "" || len(token) != len(expected) {
		return false
	}
	return hmac.Equal([]byte(strings.ToLower(strings.TrimSpace(token))), []byte(expected))
}
