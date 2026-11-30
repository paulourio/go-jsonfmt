//go:build linux && (amd64 || arm64)

package main

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

// replace swaps tmp and path atomically (renameat2 with RENAME_EXCHANGE),
// then checks that the file it swapped out is still the one read described.
// If someone saved path since it was read, it swaps the two back and
// refuses, so a save during formatting or fsync is never lost. Filesystems
// without the exchange fall back to renameChecked.
func replace(tmp, path string, read os.FileInfo) error {
	err := exchange(tmp, path)
	if errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EINVAL) {
		return renameChecked(tmp, path, read)
	}
	if err != nil {
		return err
	}
	// tmp now names the file that was at path.
	if old, serr := os.Lstat(tmp); serr != nil || !unchanged(old, read) {
		return errors.Join(errChanged, exchange(tmp, path))
	}
	return nil
}

const renameExchange = 1 << 1 // RENAME_EXCHANGE, linux/fs.h

// exchange atomically swaps the files at paths a and b.
func exchange(a, b string) error {
	pa, err := syscall.BytePtrFromString(a)
	if err != nil {
		return err
	}
	pb, err := syscall.BytePtrFromString(b)
	if err != nil {
		return err
	}
	atFDCWD := -100 // AT_FDCWD: relative paths resolve from the working directory
	_, _, errno := syscall.Syscall6(sysRenameat2(), uintptr(atFDCWD), uintptr(unsafe.Pointer(pa)),
		uintptr(atFDCWD), uintptr(unsafe.Pointer(pb)), renameExchange, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

// sysRenameat2 is renameat2's system call number, which the syscall package
// defines for arm64 only.
func sysRenameat2() uintptr {
	if runtime.GOARCH == "amd64" {
		return 316
	}
	return 276 // arm64
}
