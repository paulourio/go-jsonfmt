// Command jsonfmt formats JSON for people to read.
//
// Usage:
//
//	jsonfmt [flags] [path ...]
//
// With no paths, jsonfmt formats standard input to standard output. A path
// that is a directory is walked for files named *.json, skipping names that
// start with a dot. By default the formatted files are written to standard
// output; -w rewrites them in place, -l lists the files whose formatting
// differs, -d prints the differences as unified diffs, and -check exits with
// status 1 if any file's formatting differs.
//
// The exit status is 0 on success, 1 when -check found a file to reformat,
// and 2 on any error, as with gofmt.
//
// The environment variable JSONFMT_KERNEL selects the stage-1 scanner for
// diagnosis, for example JSONFMT_KERNEL=swar to bypass a SIMD kernel; every
// kernel produces identical output.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/paulourio/go-jsonfmt"
)

// Exit statuses.
const (
	exitOK      = 0
	exitDiffers = 1 // -check found a file whose formatting differs
	exitError   = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// config is the parsed command line.
type config struct {
	opt     jsonfmt.Options
	write   bool
	list    bool
	diff    bool
	check   bool
	maxSize int64
	paths   []string
}

func parseArgs(args []string, stderr io.Writer) (config, error) {
	d := jsonfmt.DefaultOptions()
	c := config{opt: d}
	fs := flag.NewFlagSet("jsonfmt", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(stderr, "usage: jsonfmt [flags] [path ...]\n")
		fs.PrintDefaults()
	}
	fs.IntVar(&c.opt.Width, "width", d.Width, "line `width` to fit lines into")
	fs.IntVar(&c.opt.Indent, "indent", d.Indent, "`spaces` per nesting level")
	fs.IntVar(&c.opt.MaxInlineComplexity, "inline", d.MaxInlineComplexity,
		"deepest nesting of a container written on one line by itself (0 for none)")
	fs.IntVar(&c.opt.MaxCompactArrayComplexity, "compact", d.MaxCompactArrayComplexity,
		"deepest nesting of arrays written several elements per line (0 disables)")
	fs.IntVar(&c.opt.MinCompactArrayRowItems, "compact-min", d.MinCompactArrayRowItems,
		"elements that must fit on a line for the compact layout")
	fs.IntVar(&c.opt.MaxTableRowComplexity, "table", d.MaxTableRowComplexity,
		"deepest nesting of a table row (0 disables tables)")
	fs.IntVar(&c.opt.MaxKeyPadding, "align", d.MaxKeyPadding,
		"largest key width difference for which object values are aligned")
	fs.IntVar(&c.opt.SplitArrayElementItems, "split-array", d.SplitArrayElementItems,
		"member `count` of an element that splits a multi-element array across lines (0 disables)")
	fs.IntVar(&c.opt.MaxOutputRatio, "max-output-ratio", d.MaxOutputRatio,
		"fail when a file's output exceeds this `multiple` of its size, plus 1 MiB (-1 for no limit)")
	fs.BoolVar(&c.write, "w", false, "write result to the source file instead of standard output")
	fs.BoolVar(&c.list, "l", false, "list files whose formatting differs")
	fs.BoolVar(&c.diff, "d", false, "display diffs instead of formatted output")
	fs.BoolVar(&c.check, "check", false, "exit with status 1 if any file's formatting differs")
	fs.Int64Var(&c.maxSize, "max-size", 1<<30,
		"largest input to read, in `bytes`; formatting needs about 16 bytes of memory per JSON value besides the output")
	if err := fs.Parse(args); err != nil {
		return c, err
	}
	c.paths = fs.Args()
	if len(c.paths) == 0 {
		c.paths = []string{"-"}
	}
	switch {
	case c.write && slices.Contains(c.paths, "-"):
		return c, errors.New("-w needs file paths; it cannot rewrite standard input")
	case c.write && c.check:
		return c, errors.New("-check reports differences without fixing them; it cannot be used with -w")
	case c.maxSize <= 0 || c.maxSize > jsonfmt.MaxInputSize:
		return c, fmt.Errorf("-max-size must be between 1 and %d", int64(jsonfmt.MaxInputSize))
	}
	return c, nil
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	c, err := parseArgs(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	if err != nil {
		fmt.Fprintln(stderr, "jsonfmt:", err)
		return exitError
	}
	f, err := jsonfmt.NewFormatter(c.opt)
	if err != nil {
		fmt.Fprintln(stderr, "jsonfmt:", err)
		return exitError
	}
	r := runner{config: &c, f: f, stdin: stdin, stdout: stdout, stderr: stderr}
	for _, path := range c.paths {
		r.visit(path)
	}
	switch {
	case r.failed:
		return exitError
	case r.differs && c.check:
		return exitDiffers
	}
	return exitOK
}

// runner formats the inputs named on the command line with one Formatter,
// reporting each input's error as it goes.
type runner struct {
	*config
	f       *jsonfmt.Formatter
	stdin   io.Reader
	stdout  io.Writer
	stderr  io.Writer
	out     []byte // output buffer, reused between inputs
	failed  bool   // some input failed
	differs bool   // some input's formatting differs
}

func (r *runner) report(err error) {
	if err != nil {
		fmt.Fprintln(r.stderr, err)
		r.failed = true
	}
}

// visit formats path: standard input for "-", a file, or every *.json file
// under a directory.
func (r *runner) visit(path string) {
	if path == "-" {
		r.report(r.file(path))
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		r.report(err)
		return
	}
	if !info.IsDir() {
		r.report(r.file(path))
		return
	}
	r.report(filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			r.report(err) // and keep walking
		case p != path && strings.HasPrefix(d.Name(), "."):
			if d.IsDir() {
				return filepath.SkipDir
			}
		case !d.IsDir() && strings.HasSuffix(d.Name(), ".json"):
			if d.Type()&fs.ModeSymlink != 0 {
				if st, serr := os.Stat(p); serr == nil && st.IsDir() {
					return nil
				}
			}
			r.report(r.file(p))
		}
		return nil
	}))
}

// file formats one input and acts on the result as the flags say.
func (r *runner) file(path string) error {
	name, src, info, err := r.read(path)
	if err != nil {
		return err
	}
	r.out, err = r.f.Append(r.out[:0], src)
	var se *jsonfmt.SyntaxError
	switch {
	case errors.As(err, &se):
		return fmt.Errorf("%s:%w", name, err) // name:line:col: message
	case errors.Is(err, jsonfmt.ErrOutputTooLarge):
		ratio := r.opt.MaxOutputRatio
		if ratio == 0 {
			ratio = jsonfmt.DefaultOptions().MaxOutputRatio
		}
		return fmt.Errorf("%s: %w; raise -max-output-ratio (now %d) to allow it, or -1 for no limit",
			name, err, ratio)
	case err != nil:
		return fmt.Errorf("%s: %w", name, err)
	}
	if !r.list && !r.write && !r.diff && !r.check {
		_, err = r.stdout.Write(r.out)
		return err
	}
	if bytes.Equal(src, r.out) {
		return nil
	}
	r.differs = true
	if r.list {
		if _, err := fmt.Fprintln(r.stdout, name); err != nil {
			return err
		}
	}
	if r.diff {
		if _, err := io.WriteString(r.stdout, unifiedDiff(name, string(src), string(r.out))); err != nil {
			return err
		}
	}
	if r.write {
		if err := writeFile(path, r.out, info); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

// read returns the name to report path by, its contents, and, for a file,
// its description as read (for -w).
func (r *runner) read(path string) (name string, src []byte, info os.FileInfo, err error) {
	if path == "-" {
		name = "<standard input>"
		src, err = readBounded(r.stdin, r.maxSize)
	} else {
		name = path
		src, info, err = r.readFile(path)
	}
	if err != nil {
		return name, nil, nil, fmt.Errorf("%s: %w", name, err)
	}
	return name, src, info, nil
}

func (r *runner) readFile(path string) ([]byte, os.FileInfo, error) {
	if r.write {
		// Refuse before opening: opening a FIFO blocks for a writer, and
		// reading it would consume data that -w then discards.
		if st, err := os.Stat(path); err == nil && !st.Mode().IsRegular() {
			return nil, nil, fmt.Errorf("not a regular file (%s); not rewritten", st.Mode().Type())
		}
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	src, err := readBounded(file, r.maxSize)
	return src, info, err
}

// readBounded reads all of r, failing once it exceeds limit bytes.
func readBounded(r io.Reader, limit int64) ([]byte, error) {
	src, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(src)) > limit {
		return nil, fmt.Errorf("input exceeds -max-size of %d bytes; raise -max-size to allow it", limit)
	}
	return src, nil
}
