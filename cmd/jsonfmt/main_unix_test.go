//go:build unix

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestWriteRefusesFIFO checks that -w refuses a FIFO before opening it:
// opening one blocks until a writer appears, and reading it would consume
// the writer's data only to discard it.
func TestWriteRefusesFIFO(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "fifo.json")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skip("cannot create a FIFO:", err)
	}
	type result struct {
		code int
		errs string
	}
	done := make(chan result, 1)
	go func() {
		code, _, errs := runCLI(t, "", "-w", fifo)
		done <- result{code, errs}
	}()
	select {
	case r := <-done:
		if r.code != exitError || !strings.Contains(r.errs, "not a regular file") {
			t.Fatalf("-w on a FIFO: code %d, stderr %q", r.code, r.errs)
		}
	case <-time.After(5 * time.Second):
		_ = os.WriteFile(fifo, nil, 0o644) // unblock the reader so the test can end
		t.Fatal("-w opened the FIFO and blocked waiting for a writer")
	}
}
