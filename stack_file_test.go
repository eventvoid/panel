package main

import (
	"os"
	"regexp"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestStackFilePinsSameImage(t *testing.T) {
	data, err := os.ReadFile("stack.yml")
	if err != nil {
		t.Fatal(err)
	}
	var stack struct {
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(data, &stack); err != nil {
		t.Fatal(err)
	}

	pinnedImage := regexp.MustCompile(`^\$\{PANEL_IMAGE:-[^@{}\s]+@sha256:[0-9A-Fa-f]{64}\}$`)
	for _, name := range []string{"panel", "agent"} {
		if image := stack.Services[name].Image; !pinnedImage.MatchString(image) {
			t.Errorf("%s image = %q, want a PANEL_IMAGE default with a SHA-256 digest", name, image)
		}
	}
	if panel, agent := stack.Services["panel"].Image, stack.Services["agent"].Image; panel != agent {
		t.Errorf("panel and agent images differ: panel = %q, agent = %q", panel, agent)
	}
}
