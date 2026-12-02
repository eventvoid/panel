package docker

import (
	"context"
	"os"
	"os/exec"
)

func dockerCommand(ctx context.Context, args ...string) *exec.Cmd {
	return dockerCommandWithEnv(ctx, "", nil, args...)
}

func dockerCommandWithEnv(ctx context.Context, registryDir string, stackEnv []string, args ...string) *exec.Cmd {
	allowed := [...]string{
		"PATH", "HOME", "DOCKER_HOST", "DOCKER_CONFIG", "DOCKER_CERT_PATH",
		"DOCKER_TLS_VERIFY", "DOCKER_API_VERSION", "TMPDIR",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy", "TZ",
	}
	env := make([]string, 0, len(allowed)+len(stackEnv))
	for _, name := range allowed {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	if registryDir != "" {
		env = registryEnv(env, registryDir)
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = append(env, stackEnv...)
	return cmd
}
