// Package crash marks the points where a hard kill matters for recovery.
// Production code calls Point; tests install a hook that kills the process
// at a named point to check roll-forward recovery.
package crash

// Points at which a writer has put a file in place, plus Staged and
// EditorClosed, where tests make outside edits.
const (
	// Staged follows copying an album file to staging, before writing it.
	Staged = "staged"
	// ContentRenamed follows renaming a written file over the original.
	ContentRenamed = "content-renamed"
	// IntentWritten follows renaming a new turnip.toml into place.
	IntentWritten = "intent-written"
	// PathRenamed follows renaming a file.
	PathRenamed = "path-renamed"
	// AlbumMoved follows moving an album directory.
	AlbumMoved = "album-moved"
	// EditorClosed follows the editor exiting during an edit.
	EditorClosed = "editor-closed"
	// ImportStaged follows copying an import into staging.
	ImportStaged = "import-staged"
	// Encoded follows publishing a mirror file just encoded.
	Encoded = "encoded"
)

var hook func(name string)

// SetHook installs a function called at every point. Tests only.
func SetHook(f func(name string)) { hook = f }

// Point marks a crash point.
func Point(name string) {
	if hook != nil {
		hook(name)
	}
}
