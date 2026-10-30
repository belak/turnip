package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/editdoc"
	"github.com/belak/turnip/internal/fix"
	"github.com/belak/turnip/internal/importer"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/review"
)

func (a *app) editCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("edit").SetParent(parent)
	return &ff.Command{
		Name:      "edit",
		Usage:     "turnip edit PATH ...",
		ShortHelp: "edit albums' metadata in $EDITOR, then fix them",
		LongHelp: "Opens the selected albums as one TOML document in $EDITOR. A field\n" +
			"equal on every track is shown once for the album; one that varies\n" +
			"is listed per track. A value that differs from MusicBrainz is an\n" +
			"override, marked with the MusicBrainz value it replaces; delete the\n" +
			"line, or set it back, to drop it, and use \"\" to clear a field.\n" +
			"Changing release rematches the album, keeping the overrides that\n" +
			"still differ from the new release. A document with errors reopens\n" +
			"with them at the top; an unchanged one exits.\n\n" +
			"On save, each changed album shows the change screen: [a] apply\n" +
			"records the changes and fixes the files, [e] edits again, [q]\n" +
			"quits without recording. A PATH is an album directory or any file\n" +
			"in it.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			return a.edit(ctx, args)
		},
	}
}

func (a *app) edit(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usageErr(errors.New("edit needs at least one PATH"))
	}
	if !a.tty {
		return usageErr(errors.New("not a terminal; edit opens $EDITOR"))
	}
	s, err := a.openWriter(ctx)
	if err != nil {
		return err
	}
	defer s.Close()
	all, err := catalog.Load(ctx, s.db.Q)
	if err != nil {
		return failureErr(err)
	}
	selected, err := s.selectAlbums(all, args)
	if err != nil {
		return err
	}
	w := a.newWriters(s, all)
	if _, _, err := a.editLibrary(ctx, w, selected); err != nil {
		return failureErr(err)
	}
	if ctx.Err() != nil {
		return failureErr(fix.ErrInterrupted)
	}
	return nil
}

// editLibrary edits library albums: the document, then each changed
// album's change screen. It reports how many albums it applied and whether
// the user quit.
func (a *app) editLibrary(ctx context.Context, w *writers, albums []*catalog.Album) (int, bool, error) {
	doc := make([]editdoc.Album, len(albums))
	for i, al := range albums {
		doc[i] = editdoc.Album{Path: al.Path, Release: al.ReleaseID}
		for _, t := range al.Tracks {
			doc[i].Tracks = append(doc[i].Tracks, editdoc.Track{File: t.File, Values: t.Values(), MB: al.MB(t)})
		}
	}
	text := editdoc.Render(doc, nil)
	orig := text
	applied := 0
	for {
		var edits []*importer.Edit
		check := func(res []editdoc.Result) []string {
			edits = nil
			var errs []string
			for i, r := range res {
				cur, err := catalog.LoadAlbum(ctx, w.s.db.Q, albums[i].ID)
				if err != nil {
					return []string{err.Error()}
				}
				e, err := w.im.EditAlbum(ctx, cur, r.Release, r.Want)
				if err != nil {
					errs = append(errs, fmt.Sprintf("%s: %v", albums[i].Path, err))
					continue
				}
				edits = append(edits, e)
			}
			return errs
		}
		next, ok, err := a.editDoc(ctx, doc, orig, text, check)
		if err != nil || !ok {
			return applied, false, err
		}
		text = next

		again := false
		for _, e := range edits {
			if !e.Changed {
				continue
			}
			p := w.pl.Plan(ctx, e.Album)
			var key string
			if len(p.Errs) > 0 {
				a.planErrors(e.Album.Path, p)
				key = a.ask([]choice{{"e", "edit"}, {"q", "quit"}})
			} else {
				key = a.approve(p.Review(), []choice{{"a", "apply"}, {"e", "edit"}, {"q", "quit"}})
			}
			switch key {
			case "a":
				if err := w.im.Record(ctx, e); err != nil {
					return applied, false, err
				}
				if err := w.ex.Apply(ctx, p); err != nil {
					return applied, false, fmt.Errorf("%s: recorded, but fix failed: %w", e.Album.Path, err)
				}
				if _, err := w.s.db.Q.DeleteUnusedReleases(context.WithoutCancel(ctx)); err != nil {
					return applied, false, err
				}
				applied++
				fmt.Fprintf(a.stdout, "fixed %s/\n", p.Dir)
			case "e":
				again = true
			default:
				return applied, true, nil
			}
			if again {
				break
			}
		}
		if !again {
			return applied, false, nil
		}
	}
}

// editCandidate edits an album in import's review, before anything is
// written. The rip's values about to be lost are offered as comments.
func (a *app) editCandidate(ctx context.Context, im *importer.Importer, c *importer.Candidate) error {
	al := c.Album()
	d := editdoc.Album{Path: c.Label(), Release: al.ReleaseID}
	for i, t := range al.Tracks {
		values := t.Values()
		rip := meta.Values{}
		for _, f := range editdoc.Fields() {
			if rv := c.Files.Values[i][f.Name]; len(rv) > 0 && !meta.Equal(rv, values[f.Name]) {
				rip[f.Name] = rv
			}
		}
		d.Tracks = append(d.Tracks, editdoc.Track{File: t.File, Values: values, MB: al.MB(t), Rip: rip})
	}
	doc := []editdoc.Album{d}
	text := editdoc.Render(doc, nil)
	_, _, err := a.editDoc(ctx, doc, text, text, func(res []editdoc.Result) []string {
		if err := im.Edit(ctx, c, res[0].Release, res[0].Want); err != nil {
			return []string{err.Error()}
		}
		return nil
	})
	return err
}

// editDoc opens text in $EDITOR until it parses and check accepts it, and
// returns the accepted text. ok is false when the document comes back the
// same as orig.
func (a *app) editDoc(ctx context.Context, albums []editdoc.Album, orig, text string,
	check func([]editdoc.Result) []string,
) (string, bool, error) {
	f, err := os.CreateTemp("", "turnip-edit-*.toml")
	if err != nil {
		return "", false, err
	}
	file := f.Name()
	_ = f.Close()
	defer func() { _ = os.Remove(file) }()

	for {
		out, err := a.runEditor(ctx, file, text)
		if err != nil {
			return "", false, err
		}
		crash.Point(crash.EditorClosed)
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		out = editdoc.StripErrors(out)
		if out == editdoc.StripErrors(orig) {
			fmt.Fprintln(a.stdout, "no changes")
			return "", false, nil
		}
		res, errs := editdoc.Parse(out, albums)
		if len(errs) == 0 {
			errs = check(res)
		}
		if len(errs) == 0 {
			return out, true, nil
		}
		for _, e := range errs {
			a.warn("%s", e)
		}
		text = editdoc.WithErrors(out, errs)
	}
}

// runEditor writes text to file, runs $EDITOR on it, and reads it back.
func (a *app) runEditor(ctx context.Context, file, text string) (string, error) {
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		return "", err
	}
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}
	// Not tied to ctx: an editor is left to exit on its own.
	cmd := exec.Command("sh", "-c", editor+` "$@"`, editor, file)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = a.editorIn, a.editorOut, a.stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return text, nil
		}
		return "", fmt.Errorf("editor %s: %w; nothing changed", editor, err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// approve shows the change screen and asks for one of choices, with [v]
// show all toggling every field. It returns "" at end of input.
func (a *app) approve(ra *review.Album, choices []choice) string {
	all := false
	choices = append(choices, choice{"v", "show all"})
	for {
		a.screen(ra, all)
		key := a.ask(choices)
		if key != "v" {
			return key
		}
		all = !all
	}
}

// writers are what the writing commands share.
type writers struct {
	s  *session
	pl *fix.Planner
	ex *fix.Executor
	im *importer.Importer
}
