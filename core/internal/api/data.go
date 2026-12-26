package api

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/countingticks/openvatra/core/internal/backup"
	"github.com/countingticks/openvatra/core/internal/datajob"
	"github.com/countingticks/openvatra/core/internal/event"
)

// DataFile names the file of a data job: a path that main got from Windows' dialog. It is never logged or answered.
type DataFile struct {
	Path string `json:"path" doc:"an absolute path that ends in .zip; a file there is replaced once the new one is whole"`
}

// dataRoutes back up the user's data. Only main may name a file: the window never sends or learns a path.
func dataRoutes(jobs *datajob.Runner, backups *backup.Service) []Route {
	return []Route{
		JSON(http.MethodGet, "/api/data", UI, "getData",
			"The backup, restore or import that runs, or how the last one ended",
			func(context.Context, struct{}) (datajob.DataBody, error) { return jobs.Body(), nil }),
		JSON(http.MethodDelete, "/api/data/job", UI, "cancelDataJob",
			"Cancel the running data job; answers once it has cleaned up",
			func(ctx context.Context, _ struct{}) (NoContent, error) { return NoContent{}, jobs.Cancel(ctx) }),
		JSON(http.MethodPost, "/api/data/backup", Shell, "startBackup",
			"Write the chats, projects, files, prompts and settings to one file",
			func(_ context.Context, in DataFile) (StatusBody, error) {
				if !filepath.IsAbs(in.Path) || !strings.EqualFold(filepath.Ext(in.Path), ".zip") {
					return StatusBody{}, &Error{Status: http.StatusBadRequest, Code: "bad_request",
						Message: "The path must be absolute and end in .zip."}
				}
				if backups == nil {
					return StatusBody{}, event.ErrUnavailable
				}
				return StatusBody{"started"}, jobs.Start(datajob.Backup, func(ctx context.Context, report func(done, total int64)) error {
					return backups.Write(ctx, in.Path, report)
				})
			}).
			WithStatus(http.StatusAccepted).
			WithErrors("invalid_request", "bad_request", "data_busy", "chat_unavailable"),
	}
}
