package nodecred

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"testing"
)

func TestCredentialDerivations(t *testing.T) {
	const secret = "test-secret"
	signingKey := AgentSigningKey(secret)
	seen := map[string]string{}
	for _, tc := range []struct{ purpose, got, want string }{
		{"signing seed", hex.EncodeToString(signingKey.Seed()), "1176796b249c9fbbb680592d50a05e42a07d4ee2e0cd112f3d6acc4d92db669a"},
		{"probe key", fmt.Sprintf("%x", AgentProbeKey(secret)), "1f1e322c269afdddede44ead8625575caaed2b2444565add86887aacd6b3aec0"},
		{"agent token", AgentToken(secret), "9157a9da09044796f4c68e7708f7c4f13a193615ce6f07ac30e408cdfbefc39e"},
		{"firewall token", FirewallToken(secret), "6ca6888bed12a6926f021ec4acbb835050dd2b06489de809962a1a0a02ff50be"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %s, want %s", tc.purpose, tc.got, tc.want)
		}
		if other, found := seen[tc.got]; found {
			t.Errorf("%s and %s have the same derivation", tc.purpose, other)
		}
		seen[tc.got] = tc.purpose
	}
	if got := base64.RawStdEncoding.EncodeToString(signingKey.Public().(ed25519.PublicKey)); got != "2uBNd8vS+Kaw/SbBfXmFgReBxyu5HyyuGfOJa5PIBvQ" {
		t.Errorf("public key = %s", got)
	}
}
