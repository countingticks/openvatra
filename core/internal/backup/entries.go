package backup

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/countingticks/openvatra/core/internal/store"
)

// What a backup may hold. Writing and reading one go by the same rules, so that what is written can be read back.
const (
	manifestName   = "manifest.json"
	textExt        = ".txt"
	maxPrompts     = 500
	maxPromptBytes = 128 << 10
)

const uuid = `[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}` // as store.NewID makes them

var attachmentName = regexp.MustCompile(`^attachments/` + uuid + `/` + uuid + `(\.txt)?$`)

// allowed reports whether a backup may have an entry with that name. Names are compared whole.
func allowed(name string) bool {
	if name == manifestName || name == store.FileName || attachmentName.MatchString(name) {
		return true
	}
	file, ok := strings.CutPrefix(name, promptsDir+"/")
	return ok && isPrompt(file) && isFileName(file)
}

// isPrompt reports whether a file of the prompts folder is one, as the app sees it: *.md, in any case.
func isPrompt(file string) bool {
	ext := filepath.Ext(file)
	return strings.EqualFold(ext, ".md") && len(file) > len(ext)
}

// isFileName reports whether name is one file name that Windows allows: no folder, no device, no stream.
func isFileName(name string) bool {
	return utf8.ValidString(name) && filepath.IsLocal(name) && !strings.ContainsAny(name, `/\:*?"<>|`) &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

// entryNames is the names a backup has so far.
type entryNames map[string]bool

// free reports whether name is allowed and not there yet, whatever its case.
func (e entryNames) free(name string) bool { return allowed(name) && !e[strings.ToLower(name)] }

// take adds name; false when it isn't free.
func (e entryNames) take(name string) bool {
	if !e.free(name) {
		return false
	}
	e[strings.ToLower(name)] = true
	return true
}
