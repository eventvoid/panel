package docker

import (
	"strings"
	"testing"
)

func TestEditStackNetworks(t *testing.T) {
	shared := Network{Name: "shared"}
	tests := []struct {
		name, compose    string
		add, remove      []Network
		contains, absent []string
		fail             bool
	}{
		{name: "implicit default", compose: "version: '3.8'\nservices:\n  web:\n    image: nginx\n", add: []Network{shared}, contains: []string{"- default", "- shared", "external: true", "name: shared"}},
		{name: "mapping preserves aliases and another service", compose: "services:\n  web:\n    image: nginx\n    networks:\n      app:\n        aliases: [web]\n      shared: null\n  worker:\n    image: nginx\n    networks: [shared]\nnetworks:\n  app: {}\n  shared: {external: true}\n", remove: []Network{shared}, contains: []string{"aliases: [web]", "networks: [shared]", "external: true"}, absent: []string{"shared: null"}},
		{name: "existing external name", compose: "services:\n  web:\n    image: nginx\n    networks: [app]\nnetworks:\n  app: {}\n  external_app: {external: true, name: shared}\n", add: []Network{shared}, contains: []string{"[app, external_app]"}, absent: []string{"shared_external"}},
		{name: "legacy external name and default fallback", compose: "services:\n  web:\n    networks: [legacy]\nnetworks:\n  legacy: {external: {name: shared}}\n", remove: []Network{shared}, contains: []string{"networks: [default]", "legacy: {external: {name: shared}}"}},
		{name: "external key collisions", compose: "services:\n  web:\n    networks: {}\nnetworks:\n  default_external: {}\n", add: []Network{{Name: "default"}}, contains: []string{"{default: null, default_external_external: null}", "default_external_external:\n        external: true\n        name: default"}},
		{name: "add implicit stack default", compose: "services:\n  web:\n    networks: [shared]\nnetworks:\n  shared: {external: true}\n", add: []Network{{Name: "demo_default", Stack: "demo"}}, contains: []string{"networks: [shared, default]"}, absent: []string{"name: demo_default"}},
		{name: "replace implicit default", compose: "services:\n  web:\n    image: nginx\n", add: []Network{shared}, remove: []Network{{Name: "demo_default"}}, contains: []string{"- shared", "name: shared"}, absent: []string{"- default"}},
		{name: "shared YAML anchor", compose: "services:\n  web:\n    image: nginx\n    networks: &shared [default]\n  worker:\n    image: nginx\n    networks: *shared\n", add: []Network{shared}, fail: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := EditStackNetworks(tt.compose, "demo", "web", tt.add, tt.remove)
			if (err != nil) != tt.fail {
				t.Fatalf("compose=%q error=%v", got, err)
			}
			for _, wanted := range tt.contains {
				if !strings.Contains(got, wanted) {
					t.Errorf("missing %q in %s", wanted, got)
				}
			}
			for _, unwanted := range tt.absent {
				if strings.Contains(got, unwanted) {
					t.Errorf("unexpected %q in %s", unwanted, got)
				}
			}
		})
	}
}

func TestEditStackNetworksValidation(t *testing.T) {
	const compose = "services:\n  web:\n    image: nginx\n"
	for _, tt := range []struct {
		name, compose, wantErr string
		add, remove            []Network
	}{
		{name: "malformed YAML", compose: "services: [", wantErr: "invalid Compose YAML"},
		{name: "empty YAML", wantErr: "invalid Compose YAML"},
		{name: "missing service", compose: "services: {}", wantErr: "open the Compose editor to change networks for web"},
		{name: "merged service", compose: compose + "    <<: {networks: [private]}\n", wantErr: "open the Compose editor to change inherited networks or network_mode"},
		{name: "extended service", compose: compose + "    extends: base\n", wantErr: "open the Compose editor to change inherited networks or network_mode"},
		{name: "network mode", compose: compose + "    network_mode: host\n", wantErr: "open the Compose editor to change inherited networks or network_mode"},
		{name: "scalar attachments", compose: compose + "    networks: shared\n", wantErr: "open the Compose editor to change this networks declaration"},
		{name: "anchored service", compose: "services: {web: &web {image: nginx}}", wantErr: "open the Compose editor to change a shared YAML anchor"},
		{name: "sequence definitions", compose: compose + "networks: []\n", wantErr: "open the Compose editor to change shared network definitions"},
		{name: "anchored definitions", compose: compose + "networks: &definitions {}\n", wantErr: "open the Compose editor to change shared network definitions"},
		{name: "merged definitions", compose: compose + "networks: {<<: {shared: {}}}\n", wantErr: "open the Compose editor to change shared network definitions"},
		{name: "missing removal checked before add", compose: compose, add: []Network{{Name: "foreign", Stack: "other"}}, remove: []Network{{Name: "missing"}}, wantErr: "open the Compose editor to remove missing"},
		{name: "foreign stack network", compose: compose, add: []Network{{Name: "foreign", Stack: "other"}}, wantErr: "open the Compose editor to select network foreign"},
		{name: "remove only default", compose: compose + "networks: {default: {name: custom}}\n", remove: []Network{{Name: "custom"}}, wantErr: "connect another network before removing the default Compose network"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := EditStackNetworks(tt.compose, "demo", "web", tt.add, tt.remove)
			if got != "" || err == nil || err.Error() != tt.wantErr {
				t.Fatalf("EditStackNetworks() = %q, %v, want empty YAML and error %q", got, err, tt.wantErr)
			}
		})
	}
}
