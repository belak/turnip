package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/review"
)

// stage is a reviewLoop's plan, standing in for a real stage.
type stage struct {
	screen   review.Album
	changes  bool
	text     []byte
	hints    []intent.RefTable
	applied  int
	applyErr []error
	replans  []string
	replan   func(text []byte) error
}

func (s *stage) loop() *reviewLoop {
	l := &reviewLoop{
		plan: func() (*review.Album, bool) { return &s.screen, s.changes },
		apply: func(context.Context) error {
			s.applied++
			if len(s.applyErr) == 0 {
				return nil
			}
			err := s.applyErr[0]
			s.applyErr = s.applyErr[1:]
			return err
		},
	}
	if s.text != nil {
		l.proposed = func() []byte { return s.text }
		if s.hints != nil {
			l.hints = func() []intent.RefTable { return s.hints }
		}
		l.replan = func(_ context.Context, text []byte) error {
			s.replans = append(s.replans, string(text))
			if s.replan != nil {
				return s.replan(text)
			}
			return nil
		}
	}
	return l
}

// newStage is a stage with changes whose screen holds "HEADER".
func newStage() *stage {
	return &stage{screen: review.Album{Header: "HEADER", From: "/a", To: "/a"}, changes: true}
}

// review runs the stage's loop with input on stdin, on a terminal unless
// tty is false, and returns the exit code and what was printed.
func (s *stage) review(t *testing.T, input string, tty bool, ap approval) (code int, stdout, stderr string) {
	t.Helper()
	var out, errs bytes.Buffer
	a := &app{
		stdin:  newLineReader(strings.NewReader(input)),
		stdout: &out, stderr: &errs, tty: tty,
	}
	code = report(&errs, a.runReview(context.Background(), s.loop(), ap))
	return code, out.String(), errs.String()
}

func TestReviewDryRun(t *testing.T) {
	changes := newStage()
	code, out, _ := changes.review(t, "", false, approval{dryRun: true})
	assert.Equal(t, exitPending, code)
	assert.Contains(t, out, "HEADER")
	assert.Equal(t, 0, changes.applied)

	none := newStage()
	none.changes = false
	code, out, _ = none.review(t, "", false, approval{dryRun: true})
	assert.Equal(t, exitOK, code)
	assert.Equal(t, "/a: up to date\n", out)

	failing := newStage()
	failing.screen.Errors = []string{"bad"}
	code, out, _ = failing.review(t, "", false, approval{dryRun: true})
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, out, "bad")
}

func TestReviewNeedsTerminal(t *testing.T) {
	s := newStage()
	code, _, stderr := s.review(t, "a\n", false, approval{})
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "needs a terminal; use -n to preview, or -y to apply")
	assert.Equal(t, 0, s.applied)

	code, _, stderr = s.review(t, "", false, approval{yes: true})
	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, 1, s.applied)
}

func TestReviewApply(t *testing.T) {
	s := newStage()
	code, _, stderr := s.review(t, "a\n", true, approval{})
	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, 1, s.applied)

	s = newStage()
	s.applyErr = []error{errors.New("disk full")}
	code, _, stderr = s.review(t, "a\n", true, approval{})
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "disk full")
}

func TestReviewQuit(t *testing.T) {
	for _, input := range []string{"q\n", ""} {
		s := newStage()
		code, _, stderr := s.review(t, input, true, approval{})
		assert.Equal(t, exitOK, code, "%q", input)
		assert.Contains(t, stderr, "nothing written")
		assert.Equal(t, 0, s.applied, "%q", input)
	}
}

func TestReviewShowAll(t *testing.T) {
	s := newStage()
	_, out, _ := s.review(t, "v\nq\n", true, approval{})
	assert.Equal(t, 2, strings.Count(out, "HEADER"), "v shows the screen again")
}

// A plan with errors cannot be applied, and a loop without a proposed
// turnip.toml has no editor.
func TestReviewOffersOnlyWhatApplies(t *testing.T) {
	s := newStage()
	s.screen.Errors = []string{"bad"}
	code, _, stderr := s.review(t, "a\nq\n", true, approval{})
	assert.Equal(t, exitOK, code)
	assert.Equal(t, 0, s.applied)
	assert.Contains(t, stderr, "answer one of")
	assert.NotContains(t, stderr, "[a] apply")

	s = newStage()
	_, _, stderr = s.review(t, "e\nq\n", true, approval{})
	assert.Contains(t, stderr, "answer one of")
	assert.NotContains(t, stderr, "[e] edit")
}

func TestReviewEdit(t *testing.T) {
	s := newStage()
	s.text = []byte("name = \"one\"\n")
	seen := editor(t, replace(`"one"`, `"two"`))
	code, _, stderr := s.review(t, "e\na\n", true, approval{})
	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, `name = "one"`+"\n", seen(0))
	assert.Equal(t, []string{"name = \"two\"\n"}, s.replans)
	assert.Equal(t, 1, s.applied)
}

// The editor shows the hints under each table, and what is saved is
// planned without them; saved as opened, it is not planned again.
func TestReviewEditHints(t *testing.T) {
	hints := []intent.RefTable{{Fields: []intent.RefField{{Name: "album", Value: []string{"A"}}}}}
	s := newStage()
	s.text = []byte("[album]\ngenre = \"one\"\n")
	s.hints = hints
	seen := editor(t, replace(`"one"`, `"two"`))
	code, _, stderr := s.review(t, "e\na\n", true, approval{})
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, seen(0), "[album]\n#= album = \"A\"\ngenre = \"one\"\n")
	assert.Equal(t, []string{"[album]\ngenre = \"two\"\n"}, s.replans)

	s = newStage()
	s.text = []byte("[album]\ngenre = \"one\"\n")
	s.hints = hints
	editor(t)
	_, _, stderr = s.review(t, "e\nq\n", true, approval{})
	assert.Contains(t, stderr, "no changes")
	assert.Equal(t, 0, len(s.replans))
}

// Text saved as it was opened is not planned again.
func TestReviewEditUnchanged(t *testing.T) {
	s := newStage()
	s.text = []byte("name = \"one\"\n")
	editor(t)
	_, _, stderr := s.review(t, "e\nq\n", true, approval{})
	assert.Contains(t, stderr, "no changes")
	assert.Equal(t, 0, len(s.replans))
}

// A replan that fails with problems in turnip.toml reopens the editor
// with them on top; saving it without a change gives the edit up.
func TestReviewEditProblems(t *testing.T) {
	s := newStage()
	s.text = []byte("name = \"one\"\n")
	s.replan = func(text []byte) error {
		if strings.Contains(string(text), "fixed") {
			return nil
		}
		return editProblems{"name is wrong"}
	}
	seen := editor(t, replace(`"one"`, `"bad"`), replace(`"bad"`, `"fixed"`))
	code, _, stderr := s.review(t, "e\na\n", true, approval{})
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, seen(1), "# error: name is wrong")
	assert.Equal(t, 2, len(s.replans))
	assert.Equal(t, 1, s.applied)

	s = newStage()
	s.text = []byte("name = \"one\"\n")
	s.replan = func([]byte) error { return editProblems{"name is wrong"} }
	seen = editor(t, replace(`"one"`, `"bad"`))
	_, _, stderr = s.review(t, "e\nq\n", true, approval{})
	assert.Equal(t, 1, len(s.replans), "saved as it was reopened: given up")
	assert.Contains(t, stderr, "no changes")
	assert.NotZero(t, seen(1))
}

// A replan that fails any other way ends the command.
func TestReviewEditFailure(t *testing.T) {
	s := newStage()
	s.text = []byte("name = \"one\"\n")
	s.replan = func([]byte) error { return errors.New("no network") }
	editor(t, replace(`"one"`, `"two"`))
	code, _, stderr := s.review(t, "e\n", true, approval{})
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "no network")
}

// Quitting after an edit keeps it, and says where.
func TestReviewQuitKeepsEdits(t *testing.T) {
	s := newStage()
	s.text = []byte("name = \"one\"\n")
	editor(t, replace(`"one"`, `"two"`))
	code, _, stderr := s.review(t, "e\nq\n", true, approval{})
	assert.Equal(t, exitOK, code)
	_, path, ok := strings.Cut(stderr, "your edits are in ")
	assert.True(t, ok, stderr)
	data, err := os.ReadFile(strings.TrimSpace(path))
	assert.NoError(t, err)
	assert.Equal(t, "name = \"two\"\n", string(data))
	assert.NoError(t, os.Remove(strings.TrimSpace(path)))

	// An applied edit leaves nothing behind.
	s = newStage()
	s.text = []byte("name = \"one\"\n")
	editor(t, replace(`"one"`, `"two"`))
	_, _, stderr = s.review(t, "e\na\n", true, approval{})
	assert.NotContains(t, stderr, "your edits")
}
