//go:build !windows

package app

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/apimgr/airports/src/svcmgr"
	"golang.org/x/sys/unix"
)

const windowsServiceOwner = -1

func execUpdatedBinary(path, version string) error {
	env := append(os.Environ(), "AIRPORTS_UPDATE_ATTEMPT="+version)
	return syscall.Exec(path, os.Args, env)
}

func renameUpdateFile(source, destination string) error {
	return os.Rename(source, destination)
}

func applyWindowsManualUpdate(string, string) error {
	return fmt.Errorf("windows updater is unavailable on this platform")
}

func stopWindowsUpdateService() error {
	return fmt.Errorf("windows service control is unavailable on this platform")
}

func startWindowsUpdateService() error {
	return fmt.Errorf("windows service control is unavailable on this platform")
}

func restartWindowsUpdateService() error {
	return fmt.Errorf("windows service control is unavailable on this platform")
}

func setWindowsOwner(string, int) error {
	return fmt.Errorf("windows file ownership is unavailable on this platform")
}

func execUpdatedBinaryServer(path, version string) error {
	env := append(os.Environ(), "AIRPORTS_UPDATE_ATTEMPT="+version)
	return syscall.Exec(path, []string{path}, env)
}

func openOwnedRegularFile(path string, expectedUID int) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || int(stat.Uid) != expectedUID {
		_ = file.Close()
		return nil, fmt.Errorf("staged file is not a regular file owned by UID %d", expectedUID)
	}
	return file, nil
}

func expectedStagingOwner(startedElevated bool) (int, error) {
	if !startedElevated {
		return os.Geteuid(), nil
	}
	uid, _, err := svcmgr.ServiceUserIDs()
	return uid, err
}

func validateStagingDirectory(path string, expectedUID int) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || updateFileOwner(path) != expectedUID {
		return fmt.Errorf("staging directory must be a real directory owned by UID %d", expectedUID)
	}
	return nil
}

func readOwnedStagingText(path string, expectedUID int) (string, error) {
	file, err := openOwnedRegularFile(path, expectedUID)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil {
		return "", err
	}
	if len(data) > 4096 {
		return "", fmt.Errorf("staging metadata %s is too large", filepath.Base(path))
	}
	return strings.TrimSpace(string(data)), nil
}

func updateFileOwner(path string) int {
	info, err := os.Lstat(path)
	if err != nil {
		return -1
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return -1
	}
	return int(stat.Uid)
}

func installOwnedByCurrentUser(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || updateFileOwner(path) != os.Geteuid() {
		return false
	}
	dirInfo, err := os.Lstat(filepath.Dir(path))
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 || updateFileOwner(filepath.Dir(path)) != os.Geteuid() {
		return false
	}
	return dirInfo.Mode().Perm()&0o200 != 0
}

func copyToProtectedInstallTemp(currentPath string, source *os.File) (string, []byte, error) {
	if _, err := source.Seek(0, io.SeekStart); err != nil {
		return "", nil, err
	}
	return copyReaderToInstallTemp(currentPath, source)
}

func copyToProtectedInstallTempFromPath(source string) (string, error) {
	input, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer func() { _ = input.Close() }()
	path, _, err := copyReaderToInstallTemp(source, input)
	return path, err
}

func copyReaderToInstallTemp(path string, reader io.Reader) (string, []byte, error) {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".update-protected-*")
	if err != nil {
		return "", nil, err
	}
	temporaryPath := temporary.Name()
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		_ = os.Remove(temporaryPath)
		return "", nil, err
	}
	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(temporary, hasher), io.LimitReader(reader, (256<<20)+1))
	if copyErr == nil && (written == 0 || written > 256<<20) {
		copyErr = fmt.Errorf("staged binary size %d is outside the permitted range", written)
	}
	syncErr := temporary.Sync()
	closeErr := temporary.Close()
	if err := firstError(copyErr, syncErr, closeErr); err != nil {
		_ = os.Remove(temporaryPath)
		return "", nil, err
	}
	if err := syncUpdateDirectory(filepath.Dir(temporaryPath)); err != nil {
		_ = os.Remove(temporaryPath)
		return "", nil, err
	}
	return temporaryPath, hasher.Sum(nil), nil
}

func preserveInstallOwnership(source, destination string) error {
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot determine owner of %s", source)
	}
	return os.Chown(destination, int(stat.Uid), int(stat.Gid))
}

func restorePreviousBinary(currentPath, previousPath string) error {
	previousInfo, err := os.Lstat(previousPath)
	if err != nil {
		return err
	}
	if !previousInfo.Mode().IsRegular() || previousInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("previous update is not a regular file")
	}
	previousUID := updateFileOwner(previousPath)
	if previousUID < 0 {
		return fmt.Errorf("cannot determine previous update owner")
	}
	input, err := openOwnedRegularFile(previousPath, previousUID)
	if err != nil {
		return err
	}
	restorePath, _, copyErr := copyToProtectedInstallTemp(currentPath, input)
	closeErr := input.Close()
	if err := firstError(copyErr, closeErr); err != nil {
		return err
	}
	defer func() { _ = os.Remove(restorePath) }()
	if err := os.Chmod(restorePath, previousInfo.Mode().Perm()); err != nil {
		return err
	}
	if err := preserveInstallOwnership(previousPath, restorePath); err != nil {
		return err
	}
	if err := os.Rename(restorePath, currentPath); err != nil {
		return err
	}
	return syncUpdateDirectory(filepath.Dir(currentPath))
}

func updateAttemptMatches(dataDir string, pending stagedUpdatePending) bool {
	if pending.AttemptedVersion == "" {
		return false
	}
	if os.Getenv("AIRPORTS_UPDATE_ATTEMPT") == pending.AttemptedVersion {
		return true
	}
	if pending.Attempt != pending.AttemptedVersion {
		return false
	}
	stageDir := filepath.Join(dataDir, "update")
	attempt := filepath.Join(stageDir, pending.AttemptedVersion+".attempt")
	if !markerMatches(attempt, pending.AttemptedVersion) {
		return false
	}
	return os.Rename(attempt, attempt+".consumed") == nil
}

func writeUpdateAttemptMarker(dataDir, version string) error {
	stageDir := filepath.Join(dataDir, "update")
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(stageDir, version+".attempt")
	if err := writeUpdateFile(path, []byte(version+"\n"), 0o600); err != nil {
		return err
	}
	uid, gid := os.Geteuid(), os.Getegid()
	if os.Geteuid() == 0 {
		serviceUID, serviceGID, err := svcmgr.ServiceUserIDs()
		if err != nil {
			_ = os.Remove(path)
			return err
		}
		uid, gid = serviceUID, serviceGID
	}
	if err := chownOwnedRegularFile(path, uid, gid); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func setStagedUpdateOwner(stageDir string, names ...string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	uid, gid, err := svcmgr.ServiceUserIDs()
	if err != nil {
		return err
	}
	dirFD, err := unix.Open(stageDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(dirFD) }()
	if err := unix.Fchown(dirFD, uid, gid); err != nil {
		return err
	}
	for _, name := range names {
		fileFD, err := unix.Openat(dirFD, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		var stat unix.Stat_t
		statErr := unix.Fstat(fileFD, &stat)
		if statErr == nil && stat.Mode&unix.S_IFMT != unix.S_IFREG {
			statErr = fmt.Errorf("staged update entry %s is not a regular file", filepath.Base(name))
		}
		if statErr == nil {
			statErr = unix.Fchown(fileFD, uid, gid)
		}
		closeErr := unix.Close(fileFD)
		if err := firstError(statErr, closeErr); err != nil {
			return err
		}
	}
	return nil
}

func chownOwnedRegularFile(path string, uid, gid int) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	var stat unix.Stat_t
	statErr := unix.Fstat(fd, &stat)
	if statErr == nil && stat.Mode&unix.S_IFMT != unix.S_IFREG {
		statErr = fmt.Errorf("update marker is not a regular file")
	}
	if statErr == nil {
		statErr = unix.Fchown(fd, uid, gid)
	}
	closeErr := unix.Close(fd)
	return firstError(statErr, closeErr)
}
