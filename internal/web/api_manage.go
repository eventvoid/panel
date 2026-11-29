package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"modularnost/internal/docker"
	"modularnost/internal/store"
)

type apiWebhookCreate struct {
	Action  string `json:"action" enum:"force_update,stack_redeploy"`
	Service string `json:"service,omitempty" doc:"Required for force_update"`
	Stack   string `json:"stack,omitempty" doc:"Required for stack_redeploy"`
}

type apiModuleInstall struct {
	Name         string   `json:"name" doc:"Shown in the panel and used in the module's URL"`
	Image        string   `json:"image"`
	Port         string   `json:"port,omitempty" doc:"The module's HTTP port; 8080 when empty"`
	Service      string   `json:"service,omitempty" doc:"Swarm service name; <name>_module when empty"`
	Network      string   `json:"network,omitempty" doc:"Overlay network; the panel's own when empty"`
	RegistryHost string   `json:"registry_host,omitempty" maxLength:"255" doc:"Saved registry host for this image"`
	Env          []string `json:"env,omitempty" doc:"KEY=value entries" nullable:"false"`
}

type apiModuleInstalled struct {
	Name    string `json:"name"`
	Service string `json:"service"`
}

type apiWebhookCreated struct {
	Webhook
	Path string `json:"path" doc:"Contains the secret and is shown only at creation"`
}

type webhookOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         apiWebhookCreated
}
type moduleInstalledOutput struct{ Body apiModuleInstalled }

func (s *Server) registerManage(api huma.API) {
	admin := s.humaAuth(api, store.RoleAdmin)

	huma.Register(api, huma.Operation{
		OperationID: "create-webhook", Method: http.MethodPost, Path: "/api/v1/webhooks",
		Summary: "Create a webhook; its path carries the secret", DefaultStatus: http.StatusCreated,
		Middlewares: admin, Security: signedIn,
	}, func(_ context.Context, in *struct{ Body apiWebhookCreate }) (*webhookOutput, error) {
		b := in.Body
		switch {
		case b.Action == "force_update" && (b.Service == "" || b.Stack != ""):
			return nil, problem(http.StatusUnprocessableEntity, "invalid_input", "force_update takes a service and no stack")
		case b.Action == "stack_redeploy" && (b.Stack == "" || b.Service != ""):
			return nil, problem(http.StatusUnprocessableEntity, "invalid_input", "stack_redeploy takes a stack and no service")
		}
		hook, err := s.DB.CreateWebhook(store.Webhook{
			ServiceName: b.Service, StackName: b.Stack, ActionType: b.Action,
		})
		if err != nil {
			return nil, backendProblem(http.StatusInternalServerError, "internal", err)
		}
		return &webhookOutput{
			CacheControl: "no-store",
			Body:         apiWebhookCreated{Webhook: toAPIWebhook(hook), Path: "/hook/" + hook.SecretToken},
		}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "delete-webhook", Method: http.MethodDelete, Path: "/api/v1/webhooks/{id}",
		Summary: "Delete a webhook", DefaultStatus: http.StatusNoContent, Middlewares: admin, Security: signedIn,
	}, func(_ context.Context, in *struct {
		ID int64 `path:"id"`
	}) (*struct{}, error) {
		found, err := s.DB.DeleteWebhook(in.ID)
		if err != nil {
			return nil, backendProblem(http.StatusInternalServerError, "internal", err)
		}
		if !found {
			return nil, problem(http.StatusNotFound, "not_found", "no such webhook")
		}
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "install-module", Method: http.MethodPost, Path: "/api/v1/modules",
		Summary: "Deploy a module image as a service the panel will pick up", DefaultStatus: http.StatusCreated,
		Middlewares: admin, Security: signedIn,
	}, func(ctx context.Context, in *struct{ Body apiModuleInstall }) (*moduleInstalledOutput, error) {
		b := in.Body
		m := moduleInstall{Name: b.Name, Image: b.Image, Port: b.Port, Service: b.Service, Network: b.Network, Env: b.Env}
		if err := m.validate(); err != nil {
			return nil, problem(http.StatusUnprocessableEntity, "invalid_input", err.Error())
		}
		if b.RegistryHost != "" && docker.RegistryHost(strings.TrimSpace(b.Image)) != b.RegistryHost {
			return nil, problem(http.StatusUnprocessableEntity, "invalid_input", "selected registry must match the image host")
		}
		auth, err := s.encodeRegistryAuth(b.RegistryHost, strings.TrimSpace(b.Image))
		if err != nil {
			return nil, err
		}
		service, err := s.deployModule(ctx, m, b.RegistryHost, auth, nil, nil)
		if errors.Is(err, errModuleExists) {
			return nil, problem(http.StatusConflict, "module_exists", err.Error())
		}
		if err != nil {
			return nil, backendProblem(http.StatusBadGateway, "docker_error", err)
		}
		return &moduleInstalledOutput{Body: apiModuleInstalled{Name: m.Name, Service: service}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "uninstall-module", Method: http.MethodDelete, Path: "/api/v1/modules/{name}",
		Summary:       "Remove the module's service or managed stack; preserve image and data",
		DefaultStatus: http.StatusNoContent, Middlewares: admin, Security: signedIn,
	}, func(ctx context.Context, in *struct {
		Name string `path:"name"`
	}) (*struct{}, error) {
		s.moduleMu.Lock()
		defer s.moduleMu.Unlock()
		m, ok := s.Modules.Get(ctx, in.Name)
		if !ok {
			return nil, problem(http.StatusNotFound, "not_found", "no such module")
		}
		service, found, err := s.Docker.Service(ctx, m.Service)
		if err != nil {
			return nil, backendProblem(http.StatusBadGateway, "docker_error", err)
		}
		if !found {
			return nil, problem(http.StatusNotFound, "not_found", "no such module service")
		}
		stack := catalogStackName(m.Name)
		if service.Stack == stack && service.Labels[catalogStackLabel] == stack && service.Name == stack+"_module" {
			defer s.lockStack(stack)()
			err = s.Docker.RemoveCatalogStack(ctx, stack)
		} else {
			err = s.Docker.RemoveService(ctx, service.ID)
		}
		if err != nil {
			return nil, backendProblem(http.StatusBadGateway, "docker_error", err)
		}
		s.Modules.Forget()
		return nil, nil
	})
}
