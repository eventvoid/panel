package web

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"modularnost/internal/store"
)

type auditListOutput struct {
	CacheControl string             `header:"Cache-Control"`
	Body         []store.AuditEvent `nullable:"false"`
}

func (s *Server) registerAudit(api huma.API) {
	admin := huma.Middlewares{s.humaAuth(api, store.RoleAdmin)}
	huma.Register(api, huma.Operation{
		OperationID: "list-audit-events", Method: http.MethodGet, Path: "/api/v1/audit",
		Summary: "Audit events, newest first", Middlewares: admin, Security: signedIn,
	}, func(ctx context.Context, in *struct {
		Limit    int   `query:"limit" default:"100" minimum:"1" maximum:"500"`
		BeforeID int64 `query:"before_id" minimum:"1" doc:"Only events with an ID lower than this value"`
	}) (*auditListOutput, error) {
		events, err := s.DB.AuditEvents(ctx, in.Limit, in.BeforeID)
		if err != nil {
			return nil, backendProblem(http.StatusInternalServerError, "internal", err)
		}
		return &auditListOutput{CacheControl: "no-store", Body: events}, nil
	})
}
