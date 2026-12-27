//go:build !windows

package server

import (
	"fmt"
	"os"
	"syscall"
)

const windowsNames = false

// openNoFollow refuses a symlink and never blocks on a FIFO.
func openNoFollow(path string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, perm)
}

// lockDirectory makes other saves wait, including those of other server processes,
// so that two of them cannot both find a message missing and save it twice.
func lockDirectory(path string) (unlock func() error, err error) {
	directory, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(directory.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		directory.Close()
		return nil, fmt.Errorf("Cannot lock the save directory: %w", err)
	}
	return directory.Close, nil
}

// storedCredentials: only Windows reads a system password store directly.
func storedCredentials() (user, password string) { return "", "" }
