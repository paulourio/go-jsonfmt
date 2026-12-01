//go:build linux && (amd64 || arm64)

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// TestReplaceRollbackFailureKeepsTmp checks that if rolling back a swapped-out
// modified file fails, replace instructs writeFile to leave tmp intact so the
// user's saved file is never deleted.
func TestReplaceRollbackFailureKeepsTmp(t *testing.T) {
	dir := t.TempDir()
	path, tmp := filepath.Join(dir, "f.json"), filepath.Join(dir, ".jsonfmt-tmp")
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
	edited := []byte(`{"saved":"meanwhile"}`)
	if err = os.WriteFile(path+".new", edited, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
	calls := 0
	keepTmp, err := replaceExchange(tmp, path, read, func(a, b string) error {
		calls++
		if calls == 1 {
			return exchange(a, b) // first swap succeeds; tmp now holds edited
		}
		return syscall.EIO // rollback fails
	})
	if !keepTmp || !errors.Is(err, errChanged) || !strings.Contains(err.Error(), tmp) {
		t.Fatalf("rollback failure: keepTmp=%v, err=%v; want keepTmp=true and err naming %s", keepTmp, err, tmp)
	}
	if got, _ := os.ReadFile(tmp); !bytes.Equal(got, edited) {
		t.Fatalf("tmp does not preserve edited content: %q", got)
	}
}

// TestReplaceEOPNOTSUPPFallback checks that filesystems returning EOPNOTSUPP
// from renameat2 fall back to renameChecked.
func TestReplaceEOPNOTSUPPFallback(t *testing.T) {
	dir := t.TempDir()
	path, tmp := filepath.Join(dir, "f.json"), filepath.Join(dir, ".jsonfmt-tmp")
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
	keepTmp, err := replaceExchange(tmp, path, read, func(_, _ string) error {
		return syscall.EOPNOTSUPP
	})
	if keepTmp || err != nil {
		t.Fatalf("EOPNOTSUPP fallback: keepTmp=%v, err=%v", keepTmp, err)
	}
	if got, _ := os.ReadFile(path); string(got) != "[1, 2]\n" {
		t.Fatalf("file content after fallback = %q", got)
	}
}
