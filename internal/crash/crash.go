// Package crash marks the points where a hard kill matters for recovery.
// Production code calls Point; tests install a hook that kills the process
// at a named point to check roll-forward recovery.
package crash

// Points at which a writer has put a file in place but not yet recorded
// it, plus Staged and EditorClosed, where tests make outside edits.
const (
	// Staged follows copying a master file to staging, before writing it.
	Staged = "staged"
	// ContentRenamed follows renaming a retagged file over a master file.
	ContentRenamed = "content-renamed"
	// TempRenamed follows moving a master file to its temporary name.
	TempRenamed = "temp-renamed"
	// PathRenamed follows moving a master album directory, or a file from
	// its temporary name to its new one.
	PathRenamed = "path-renamed"
	// EditorClosed follows the editor exiting during an edit.
	EditorClosed = "editor-closed"
	// ImportStaged follows building a copying import's album in staging,
	// before it is published.
	ImportStaged = "import-staged"
	// ImportPublished follows the directory rename that publishes a
	// copying import, before it is recorded.
	ImportPublished = "import-published"
	// OutputEncoded follows encoding one track into the mirror's staging.
	OutputEncoded = "output-encoded"
	// OutputMeasured follows recording ReplayGain measured on an album's
	// mirror files, before any of them is written.
	OutputMeasured = "output-measured"
	// OutputPublished follows putting a mirror file in place, before its
	// stat is recorded.
	OutputPublished = "output-published"
	// OutputTempMoved follows moving a mirror file to its temporary name,
	// before the move is recorded.
	OutputTempMoved = "output-temp-moved"
	// OutputMoved follows moving a mirror file from its temporary name to
	// its new path, before the move is recorded.
	OutputMoved = "output-moved"
	// OutputPruned follows deleting a mirror file, before its record is
	// removed.
	OutputPruned = "output-pruned"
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
