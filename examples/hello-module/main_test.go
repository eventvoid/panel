package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestModuleDocuments(t *testing.T) {
	for _, tt := range []struct {
		name string
		path string
		core coreExchange
		want string
	}{
		{
			name: "manifest declares the operator page and its permissions",
			path: "/manifest",
			want: `{
				"contract": 3, "name": "hello", "version": "0.2.0",
				"contributions": [{"slot": "nav", "title": "Hello", "path": "/", "role": "operator"}],
				"permissions": ["service:read", "service:update"]
			}`,
		},
		{
			name: "page lists services in a redeploy form",
			path: "/",
			core: coreExchange{http.MethodGet, "/internal/services", http.StatusOK, `[{"name":"shop_web"},{"name":"shop_db"}]`},
			want: `{"ui": 1, "blocks": [
				{"type": "heading", "level": 1, "text": "hello-module"},
				{"type": "text", "text": "Services the core can see:"},
				{"type": "form", "action": "/action/redeploy", "submit": "Redeploy",
				 "confirm": "Redeploy this service?",
				 "fields": [{"name": "service", "label": "Service", "type": "select",
				             "options": [{"value": "shop_web"}, {"value": "shop_db"}]}]}
			]}`,
		},
		{
			name: "page shows the core error without a form",
			path: "/",
			core: coreExchange{http.MethodGet, "/internal/services", http.StatusServiceUnavailable, "services unavailable"},
			want: `{"ui": 1, "blocks": [
				{"type": "heading", "level": 1, "text": "hello-module"},
				{"type": "banner", "tone": "error", "text": "core unreachable: core: 503 Service Unavailable: services unavailable"}
			]}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			module := newTestModule(t, tt.core)
			discovery := panelRequest(http.MethodGet, "/manifest", nil)
			got := httptest.NewRecorder()
			module.ServeHTTP(got, discovery)
			if tt.path != "/manifest" {
				got = httptest.NewRecorder()
				module.ServeHTTP(got, httptest.NewRequest(http.MethodGet, tt.path, nil))
			}
			if got.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d: %s", got.Code, http.StatusOK, got.Body)
			}
			assertJSON(t, got, tt.want)
		})
	}
}

func TestRedeployAction(t *testing.T) {
	for _, tt := range []struct {
		name   string
		body   string
		core   coreExchange
		status int
		want   string
	}{
		{
			name:   "redeploys the selected service",
			body:   `{"service":"shop_web"}`,
			core:   coreExchange{http.MethodPost, "/internal/services/shop_web/update", http.StatusOK, `{}`},
			status: http.StatusOK,
			want:   `{"message":"redeployed shop_web"}`,
		},
		{
			name:   "rejects malformed JSON",
			body:   `{"service":`,
			status: http.StatusBadRequest,
			want:   "send {\"service\": \"<name>\"}\n",
		},
		{
			name:   "requires a service",
			body:   `{}`,
			status: http.StatusBadRequest,
			want:   "send {\"service\": \"<name>\"}\n",
		},
		{
			name:   "reports a failed update",
			body:   `{"service":"missing"}`,
			core:   coreExchange{http.MethodPost, "/internal/services/missing/update", http.StatusNotFound, "404 page not found\n"},
			status: http.StatusBadGateway,
			want:   "core: 404 Not Found: 404 page not found\n\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			module := newTestModule(t, tt.core)
			got := httptest.NewRecorder()
			module.ServeHTTP(got, panelRequest(http.MethodPost, "/action/redeploy", strings.NewReader(tt.body)))
			if got.Code != tt.status {
				t.Fatalf("status = %d, want %d: %s", got.Code, tt.status, got.Body)
			}
			if tt.status == http.StatusOK {
				assertJSON(t, got, tt.want)
			} else if got.Body.String() != tt.want {
				t.Errorf("body = %q, want %q", got.Body.String(), tt.want)
			}
		})
	}
}

type coreExchange struct {
	method string
	path   string
	status int
	body   string
}

type coreTransport func(*http.Request) (*http.Response, error)

func (f coreTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newTestModule(t *testing.T, expected coreExchange) *http.ServeMux {
	t.Helper()
	oldCore, oldClient, oldCreds := core, http.DefaultClient, creds.Swap(nil)
	core = "http://panel.test"
	calls := 0
	http.DefaultClient = &http.Client{Transport: coreTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if expected.method == "" {
			t.Errorf("unexpected core request: %s %s", r.Method, r.URL)
			return nil, fmt.Errorf("unexpected core request")
		}
		if r.Method != expected.method || r.URL.String() != core+expected.path {
			t.Errorf("core request = %s %s, want %s %s%s", r.Method, r.URL, expected.method, core, expected.path)
		}
		if r.Header.Get("X-Panel-Module") != "hello" || r.Header.Get("X-Panel-Token") != "test-token" {
			t.Error("core request is missing the module credentials")
		}
		resp := httptest.NewRecorder()
		resp.WriteHeader(expected.status)
		io.WriteString(resp, expected.body)
		return resp.Result(), nil
	})}
	t.Cleanup(func() {
		core, http.DefaultClient = oldCore, oldClient
		creds.Store(oldCreds)
		if expected.method != "" && calls != 1 {
			t.Errorf("core calls = %d, want 1", calls)
		}
	})
	mux := http.NewServeMux()
	registerHandlers(mux)
	return mux
}

func panelRequest(method, path string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, path, body)
	req.Header.Set("X-Panel-Module", "hello")
	req.Header.Set("X-Panel-Token", "test-token")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func assertJSON(t *testing.T, got *httptest.ResponseRecorder, want string) {
	t.Helper()
	if contentType := got.Header().Get("Content-Type"); contentType != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", contentType)
	}
	var actual, expected any
	if err := json.Unmarshal(got.Body.Bytes(), &actual); err != nil {
		t.Fatalf("invalid response JSON: %v", err)
	}
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatalf("invalid expected JSON: %v", err)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Errorf("body = %s, want %s", got.Body, want)
	}
}
