package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/marker"
)

type initOpts struct {
	library      bool
	root, mirror string
}

func (a *app) initCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("init").SetParent(parent)
	var o initOpts
	flags.BoolVar(&o.library, 0, "library", "mark paths.root as the library")
	flags.StringVar(&o.root, 0, "root", "", "mark `ROOT` as the library")
	flags.StringVar(&o.mirror, 0, "mirror", "", "mark the root of the mirror called `NAME`")
	return &ff.Command{
		Name:      "init",
		Usage:     "turnip init --library | --root ROOT | --mirror NAME",
		ShortHelp: "mark the library or a mirror's root",
		LongHelp: "Marks the library root with .turnip-library, or a mirror's root\n" +
			"with .turnip-mirror. Commands refuse a root without its marker, so\n" +
			"an unmounted share is an error rather than an empty new library or\n" +
			"mirror. Run it once for each.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) > 0 {
				return usageErr(errors.New("init takes no arguments"))
			}
			n := 0
			for _, set := range []bool{o.library, o.root != "", o.mirror != ""} {
				if set {
					n++
				}
			}
			if n != 1 {
				return usageErr(errors.New("init needs one of --library, --root ROOT, or --mirror NAME"))
			}
			if o.mirror != "" {
				return a.initMirror(o.mirror)
			}
			return a.initLibrary(o.root)
		},
	}
}

func (a *app) initLibrary(flag string) error {
	cfg, _, err := a.loadConfig()
	if err != nil {
		return err
	}
	root, err := rootDir(flag, cfg.Paths.Root)
	if err != nil {
		return err
	}
	wrote, err := marker.Write(root, marker.Library, marker.LibraryContent)
	if err != nil {
		return failureErr(err)
	}
	if !wrote {
		fmt.Fprintf(a.stdout, "%s: already marked as the library\n", root)
		return nil
	}
	fmt.Fprintf(a.stdout, "%s: marked as the library\n", root)
	return nil
}

func (a *app) initMirror(name string) error {
	cfg, _, err := a.loadConfig()
	if err != nil {
		return err
	}
	m, err := cfg.Mirror(name)
	if err != nil {
		return usageErr(err)
	}
	if info, err := os.Stat(m.Root); err != nil || !info.IsDir() {
		return failureErr(fmt.Errorf("mirror %s: %s is not a directory; is it mounted?", name, m.Root))
	}
	root, err := rootDir(m.Root, "")
	if err != nil {
		return failureErr(fmt.Errorf("mirror %s: %w", name, err))
	}
	if library, err := rootDir("", cfg.Paths.Root); err == nil && overlaps(root, library) {
		return usageErr(fmt.Errorf("mirror %s: %s overlaps the library at %s", name, root, library))
	}
	wrote, err := marker.Write(root, marker.Mirror, name)
	if err != nil {
		return failureErr(fmt.Errorf("mirror %s: %w", name, err))
	}
	if !wrote {
		fmt.Fprintf(a.stdout, "%s: already marked as mirror %s\n", root, name)
		return nil
	}
	fmt.Fprintf(a.stdout, "%s: marked as mirror %s\n", root, name)
	return nil
}
