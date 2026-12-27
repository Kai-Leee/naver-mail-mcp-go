package server

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const windowsNames = true

// openNoFollow refuses anything but a regular file. With O_EXCL Go itself does not follow symlinks.
// shortcut: check and open are two steps, use a reparse-point handle if others can write to the directory.
func openNoFollow(path string, flag int, perm os.FileMode) (*os.File, error) {
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() && flag&os.O_EXCL == 0 {
		return nil, fmt.Errorf("%s is not a regular file", path)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return os.OpenFile(path, flag, perm)
}

// lockDirectory makes other saves wait, including those of other server processes,
// so that two of them cannot both find a message missing and save it twice.
// Windows cannot lock a directory, so the lock is a file in the user's temporary directory.
func lockDirectory(path string) (unlock func() error, err error) {
	sum := sha256.Sum256([]byte(strings.ToLower(path)))
	file, err := os.OpenFile(filepath.Join(os.TempDir(), fmt.Sprintf("naver-mail-mcp-%x.lock", sum[:8])), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, new(windows.Overlapped)); err != nil {
		file.Close()
		return nil, fmt.Errorf("Cannot lock the save directory: %w", err)
	}
	return file.Close, nil
}

var (
	credentialTarget = "naver-mail-mcp"
	advapi32         = windows.NewLazySystemDLL("advapi32.dll")
	credRead         = advapi32.NewProc("CredReadW")
	credFree         = advapi32.NewProc("CredFree")
)

// credential is CREDENTIALW.
type credential struct {
	flags, kind         uint32
	targetName, comment *uint16
	lastWritten         windows.Filetime
	blobSize            uint32
	blob                *byte
	persist, attributes uint32
	attributeList       uintptr
	targetAlias, user   *uint16
}

// storedCredentials reads the generic credential that cmdkey saved in Credential Manager.
func storedCredentials() (user, password string) {
	target, err := windows.UTF16PtrFromString(credentialTarget)
	if err != nil {
		return "", ""
	}
	var c *credential
	const generic = 1
	if ok, _, _ := credRead.Call(uintptr(unsafe.Pointer(target)), generic, 0, uintptr(unsafe.Pointer(&c))); ok == 0 {
		return "", ""
	}
	defer credFree.Call(uintptr(unsafe.Pointer(c)))
	if c.blob == nil {
		return "", ""
	}
	// cmdkey stores UTF-16LE without a terminator.
	blob := unsafe.Slice((*uint16)(unsafe.Pointer(c.blob)), c.blobSize/2)
	return windows.UTF16PtrToString(c.user), windows.UTF16ToString(blob)
}
