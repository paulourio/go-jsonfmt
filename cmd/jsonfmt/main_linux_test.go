//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestWriteKeepsXattrs checks that -w carries extended attributes (and so
// POSIX ACLs, which are stored as such) over to the rewritten file.
func TestWriteKeepsXattrs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.json")
	if err := os.WriteFile(path, []byte(`[ 1 ,2 ]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Setxattr(path, "user.note", []byte("keep"), 0); err != nil {
		if errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EPERM) {
			t.Skip("filesystem has no user extended attributes:", err)
		}
		t.Fatal(err)
	}
	if code, _, errs := runCLI(t, "", "-w", path); code != exitOK {
		t.Fatalf("code %d, stderr %q", code, errs)
	}
	if got, _ := os.ReadFile(path); string(got) != "[1, 2]\n" {
		t.Fatalf("file not rewritten: %q", got)
	}
	buf := make([]byte, 16)
	n, err := syscall.Getxattr(path, "user.note", buf)
	if err != nil || string(buf[:n]) != "keep" {
		t.Fatalf("user.note after -w: %q, %v", buf[:max(n, 0)], err)
	}
}
