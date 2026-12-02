//go:build !((linux && (amd64 || arm64)) || darwin)

package main

import "os"

// replace renames tmp over path, after checking once more that path is still
// the file read described (see renameChecked).
func replace(tmp, path string, read os.FileInfo) (bool, error) {
	return false, renameChecked(tmp, path, read)
}
