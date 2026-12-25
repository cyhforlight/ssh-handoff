//go:build linux || darwin

package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// OpenSSH binds a temporary socket with a dot and 16 random characters
// appended. Both names must fit sun_path, including the terminating NUL.
const maximumControlPath = len(unix.RawSockaddrUnix{}.Path) - 17 - 1

type platformSessionState struct {
	ControlPath string `json:"control_path"`
}

func controlPath(dir, id string) string {
	return filepath.Join(dir, id+".sock")
}

func newPlatformSessionState(dir, id string) platformSessionState {
	return platformSessionState{ControlPath: controlPath(dir, id)}
}

func removePlatformSessionFiles(dir, id string) {
	_ = os.Remove(controlPath(dir, id))
}

func runtimeDirectory() string {
	base := cmp.Or(os.Getenv("XDG_RUNTIME_DIR"), os.TempDir())
	name := fmt.Sprintf("ssh-handoff-%d", os.Getuid())
	dir := filepath.Join(base, name)
	if len(controlPath(dir, "ABCD")) > maximumControlPath {
		return filepath.Join("/tmp", name)
	}
	return dir
}

func ensurePrivateDirectory(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	permissions, err := privateDirectoryPermissions(path)
	if err != nil {
		return err
	}
	if permissions != 0o700 {
		return os.Chmod(path, 0o700)
	}
	return nil
}

func validatePrivateDirectory(path string) error {
	permissions, err := privateDirectoryPermissions(path)
	if err != nil {
		return err
	}
	if permissions != 0o700 {
		return fmt.Errorf("runtime directory permissions are %o, want 700: %s", permissions, path)
	}
	return nil
}

func privateDirectoryPermissions(path string) (uint32, error) {
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil {
		return 0, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR {
		return 0, fmt.Errorf("runtime path is not a directory: %s", path)
	}
	if stat.Uid != uint32(os.Getuid()) {
		return 0, fmt.Errorf("runtime directory is not owned by the current user: %s", path)
	}
	return uint32(stat.Mode & 0o777), nil
}

func lockRegistry(dir string) (func(), error) {
	file, err := os.OpenFile(filepath.Join(dir, ".registry.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}

	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX); err != nil {
		_ = file.Close()
		return nil, err
	}
	return func() { _ = file.Close() }, nil
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := unix.Kill(pid, 0)
	return err == nil || errors.Is(err, unix.EPERM)
}
