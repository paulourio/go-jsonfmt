//go:build (linux && (amd64 || arm64)) || darwin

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

// TestExchangeSwapsAtomically verifies the platform exchange syscall swaps
// two files' contents and inodes in place.
func TestExchangeSwapsAtomically(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	if err := os.WriteFile(a, []byte("first"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("second"), 0o644); err != nil {
		t.Fatal(err)
	}
	infoA, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	infoB, err := os.Stat(b)
	if err != nil {
		t.Fatal(err)
	}
	if err = exchange(a, b); err != nil {
		if errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EINVAL) ||
			errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.ENOTSUP) {
			t.Skip("filesystem does not support atomic exchange:", err)
		}
		t.Fatal(err)
	}
	gotA, _ := os.ReadFile(a)
	gotB, _ := os.ReadFile(b)
	if string(gotA) != "second" || string(gotB) != "first" {
		t.Fatalf("after exchange: a=%q, b=%q; want second, first", gotA, gotB)
	}
	afterA, _ := os.Stat(a)
	afterB, _ := os.Stat(b)
	if !os.SameFile(afterA, infoB) || !os.SameFile(afterB, infoA) {
		t.Fatalf("exchange did not swap inodes")
	}
}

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

// TestReplaceUnsupportedFallback checks that filesystems returning EOPNOTSUPP
// or ENOTSUP from the exchange syscall fall back to renameChecked.
func TestReplaceUnsupportedFallback(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.EOPNOTSUPP, syscall.ENOTSUP} {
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
			return errno
		})
		if keepTmp || err != nil {
			t.Fatalf("%v fallback: keepTmp=%v, err=%v", errno, keepTmp, err)
		}
		if got, _ := os.ReadFile(path); string(got) != "[1, 2]\n" {
			t.Fatalf("file content after %v fallback = %q", errno, got)
		}
	}
}
