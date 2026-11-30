//go:build !linux

package main

// copyXattrs does nothing: the syscall package exposes extended attributes
// on Linux only, so elsewhere -w does not carry them over (see README).
func copyXattrs(_, _ string) error { return nil }
