package docker

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/registry"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"
)

// NewService is what the "run a service" form collects. Anything fancier than
// this belongs in a compose file and goes through DeployStack.
type NewService struct {
	Name         string
	Image        string
	Replicas     uint64
	Env          []string // KEY=value
	Ports        []string // published:target[/proto]
	Networks     []string
	Mounts       []mount.Mount
	Secrets      []*swarm.SecretReference
	NodeID       string
	Labels       map[string]string
	RegistryAuth string
}

// Swarm object names: the CLI is not a shell here, but a name starting with a
// dash would still be read as a flag, and Swarm rejects the rest anyway.
var nameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

func ValidName(s string) bool { return len(s) <= 63 && nameRe.MatchString(s) }

// parsePorts turns "8080:80" or "53:53/udp" into a Swarm port config.
func parsePorts(specs []string) ([]swarm.PortConfig, error) {
	var out []swarm.PortConfig
	for _, spec := range specs {
		spec = strings.TrimSpace(spec)
		if spec == "" {
			continue
		}
		proto := "tcp"
		if body, p, ok := strings.Cut(spec, "/"); ok {
			spec, proto = body, strings.ToLower(p)
			if proto != "tcp" && proto != "udp" {
				return nil, fmt.Errorf("port %q: protocol must be tcp or udp", spec)
			}
		}
		pubStr, targetStr, ok := strings.Cut(spec, ":")
		if !ok {
			return nil, fmt.Errorf("port %q: expected published:target", spec)
		}
		pub, err := strconv.ParseUint(strings.TrimSpace(pubStr), 10, 16)
		if err != nil || pub == 0 {
			return nil, fmt.Errorf("port %q: bad published port", spec)
		}
		target, err := strconv.ParseUint(strings.TrimSpace(targetStr), 10, 16)
		if err != nil || target == 0 {
			return nil, fmt.Errorf("port %q: bad target port", spec)
		}
		out = append(out, swarm.PortConfig{
			Protocol:      network.IPProtocol(proto),
			PublishedPort: uint32(pub),
			TargetPort:    uint32(target),
			PublishMode:   swarm.PortConfigPublishModeIngress,
		})
	}
	return out, nil
}

// CreateService starts a single replicated service. The image is resolved
// against the registry so the digest lands in the spec from the start.
func (c *Client) CreateService(ctx context.Context, n NewService) (string, error) {
	if !ValidName(n.Name) {
		return "", fmt.Errorf("service name %q: letters, digits, dot, dash and underscore only", n.Name)
	}
	if strings.TrimSpace(n.Image) == "" {
		return "", fmt.Errorf("image is required")
	}
	ports, err := parsePorts(n.Ports)
	if err != nil {
		return "", err
	}
	if n.Replicas == 0 {
		n.Replicas = 1
	}
	var nets []swarm.NetworkAttachmentConfig
	for _, name := range n.Networks {
		if name = strings.TrimSpace(name); name != "" {
			nets = append(nets, swarm.NetworkAttachmentConfig{Target: name})
		}
	}

	spec := swarm.ServiceSpec{
		Annotations: swarm.Annotations{Name: n.Name, Labels: n.Labels},
		TaskTemplate: swarm.TaskSpec{
			ContainerSpec: &swarm.ContainerSpec{Image: n.Image, Env: n.Env, Mounts: n.Mounts, Secrets: n.Secrets},
			Networks:      nets,
		},
		Mode:         swarm.ServiceMode{Replicated: &swarm.ReplicatedService{Replicas: &n.Replicas}},
		EndpointSpec: &swarm.EndpointSpec{Ports: ports},
	}
	if n.NodeID != "" {
		spec.TaskTemplate.Placement = &swarm.Placement{Constraints: []string{"node.id==" + n.NodeID}}
	}
	resp, err := c.api.ServiceCreate(ctx, client.ServiceCreateOptions{Spec: spec, QueryRegistry: true, EncodedRegistryAuth: n.RegistryAuth})
	if err != nil {
		return "", err
	}
	return resp.ID, nil
}

// DeployStack runs `docker stack deploy`: compose is a client-side format the
// daemon API does not know, so the image ships the CLI.
func (c *Client) DeployStack(ctx context.Context, name, compose string, values map[string]string, auth *registry.AuthConfig) (string, error) {
	return c.deployStack(ctx, name, compose, values, auth, true)
}

func (c *Client) deployStack(ctx context.Context, name, compose string, values map[string]string, auth *registry.AuthConfig, prune bool) (string, error) {
	if !ValidName(name) {
		return "", fmt.Errorf("stack name %q: letters, digits, dot, dash and underscore only", name)
	}
	if strings.TrimSpace(compose) == "" {
		return "", fmt.Errorf("compose file is empty")
	}
	compose, variables, err := stackComposeEnvironment(compose, values)
	if err != nil {
		return "", err
	}
	args := []string{"stack", "deploy",
		"--compose-file", "-", // read the file from stdin, nothing hits the disk
		"--detach=true"}
	if prune {
		args = append(args, "--prune")
	}
	var registryDir string
	if auth != nil {
		dir, err := os.MkdirTemp("", "panel-registry-")
		if err != nil {
			return "", err
		}
		defer func() { _ = os.RemoveAll(dir) }()
		if err := writeRegistryConfig(dir, auth); err != nil {
			return "", err
		}
		registryDir = dir
		args = append(args, "--with-registry-auth")
	}
	cmd := dockerCommandWithEnv(ctx, registryDir, variables, append(args, name)...)
	cmd.Stdin = strings.NewReader(compose)
	out, err := cmd.CombinedOutput()
	if len(variables) > 0 {
		// Docker can print interpolated values in diagnostics.
		if err != nil {
			return "", fmt.Errorf("docker stack deploy with environment variables: %w", err)
		}
		return "", nil
	}
	if err != nil {
		return string(out), fmt.Errorf("docker stack deploy: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// RemoveStack deletes every service of a stack through the API.
func (c *Client) RemoveStack(ctx context.Context, name string) error {
	list, err := c.stackServices(ctx, name)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return fmt.Errorf("stack %q not found", name)
	}
	for _, s := range list {
		if _, err := c.api.ServiceRemove(ctx, s.ID, client.ServiceRemoveOptions{}); err != nil {
			return fmt.Errorf("%s: %w", s.Spec.Name, err)
		}
	}
	return nil
}

func (c *Client) RemoveService(ctx context.Context, nameOrID string) error {
	s, err := c.service(ctx, nameOrID)
	if err != nil {
		return err
	}
	_, err = c.api.ServiceRemove(ctx, s.ID, client.ServiceRemoveOptions{})
	return err
}
