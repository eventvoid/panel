package web

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"modularnost/internal/docker"
	"modularnost/internal/store"
)

type apiUpdateApply struct {
	Version string `json:"version" doc:"A tag from GET /api/v1/updates; any other value is refused"`
}

type apiUpdateStarted struct {
	Version string `json:"version"`
	Image   string `json:"image" doc:"The image tag the panel service is moved to, shortly after this answer"`
	Backup  string `json:"backup,omitempty" doc:"The database copy taken before the update, on the panel's volume"`
}

type updateStartedOutput struct{ Body apiUpdateStarted }

// panelUpdateDelay leaves the answer time to reach the client: moving the
// panel's own service replaces the process that is writing it.
const panelUpdateDelay = time.Second

func (s *Server) registerUpdateApply(api huma.API) {
	admin := huma.Middlewares{s.humaAuth(api, store.RoleAdmin)}

	huma.Register(api, huma.Operation{
		OperationID: "apply-update", Method: http.MethodPost, Path: "/api/v1/updates/apply",
		Summary:       "Update the agents and then the panel to a release the last check listed",
		DefaultStatus: http.StatusAccepted, Middlewares: admin, Security: signedIn,
	}, func(ctx context.Context, in *struct{ Body apiUpdateApply }) (*updateStartedOutput, error) {
		tag := in.Body.Version
		if s.Updates == nil || !s.Updates.Has(tag) {
			return nil, problem(http.StatusUnprocessableEntity, "invalid_input",
				"not a release newer than the running one: check for updates first")
		}
		self, err := s.Docker.Self(ctx)
		if err != nil || self.Service == "" {
			return nil, problem(http.StatusConflict, "not_a_service", "the panel does not run as a swarm service")
		}
		if !s.updating.CompareAndSwap(false, true) {
			return nil, problem(http.StatusConflict, "update_in_progress", "an update is already running")
		}
		started := false
		defer func() {
			if !started {
				s.updating.Store(false)
			}
		}()

		rollout, err := s.Docker.ServiceRollout(ctx, self.Service)
		if err != nil {
			return nil, backendProblem(http.StatusBadGateway, "docker_unavailable", err)
		}
		if rollout.Active() {
			return nil, problem(http.StatusConflict, "update_in_progress", "the Swarm service is already updating")
		}
		image := strings.TrimPrefix(tag, "v")
		var agentRollout docker.Rollout
		if s.AgentService != "" {
			agentRollout, err = s.Docker.ServiceRollout(ctx, s.AgentService)
			if err != nil {
				return nil, backendProblem(http.StatusBadGateway, "docker_unavailable", err)
			}
		}
		targetTag, agentTag, err := s.verifyUpdateImages(ctx, image, rollout.Image, agentRollout.Image)
		if err != nil {
			return nil, err
		}

		if err := s.confirmPreviousUpdateBackup(ctx, self.Service, rollout); err != nil {
			log.Printf("confirming update backup: %v", err)
		}
		backup, err := s.DB.CreateUpdateBackup(tag)
		if err != nil {
			return nil, backendProblem(http.StatusInternalServerError, "backup_failed", err)
		}
		attempt := store.PanelUpdate{
			Version: tag, Service: self.Service, Image: docker.ImageRepo(rollout.Image) + ":" + targetTag,
			OriginalImage: rollout.Image, AgentOriginalImage: agentRollout.Image, Backup: backup,
			RequestedAt: time.Now(), PreviousStart: rollout.StartedAt,
		}
		if err := s.DB.SavePanelUpdate(ctx, attempt); err != nil {
			return nil, backendProblem(http.StatusInternalServerError, "internal", err)
		}
		me, _ := ctx.Value(ctxKey{}).(store.User)

		// Agents first, and synchronously: a failure here leaves the panel alone.
		if s.AgentService != "" {
			finish, _ := s.DB.StartDeploy(store.DeployEvent{ServiceName: s.AgentService, Source: "update", TriggeredBy: me.Username})
			deployCtx, cancel := deployContext(ctx)
			d, err := s.Docker.UpdateImage(deployCtx, s.AgentService, agentTag)
			cancel()
			finish(d.OldDigest, d.NewDigest, err)
			logWarnings(d)
			if err != nil {
				s.failPanelUpdate(attempt)
				return nil, backendProblem(http.StatusBadGateway, "docker_error", fmt.Errorf("agent service: %w", err))
			}
		}

		started = true
		go func() {
			defer s.updating.Store(false)
			time.Sleep(panelUpdateDelay)
			finish, _ := s.DB.StartDeploy(store.DeployEvent{ServiceName: self.Service, Source: "update", TriggeredBy: me.Username})
			deployCtx, cancel := deployContext(ctx)
			d, err := s.Docker.UpdateImage(deployCtx, self.Service, targetTag)
			cancel()
			finish(d.OldDigest, d.NewDigest, err)
			logWarnings(d)
			if err != nil {
				s.failPanelUpdate(attempt)
				log.Printf("update to %s: %v", tag, err)
				if s.AgentService != "" && agentRollout.Image != "" {
					rbFinish, _ := s.DB.StartDeploy(store.DeployEvent{ServiceName: s.AgentService, Source: "rollback", TriggeredBy: "panel"})
					rollbackCtx, cancel := deployContext(ctx)
					defer cancel()
					rbDeploy, rbErr := s.Docker.Rollback(rollbackCtx, s.AgentService, agentRollout.Image)
					rbFinish(rbDeploy.OldDigest, rbDeploy.NewDigest, rbErr)
					logWarnings(rbDeploy)
					if rbErr != nil {
						log.Printf("rollback agent service %s: %v", s.AgentService, rbErr)
					}
				}
			}
		}()
		return &updateStartedOutput{Body: apiUpdateStarted{Version: tag, Image: targetTag, Backup: backup}}, nil
	})
}

func (s *Server) verifyUpdateImages(ctx context.Context, tag, panelImage, agentImage string) (string, string, error) {
	panelRepo, agentRepo := docker.ImageRepo(panelImage), docker.ImageRepo(agentImage)
	panelTag, err := s.verifyUpdateImage(ctx, panelRepo, tag)
	if err != nil {
		return "", "", problem(http.StatusUnprocessableEntity, "image_not_found",
			fmt.Sprintf("cannot verify image in registry: %v", err))
	}
	if agentRepo == "" || agentRepo == panelRepo {
		return panelTag, panelTag, nil
	}
	agentTag, err := s.verifyUpdateImage(ctx, agentRepo, tag)
	if err != nil {
		return "", "", problem(http.StatusUnprocessableEntity, "image_not_found",
			fmt.Sprintf("cannot verify agent image in registry: %v", err))
	}
	return panelTag, agentTag, nil
}

func (s *Server) verifyUpdateImage(ctx context.Context, repo, tag string) (string, error) {
	target := repo + ":" + tag
	auth, _ := s.serviceRegistryAuth(target, nil)
	insp, err := s.Docker.DistributionInspect(ctx, target, auth)
	if digest := string(insp.Descriptor.Digest); digest != "" {
		tag += "@" + digest
	}
	return tag, err
}

func (s *Server) failPanelUpdate(attempt store.PanelUpdate) {
	attempt.Failed = true
	if err := s.DB.SavePanelUpdate(context.Background(), attempt); err != nil {
		log.Printf("record update result: %v", err)
	}
}
