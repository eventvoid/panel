package web

import (
	"context"
	"net/http"
	"os"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"modularnost/internal/store"
	"modularnost/internal/updates"
)

type apiRelease struct {
	Tag         string    `json:"tag"`
	Body        string    `json:"body" doc:"The release notes as written on GitHub: Markdown source, to be shown as text"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	URL         string    `json:"url"`
}

type InstallSettings struct {
	Mode   string `json:"mode"`
	Stack  string `json:"stack"`
	Port   string `json:"port"`
	Config string `json:"config"`
}

type apiUpdates struct {
	Current             string            `json:"current"`
	ReleaseBuild        bool              `json:"release_build" doc:"False for edge and dev builds, which never list releases"`
	Enabled             bool              `json:"enabled" doc:"False when PANEL_UPDATE_CHECK=off"`
	CheckedAt           *time.Time        `json:"checked_at,omitempty" doc:"The last successful check; absent before the first one"`
	Error               string            `json:"error,omitempty" doc:"Why the last check failed; releases are from the check before it"`
	StackFile           bool              `json:"stack_file" doc:"True when the panel can keep its stack file in step with an update"`
	Install             InstallSettings   `json:"install" doc:"Settings for a manual installer update, with empty strings for unknown values"`
	Releases            []apiRelease      `json:"releases" doc:"Releases newer than the running version, newest first" nullable:"false"`
	LastUpdate          *apiUpdateAttempt `json:"last_update,omitempty"`
	SchemaVersion       int               `json:"schema_version" doc:"The database schema version at startup"`
	BinarySchemaVersion int               `json:"binary_schema_version" doc:"The latest schema version supported by this panel"`
}

type updatesOutput struct{ Body apiUpdates }

func toAPIUpdates(st updates.Status, stackFile bool, install InstallSettings) apiUpdates {
	out := apiUpdates{
		Current: st.Current, ReleaseBuild: st.ReleaseBuild, Enabled: st.Enabled,
		StackFile: stackFile, Install: install, Releases: make([]apiRelease, 0, len(st.Newer)),
	}
	if st.Error != "" {
		out.Error = "could not check for updates"
	}
	if !st.CheckedAt.IsZero() {
		out.CheckedAt = &st.CheckedAt
	}
	for _, r := range st.Newer {
		out.Releases = append(out.Releases, apiRelease{r.Tag, r.Body, r.Prerelease, r.PublishedAt, r.URL})
	}
	return out
}

func (s *Server) updateStatus() updates.Status {
	if s.Updates == nil {
		return updates.Status{Current: Version}
	}
	return s.Updates.Status()
}

func (s *Server) updatesOutput(ctx context.Context) (*updatesOutput, error) {
	out := toAPIUpdates(s.updateStatus(), s.hasStackFile(), s.Install)
	out.SchemaVersion, out.BinarySchemaVersion = s.DB.SchemaVersions()
	last, err := s.lastUpdate(ctx, out.Current)
	if err != nil {
		return nil, err
	}
	out.LastUpdate = last
	if out.Install.Mode != "standalone" && out.Install.Mode != "existing-swarm" {
		out.Install.Mode = ""
	}
	out.Install.Stack = ""
	if s.Docker != nil {
		if self, err := s.Docker.Self(ctx); err == nil {
			out.Install.Stack = self.Stack
		}
	}
	return &updatesOutput{Body: out}, nil
}

func (s *Server) registerUpdates(api huma.API) {
	admin := s.humaAuth(api, store.RoleAdmin)

	huma.Register(api, huma.Operation{
		OperationID: "get-updates", Method: http.MethodGet, Path: "/api/v1/updates",
		Summary: "Releases newer than the running version, with their notes", Middlewares: admin, Security: signedIn,
	}, func(ctx context.Context, _ *struct{}) (*updatesOutput, error) {
		return s.updatesOutput(ctx)
	})

	huma.Register(api, huma.Operation{
		OperationID: "check-updates", Method: http.MethodPost, Path: "/api/v1/updates/check",
		Summary: "Ask GitHub for releases now", Middlewares: admin, Security: signedIn,
	}, func(ctx context.Context, _ *struct{}) (*updatesOutput, error) {
		if s.Updates != nil {
			if err := s.Updates.Refresh(ctx); err != nil {
				return nil, backendProblem(http.StatusBadGateway, "updates_unavailable", err)
			}
		}
		return s.updatesOutput(ctx)
	})
}

func (s *Server) hasStackFile() bool {
	if s.StackFile == "" {
		return false
	}
	_, err := os.Stat(s.StackFile)
	return err == nil
}
