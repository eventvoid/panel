package web

import (
	"context"
	"crypto/rand"
	"errors"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/danielgtaylor/huma/v2"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/swarm"

	"modularnost/internal/docker"
	"modularnost/internal/modules"
)

type managedBuilderInstallBody struct {
	ManagedRegistryPlan
	Worker   string `json:"worker" pattern:"^[a-z0-9]+$" maxLength:"64"`
	Username string `json:"username"`
	Token    string `json:"token" writeOnly:"true"`
}

type managedBuilderInstall struct {
	ID   string `path:"id" maxLength:"63"`
	Body managedBuilderInstallBody
}

func (s *Server) registerManagedBuilder(api huma.API, admin huma.Middlewares) {
	huma.Register(api, huma.Operation{
		OperationID: "install-managed-builder", Method: http.MethodPost, Path: "/api/v1/module-catalog/{id}/builder",
		Summary:       "Verify the managed registry and install Builder and BuildKit from the approved recipe",
		DefaultStatus: http.StatusCreated, MaxBodyBytes: 256 << 10, Middlewares: admin, Security: signedIn,
	}, func(ctx context.Context, in *managedBuilderInstall) (*moduleInstalledOutput, error) {
		service, err := s.installManagedBuilder(ctx, in)
		if err != nil {
			return nil, err
		}
		return &moduleInstalledOutput{Body: apiModuleInstalled{Name: in.ID, Service: service}}, nil
	})
}

func (s *Server) installManagedBuilder(ctx context.Context, in *managedBuilderInstall) (string, error) {
	s.moduleMu.Lock()
	defer s.moduleMu.Unlock()
	entry, plan, err := s.managedRegistryInputs(ctx, in.ID, in.Body.ManagedRegistryPlan, false)
	if err != nil {
		return "", err
	}
	installed, err := s.Docker.ManagedRegistryExists(ctx, entry.Install.Image, plan)
	if err != nil || !installed {
		return "", problem(http.StatusConflict, "registry_unavailable", "Prepare the matching registry before installing Builder")
	}
	stack := catalogStackName(entry.ID)
	defer s.lockStack(stack)()
	if name, err := s.existingManagedBuilder(ctx, entry, stack, plan.Endpoint); name != "" || err != nil {
		return name, err
	}
	self, err := s.Docker.Self(ctx)
	if err != nil || self.Service == "" || self.Network == "" {
		return "", problem(http.StatusConflict, "module_unavailable", "Builder requires the panel to run on a Swarm overlay")
	}
	refs, err := s.Docker.BuilderSecrets(ctx)
	if err != nil {
		return "", problem(http.StatusConflict, "builder_tls_unavailable", "Create the Builder module’s three BuildKit client secrets first")
	}
	s.volumeMu.Lock()
	defer s.volumeMu.Unlock()
	return s.deployManagedBuilder(ctx, in, entry, plan, stack, self, refs)
}

func (s *Server) existingManagedBuilder(ctx context.Context, entry modules.CatalogEntry, stack, endpoint string) (string, error) {
	name := stack + "_module"
	services, err := s.Docker.Services(ctx)
	if err != nil {
		return "", backendProblem(http.StatusBadGateway, "docker_error", err)
	}
	for _, service := range services {
		if service.Stack != stack && service.Name != name && !strings.EqualFold(service.Labels[modules.LabelName], entry.ID) {
			continue
		}
		if service.Name == name && service.Labels[modules.LabelCatalogApproval] == entry.ApprovalLabel() &&
			service.Labels[modules.LabelPullRegistry] == endpoint {
			return s.waitForManagedBuilder(ctx, entry.ID, stack)
		}
		return "", problem(http.StatusConflict, "module_unavailable", "A different Builder installation already exists")
	}
	return "", nil
}

func (s *Server) ensureBuilderVolume(ctx context.Context, node, key, defaultName string) (string, string, error) {
	volumeNode, volume, err := s.ensureModuleVolume(ctx, key, defaultName, &catalogVolumeSelection{Node: node})
	if errors.Is(err, errModuleStorage) {
		return "", "", problem(http.StatusConflict, "module_unavailable", err.Error())
	}
	if err != nil {
		return "", "", volumeProblem(err)
	}
	return volumeNode, volume, nil
}

const builderInstallAttemptLabel = "panel.builder.install_attempt"

func (s *Server) deployManagedBuilder(ctx context.Context, in *managedBuilderInstall, entry modules.CatalogEntry, plan docker.ManagedRegistry, stack string, self docker.Self, refs []*swarm.SecretReference) (_ string, err error) {
	dataNode, data, err := s.ensureBuilderVolume(ctx, plan.Node, "builder:module", "modularnost-builder-data")
	if err != nil {
		return "", err
	}
	workerNode, workerVolume, err := s.ensureBuilderVolume(ctx, plan.Node, "builder:worker", "modularnost-builder-buildkit-data")
	if err != nil {
		return "", err
	}
	bundle, err := s.Docker.ReadModuleBundle(ctx, entry.Install.Image)
	if err != nil {
		return "", backendProblem(http.StatusBadGateway, "module_bundle_unavailable", err)
	}
	deployCtx, cancel := deployContext(ctx)
	defer cancel()
	worker, err := s.Docker.ProvisionBuildKit(deployCtx, bundle, plan.BuildNetwork, workerNode, workerVolume)
	if err != nil {
		if errdefs.IsInvalidArgument(err) {
			return "", problem(http.StatusUnprocessableEntity, "invalid_input", err.Error())
		}
		if errdefs.IsConflict(err) {
			return "", resourceProblem(err)
		}
		return "", backendProblem(http.StatusBadGateway, "buildkit_unavailable", err)
	}
	name := stack + "_module"
	var serviceID string
	attempt := rand.Text()
	defer func() {
		if err != nil {
			s.rollbackManagedBuilder(ctx, name, attempt, serviceID, worker)
		}
	}()
	probe, err := s.Docker.SeedBuilderProbe(deployCtx, plan.Endpoint)
	if err != nil {
		return "", backendProblem(http.StatusBadGateway, "registry_probe_failed", err)
	}
	if _, err := s.verifyManagedRegistry(deployCtx, &managedRegistryVerify{ID: in.ID, Body: ManagedRegistryVerifyBody{
		ManagedRegistryPlan: in.Body.ManagedRegistryPlan, Worker: in.Body.Worker, ProbeImage: probe,
		Username: in.Body.Username, Token: in.Body.Token,
	}}); err != nil {
		return "", err
	}
	serviceID, err = s.Docker.CreateService(deployCtx, docker.NewService{
		Name: name, Image: entry.Install.Image, NodeID: dataNode, Networks: []string{self.Network, plan.BuildNetwork}, Secrets: refs,
		Env:    []string{"PANEL_CORE_URL=http://" + net.JoinHostPort(self.Service, corePort(s.Addr)), "REGISTRY_PULL=" + plan.Endpoint},
		Mounts: []mount.Mount{{Type: mount.TypeVolume, Source: data, Target: "/data"}},
		Labels: map[string]string{
			"com.docker.stack.namespace": stack, catalogStackLabel: stack, builderInstallAttemptLabel: attempt,
			modules.LabelEnabled: "true", modules.LabelName: entry.ID, modules.LabelVersion: entry.Install.Version,
			modules.LabelPort: "8080", modules.LabelCatalogApproval: entry.ApprovalLabel(), modules.LabelPullRegistry: plan.Endpoint,
		},
	})
	if err != nil {
		return "", backendProblem(http.StatusBadGateway, "builder_install_failed", err)
	}
	return s.waitForManagedBuilder(deployCtx, entry.ID, stack)
}

func (s *Server) waitForManagedBuilder(ctx context.Context, id, stack string) (string, error) {
	if err := s.waitForCatalogStack(ctx, id, stack, 1); err != nil {
		return "", err
	}
	name := stack + "_module"
	if err := s.Docker.VerifyBuilderConnection(ctx, name); err != nil {
		return "", backendProblem(http.StatusBadGateway, "buildkit_unavailable", err)
	}
	return name, nil
}

func (s *Server) rollbackManagedBuilder(ctx context.Context, name, attempt, serviceID, worker string) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	if serviceID == "" {
		svc, found, err := s.Docker.Service(cleanup, name)
		if err == nil && found && svc.Labels[builderInstallAttemptLabel] == attempt {
			serviceID = svc.ID
		}
	}
	if serviceID != "" {
		if err := s.Docker.RemoveService(cleanup, serviceID); err != nil && !errdefs.IsNotFound(err) {
			log.Printf("rolling back Builder: %v", err)
			return
		}
	}
	if worker != "" {
		if err := s.Docker.RemoveService(cleanup, worker); err != nil {
			log.Printf("rolling back BuildKit: %v", err)
		}
	}
	s.Modules.Forget()
}
