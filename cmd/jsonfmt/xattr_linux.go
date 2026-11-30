//go:build linux

package main

import (
	"bytes"
	"errors"
	"fmt"
	"syscall"
)

// copyXattrs gives the file at dst every extended attribute of the file at
// src, POSIX ACLs (system.posix_acl_*) and security labels included. It
// fails, naming the attribute, when one cannot be copied, rather than drop
// it.
func copyXattrs(src, dst string) error {
	names, err := xattr(func(buf []byte) (int, error) { return syscall.Listxattr(src, buf) })
	if errors.Is(err, syscall.ENOTSUP) {
		return nil // the filesystem has no extended attributes
	}
	if err != nil {
		return fmt.Errorf("cannot list extended attributes: %w", err)
	}
	for name := range bytes.SplitSeq(bytes.TrimSuffix(names, []byte{0}), []byte{0}) {
		if len(name) == 0 {
			continue
		}
		attr := string(name)
		val, err := xattr(func(buf []byte) (int, error) { return syscall.Getxattr(src, attr, buf) })
		if err == nil {
			err = syscall.Setxattr(dst, attr, val, 0)
		}
		if err != nil {
			return fmt.Errorf("cannot keep extended attribute %s: %w", attr, err)
		}
	}
	return nil
}

// xattr calls get with a buffer large enough for its result: first to learn
// the size, then to fill it, retrying if the attribute grew in between.
// Linux caps names lists and values at 64 KiB.
func xattr(get func([]byte) (int, error)) ([]byte, error) {
	for {
		n, err := get(nil)
		if err != nil || n == 0 {
			return nil, err
		}
		buf := make([]byte, n)
		n, err = get(buf)
		if errors.Is(err, syscall.ERANGE) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return buf[:n], nil
	}
}
