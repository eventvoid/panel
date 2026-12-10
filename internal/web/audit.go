package web

import (
	"cmp"
	"context"
	"log"
	"net/http"
	"strings"
	"time"

	"modularnost/internal/store"
)

var auditExcludedPatterns = map[string]struct{}{
	"POST /internal/firewall/applied": {},
	"POST /internal/ui/changed":       {},
}

type auditKey struct{}

func setAuditActor(r *http.Request, actor, kind string) {
	if event, ok := r.Context().Value(auditKey{}).(*store.AuditEvent); ok {
		event.Actor, event.ActorKind = actor, kind
	}
}

func (s *Server) auditRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}

		event := store.AuditEvent{Method: r.Method, Actor: "system", ActorKind: "system"}
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/v1/"):
			event.Route = "/api/v1/"
		case strings.HasPrefix(r.URL.Path, "/internal/"):
			event.Route = "/internal/"
		case strings.HasPrefix(r.URL.Path, "/hook/"):
			event.Route, event.Actor, event.ActorKind = hookRoute, "webhook", "webhook"
		default:
			next.ServeHTTP(w, r)
			return
		}

		event.ClientIP = clientIP(r, s.trustedProxyPrefixes())
		r = r.WithContext(context.WithValue(r.Context(), auditKey{}, &event))
		rw := &auditResponse{ResponseWriter: w}
		next.ServeHTTP(rw, r)
		if _, excluded := auditExcludedPatterns[r.Pattern]; excluded {
			return
		}
		event.Status = cmp.Or(rw.status, http.StatusOK)
		if route, matched := strings.CutPrefix(r.Pattern, r.Method+" "); matched && event.Route != hookRoute && strings.HasPrefix(route, event.Route) {
			event.Route, event.Target = route, auditTarget(r, route)
		}

		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
		defer cancel()
		if err := s.DB.InsertAuditEvent(ctx, event); err != nil {
			log.Print(err)
		}
	})
}

func auditTarget(r *http.Request, route string) string {
	var params []string
	for segment := range strings.SplitSeq(route, "/") {
		name, ok := strings.CutPrefix(segment, "{")
		if !ok || !strings.HasSuffix(name, "}") {
			continue
		}
		name = strings.TrimSuffix(strings.TrimSuffix(name, "}"), "...")
		switch name {
		case "token", "secret":
			continue
		}
		if value := r.PathValue(name); value != "" {
			params = append(params, name+"="+value)
		}
	}
	return strings.Join(params, ", ")
}

type auditResponse struct {
	http.ResponseWriter
	status int
}

func (w *auditResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *auditResponse) WriteHeader(status int) {
	if w.status == 0 && (status >= 200 || status == http.StatusSwitchingProtocols) {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *auditResponse) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}
