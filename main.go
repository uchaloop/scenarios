// Command scenarios checks scenario files against top-level Go tests.
//
// It discovers tests without running them, validates scenario structure
// and reports unresolved references and tests without scenarios.
// Run it from the root of a Go module.
//
// Usage:
//
//	scenarios [-dir tests] [-tags tags -tags-dir directory]
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type options struct {
	dir     string
	tags    string
	tagsDir string
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, out, stderr io.Writer) int {
	var opts options

	flags := flag.NewFlagSet("scenarios", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&opts.dir, "dir", "tests", "scenario directory relative to the module root")
	flags.StringVar(&opts.tags, "tags", "", "additional Go build tags")
	flags.StringVar(&opts.tagsDir, "tags-dir", "", "subdirectory for additional tests, relative to the module root")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}

		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(stderr, "unexpected positional arguments")

		return 2
	}
	var empty string

	flags.Visit(func(f *flag.Flag) {
		if len(strings.TrimSpace(f.Value.String())) == 0 {
			empty = f.Name
		}
	})
	if len(empty) != 0 {
		fmt.Fprintf(stderr, "empty -%s\n", empty)

		return 2
	}
	if err := opts.validate(); err != nil {
		fmt.Fprintln(stderr, err)

		return 2
	}
	if err := check(&opts, out); err != nil {
		fmt.Fprintln(stderr, err)

		return 1
	}

	return 0
}

func (o *options) validate() error {
	if (len(o.tags) == 0) != (len(o.tagsDir) == 0) {
		return errors.New("-tags and -tags-dir must be used together")
	}
	if err := validateDir(o.dir); err != nil {
		return err
	}
	o.dir = filepath.Clean(o.dir)
	if len(o.tags) == 0 {
		return nil
	}
	if err := validateDir(o.tagsDir); err != nil {
		return err
	}
	o.tagsDir = filepath.Clean(o.tagsDir)
	base, err := os.Lstat(o.dir)
	if err != nil {
		return err
	}
	for child := o.tagsDir; child != "."; {
		child = filepath.Dir(child)
		ancestor, err := os.Lstat(child)
		if err != nil {
			return err
		}
		if os.SameFile(base, ancestor) {
			return nil
		}
	}

	return errors.New("-tags-dir must be a strict subdirectory of -dir")
}

func validateDir(dir string) error {
	if !filepath.IsLocal(dir) || slices.Contains(strings.Split(filepath.ToSlash(dir), "/"), "..") {
		return fmt.Errorf("invalid module-relative directory %q", dir)
	}
	path := "."
	for _, part := range strings.Split(filepath.ToSlash(filepath.Clean(dir)), "/") {
		path = filepath.Join(path, part)
		if path == "." {
			continue
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%s: expected a directory without symlinks", display(path))
		}
		isNested, err := isModuleRoot(path)
		if err != nil {
			return err
		}
		if isNested {
			return fmt.Errorf("%s: nested module", display(path))
		}
	}

	return nil
}

func isModuleRoot(path string) (bool, error) {
	info, err := os.Lstat(filepath.Join(path, "go.mod"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s: non-regular go.mod", display(path))
	}

	return true, nil
}

func check(o *options, out io.Writer) error {
	if isRoot, err := isModuleRoot("."); !isRoot || err != nil {
		if err == nil {
			return errors.New("run from module root: missing go.mod")
		}

		return fmt.Errorf("run from module root: %w", err)
	}
	base, err := discover("")
	if err != nil {
		return err
	}
	baseErr := checkProfile(out, "default", o.dir, o.tagsDir, base)
	if len(o.tags) == 0 {
		return baseErr
	}
	extra, err := discover(o.tags)
	if err == nil {
		err = subtractBase(extra, base)
	}
	if err == nil {
		err = checkProfile(out, o.tags, o.tagsDir, "", extra)
	}

	return errors.Join(baseErr, err)
}

func checkProfile(out io.Writer, label, dir, skip string, tests catalog) error {
	profile := makeProfile(tests)
	var (
		errs   []error
		target os.FileInfo
		files  int
	)

	if len(skip) != 0 {
		var err error

		target, err = os.Lstat(skip)
		if err != nil {
			return err
		}
	}
	depth := strings.Count(skip, string(filepath.Separator))
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path == skip {
				return filepath.SkipDir
			}
			if target != nil && strings.Count(path, string(filepath.Separator)) == depth {
				info, err := entry.Info()
				if err != nil {
					return err
				}
				if os.SameFile(info, target) {
					return filepath.SkipDir
				}
			}

			if path == dir {
				return nil
			}
			isNested, err := isModuleRoot(path)
			if err != nil {
				return err
			}
			if isNested {
				return filepath.SkipDir
			}
		}
		if !strings.HasSuffix(path, ".scenarios") {
			if entry.Type()&os.ModeSymlink != 0 {
				info, err := os.Stat(path)
				if err != nil {
					return err
				}
				if !info.Mode().IsRegular() {
					return fmt.Errorf("%s: expected regular file without symlinks", display(path))
				}
			}

			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s: expected regular file", display(path))
		}
		data, err := os.ReadFile(path)
		if err != nil {
			errs = append(errs, err)

			return nil
		}
		files++
		if err := profile.parse(path, string(data)); err != nil {
			errs = append(errs, err)
		}

		return nil
	})
	if err != nil {
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if files == 0 {
		return fmt.Errorf("%s: no scenario files", display(dir))
	}
	var missing []string

	for id := range tests {
		if _, isCovered := profile.covered[id]; !isCovered {
			missing = append(missing, id.String())
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)

		return fmt.Errorf(
			"%s: missing scenarios for %d of %d tests:\n  %s",
			display(label), len(missing), len(tests), strings.Join(missing, "\n  "),
		)
	}
	_, err = fmt.Fprintf(
		out, "%s: checked %d files, %d scenarios, %d tests\n",
		display(label), files, profile.count, len(tests),
	)

	return err
}

func display(s string) string {
	if !utf8.ValidString(s) {
		return strconv.Quote(s)
	}
	for _, r := range s {
		if !strconv.IsPrint(r) {
			return strconv.Quote(s)
		}
	}

	return s
}
