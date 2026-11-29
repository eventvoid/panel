package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"modularnost/internal/docker"
	"modularnost/internal/firewall"
	"modularnost/internal/store"
)

func TestAuditRequests(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/audit.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	newToken := func(username, role, name string) (string, int64) {
		t.Helper()
		u, err := db.CreateUser(username, "a-test-password", role)
		if err != nil {
			t.Fatal(err)
		}
		token, id, err := db.CreateToken(u.ID, name, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		return token, id
	}
	admin, _ := newToken("admin", store.RoleAdmin, "")
	viewer, _ := newToken("viewer", store.RoleViewer, "")
	bearer, bearerID := newToken("ci", store.RoleAdmin, "ci-key")
	hook, err := db.CreateWebhook(store.Webhook{ActionType: "force_update"})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_HOST", "unix:///unused-panel-audit.sock")
	dk, err := docker.New()
	if err != nil {
		t.Fatal(err)
	}
	defer dk.Close()
	proxies, err := ParseProxies("192.0.2.10")
	if err != nil {
		t.Fatal(err)
	}
	const moduleSecret = "audit-test-secret"
	handler := (&Server{DB: db, Docker: dk, TrustedProxies: proxies, Secret: moduleSecret}).Routes()
	do := func(method, path, cookie, token string, configure ...func(*http.Request)) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		req.RemoteAddr = "192.0.2.10:1234"
		req.Header.Set("X-Forwarded-For", "192.0.2.20")
		req.Header.Set("Content-Type", "application/json")
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		for _, f := range configure {
			if f != nil {
				f(req)
			}
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	type event struct {
		ID        int64  `json:"id"`
		Actor     string `json:"actor"`
		ActorKind string `json:"actor_kind"`
		Method    string `json:"method"`
		Route     string `json:"route"`
		Target    string `json:"target"`
		Status    int    `json:"status"`
		ClientIP  string `json:"client_ip"`
	}
	var count int
	for _, tc := range []struct {
		name, method, path, cookie, token string
		status                            int
		actor, kind, route, target        string
		configure                         func(*http.Request)
	}{
		{name: "get", method: "GET", path: "/api/v1/me", cookie: viewer, status: 200},
		{name: "head", method: "HEAD", path: "/api/v1/me", cookie: viewer, status: 200},
		{name: "options", method: "OPTIONS", path: "/api/v1/me", status: 404},
		{name: "viewer cannot list", method: "GET", path: "/api/v1/audit", cookie: viewer, status: 403},
		{name: "anonymous cannot list", method: "GET", path: "/api/v1/audit", status: 401},
		{name: "denied post", method: "POST", path: "/api/v1/stacks/shop/redeploy", cookie: viewer, status: 403,
			actor: "viewer", kind: "user", route: "/api/v1/stacks/{name}/redeploy", target: "name=shop"},
		{name: "successful post", method: "POST", path: "/api/v1/module-catalog/refresh", cookie: admin, status: 200,
			actor: "admin", kind: "user", route: "/api/v1/module-catalog/refresh"},
		{name: "self-revoking token", method: "DELETE", path: fmt.Sprintf("/api/v1/tokens/%d", bearerID), token: bearer, status: 204,
			actor: fmt.Sprintf("ci (token#%d)", bearerID), kind: "token", route: "/api/v1/tokens/{id}", target: fmt.Sprintf("id=%d", bearerID)},
		{name: "firewall report", method: "POST", path: "/internal/firewall/applied", status: 204,
			configure: func(req *http.Request) {
				req.Header.Set("X-Panel-Token", firewall.Token(moduleSecret))
				req.Body = io.NopCloser(strings.NewReader(`{"node":"node-1","ok":true}`))
			}},
		{name: "ui changed", method: "POST", path: "/internal/ui/changed", status: 401},
		{name: "unmatched report path", method: "POST", path: "/internal/firewall%2Fapplied", status: 404,
			actor: "system", kind: "system", route: "/internal/"},
		{name: "module service update", method: "POST", path: "/internal/services/shop/update", status: 401,
			actor: "system", kind: "system", route: "/internal/services/{name}/update", target: "name=shop"},
		{name: "unknown webhook", method: "POST", path: "/hook/unknown-hook-secret", status: 404,
			actor: "webhook", kind: "webhook", route: "/hook/{token}"},
		{name: "known webhook", method: "POST", path: "/hook/" + hook.SecretToken, status: 502,
			actor: fmt.Sprintf("webhook#%d", hook.ID), kind: "webhook", route: "/hook/{token}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := do(tc.method, tc.path, tc.cookie, tc.token, tc.configure)
			if rec.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			log := do("GET", "/api/v1/audit", admin, "")
			if log.Code != 200 {
				t.Fatalf("list audit: %d %s", log.Code, log.Body)
			}
			for _, secret := range []string{admin, viewer, bearer, hook.SecretToken, "unknown-hook-secret"} {
				if strings.Contains(log.Body.String(), secret) {
					t.Fatal("audit response contains a credential")
				}
			}
			var events []event
			if err := json.Unmarshal(log.Body.Bytes(), &events); err != nil {
				t.Fatal(err)
			}
			if tc.actor != "" {
				count++
			}
			if len(events) != count {
				t.Fatalf("got %d events, want %d", len(events), count)
			}
			if tc.actor != "" {
				want := event{events[0].ID, tc.actor, tc.kind, tc.method, tc.route, tc.target, tc.status, "192.0.2.20"}
				if events[0].ID <= 0 || events[0] != want {
					t.Errorf("event %+v, want %+v", events[0], want)
				}
			}
		})
	}

	t.Run("paging", func(t *testing.T) {
		page := func(query string) event {
			t.Helper()
			rec := do("GET", "/api/v1/audit"+query, admin, "")
			var events []event
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &events) != nil || len(events) != 1 {
				t.Fatalf("audit page %s: %d %s", query, rec.Code, rec.Body)
			}
			return events[0]
		}
		first := page("?limit=1")
		second := page(fmt.Sprintf("?limit=1&before_id=%d", first.ID))
		if second.ID >= first.ID || second.Actor != "webhook" {
			t.Errorf("unexpected next page after %+v: %+v", first, second)
		}
		if rec := do("GET", "/api/v1/audit?limit=501", admin, ""); rec.Code != 422 {
			t.Errorf("limit above 500: %d %s", rec.Code, rec.Body)
		}
	})
}
