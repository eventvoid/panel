package main

import (
	"strings"
	"testing"
)

func TestWriteNodeCredentials(t *testing.T) {
	const want = "PANEL_AGENT_PUBLIC_KEY=2uBNd8vS+Kaw/SbBfXmFgReBxyu5HyyuGfOJa5PIBvQ\n" +
		"PANEL_AGENT_PROBE_KEY=1f1e322c269afdddede44ead8625575caaed2b2444565add86887aacd6b3aec0\n" +
		"PANEL_FIREWALL_TOKEN=6ca6888bed12a6926f021ec4acbb835050dd2b06489de809962a1a0a02ff50be\n"
	for _, secret := range []string{"test-secret", "test-secret\n", ""} {
		var out strings.Builder
		err := writeNodeCredentials(strings.NewReader(secret), &out)
		if secret == "" {
			if err == nil || out.Len() != 0 {
				t.Errorf("empty input returned %v and wrote %d bytes", err, out.Len())
			}
		} else if err != nil || out.String() != want {
			t.Errorf("credentials = %q, error = %v", out.String(), err)
		}
	}
}
