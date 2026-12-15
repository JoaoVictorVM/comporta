//go:build !windows

package sqlite

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const (
	privateDirMode  = 0o700
	privateFileMode = 0o600
	broaderThanUser = 0o077
)

// ensurePrivateDir never touches the mode of a directory that already exists:
// that remains a decision of the operator.
func ensurePrivateDir(dir string) error {
	if info, err := os.Stat(dir); err == nil {
		if !info.IsDir() {
			return errInsecure
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dir), privateDirMode); err != nil {
		return err
	}
	if err := os.Mkdir(dir, privateDirMode); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

func createPrivateFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, privateFileMode) // #nosec G304 -- the path comes from the operator configuration and O_NOFOLLOW refuses symlinks
}

// openPrivate opens without following links and checks the opened handle, so the
// file inspected is the file read. O_NONBLOCK keeps a planted FIFO from hanging.
func openPrivate(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0) // #nosec G304 -- the path comes from the operator configuration and O_NOFOLLOW refuses symlinks
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			return nil, errInsecure
		}
		return nil, err
	}
	if err := checkPrivateHandle(file); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

// checkPrivate inspects a database file without opening it. POSIX drops every
// lock a process holds on a file when any of its descriptors closes, so opening
// one here would release the locks of SQLite, and the next process to read the
// database would reset the shared memory still in use.
func checkPrivate(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	return checkPrivateInfo(info)
}

func checkPrivateHandle(file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	return checkPrivateInfo(info)
}

func checkPrivateInfo(info fs.FileInfo) error {
	if !info.Mode().IsRegular() || info.Mode().Perm()&broaderThanUser != 0 {
		return errInsecure
	}
	return nil
}
