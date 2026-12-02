package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func runCLI(t *testing.T, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = run(args, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func TestStdinToStdout(t *testing.T) {
	code, out, errs := runCLI(t, `{"a":[1,2]}`, "-indent", "2")
	if code != 0 || out != "{ \"a\": [1, 2] }\n" || errs != "" {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errs)
	}
}

func TestSplitArrayFlag(t *testing.T) {
	in := `{"people":[{"id":1,"name":"Bob","email":"bob@example.com"},{"id":22,"name":"Carol"}],"scores":[1.5,22.25,3]}`
	want := "{\n" +
		"    \"people\": [\n" +
		"        {\"id\":  1, \"name\": \"Bob\",   \"email\": \"bob@example.com\"},\n" +
		"        {\"id\": 22, \"name\": \"Carol\"                            }\n" +
		"    ],\n" +
		"    \"scores\": [1.5, 22.25, 3]\n" +
		"}\n"
	code, out, errs := runCLI(t, in, "-split-array", "2")
	if code != exitOK || out != want || errs != "" {
		t.Fatalf("-split-array 2: code %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errs, out, want)
	}
	code, out, errs = runCLI(t, `[{"id":1,"name":"Bob"},{"id":22,"name":"Carol"}]`, "-split-array", "0")
	if code != exitOK || out != "[ {\"id\": 1, \"name\": \"Bob\"}, {\"id\": 22, \"name\": \"Carol\"} ]\n" || errs != "" {
		t.Fatalf("-split-array 0: code %d, stdout %q, stderr %q", code, out, errs)
	}
	code, _, errs = runCLI(t, "[]", "-split-array", "-1")
	if code != exitError || !strings.Contains(errs, "SplitArrayElementItems") {
		t.Fatalf("-split-array -1: code %d, stderr %q", code, errs)
	}
}

func TestSyntaxErrorNamesInput(t *testing.T) {
	code, out, errs := runCLI(t, "[1,\n]")
	if code != exitError || out != "" || errs != "<standard input>:2:1: expected JSON value, found ']'\n" {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errs)
	}
}

func TestWriteAndList(t *testing.T) {
	dir := t.TempDir()
	messy := filepath.Join(dir, "messy.json")
	clean := filepath.Join(dir, "clean.json")
	if err := os.WriteFile(messy, []byte(`[ 1 ,2 ]`), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clean, []byte("[1, 2]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	code, out, errs := runCLI(t, "", "-l", messy, clean)
	if code != 0 || out != messy+"\n" || errs != "" {
		t.Fatalf("-l: code %d, stdout %q, stderr %q", code, out, errs)
	}

	code, out, errs = runCLI(t, "", "-w", messy, clean)
	if code != 0 || out != "" || errs != "" {
		t.Fatalf("-w: code %d, stdout %q, stderr %q", code, out, errs)
	}
	got, err := os.ReadFile(messy)
	if err != nil || string(got) != "[1, 2]\n" {
		t.Fatalf("rewritten file = %q, %v", got, err)
	}
	if info, err := os.Stat(messy); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("permissions not kept: %v %v", info.Mode(), err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
}

func TestMaxSize(t *testing.T) {
	code, _, errs := runCLI(t, "[1,2]", "-max-size", "5")
	if code != 0 {
		t.Fatalf("input at the limit: code %d, stderr %q", code, errs)
	}
	code, _, errs = runCLI(t, "[1, 2]", "-max-size", "5")
	if code != exitError || !strings.Contains(errs, "exceeds -max-size of 5 bytes; raise -max-size") {
		t.Fatalf("input over the limit: code %d, stderr %q", code, errs)
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"-w"},
		{"-indent", "-1"},
		{"-max-size", "0"},
		{"-nope"},
		{"-w", "-"},
		{"-w", "-check", "x.json"},
		{"-max-output-ratio", "-2"},
		{"-split-array", "-1"},
		{"-split-array", "524289"},
	} {
		if code, _, _ := runCLI(t, "1", args...); code != exitError {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
}

func TestOutputRatio(t *testing.T) {
	// 9000 nested arrays (18 KB) at -width 2048 -indent 64 get 16 levels of
	// 64-space indentation: about 18 MB, far past 16 x 18 KB + 1 MiB.
	deep := strings.Repeat("[", 9000) + strings.Repeat("]", 9000)
	args := []string{"-indent", "64", "-width", "2048", "-inline", "0"}
	code, out, errs := runCLI(t, deep, append(args, "-max-output-ratio", "-1")...)
	if code != 0 {
		t.Fatalf("no limit: code %d, stderr %q", code, errs)
	}
	// The smallest ratio whose bound (ratio x input + 1 MiB) holds the
	// output passes; one less fails and says how to raise it.
	const slack = 1 << 20 // the 1 MiB that Options.MaxOutputRatio adds
	ratio := (len(out) - slack + len(deep) - 1) / len(deep)
	if code, _, errs = runCLI(t, deep, append(args, "-max-output-ratio", strconv.Itoa(ratio))...); code != 0 {
		t.Fatalf("ratio %d (just enough): code %d, stderr %q", ratio, code, errs)
	}
	code, _, errs = runCLI(t, deep, append(args, "-max-output-ratio", strconv.Itoa(ratio-1))...)
	if code != exitError || !strings.Contains(errs, "output too large") || !strings.Contains(errs, "raise -max-output-ratio") {
		t.Fatalf("ratio %d (one short): code %d, stderr %q", ratio-1, code, errs)
	}
}

func TestWriteKeepsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.json")
	link := filepath.Join(dir, "link.json")
	if err := os.WriteFile(target, []byte(`[ 1 ,2 ]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target.json", link); err != nil {
		t.Skip("symlinks unsupported:", err)
	}
	if code, _, errs := runCLI(t, "", "-w", link); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errs)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link replaced by a regular file: %v %v", fi.Mode(), err)
	}
	if got, _ := os.ReadFile(target); string(got) != "[1, 2]\n" {
		t.Fatalf("target = %q", got)
	}
}

func TestKernelEnv(t *testing.T) {
	for _, k := range []string{"scalar", "swar"} { // every CPU has these
		t.Setenv("JSONFMT_KERNEL", k)
		if code, out, errs := runCLI(t, `[1 ,2]`); code != 0 || out != "[1, 2]\n" {
			t.Errorf("JSONFMT_KERNEL=%s: code %d, stdout %q, stderr %q", k, code, out, errs)
		}
	}
	t.Setenv("JSONFMT_KERNEL", "avx9000")
	if code, _, errs := runCLI(t, "1"); code != exitError || !strings.Contains(errs, "swar") {
		t.Errorf("unknown kernel: code %d, stderr %q does not list the kernels", code, errs)
	}
}

// writeRefused runs -w on path and checks that it fails and leaves the
// file's content unchanged.
func writeRefused(t *testing.T, path, wantErr string) {
	t.Helper()
	before, _ := os.ReadFile(path)
	code, _, errs := runCLI(t, "", "-w", path)
	if code != exitError || !strings.Contains(errs, wantErr) {
		t.Fatalf("-w %s: code %d, stderr %q; want an error containing %q", path, code, errs, wantErr)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatalf("-w %s changed the file despite the error", path)
	}
}

func TestWriteRefusesUnsafeTargets(t *testing.T) {
	dir := t.TempDir()
	messy := []byte(`[ 1 ,2 ]`)

	readOnly := filepath.Join(dir, "ro.json")
	if err := os.WriteFile(readOnly, messy, 0o444); err != nil {
		t.Fatal(err)
	}
	if os.Getuid() != 0 { // root can write anything
		writeRefused(t, readOnly, "not writable")
	}

	h1, h2 := filepath.Join(dir, "h1.json"), filepath.Join(dir, "h2.json")
	if err := os.WriteFile(h1, messy, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(h1, h2); err == nil {
		writeRefused(t, h1, "hard links")
	}
}

func TestWriteKeepsSpecialModeBits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "g.json")
	if err := os.WriteFile(path, []byte(`[ 1 ,2 ]`), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o640|os.ModeSetgid); err != nil {
		t.Skip("cannot set setgid here:", err)
	}
	if fi, _ := os.Stat(path); fi.Mode()&os.ModeSetgid == 0 {
		t.Skip("filesystem dropped setgid")
	}
	if code, _, errs := runCLI(t, "", "-w", path); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errs)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode()&(os.ModePerm|os.ModeSetgid) != 0o640|os.ModeSetgid {
		t.Fatalf("mode after -w: %v, %v", fi.Mode(), err)
	}
}

// TestWriteRefusesChangedFile simulates an editor saving the file while
// jsonfmt formats it: the description taken at read time no longer matches.
func TestWriteRefusesChangedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(path, []byte(`[ 1 ,2 ]`), 0o644); err != nil {
		t.Fatal(err)
	}
	read, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	edited := []byte(`{"saved": "by an editor"}`)
	if err := os.WriteFile(path+".new", edited, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil { // as editors save
		t.Fatal(err)
	}
	if err := writeFile(path, []byte("[1, 2]\n"), read); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("writeFile over a changed file: err = %v", err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, edited) {
		t.Fatalf("the editor's save was lost: %q", got)
	}
}

func TestHelpExitsZero(t *testing.T) {
	if code, _, errs := runCLI(t, "", "-help"); code != exitOK || !strings.Contains(errs, "usage: jsonfmt") {
		t.Fatalf("code %d, stderr %q", code, errs)
	}
}

func TestDiff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.json")
	if err := os.WriteFile(path, []byte(`[ 1 ,2 ]`), 0o644); err != nil {
		t.Fatal(err)
	}
	want := "--- " + path + ".orig\n+++ " + path + "\n@@ -1 +1 @@\n-[ 1 ,2 ]\n\\ No newline at end of file\n+[1, 2]\n"
	if code, out, errs := runCLI(t, "", "-d", path); code != exitOK || out != want || errs != "" {
		t.Fatalf("code %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errs, out, want)
	}
	if got, _ := os.ReadFile(path); string(got) != `[ 1 ,2 ]` {
		t.Fatalf("-d changed the file: %q", got)
	}
	// Formatted input has no diff.
	if code, out, _ := runCLI(t, "[1, 2]\n", "-d"); code != exitOK || out != "" {
		t.Fatalf("formatted stdin: code %d, stdout %q", code, out)
	}
}

func TestUnifiedDiffHunks(t *testing.T) {
	old := "a\nb\nc\nd\ne\nf\ng\nh\ni\nj\n"
	edited := "a\nB\nc\nd\ne\nf\ng\nh\nI\nj\n"
	want := "--- f.orig\n+++ f\n@@ -1,10 +1,10 @@\n a\n-b\n+B\n c\n d\n e\n f\n g\n h\n-i\n+I\n j\n"
	if got := unifiedDiff("f", old, edited); got != want {
		t.Fatalf("one merged hunk:\n%s\nwant:\n%s", got, want)
	}
	old = strings.Repeat("x\n", 20) + "y\n" + strings.Repeat("x\n", 20) + "y\n"
	edited = strings.Repeat("x\n", 20) + "Y\n" + strings.Repeat("x\n", 20) + "Y\n"
	if got := unifiedDiff("f", old, edited); strings.Count(got, "@@ -") != 2 {
		t.Fatalf("distant changes should give two hunks:\n%s", got)
	}
}

func TestCheck(t *testing.T) {
	if code, out, _ := runCLI(t, "[1, 2]\n", "-check"); code != exitOK || out != "" {
		t.Fatalf("formatted: code %d, stdout %q", code, out)
	}
	if code, out, _ := runCLI(t, "[1,2]", "-check"); code != exitDiffers || out != "" {
		t.Fatalf("unformatted: code %d, stdout %q", code, out)
	}
	if code, out, _ := runCLI(t, "[1,2]", "-check", "-l"); code != exitDiffers || out != "<standard input>\n" {
		t.Fatalf("-check -l: code %d, stdout %q", code, out)
	}
	if code, _, _ := runCLI(t, "[1,", "-check"); code != exitError {
		t.Fatalf("syntax error: code %d, want %d", code, exitError)
	}
}

// TestDirectory walks a directory for *.json files, skipping dot-files and
// dot-directories, and keeps going after a bad file.
func TestDirectory(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{
		"a.json":         "[ 1 ]",
		"sub/b.json":     "[ 2 ]",
		"sub/bad.json":   "[",
		"notes.txt":      "[ 3 ]",
		".hidden.json":   "[ 4 ]",
		".git/c.json":    "[ 5 ]",
		"sub/clean.json": "[6]\n",
	} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	code, out, errs := runCLI(t, "", "-l", dir)
	want := filepath.Join(dir, "a.json") + "\n" + filepath.Join(dir, "sub", "b.json") + "\n"
	if code != exitError || out != want || !strings.Contains(errs, "bad.json:1:2") {
		t.Fatalf("code %d, stdout %q, stderr %q; want stdout %q", code, out, errs, want)
	}
}

// TestReplaceRefusesSaveDuringWrite saves the file after it was read and
// after the formatted copy was written and synced, just before the swap:
// the window that a check before writing the copy misses.
func TestReplaceRefusesSaveDuringWrite(t *testing.T) {
	dir := t.TempDir()
	path, tmp := filepath.Join(dir, "f.json"), filepath.Join(dir, ".f.json.tmp")
	if err := os.WriteFile(path, []byte(`[ 1 ,2 ]`), 0o644); err != nil {
		t.Fatal(err)
	}
	read, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(tmp, []byte("[1, 2]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	edited := []byte(`{"saved": "by an editor"}`)
	if err = os.WriteFile(path+".new", edited, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path+".new", path); err != nil { // as editors save
		t.Fatal(err)
	}
	if _, err = replace(tmp, path, read); !errors.Is(err, errChanged) {
		t.Fatalf("replace over a file saved meanwhile: err = %v", err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, edited) {
		t.Fatalf("the editor's save was lost: %q", got)
	}
}

func TestUnifiedDiffTrailingNewline(t *testing.T) {
	// Only the trailing newline differs.
	want := "--- f.orig\n+++ f\n@@ -1 +1 @@\n-[1, 2]\n\\ No newline at end of file\n+[1, 2]\n"
	if got := unifiedDiff("f", "[1, 2]", "[1, 2]\n"); got != want {
		t.Fatalf("missing newline only:\n%s\nwant:\n%s", got, want)
	}
	// Earlier edit plus missing trailing newline within context.
	want = "--- f.orig\n+++ f\n@@ -1,4 +1,4 @@\n [\n-  1,\n+    1,\n     2\n-]\n\\ No newline at end of file\n+]\n"
	if got := unifiedDiff("f", "[\n  1,\n    2\n]", "[\n    1,\n    2\n]\n"); got != want {
		t.Fatalf("edit plus missing newline:\n%s\nwant:\n%s", got, want)
	}
	// Inserting a duplicate of the last line when the old file lacks a newline.
	want = "--- f.orig\n+++ f\n@@ -1,2 +1,3 @@\n a\n-b\n\\ No newline at end of file\n+b\n+b\n"
	if got := unifiedDiff("f", "a\nb", "a\nb\nb\n"); got != want {
		t.Fatalf("duplicate last line without newline:\n%s\nwant:\n%s", got, want)
	}
}

type errWriter struct{}

func (errWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestCLIEdgeCases(t *testing.T) {
	// -max-output-ratio 0 uses the default (16) and must report 16, not 0.
	deep := strings.Repeat("[", 9000) + strings.Repeat("]", 9000)
	code, _, errs := runCLI(t, deep, "-indent", "64", "-width", "2048", "-inline", "0", "-max-output-ratio", "0")
	if code != exitError || !strings.Contains(errs, "now 16") {
		t.Fatalf("-max-output-ratio 0: code %d, stderr %q; want 'now 16'", code, errs)
	}

	// -w on a long filename near NAME_MAX must not fail with ENAMETOOLONG.
	dir := t.TempDir()
	longPath := filepath.Join(dir, strings.Repeat("a", 240)+".json")
	if err := os.WriteFile(longPath, []byte("[ 1 ,2 ]"), 0o644); err == nil {
		if code, _, errs = runCLI(t, "", "-w", longPath); code != exitOK {
			t.Fatalf("-w long filename: code %d, stderr %q", code, errs)
		}
		if got, _ := os.ReadFile(longPath); string(got) != "[1, 2]\n" {
			t.Fatalf("long filename content = %q", got)
		}
	}

	// Directory walk skips symlinks to directories named *.json.
	walkDir := t.TempDir()
	sub := filepath.Join(walkDir, "real")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(walkDir, "ok.json"), []byte("[ 1 ]"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sub, filepath.Join(walkDir, "linkdir.json")); err == nil {
		var out string
		code, out, errs = runCLI(t, "", "-l", walkDir)
		if code != exitOK || out != filepath.Join(walkDir, "ok.json")+"\n" || errs != "" {
			t.Fatalf("walk symlink-to-dir: code %d, out %q, err %q", code, out, errs)
		}
	}

	// -l must fail when writing to stdout fails.
	var errBuf bytes.Buffer
	if code = run([]string{"-l"}, strings.NewReader("[1,2]"), errWriter{}, &errBuf); code != exitError {
		t.Fatalf("-l write error: code %d, want %d (stderr %q)", code, exitError, errBuf.String())
	}
}
