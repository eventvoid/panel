package nodecred

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
)

func derive(secret, purpose string) [sha256.Size]byte {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(purpose))
	return [sha256.Size]byte(mac.Sum(nil))
}

func AgentSigningKey(secret string) ed25519.PrivateKey {
	seed := derive(secret, "panel:agent-signing:v1")
	return ed25519.NewKeyFromSeed(seed[:])
}

func AgentProbeKey(secret string) [sha256.Size]byte {
	return derive(secret, "panel:worker-registry-probe:v1")
}

func AgentToken(secret string) string {
	key := derive(secret, "service:agent")
	return hex.EncodeToString(key[:])
}

func FirewallToken(secret string) string {
	key := derive(secret, "service:firewall")
	return hex.EncodeToString(key[:])
}
