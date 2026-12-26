package api

import (
	"context"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"github.com/countingticks/openvatra/core/internal/backup"
	"github.com/countingticks/openvatra/core/internal/datajob"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/importer"
)

// DataFile names the file of a data job: a path that main got from Windows' dialog. It is never logged or answered.
type DataFile struct {
	Path string `json:"path" doc:"an absolute path that ends in .zip, or for an import also in .json; a backup replaces a file there once the new one is whole"`
}

// check refuses a path that no dialog gives: one that doesn't end in one of exts. The answer doesn't name it.
func (f DataFile) check(exts ...string) error {
	ext := filepath.Ext(f.Path)
	if !filepath.IsAbs(f.Path) || !slices.ContainsFunc(exts, func(e string) bool { return strings.EqualFold(e, ext) }) {
		return &Error{Status: http.StatusBadRequest, Code: "bad_request",
			Message: "The path must be absolute and end in " + strings.Join(exts, " or ") + "."}
	}
	return nil
}

// dataRoutes back up, restore and import the user's data. Only main may name a file: the window never sends or learns
// a path. Only main confirms a restore too, since it has to restart core after it: core would count as crashed
// otherwise.
func dataRoutes(jobs *datajob.Runner, backups *backup.Service, imports *importer.Service) []Route {
	// seal runs mark, after which nothing writes until core has started again.
	seal := func(mark func(*backup.Service) error) (NoContent, error) {
		if backups == nil {
			return NoContent{}, event.ErrUnavailable
		}
		return NoContent{}, jobs.Seal(func() error { return mark(backups) })
	}
	return []Route{
		JSON(http.MethodGet, "/api/data", UI, "getData",
			"The backup, restore or import that runs, or how the last one ended, and what there is to restore or undo",
			func(context.Context, struct{}) (datajob.DataBody, error) { return jobs.Body(), nil }),
		JSON(http.MethodDelete, "/api/data/job", UI, "cancelDataJob",
			"Cancel the running data job; answers once it has cleaned up",
			func(ctx context.Context, _ struct{}) (NoContent, error) { return NoContent{}, jobs.Cancel(ctx) }),
		JSON(http.MethodPost, "/api/data/backup", Shell, "startBackup",
			"Write the chats, projects, files, prompts and settings to one file",
			func(_ context.Context, in DataFile) (StatusBody, error) {
				if err := in.check(".zip"); err != nil {
					return StatusBody{}, err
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
		JSON(http.MethodPost, "/api/data/restore", Shell, "startRestore",
			"Check a backup and unpack it beside the live data, which stays as it is until the restore is confirmed",
			func(_ context.Context, in DataFile) (StatusBody, error) {
				if err := in.check(".zip"); err != nil {
					return StatusBody{}, err
				}
				if backups == nil {
					return StatusBody{}, event.ErrUnavailable
				}
				return StatusBody{"started"}, jobs.Start(datajob.Restore, func(ctx context.Context, report func(done, total int64)) error {
					_, err := backups.Stage(ctx, in.Path, report)
					return err
				})
			}).
			WithStatus(http.StatusAccepted).
			WithErrors("invalid_request", "bad_request", "data_busy", "chat_unavailable"),
		JSON(http.MethodPost, "/api/data/import", Shell, "startImport",
			"Make a chat of each conversation in an export of ChatGPT; those of an earlier import stay as they are",
			func(_ context.Context, in DataFile) (StatusBody, error) {
				if err := in.check(".zip", ".json"); err != nil {
					return StatusBody{}, err
				}
				if imports == nil {
					return StatusBody{}, event.ErrUnavailable
				}
				return StatusBody{"started"}, jobs.Start(datajob.Import, func(ctx context.Context, report func(done, total int64)) error {
					result, err := imports.Import(ctx, in.Path, report)
					jobs.Imported(result)
					return err
				})
			}).
			WithStatus(http.StatusAccepted).
			WithErrors("invalid_request", "bad_request", "data_busy", "chat_unavailable"),
		JSON(http.MethodPost, "/api/data/restore/confirm", Shell, "confirmRestore",
			"Put the checked backup in place at core's next start; the caller restarts core",
			func(context.Context, struct{}) (NoContent, error) { return seal((*backup.Service).Confirm) }).
			WithErrors("nothing_staged", "data_busy", "chat_unavailable"),
		JSON(http.MethodPost, "/api/data/restore/undo", Shell, "undoRestore",
			"Put back what the last restore replaced at core's next start; the caller restarts core",
			func(context.Context, struct{}) (NoContent, error) { return seal((*backup.Service).Undo) }).
			WithErrors("nothing_to_undo", "data_busy", "chat_unavailable"),
		JSON(http.MethodDelete, "/api/data/staged", UI, "dropStagedRestore", "Drop the checked backup",
			func(ctx context.Context, _ struct{}) (NoContent, error) {
				if backups == nil {
					return NoContent{}, nil
				}
				err := backups.Drop(ctx)
				jobs.Changed()
				return NoContent{}, err
			}),
	}
}

// writesNoData are the routes that aren't a GET and still leave the user's data alone. Any other is taken to write it,
// so a new route is refused while a restore waits until it is listed here.
var writesNoData = []string{
	"openaiChatCompletions", "openaiEmbeddings", "issueToken", "shutdown", "startBrowserRelay", "stopBrowserRelay",
	"cancelDataJob", "refreshHardware", "refreshModels", "loadModel", "unloadModel", "recognizePages", "testSearch",
}

// refuseWhileSealed makes every route that writes the user's data answer restore_pending once a restore or an undo is
// confirmed: the next start would throw away what they write.
func refuseWhileSealed(routes []Route, jobs *datajob.Runner) []Route {
	for i, rt := range routes {
		if rt.Method == http.MethodGet || slices.Contains(writesNoData, rt.OperationID) {
			continue
		}
		rt = rt.WithErrors("restore_pending")
		if jobs != nil {
			rt.refuse = func() error {
				if jobs.Sealed() {
					return datajob.ErrSealed
				}
				return nil
			}
		}
		routes[i] = rt
	}
	return routes
}
