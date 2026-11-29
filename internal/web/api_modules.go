package web

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"modularnost/internal/modules"
	"modularnost/internal/store"
)

type apiContribution struct {
	Slot  string            `json:"slot" enum:"nav,service.tab,services.action"`
	Title string            `json:"title"`
	Path  string            `json:"path" doc:"The page the module answers at"`
	Role  string            `json:"role" enum:"viewer,operator,admin" doc:"The lowest role that sees it and may reach the path"`
	Match map[string]string `json:"match" nullable:"false" doc:"For service.tab: only services carrying all these labels"`
}

type apiModule struct {
	Name           string            `json:"name"`
	Version        string            `json:"version"`
	Service        string            `json:"service"`
	OK             bool              `json:"ok"`
	State          string            `json:"state" enum:"ready,starting,failed,error" doc:"starting: not all replicas run yet; failed: Swarm rejects or fails its tasks, error holds the reason; error: it runs but serves no manifest"`
	Error          string            `json:"error,omitempty" doc:"Why the module is not ready"`
	Contributions  []apiContribution `json:"contributions" nullable:"false"`
	Permissions    []string          `json:"permissions" nullable:"false"`
	Requested      []string          `json:"requested_permissions" nullable:"false"`
	Approved       []string          `json:"approved_permissions" nullable:"false"`
	Pending        []string          `json:"pending_permissions" nullable:"false"`
	CatalogManaged bool              `json:"catalog_managed" doc:"Whether the catalog controls approvals"`
}

func toAPIModules(in []modules.Module) []apiModule {
	out := make([]apiModule, 0, len(in))
	for _, m := range in {
		state := m.State
		if state == "" { // a module built by hand, not by discovery
			state = modules.StateReady
			if !m.OK() {
				state = modules.StateError
			}
		}
		mod := apiModule{
			Name: m.Name, Version: m.Version, Service: m.Service, OK: m.OK(), State: state,
			Contributions:  []apiContribution{},
			Permissions:    append([]string{}, m.Manifest.Permissions...),
			Requested:      append([]string{}, m.Requested...),
			Approved:       append([]string{}, m.Approved...),
			Pending:        append([]string{}, m.Pending...),
			CatalogManaged: m.CatalogManaged(),
		}
		switch state {
		case modules.StateStarting:
			mod.Error = m.Err
		case modules.StateFailed:
			mod.Error = "module tasks failed"
		case modules.StateError:
			mod.Error = "could not load the module manifest"
			if m.CatalogError != "" {
				mod.Error = m.CatalogError
			}
		}
		for _, c := range m.Manifest.Contributions {
			match := c.Match
			if match == nil {
				match = map[string]string{}
			}
			mod.Contributions = append(mod.Contributions, apiContribution{c.Slot, c.Title, c.Path, c.Role, match})
		}
		out = append(out, mod)
	}
	return out
}

type Webhook struct {
	ID            int64      `json:"id"`
	Service       string     `json:"service,omitempty"`
	Stack         string     `json:"stack,omitempty"`
	Action        string     `json:"action" enum:"force_update,stack_redeploy"`
	CreatedAt     time.Time  `json:"created_at"`
	LastTriggered *time.Time `json:"last_triggered_at,omitempty"`
}

func toAPIWebhooks(in []store.Webhook) []Webhook {
	out := make([]Webhook, 0, len(in))
	for _, w := range in {
		out = append(out, toAPIWebhook(w))
	}
	return out
}

func toAPIWebhook(w store.Webhook) Webhook {
	h := Webhook{ID: w.ID, Service: w.ServiceName, Stack: w.StackName, Action: w.ActionType, CreatedAt: w.CreatedAt}
	if w.LastTriggered.Valid {
		h.LastTriggered = &w.LastTriggered.Time
	}
	return h
}

type moduleListOutput struct {
	Body []apiModule `nullable:"false"`
}
type webhookListOutput struct {
	Body []Webhook `nullable:"false"`
}

type apiApproveModulePermissions struct{}

func (s *Server) registerModules(api huma.API, viewer huma.Middlewares) {
	admin := huma.Middlewares{s.humaAuth(api, store.RoleAdmin)}
	s.registerModulePermissions(api, admin)

	huma.Register(api, huma.Operation{
		OperationID: "list-modules", Method: http.MethodGet, Path: "/api/v1/modules",
		Summary: "Installed modules with their manifests", Middlewares: viewer, Security: signedIn,
	}, func(ctx context.Context, _ *struct{}) (*moduleListOutput, error) {
		mods, err := s.Modules.List(ctx)
		if err != nil {
			return nil, backendProblem(http.StatusBadGateway, "docker_unavailable", err)
		}
		return &moduleListOutput{Body: toAPIModules(mods)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-webhooks", Method: http.MethodGet, Path: "/api/v1/webhooks",
		Summary: "All webhooks", Middlewares: admin, Security: signedIn,
	}, func(ctx context.Context, _ *struct{}) (*webhookListOutput, error) {
		hooks, err := s.DB.Webhooks()
		if err != nil {
			return nil, backendProblem(http.StatusInternalServerError, "internal", err)
		}
		return &webhookListOutput{Body: toAPIWebhooks(hooks)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-service-webhooks", Method: http.MethodGet, Path: "/api/v1/services/{id}/webhooks",
		Summary: "Webhooks that fire for one service, its own and its stack's", Middlewares: admin, Security: signedIn,
	}, func(ctx context.Context, in *struct {
		ID string `path:"id"`
	}) (*webhookListOutput, error) {
		sv, err := s.apiFindService(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		hooks, err := s.DB.WebhooksFor(sv.Name, sv.Stack)
		if err != nil {
			return nil, backendProblem(http.StatusInternalServerError, "internal", err)
		}
		return &webhookListOutput{Body: toAPIWebhooks(hooks)}, nil
	})
}

func (s *Server) manualModule(ctx context.Context, name string) (modules.Module, error) {
	m, ok := s.Modules.Get(ctx, name)
	if !ok {
		return m, problem(http.StatusNotFound, "not_found", "Module not found")
	}
	if m.CatalogManaged() {
		return m, problem(http.StatusConflict, "catalog_managed", "The catalog controls this module's permissions")
	}
	return m, nil
}

func (s *Server) registerModulePermissions(api huma.API, admin huma.Middlewares) {
	const path = "/api/v1/modules/{name}/permissions"
	huma.Register(api, huma.Operation{
		OperationID: "approve-module-permissions", Method: http.MethodPut, Path: path,
		Summary:       "Approve the currently requested permissions of a non-catalog module",
		DefaultStatus: http.StatusNoContent, Middlewares: admin, Security: signedIn,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict},
	}, func(ctx context.Context, in *struct {
		Name string `path:"name"`
		Body apiApproveModulePermissions
	}) (*struct{}, error) {
		m, err := s.manualModule(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		if !m.OK() {
			return nil, problem(http.StatusConflict, "module_not_ready", "The module's manifest is unavailable")
		}
		u, _ := ctx.Value(ctxKey{}).(store.User)
		if err := s.DB.SetModuleApproval(ctx, m.Name, m.Requested, u.Username); err != nil {
			return nil, backendProblem(http.StatusInternalServerError, "internal", err)
		}
		s.Modules.Forget()
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "revoke-module-permissions", Method: http.MethodDelete, Path: path,
		Summary:       "Revoke the approved permissions of a non-catalog module",
		DefaultStatus: http.StatusNoContent, Middlewares: admin, Security: signedIn,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict},
	}, func(ctx context.Context, in *struct {
		Name string `path:"name"`
	}) (*struct{}, error) {
		m, err := s.manualModule(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		if err := s.DB.DeleteModuleApproval(ctx, m.Name); err != nil {
			return nil, backendProblem(http.StatusInternalServerError, "internal", err)
		}
		s.Modules.Forget()
		return nil, nil
	})
}
