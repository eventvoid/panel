package agent

import (
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"modularnost/internal/nodecred"
)

type Credentials struct {
	publicKey   ed25519.PublicKey
	legacyToken string
	probeCipher cipher.AEAD
}

func NewCredentials(secret, publicKey, probeKey string) (Credentials, error) {
	var creds Credentials
	if publicKey != "" {
		key, err := base64.RawStdEncoding.DecodeString(publicKey)
		if err != nil || len(key) != ed25519.PublicKeySize {
			return creds, errors.New("PANEL_AGENT_PUBLIC_KEY must be a 32-byte key in raw standard base64")
		}
		creds.publicKey = ed25519.PublicKey(key)
	} else if secret != "" {
		creds.legacyToken = Token(secret)
	} else {
		return creds, errors.New("PANEL_AGENT_PUBLIC_KEY or PANEL_MODULE_SECRET is required in agent mode")
	}

	var key [sha256.Size]byte
	switch {
	case probeKey != "":
		decoded, err := hex.DecodeString(probeKey)
		if err != nil || len(decoded) != len(key) {
			return creds, errors.New("PANEL_AGENT_PROBE_KEY must be a 32-byte key in hex")
		}
		copy(key[:], decoded)
	case creds.publicKey != nil:
		return creds, errors.New("PANEL_AGENT_PROBE_KEY is required with PANEL_AGENT_PUBLIC_KEY")
	default:
		key = nodecred.AgentProbeKey(secret)
	}
	creds.probeCipher = registryProbeCipher(key)
	return creds, nil
}

func (c Credentials) authenticate(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var valid bool
		if c.publicKey != nil {
			valid = c.verify(w, r)
		} else {
			valid = c.legacyToken != "" && hmac.Equal([]byte(r.Header.Get("X-Panel-Token")), []byte(c.legacyToken))
		}
		if !valid {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func (c Credentials) verify(w http.ResponseWriter, r *http.Request) bool {
	stamp := r.Header.Get("X-Panel-Time")
	seconds, err := strconv.ParseInt(stamp, 10, 64)
	now := time.Now().Unix()
	if err != nil || seconds < now-60 || seconds > now+60 {
		return false
	}
	sig, err := base64.RawStdEncoding.DecodeString(r.Header.Get("X-Panel-Signature"))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return false
	}
	var body []byte
	if r.Body != nil {
		body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, registryProbeBodyLimit))
		if err != nil {
			return false
		}
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	return ed25519.Verify(c.publicKey, signatureMessage(r, stamp, body), sig)
}

func signatureMessage(r *http.Request, stamp string, body []byte) []byte {
	return fmt.Appendf(nil, "%s\n%s\n%s\n%x", r.Method, r.URL.RequestURI(), stamp, sha256.Sum256(body))
}

func (c *Collector) signedRequest(ctx context.Context, method, url string, body []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create agent request: %w", err)
	}
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	sig := ed25519.Sign(c.signingKey, signatureMessage(req, stamp, body))
	req.Header.Set("X-Panel-Time", stamp)
	req.Header.Set("X-Panel-Signature", base64.RawStdEncoding.EncodeToString(sig))
	req.Header.Set("X-Panel-Token", c.legacyToken)
	return req, nil
}
