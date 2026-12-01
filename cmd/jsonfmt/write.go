package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// errChanged reports a file saved by someone else while jsonfmt worked on it.
var errChanged = errors.New("file changed while it was being formatted; not rewritten")

// writeFile replaces the file at path with data, atomically: it writes a
// temporary file in the same directory, syncs it, and swaps it in. It
// refuses, leaving the file untouched, when the swap would lose something:
// the file is not a regular file, is not writable, has other hard links,
// changed since it was read (read describes it as read), or has an owner,
// mode bits, or extended attributes (such as ACLs) that cannot be carried
// over. The check for changes is repeated at the swap itself (see replace).
// A symbolic link is followed, so the link survives and its target is
// rewritten.
func writeFile(path string, data []byte, read os.FileInfo) error {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if err = checkReplaceable(path, info, read); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".jsonfmt-*")
	if err != nil {
		return err
	}
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = os.Remove(tmp.Name()) // after a successful replace, the original's old inode
		}
	}()
	if err = fill(tmp, data, path, info); err != nil {
		return errors.Join(err, tmp.Close())
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	keepTmp, err := replace(tmp.Name(), path, read)
	if keepTmp {
		removeTmp = false
	}
	if err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

// checkReplaceable reports why path must not be replaced, if it must not.
func checkReplaceable(path string, info, read os.FileInfo) error {
	if !info.Mode().IsRegular() {
		return fmt.Errorf("not a regular file (%s); not rewritten", info.Mode().Type())
	}
	if !unchanged(info, read) {
		return errChanged
	}
	if hardLinked(info) {
		return errors.New("file has other hard links, which rewriting would break; not rewritten")
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0) // permission check only; no truncation
	if err != nil {
		return fmt.Errorf("not writable: %w", err)
	}
	return f.Close()
}

// unchanged reports whether info describes the same file, with the same
// size and modification time, as read did. A nil read (nothing to compare)
// counts as unchanged.
func unchanged(info, read os.FileInfo) bool {
	return read == nil ||
		os.SameFile(info, read) && info.Size() == read.Size() && info.ModTime().Equal(read.ModTime())
}

// fill writes data to tmp and gives it the owner, mode and extended
// attributes of the original at path, which info describes.
func fill(tmp *os.File, data []byte, path string, info os.FileInfo) error {
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := keepOwner(tmp, info); err != nil {
		return fmt.Errorf("cannot keep the file's owner: %w; not rewritten", err)
	}
	// Chmod after chown: changing the owner can clear setuid and setgid.
	mode := info.Mode() & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	// Extended attributes last: copying an ACL also sets the group mode bits
	// to its mask, as on the original.
	if err := copyXattrs(path, tmp.Name()); err != nil {
		return fmt.Errorf("%w; not rewritten", err)
	}
	return tmp.Sync()
}

// renameChecked renames tmp over path after checking, once more, that path
// is still the file read described. A save in the instant between the check
// and the rename can still be lost; replace closes that gap where the
// system can swap two files atomically.
func renameChecked(tmp, path string, read os.FileInfo) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !unchanged(info, read) {
		return errChanged
	}
	return os.Rename(tmp, path)
}

// syncDir makes the rename durable. Directories that cannot be synced (on
// some platforms) are not an error.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return nil //nolint:nilerr // best effort: the rename itself succeeded
	}
	_ = d.Sync() // best effort, for the same reason
	return d.Close()
}
