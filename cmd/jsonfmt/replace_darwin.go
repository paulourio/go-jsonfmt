//go:build darwin

package main

import (
	"syscall"
	"unsafe"
)

const (
	sysRenameatxNP = 488 // SYS_renameatx_np, sys/syscall.h
	renameSwap     = 2   // RENAME_SWAP, sys/stdio.h
)

// exchange atomically swaps the files at paths a and b via renameatx_np.
func exchange(a, b string) error {
	pa, err := syscall.BytePtrFromString(a)
	if err != nil {
		return err
	}
	pb, err := syscall.BytePtrFromString(b)
	if err != nil {
		return err
	}
	atFDCWD := -2 // AT_FDCWD on Darwin, sys/fcntl.h
	_, _, errno := syscall.Syscall6(sysRenameatxNP, uintptr(atFDCWD), uintptr(unsafe.Pointer(pa)),
		uintptr(atFDCWD), uintptr(unsafe.Pointer(pb)), renameSwap, 0)
	if errno != 0 {
		return errno
	}
	return nil
}
