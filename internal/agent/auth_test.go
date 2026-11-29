package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"modularnost/internal/nodecred"
)

type agentTransport func(*http.Request) (*http.Response, error)

func (f agentTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCollectorSendsBothAgentCredentials(t *testing.T) {
	const secret = "test-secret"
	publicKey := nodecred.AgentSigningKey(secret).Public().(ed25519.PublicKey)
	addr := netip.MustParseAddr("192.0.2.1")
	for _, tc := range []struct {
		name, method, target, response string
		request                        func(context.Context, *Collector) error
	}{
		{"stats", http.MethodGet, "/stats?service=front+end%2Fv2", "[]", func(ctx context.Context, c *Collector) error {
			_, err := c.fetch(ctx, "192.0.2.1:8080", "front end/v2")
			return err
		}},
		{"local", http.MethodPost, "/networks?name=a%2Fb", "{}", func(ctx context.Context, c *Collector) error {
			return c.LocalRequest(ctx, addr, http.MethodPost, "/networks?name=a%2Fb", map[string]string{"name": "test"}, &NetworkCreated{})
		}},
		{"registry", http.MethodPost, "/registry-probe", `"passed"`, func(ctx context.Context, c *Collector) error {
			_, err := c.VerifyRegistry(ctx, addr, "registry.example", "registry.example/test:1", "encoded-auth")
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewCollector("", "8080", secret, nil)
			c.http.Transport = agentTransport(func(r *http.Request) (*http.Response, error) {
				body := readAgentBody(t, r)
				if got := r.Header.Get("X-Panel-Token"); got != Token(secret) {
					t.Error("missing or incorrect legacy token")
				}
				if r.Method != tc.method || r.URL.RequestURI() != tc.target {
					t.Errorf("request = %s %s, want %s %s", r.Method, r.URL.RequestURI(), tc.method, tc.target)
				}
				stamp := r.Header.Get("X-Panel-Time")
				message := fmt.Sprintf("%s\n%s\n%s\n%x", tc.method, tc.target, stamp, sha256.Sum256(body))
				sig, err := base64.RawStdEncoding.DecodeString(r.Header.Get("X-Panel-Signature"))
				if stamp == "" || err != nil || !ed25519.Verify(publicKey, []byte(message), sig) {
					t.Error("missing or incorrect request signature")
				}
				if tc.name == "registry" {
					checkRegistryProbeKey(t, secret, body)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
			})
			if err := tc.request(t.Context(), c); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func readAgentBody(t *testing.T, r *http.Request) []byte {
	t.Helper()
	if r.Body == nil {
		return nil
	}
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func checkRegistryProbeKey(t *testing.T, secret string, body []byte) {
	t.Helper()
	var request registryProbeRequest
	if err := json.Unmarshal(body, &request); err != nil {
		t.Fatal(err)
	}
	aead := registryProbeCipher(nodecred.AgentProbeKey(secret))
	auth, err := aead.Open(nil, nil, request.SealedAuth, []byte(request.Image))
	if err != nil || string(auth) != "encoded-auth" {
		t.Errorf("cannot open probe with derived probe key: %v", err)
	}
}

func TestAgentRequestAuthentication(t *testing.T) {
	const secret = "test-secret"
	const target = "/registry-probe?image=a%2Fb"
	const body = `{"image":"example.com/test:1"}`
	key := nodecred.AgentSigningKey(secret)
	otherKey := nodecred.AgentSigningKey("other")
	publicKey := func(key ed25519.PrivateKey) string {
		return base64.RawStdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
	}
	probeKey := fmt.Sprintf("%x", nodecred.AgentProbeKey(secret))
	for _, tc := range []struct {
		name      string
		publicKey string
		legacy    bool
		signing   ed25519.PrivateKey
		skew      time.Duration
		body      string
		target    string
		want      int
	}{
		{name: "signed", publicKey: publicKey(key), signing: key, body: body, target: target, want: http.StatusBadRequest},
		{name: "wrong signature", publicKey: publicKey(key), signing: otherKey, body: body, target: target, want: http.StatusUnauthorized},
		{name: "wrong public key", publicKey: publicKey(otherKey), signing: key, body: body, target: target, want: http.StatusUnauthorized},
		{name: "old timestamp", publicKey: publicKey(key), signing: key, skew: -61 * time.Second, body: body, target: target, want: http.StatusUnauthorized},
		{name: "future timestamp", publicKey: publicKey(key), signing: key, skew: 2 * time.Minute, body: body, target: target, want: http.StatusUnauthorized},
		{name: "modified body", publicKey: publicKey(key), signing: key, body: body + " ", target: target, want: http.StatusUnauthorized},
		{name: "modified query", publicKey: publicKey(key), signing: key, body: body, target: "/registry-probe?image=b%2Fa", want: http.StatusUnauthorized},
		{name: "legacy", legacy: true, body: body, target: target, want: http.StatusBadRequest},
		{name: "legacy token rejected in signed mode", publicKey: publicKey(key), legacy: true, body: body, target: target, want: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var configuredSecret, configuredProbeKey string
			if tc.legacy {
				configuredSecret = secret
			}
			if tc.publicKey != "" {
				configuredProbeKey = probeKey
			}
			creds, err := NewCredentials(configuredSecret, tc.publicKey, configuredProbeKey)
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodPost, tc.target, strings.NewReader(tc.body))
			if tc.legacy {
				r.Header.Set("X-Panel-Token", Token(secret))
			}
			if tc.signing != nil {
				stamp := strconv.FormatInt(time.Now().Add(tc.skew).Unix(), 10)
				message := fmt.Sprintf("POST\n%s\n%s\n%x", target, stamp, sha256.Sum256([]byte(body)))
				r.Header.Set("X-Panel-Time", stamp)
				r.Header.Set("X-Panel-Signature", base64.RawStdEncoding.EncodeToString(ed25519.Sign(tc.signing, []byte(message))))
			}
			w := httptest.NewRecorder()
			Routes(creds, "worker", nil).ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Errorf("status = %d, want %d", w.Code, tc.want)
			}
		})
	}
}

func TestAgentCredentialConfiguration(t *testing.T) {
	const secret = "test-secret"
	publicKey := base64.RawStdEncoding.EncodeToString(nodecred.AgentSigningKey(secret).Public().(ed25519.PublicKey))
	probeKey := fmt.Sprintf("%x", nodecred.AgentProbeKey(secret))
	aead := registryProbeCipher(nodecred.AgentProbeKey(secret))
	sealed := aead.Seal(nil, nil, []byte("auth"), nil)
	for _, tc := range []struct {
		name, secret, publicKey, probeKey string
		wantError                         string
	}{
		{name: "signed", publicKey: publicKey, probeKey: probeKey},
		{name: "legacy", secret: secret},
		{name: "missing authentication", wantError: "PANEL_AGENT_PUBLIC_KEY"},
		{name: "malformed public key with legacy secret", secret: secret, publicKey: "bad", wantError: "PANEL_AGENT_PUBLIC_KEY"},
		{name: "missing probe key", publicKey: publicKey, wantError: "PANEL_AGENT_PROBE_KEY"},
		{name: "malformed probe key", publicKey: publicKey, probeKey: "abcd", wantError: "PANEL_AGENT_PROBE_KEY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			creds, err := NewCredentials(tc.secret, tc.publicKey, tc.probeKey)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Errorf("configuration error = %v, want %s", err, tc.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if decoded, err := creds.probeCipher.Open(nil, nil, sealed, nil); err != nil || string(decoded) != "auth" {
				t.Errorf("cannot open probe with configured probe key: %v", err)
			}
		})
	}
}
