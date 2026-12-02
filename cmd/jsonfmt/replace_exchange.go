//go:build (linux && (amd64 || arm64)) || darwin

package main

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// replace swaps tmp and path atomically (renameat2 with RENAME_EXCHANGE on
// Linux, renameatx_np with RENAME_SWAP on macOS), then checks that the file
// it swapped out is still the one read described. If someone saved path since
// it was read, it swaps the two back and refuses, so a save during formatting
// or fsync is never lost. If that rollback fails, keepTmp is true so
// writeFile leaves the user's file at tmp intact. Filesystems without the
// exchange fall back to renameChecked.
func replace(tmp, path string, read os.FileInfo) (keepTmp bool, err error) {
	return replaceExchange(tmp, path, read, exchange)
}

func replaceExchange(tmp, path string, read os.FileInfo, swap func(a, b string) error) (keepTmp bool, err error) {
	err = swap(tmp, path)
	if errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EINVAL) ||
		errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.ENOTSUP) {
		return false, renameChecked(tmp, path, read)
	}
	if err != nil {
		return false, err
	}
	// tmp now names the file that was at path.
	if old, serr := os.Lstat(tmp); serr != nil || !unchanged(old, read) {
		if rerr := swap(tmp, path); rerr != nil {
			return true, fmt.Errorf("%w (rollback failed: %w; original file preserved at %s)", errChanged, rerr, tmp)
		}
		return false, errChanged
	}
	return false, nil
}
