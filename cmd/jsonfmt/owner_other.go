//go:build !unix

package main

import "os"

func hardLinked(os.FileInfo) bool { return false }

func keepOwner(*os.File, os.FileInfo) error { return nil }
