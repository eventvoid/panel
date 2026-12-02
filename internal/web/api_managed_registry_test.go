package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"modularnost/internal/docker"
	"modularnost/internal/modules"
	"modularnost/internal/store"
)

type catalogTestTransport func(*http.Request) (*http.Response, error)

func (f catalogTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func managedRegistryFixture(t *testing.T) (*Server, ManagedRegistryPlan) {
	t.Helper()
	entry := modules.CatalogEntry{
		ID: "builder", Title: "Builder", Summary: "Build images", Maintainer: "Example",
		SourceURL: "https://example.test/builder", Requires: modules.CatalogRequirement{Contract: modules.ContractVersion},
		Permissions: []string{}, Install: modules.CatalogInstall{
			Kind: modules.CatalogSwarmStack, Version: "1.0.0", Image: "ghcr.io/example/builder@sha256:" + strings.Repeat("a", 64),
		},
	}
	body, err := json.Marshal(map[string]any{"schema_version": 1, "modules": []modules.CatalogEntry{entry}})
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.TempDir() + "/panel.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	catalog := modules.NewCatalog(t.Context(), db)
	transport := http.DefaultTransport
	defer func() { http.DefaultTransport = transport }()
	http.DefaultTransport = catalogTestTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})
	if err := catalog.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	cipher, err := store.RegistryCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	return &Server{Catalog: catalog, RegistryEncryption: cipher}, ManagedRegistryPlan{
		Version: entry.Install.Version, Revision: entry.Revision(), Endpoint: "registry.example.test:5000",
		BuildNetwork: "buildnet", PullNetwork: "pullnet",
	}
}

func TestManagedRegistryInputsValidateBeforeDocker(t *testing.T) {
	s, plan := managedRegistryFixture(t)
	for _, tt := range []struct {
		name    string
		change  func(*ManagedRegistryPlan)
		status  int
		code    string
		message string
	}{
		{"catalog revision", func(p *ManagedRegistryPlan) { p.Revision = "old" }, http.StatusConflict, "catalog_changed", "The catalog entry changed. Review it before installing"},
		{"IP address", func(p *ManagedRegistryPlan) { p.Endpoint = "192.0.2.1" }, http.StatusUnprocessableEntity, "invalid_input", "Enter a registry DNS name with an optional port"},
		{"zero port", func(p *ManagedRegistryPlan) { p.Endpoint = "registry.example.test:0" }, http.StatusUnprocessableEntity, "invalid_input", "Enter a valid endpoint port"},
		{"shared network", func(p *ManagedRegistryPlan) { p.PullNetwork = p.BuildNetwork }, http.StatusUnprocessableEntity, "invalid_input", "Select separate build and private routing overlays"},
		{"entry point", func(p *ManagedRegistryPlan) { p.PullEntrypoint = "bad/name" }, http.StatusUnprocessableEntity, "invalid_input", "Traefik routing requires a named private entry point and registry DNS name"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := plan
			tt.change(&in)
			entry, resolved, err := s.managedRegistryInputs(t.Context(), "builder", in, true)
			var p *apiProblem
			if entry.ID != "builder" || resolved != (docker.ManagedRegistry{}) || !errors.As(err, &p) ||
				p.status != tt.status || p.Detail.Code != tt.code || p.Detail.Message != tt.message {
				t.Fatalf("got %q, %+v, %v", entry.ID, resolved, err)
			}
		})
	}
}

func TestInstallManagedBuilderChecksRegistryInputsBeforeDocker(t *testing.T) {
	s, plan := managedRegistryFixture(t)
	s.RegistryEncryption = nil
	in := &managedBuilderInstall{ID: "builder", Body: managedBuilderInstallBody{ManagedRegistryPlan: plan}}
	name, err := s.installManagedBuilder(t.Context(), in)
	var p *apiProblem
	if name != "" || !errors.As(err, &p) || p.status != http.StatusServiceUnavailable ||
		p.Detail != (problemBody{Code: "registry_not_configured", Message: "Configure encrypted registry credentials first"}) {
		t.Fatalf("got %q, %v", name, err)
	}
}

func TestManagedRegistryInputsKeepsBuildNetworkOnPullCreateFailure(t *testing.T) {
	for _, provision := range []bool{false, true} {
		name := "verify"
		if provision {
			name = "provision"
		}
		t.Run(name, func(t *testing.T) {
			s, plan := managedRegistryFixture(t)
			created := make(chan docker.NewNetwork, 2)
			daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/_ping":
					w.Header().Set("API-Version", "1.51")
				case r.Method == http.MethodGet && (r.URL.Path == "/v1.51/networks" || r.URL.Path == "/v1.51/services"):
					_, _ = io.WriteString(w, `[]`)
				case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1.51/containers/"):
					http.NotFound(w, r)
				case r.Method == http.MethodPost && r.URL.Path == "/v1.51/networks/create":
					var network docker.NewNetwork
					if err := json.NewDecoder(r.Body).Decode(&network); err != nil {
						t.Error(err)
					}
					select {
					case created <- network:
					default:
						t.Error("unexpected additional network creation")
					}
					if network.Name == plan.PullNetwork {
						http.Error(w, "could not create pull network", http.StatusInternalServerError)
						return
					}
					_, _ = io.WriteString(w, `{"Id":"build-overlay"}`)
				default:
					t.Errorf("unexpected Docker request: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer daemon.Close()
			t.Setenv("DOCKER_HOST", daemon.URL)
			t.Setenv("DOCKER_API_VERSION", "")
			t.Setenv("DOCKER_TLS_VERIFY", "")
			t.Setenv("DOCKER_CERT_PATH", "")
			dk, err := docker.New()
			if err != nil {
				t.Fatal(err)
			}
			defer dk.Close()
			s.Docker = dk
			_, resolved, err := s.managedRegistryInputs(t.Context(), "builder", plan, provision)
			close(created)
			var got, want []docker.NewNetwork
			for network := range created {
				got = append(got, network)
			}
			status := http.StatusConflict
			if provision {
				status = http.StatusBadGateway
				want = []docker.NewNetwork{{Name: plan.BuildNetwork, Attachable: true}, {Name: plan.PullNetwork, Attachable: true, Internal: true}}
			}
			var p *apiProblem
			if resolved != (docker.ManagedRegistry{}) || !errors.As(err, &p) || p.status != status || p.Detail.Code != "registry_network_unavailable" {
				t.Errorf("got %+v, %v", resolved, err)
			}
			if !slices.Equal(got, want) {
				t.Errorf("created %+v, want %+v", got, want)
			}
		})
	}
}
