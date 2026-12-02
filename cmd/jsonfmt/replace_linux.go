//go:build linux && (amd64 || arm64)

package main

import (
	"runtime"
	"syscall"
	"unsafe"
)

const renameExchange = 1 << 1 // RENAME_EXCHANGE, linux/fs.h

// exchange atomically swaps the files at paths a and b via renameat2.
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
