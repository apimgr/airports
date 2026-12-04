//go:build windows

package app

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/apimgr/airports/src/svcmgr"
	"golang.org/x/sys/windows"
)

const windowsServiceOwner = 1

func renameUpdateFile(source, destination string) error {
	sourcePath, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	destinationPath, err := windows.UTF16PtrFromString(destination)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(sourcePath, destinationPath, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

func applyWindowsManualUpdate(dataDir, version string) error {
	startedElevated := svcmgr.IsElevated()
	if failure := applyStagedUpdateMode(dataDir, startedElevated, true); failure != nil {
		return fmt.Errorf("update %s failed: %w", failure.version, failure.cause)
	}
	return nil
}

func windowsServiceState() (string, error) {
	output, err := exec.Command("sc.exe", "query", ProjectName).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("query Windows service: %w", err)
	}
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 4 && strings.EqualFold(fields[0], "STATE") {
			return strings.TrimSpace(fields[len(fields)-1]), nil
		}
	}
	return "", fmt.Errorf("Windows service state is unavailable")
}

func waitWindowsServiceState(expected string, maximum time.Duration) error {
	deadline := time.Now().Add(maximum)
	for time.Now().Before(deadline) {
		state, err := windowsServiceState()
		if err == nil && strings.EqualFold(state, expected) {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("Windows service did not reach %s state", expected)
}

func restartWindowsUpdateService() error {
	state, err := windowsServiceState()
	if err != nil {
		return err
	}
	if state != "STOPPED" {
		if output, err := exec.Command("sc.exe", "stop", ProjectName).CombinedOutput(); err != nil {
			return fmt.Errorf("stop Windows service: %w: %s", err, strings.TrimSpace(string(output)))
		}
		if err := waitWindowsServiceState("STOPPED", 60*time.Second); err != nil {
			return err
		}
	}
	if output, err := exec.Command("sc.exe", "start", ProjectName).CombinedOutput(); err != nil {
		return fmt.Errorf("start Windows service: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return waitWindowsServiceState("RUNNING", 60*time.Second)
}

func stopWindowsUpdateService() error {
	state, err := windowsServiceState()
	if err != nil {
		return err
	}
	if state == "STOPPED" {
		return nil
	}
	if output, err := exec.Command("sc.exe", "stop", ProjectName).CombinedOutput(); err != nil {
		return fmt.Errorf("stop Windows service: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return waitWindowsServiceState("STOPPED", 60*time.Second)
}

func startWindowsUpdateService() error {
	if output, err := exec.Command("sc.exe", "start", ProjectName).CombinedOutput(); err != nil {
		return fmt.Errorf("start Windows service: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return waitWindowsServiceState("RUNNING", 60*time.Second)
}

func execUpdatedBinary(path, version string) error {
	cmd := exec.Command(path, os.Args[1:]...)
	cmd.Env = append(os.Environ(), "AIRPORTS_UPDATE_ATTEMPT="+version)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start updated binary: %w", err)
	}
	os.Exit(0)
	return nil
}

func execUpdatedBinaryServer(path, version string) error {
	cmd := exec.Command(path)
	cmd.Env = append(os.Environ(), "AIRPORTS_UPDATE_ATTEMPT="+version)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start updated server: %w", err)
	}
	return nil
}

func currentWindowsSID() (*windows.SID, error) {
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return nil, err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, err
	}
	return user.User.Sid, nil
}

func lookupWindowsSID(account string) (*windows.SID, error) {
	accountName, err := windows.UTF16PtrFromString(account)
	if err != nil {
		return nil, err
	}
	var sidSize, domainSize uint32
	var use uint32
	err = windows.LookupAccountName(nil, accountName, nil, &sidSize, nil, &domainSize, &use)
	if err != windows.ERROR_INSUFFICIENT_BUFFER {
		return nil, err
	}
	buffer := make([]byte, sidSize)
	domain := make([]uint16, domainSize)
	sid := (*windows.SID)(unsafe.Pointer(&buffer[0]))
	if err := windows.LookupAccountName(nil, accountName, sid, &sidSize, &domain[0], &domainSize, &use); err != nil {
		return nil, err
	}
	return sid, nil
}

func windowsPathOwner(path string) (*windows.SID, error) {
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return nil, err
	}
	if descriptor == nil {
		return nil, fmt.Errorf("security descriptor is unavailable")
	}
	owner, _, err := descriptor.Owner()
	return owner, err
}

func windowsOwnerMatches(path string, expectedUID int) bool {
	owner, err := windowsPathOwner(path)
	return windowsOwnerSIDMatches(owner, err, expectedUID)
}

func windowsHandleOwnerMatches(handle windows.Handle, expectedUID int) bool {
	descriptor, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil || descriptor == nil {
		return false
	}
	owner, _, err := descriptor.Owner()
	return windowsOwnerSIDMatches(owner, err, expectedUID)
}

func windowsOwnerSIDMatches(owner *windows.SID, err error, expectedUID int) bool {
	if err != nil || owner == nil {
		return false
	}
	var expected *windows.SID
	if expectedUID == windowsServiceOwner {
		expected, err = lookupWindowsSID(`NT SERVICE\` + ProjectName)
	} else {
		expected, err = currentWindowsSID()
	}
	return err == nil && owner.Equals(expected)
}

func openOwnedRegularFile(path string, expectedUID int) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		_ = windows.CloseHandle(handle)
		return nil, err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 || !windowsHandleOwnerMatches(handle, expectedUID) {
		_ = windows.CloseHandle(handle)
		return nil, fmt.Errorf("staged file is not a regular file owned by the expected account")
	}
	return os.NewFile(uintptr(handle), path), nil
}

func expectedStagingOwner(startedElevated bool) (int, error) {
	if startedElevated {
		return windowsServiceOwner, nil
	}
	return 2, nil
}

func validateStagingDirectory(path string, expectedUID int) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !windowsOwnerMatches(path, expectedUID) {
		return fmt.Errorf("staging directory must be a real directory owned by the expected account")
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
	if windowsOwnerMatches(path, windowsServiceOwner) {
		return windowsServiceOwner
	}
	if windowsOwnerMatches(path, 2) {
		return 2
	}
	return -1
}

func installOwnedByCurrentUser(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	if !windowsOwnerMatches(path, 2) {
		return false
	}
	directory := filepath.Dir(path)
	dirInfo, err := os.Lstat(directory)
	return err == nil && dirInfo.IsDir() && dirInfo.Mode()&os.ModeSymlink == 0 && windowsOwnerMatches(directory, 2)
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
	open := func(path string, access uint32) (windows.Handle, error) {
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return 0, err
		}
		return windows.CreateFile(name, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
			windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_ATTRIBUTE_NORMAL, 0)
	}
	sourceHandle, err := open(source, windows.READ_CONTROL)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(sourceHandle)
	destinationHandle, err := open(destination, windows.READ_CONTROL|windows.WRITE_DAC)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(destinationHandle) }()
	security, err := windows.GetSecurityInfo(sourceHandle, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := security.Owner()
	if err != nil {
		return err
	}
	group, _, err := security.Group()
	if err != nil {
		return err
	}
	destinationSecurity, err := windows.GetSecurityInfo(destinationHandle, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	destinationOwner, _, err := destinationSecurity.Owner()
	if err != nil {
		return err
	}
	destinationGroup, _, err := destinationSecurity.Group()
	if err != nil {
		return err
	}
	dacl, _, err := security.DACL()
	if err != nil {
		return err
	}
	flags := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
	needsOwnerWrite := false
	if !owner.Equals(destinationOwner) {
		flags |= windows.OWNER_SECURITY_INFORMATION
		needsOwnerWrite = true
	}
	if !group.Equals(destinationGroup) {
		flags |= windows.GROUP_SECURITY_INFORMATION
		needsOwnerWrite = true
	}
	control, _, err := security.Control()
	if err != nil {
		return err
	}
	if control&windows.SE_DACL_PROTECTED != 0 {
		flags |= windows.PROTECTED_DACL_SECURITY_INFORMATION
	} else {
		flags |= windows.UNPROTECTED_DACL_SECURITY_INFORMATION
	}
	var restorePrivilege func()
	if needsOwnerWrite {
		restorePrivilege, err = enableWindowsRestorePrivilege()
		if err != nil {
			return err
		}
		_ = windows.CloseHandle(destinationHandle)
		destinationHandle, err = open(destination, windows.READ_CONTROL|windows.WRITE_DAC|windows.WRITE_OWNER)
		if err != nil {
			restorePrivilege()
			return err
		}
	}
	var newOwner, newGroup *windows.SID
	if flags&windows.OWNER_SECURITY_INFORMATION != 0 {
		newOwner = owner
	}
	if flags&windows.GROUP_SECURITY_INFORMATION != 0 {
		newGroup = group
	}
	setErr := windows.SetSecurityInfo(destinationHandle, windows.SE_FILE_OBJECT, flags, newOwner, newGroup, dacl, nil)
	if restorePrivilege != nil {
		restorePrivilege()
	}
	return setErr
}

func restorePreviousBinary(currentPath, previousPath string) error {
	previousInfo, err := os.Lstat(previousPath)
	if err != nil {
		return err
	}
	if !previousInfo.Mode().IsRegular() || previousInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("previous update is not a regular file")
	}
	owner := updateFileOwner(previousPath)
	if owner < 0 {
		return fmt.Errorf("cannot determine previous update owner")
	}
	input, err := openOwnedRegularFile(previousPath, owner)
	if err != nil {
		return err
	}
	restorePath, _, copyErr := copyToProtectedInstallTemp(currentPath, input)
	closeErr := input.Close()
	if err := firstError(copyErr, closeErr); err != nil {
		return err
	}
	defer func() { _ = os.Remove(restorePath) }()
	if err := preserveInstallOwnership(previousPath, restorePath); err != nil {
		return err
	}
	return replaceBinary(currentPath, restorePath)
}

func enableWindowsRestorePrivilege() (func(), error) {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		return nil, err
	}
	privilegeName, _ := windows.UTF16PtrFromString("SeRestorePrivilege")
	var privilegeLUID windows.LUID
	if err := windows.LookupPrivilegeValue(nil, privilegeName, &privilegeLUID); err != nil {
		token.Close()
		return nil, err
	}
	previous := windows.Tokenprivileges{}
	state := windows.Tokenprivileges{PrivilegeCount: 1}
	state.Privileges[0] = windows.LUIDAndAttributes{Luid: privilegeLUID, Attributes: windows.SE_PRIVILEGE_ENABLED}
	var returned uint32
	if err := windows.AdjustTokenPrivileges(token, false, &state, uint32(unsafe.Sizeof(previous)), &previous, &returned); err != nil {
		token.Close()
		return nil, err
	}
	if err := windows.GetLastError(); err == windows.ERROR_NOT_ALL_ASSIGNED {
		_ = windows.AdjustTokenPrivileges(token, false, &previous, 0, nil, &returned)
		token.Close()
		return nil, fmt.Errorf("Administrator token cannot restore install ownership")
	}
	return func() {
		var returned uint32
		_ = windows.AdjustTokenPrivileges(token, false, &previous, 0, nil, &returned)
		token.Close()
	}, nil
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
	attempt := filepath.Join(dataDir, "update", pending.AttemptedVersion+".attempt")
	if !markerMatches(attempt, pending.AttemptedVersion) {
		return false
	}
	return os.Rename(attempt, attempt+".consumed") == nil
}

func writeUpdateAttemptMarker(dataDir, version string) error {
	path := filepath.Join(dataDir, "update", version+".attempt")
	if err := writeUpdateFile(path, []byte(version+"\n"), 0o600); err != nil {
		return err
	}
	owner := 2
	if svcmgr.IsElevated() {
		owner = windowsServiceOwner
	}
	return setWindowsOwner(path, owner)
}

func setStagedUpdateOwner(stageDir string, names ...string) error {
	paths := append([]string{stageDir}, updateNamesToPaths(stageDir, names...)...)
	if svcmgr.IsElevated() {
		for _, path := range paths {
			if windowsOwnerMatches(path, windowsServiceOwner) {
				continue
			}
			if err := setWindowsOwner(path, windowsServiceOwner); err != nil {
				return err
			}
		}
		return nil
	}
	for _, path := range paths {
		if !windowsOwnerMatches(path, windowsServiceOwner) && !windowsOwnerMatches(path, 2) {
			return fmt.Errorf("staged update entry is not owned by the service or current account")
		}
	}
	return nil
}

func updateNamesToPaths(directory string, names ...string) []string {
	paths := make([]string, 0, len(names))
	for _, name := range names {
		paths = append(paths, filepath.Join(directory, name))
	}
	return paths
}

func setWindowsOwner(path string, expectedUID int) error {
	var owner *windows.SID
	var err error
	if expectedUID == windowsServiceOwner {
		owner, err = lookupWindowsSID(`NT SERVICE\` + ProjectName)
	} else {
		owner, err = currentWindowsSID()
	}
	if err != nil {
		return err
	}
	var token windows.Token
	var previous windows.Tokenprivileges
	var restorePrivilege bool
	if expectedUID == windowsServiceOwner {
		if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
			return err
		}
		defer token.Close()
		privilegeName, _ := windows.UTF16PtrFromString("SeRestorePrivilege")
		var privilegeLUID windows.LUID
		if err := windows.LookupPrivilegeValue(nil, privilegeName, &privilegeLUID); err != nil {
			return err
		}
		state := windows.Tokenprivileges{PrivilegeCount: 1}
		state.Privileges[0] = windows.LUIDAndAttributes{Luid: privilegeLUID, Attributes: windows.SE_PRIVILEGE_ENABLED}
		var returned uint32
		if err := windows.AdjustTokenPrivileges(token, false, &state, uint32(unsafe.Sizeof(previous)), &previous, &returned); err != nil {
			return err
		}
		if err := windows.GetLastError(); err == windows.ERROR_NOT_ALL_ASSIGNED {
			return fmt.Errorf("Administrator token cannot assign the service account as file owner")
		}
		restorePrivilege = true
	}
	if restorePrivilege {
		defer func() {
			var returned uint32
			_ = windows.AdjustTokenPrivileges(token, false, &previous, 0, nil, &returned)
		}()
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(name, windows.WRITE_OWNER, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	return windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, owner, nil, nil, nil)
}
