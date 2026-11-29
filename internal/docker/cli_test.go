package docker

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/registry"
)

func TestDockerCommandEnvironment(t *testing.T) {
	allowed := map[string]string{
		"PATH":               "/usr/bin:/bin",
		"HOME":               "/home/panel",
		"DOCKER_HOST":        "unix:///var/run/docker.sock",
		"DOCKER_CONFIG":      "/home/panel/.docker",
		"DOCKER_CERT_PATH":   "/etc/docker/certs",
		"DOCKER_TLS_VERIFY":  "1",
		"DOCKER_API_VERSION": "1.51",
		"TMPDIR":             "/tmp/panel",
		"HTTP_PROXY":         "http://proxy.example",
		"HTTPS_PROXY":        "http://proxy.example",
		"NO_PROXY":           "",
		"http_proxy":         "http://proxy.example",
		"https_proxy":        "http://proxy.example",
		"no_proxy":           "registry.example",
		"TZ":                 "UTC",
	}
	for name, value := range allowed {
		t.Setenv(name, value)
	}
	for _, name := range []string{"PANEL_MODULE_SECRET", "PANEL_ADMIN_PASSWORD", "PANEL_FUTURE_SETTING", "UNRELATED", "DOCKER_CONTEXT"} {
		t.Setenv(name, "excluded")
	}
	for _, tc := range []struct {
		name        string
		registryDir string
		stackEnv    []string
	}{
		{name: "default Docker config"},
		{name: "stack variables", stackEnv: []string{"PANEL_STACK_TEST_TAG=1.28", "PANEL_STACK_TEST_EMPTY="}},
		{name: "registry override", registryDir: "/tmp/registry", stackEnv: []string{"PANEL_STACK_TEST_DOCKER_HOST=stack-value"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := maps.Clone(allowed)
			if tc.registryDir != "" {
				want["DOCKER_CONFIG"] = tc.registryDir
			}
			for _, entry := range tc.stackEnv {
				name, value, _ := strings.Cut(entry, "=")
				want[name] = value
			}
			cmd := dockerCommandWithEnv(t.Context(), tc.registryDir, tc.stackEnv, "stack", "deploy")
			for _, entry := range cmd.Env {
				name, value, _ := strings.Cut(entry, "=")
				if expected, ok := want[name]; !ok || value != expected {
					t.Errorf("unexpected environment entry for %q", name)
					continue
				}
				delete(want, name)
			}
			for name := range want {
				t.Errorf("missing expected value for %q", name)
			}
		})
	}
}

func TestDeployStackIsolatesPanelEnvironment(t *testing.T) {
	dir := t.TempDir()
	const script = `#!/bin/sh
if [ "${PANEL_MODULE_SECRET+x}" ]; then
    echo 'Docker inherited PANEL_MODULE_SECRET' >&2
    exit 1
fi
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("PANEL_MODULE_SECRET", "test-secret")
	for _, tc := range []struct {
		name string
		auth *registry.AuthConfig
	}{
		{name: "without registry auth"},
		{name: "with registry auth", auth: &registry.AuthConfig{ServerAddress: "registry.example", Username: "user", Password: "token"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const compose = "services:\n  app:\n    image: busybox\n    environment:\n      VALUE: ${PANEL_MODULE_SECRET}\n"
			if _, err := (&Client{}).DeployStack(t.Context(), "test", compose, nil, tc.auth); err != nil {
				t.Fatal(err)
			}
		})
	}
}
