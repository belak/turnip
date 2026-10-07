// Package crash marks the points where a hard kill matters for recovery.
// Production code calls Point; tests install a hook that kills the process
// at a named point to check roll-forward recovery.
package crash

// Points at which a writer has published a file but not yet recorded it,
// plus Staged and EditorClosed, where tests make outside edits.
const (
	// Staged follows copying a master file to staging, before writing it.
	Staged = "staged"
	// ContentRenamed follows renaming a staged file over a master file.
	ContentRenamed = "content-renamed"
	// PathRenamed follows moving a master file or asset to its new path.
	PathRenamed = "path-renamed"
	// CoverCreated follows publishing a cover extracted during import.
	CoverCreated = "cover-created"
	// IntentCommitted follows committing a plan's new pins and analysis,
	// before any of its files are written.
	IntentCommitted = "intent-committed"
	// EditorClosed follows the editor exiting during turnip edit, where
	// tests make outside edits during an editor session.
	EditorClosed = "editor-closed"
	// ImportStaged follows building a copying import's album in staging,
	// before it is published.
	ImportStaged = "import-staged"
	// ImportPublished follows the directory rename that publishes a
	// copying import, before its catalog commit.
	ImportPublished = "import-published"
	// ImportCommitted follows the import's catalog commit, before any
	// master file is written.
	ImportCommitted = "import-committed"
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
