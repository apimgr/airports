package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/apimgr/airports/src/config"
	"github.com/apimgr/airports/src/logging"
	"github.com/apimgr/airports/src/notify"
	"github.com/apimgr/airports/src/svcmgr"
)

func stageReleaseBinary(client *http.Client, release *releaseInfo, dataDir string) error {
	currentPath, err := os.Executable()
	if err == nil {
		currentPath, err = filepath.EvalSymlinks(currentPath)
	}
	if err != nil {
		return fmt.Errorf("resolve current binary before staging: %w", err)
	}
	if _, err := os.Lstat(currentPath + ".update-pending.json"); err == nil {
		return errors.New("an update is still pending; resolve it before staging another")
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check pending update: %w", err)
	}
	assetName := fmt.Sprintf("%s-%s-%s", ProjectName, runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		assetName += ".exe"
	}
	var binaryURL, sumsURL string
	for _, asset := range release.Assets {
		switch asset.Name {
		case assetName:
			binaryURL = asset.BrowserDownloadURL
		case "SHA256SUMS":
			sumsURL = asset.BrowserDownloadURL
		}
	}
	if binaryURL == "" || sumsURL == "" {
		return fmt.Errorf("release is missing %s or SHA256SUMS", assetName)
	}

	sumsResponse, err := client.Get(sumsURL)
	if err != nil {
		return fmt.Errorf("fetch SHA256SUMS: %w", err)
	}
	defer func() { _ = sumsResponse.Body.Close() }()
	if sumsResponse.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch SHA256SUMS: HTTP %d", sumsResponse.StatusCode)
	}
	sums, err := io.ReadAll(io.LimitReader(sumsResponse.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read SHA256SUMS: %w", err)
	}
	var expected string
	for _, line := range strings.Split(string(sums), "\n") {
		parts := strings.Fields(line)
		if len(parts) == 2 && parts[1] == assetName {
			expected = strings.ToLower(parts[0])
			break
		}
	}
	if len(expected) != sha256.Size*2 {
		return fmt.Errorf("SHA256SUMS has no valid digest for %s", assetName)
	}
	if _, err := hex.DecodeString(expected); err != nil {
		return fmt.Errorf("SHA256SUMS has an invalid digest for %s", assetName)
	}

	stageDir := filepath.Join(dataDir, "update")
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return fmt.Errorf("create update staging directory: %w", err)
	}
	if err := os.Chmod(stageDir, 0o700); err != nil {
		return fmt.Errorf("secure update staging directory: %w", err)
	}
	for _, name := range []string{ProjectName + ".new", ProjectName + ".sha256", ProjectName + ".new.version", ProjectName + ".version", ProjectName + ".previous_version"} {
		if err := os.Remove(filepath.Join(stageDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("clear previous staged update: %w", err)
		}
	}
	stagedPath := filepath.Join(stageDir, ProjectName+".new")
	temporaryPath := stagedPath + ".tmp"
	_ = os.Remove(temporaryPath)
	output, err := os.OpenFile(temporaryPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return fmt.Errorf("create staged binary: %w", err)
	}
	download, err := client.Get(binaryURL)
	if err != nil {
		_ = output.Close()
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("download update binary: %w", err)
	}
	if download.StatusCode != http.StatusOK {
		_ = download.Body.Close()
		_ = output.Close()
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("download update binary: HTTP %d", download.StatusCode)
	}
	hasher := sha256.New()
	const maxUpdateSize = 256 << 20
	written, copyErr := io.Copy(io.MultiWriter(output, hasher), io.LimitReader(download.Body, maxUpdateSize+1))
	_ = download.Body.Close()
	closeErr := output.Close()
	if copyErr != nil || closeErr != nil || written == 0 || written > maxUpdateSize {
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("save staged update: %w", firstError(copyErr, closeErr, fmt.Errorf("invalid update size %d", written)))
	}
	actual := hex.EncodeToString(hasher.Sum(nil))
	if actual != expected {
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("checksum mismatch for %s", assetName)
	}
	if err := os.Rename(temporaryPath, stagedPath); err != nil {
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("publish staged binary: %w", err)
	}
	version := normalizedReleaseVersion(release.TagName)
	for filename, value := range map[string]string{
		ProjectName + ".sha256":           expected + "\n",
		ProjectName + ".new.version":      version + "\n",
		ProjectName + ".previous_version": Version + "\n",
	} {
		if err := os.WriteFile(filepath.Join(stageDir, filename), []byte(value), 0o600); err != nil {
			_ = os.RemoveAll(stageDir)
			return fmt.Errorf("write staged update metadata: %w", err)
		}
	}
	if err := setStagedUpdateOwner(stageDir, ProjectName+".new", ProjectName+".sha256", ProjectName+".new.version", ProjectName+".previous_version"); err != nil {
		removeStagedArtifacts(stageDir)
		return fmt.Errorf("set staged update ownership: %w", err)
	}
	return nil
}

func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

type stagedUpdateFailure struct {
	version string
	cause   error
	fatal   bool
}

type stagedUpdatePending struct {
	PreviousVersion  string `json:"previous_version"`
	AttemptedVersion string `json:"attempted_version"`
	InstallPath      string `json:"install_path"`
	Attempt          string `json:"attempt,omitempty"`
}

type stagedUpdateRollback struct {
	PreviousVersion  string `json:"previous_version"`
	AttemptedVersion string `json:"attempted_version"`
	FailureStage     string `json:"failure_stage"`
	Reason           string `json:"reason"`
}

var officialReleaseChecksumURL = func(version string) string {
	tag := version
	if kind, normalized, _, ok := classifyReleaseVersion(version); ok && (kind == releaseVersionStable || kind == releaseVersionSemVerBeta || kind == releaseVersionTimestampBeta) {
		tag = "v" + normalized
	}
	return "https://github.com/" + url.PathEscape(ProjectOrg) + "/" + url.PathEscape(ProjectName) + "/releases/download/" + url.PathEscape(tag) + "/SHA256SUMS"
}

func applyStagedUpdate(dataDir string, startedElevated bool) *stagedUpdateFailure {
	return applyStagedUpdateMode(dataDir, startedElevated, false)
}

func applyStagedUpdateMode(dataDir string, startedElevated, manual bool) *stagedUpdateFailure {
	currentPath, err := os.Executable()
	if err == nil {
		currentPath, err = filepath.EvalSymlinks(currentPath)
	}
	if err != nil {
		return &stagedUpdateFailure{version: "unknown", cause: fmt.Errorf("resolve installed binary: %w", err)}
	}
	pendingPath := currentPath + ".update-pending.json"
	previousPath := currentPath + ".previous"
	if data, readErr := os.ReadFile(pendingPath); readErr == nil {
		var pending stagedUpdatePending
		if err := json.Unmarshal(data, &pending); err != nil || pending.InstallPath != currentPath || !validUpdateVersion(pending.AttemptedVersion) || !validUpdateVersion(pending.PreviousVersion) {
			return &stagedUpdateFailure{version: "unknown", cause: errors.New("pending update record is invalid; manual recovery required"), fatal: true}
		}
		readyPath := filepath.Join(dataDir, "update", pending.AttemptedVersion+".ready")
		if updateAttemptMatches(dataDir, pending) && Version == pending.AttemptedVersion {
			armUpdateReadinessWatchdog(dataDir, pending.AttemptedVersion)
			return nil
		}
		if runtime.GOOS == "windows" && !startedElevated && !installOwnedByCurrentUser(currentPath) {
			return nil
		}
		if !startedElevated && runtime.GOOS != "windows" && os.Geteuid() != updateFileOwner(pendingPath) {
			return &stagedUpdateFailure{version: pending.AttemptedVersion, cause: errors.New("pending update requires its owner or an elevated process")}
		}
		if !startedElevated && runtime.GOOS == "windows" && installOwnedByCurrentUser(currentPath) && updateFileOwner(pendingPath) != 2 {
			return &stagedUpdateFailure{version: pending.AttemptedVersion, cause: errors.New("pending update is not owned by the installing account"), fatal: true}
		}
		if markerMatches(readyPath, pending.AttemptedVersion) {
			installed := pending.PreviousVersion + "\n" + pending.AttemptedVersion + "\n"
			if err := writeUpdateFile(filepath.Join(dataDir, "update_installed"), []byte(installed), 0o600); err != nil {
				return &stagedUpdateFailure{version: pending.AttemptedVersion, cause: fmt.Errorf("record finalized update: %w", err)}
			}
			if err := os.Remove(pendingPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return &stagedUpdateFailure{version: pending.AttemptedVersion, cause: fmt.Errorf("finalize update cleanup: %w", err)}
			}
			if err := syncUpdateDirectory(filepath.Dir(currentPath)); err != nil {
				return &stagedUpdateFailure{version: pending.AttemptedVersion, cause: fmt.Errorf("sync finalized update: %w", err)}
			}
			cleanupUpdateArtifacts(previousPath, readyPath)
			if err := syncUpdateDirectory(filepath.Dir(currentPath)); err != nil {
				log.Printf("Warning: sync finalized update cleanup: %v", err)
			}
		} else if _, statErr := os.Stat(readyPath); !errors.Is(statErr, os.ErrNotExist) {
			return &stagedUpdateFailure{version: pending.AttemptedVersion, cause: fmt.Errorf("inspect update readiness marker: %w", statErr), fatal: true}
		} else {
			if !startedElevated && !installOwnedByCurrentUser(currentPath) {
				return &stagedUpdateFailure{version: pending.AttemptedVersion, cause: errors.New("update rollback is not permitted for this install")}
			}
			if restoreErr := restorePreviousBinary(currentPath, previousPath); restoreErr != nil {
				return &stagedUpdateFailure{version: pending.AttemptedVersion, cause: fmt.Errorf("restore previous binary: %w", restoreErr), fatal: true}
			}
			rollback := stagedUpdateRollback{
				PreviousVersion: pending.PreviousVersion, AttemptedVersion: pending.AttemptedVersion,
				FailureStage: "readiness", Reason: "candidate exited before readiness",
			}
			rollbackData, marshalErr := json.Marshal(rollback)
			if marshalErr != nil {
				return &stagedUpdateFailure{version: pending.AttemptedVersion, cause: fmt.Errorf("record update rollback: %w", marshalErr), fatal: true}
			}
			if writeErr := writeUpdateFile(filepath.Join(dataDir, "update_rolled_back"), append(rollbackData, '\n'), 0o600); writeErr != nil {
				return &stagedUpdateFailure{version: pending.AttemptedVersion, cause: fmt.Errorf("record update rollback: %w", writeErr), fatal: true}
			}
			if err := os.Remove(pendingPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return &stagedUpdateFailure{version: pending.AttemptedVersion, cause: fmt.Errorf("clear pending update: %w", err), fatal: true}
			}
			if err := syncUpdateDirectory(filepath.Dir(currentPath)); err != nil {
				return &stagedUpdateFailure{version: pending.AttemptedVersion, cause: fmt.Errorf("sync update rollback: %w", err), fatal: true}
			}
			cleanupUpdateArtifacts(previousPath, readyPath, filepath.Join(dataDir, "update", pending.AttemptedVersion+".attempt"), filepath.Join(dataDir, "update", pending.AttemptedVersion+".attempt.consumed"))
			if err := syncUpdateDirectory(filepath.Dir(currentPath)); err != nil {
				log.Printf("Warning: sync update rollback cleanup: %v", err)
			}
			if err := cleanupWindowsRunningBinaries(currentPath); err != nil {
				log.Printf("Warning: remove failed update binary: %v", err)
			}
			if execErr := execUpdatedBinary(currentPath, ""); execErr != nil {
				return &stagedUpdateFailure{version: pending.AttemptedVersion, cause: fmt.Errorf("previous binary restored but could not be restarted: %w", execErr), fatal: true}
			}
			return nil
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return &stagedUpdateFailure{version: "unknown", cause: fmt.Errorf("read pending update record: %w", readErr)}
	}
	if os.Getenv("AIRPORTS_UPDATE_ATTEMPT") == Version {
		armUpdateReadinessWatchdog(dataDir, Version)
		return nil
	}
	if !startedElevated && !installOwnedByCurrentUser(currentPath) {
		return nil
	}
	if err := removeOrphanedPreviousBinary(currentPath, previousPath); err != nil {
		return &stagedUpdateFailure{version: "unknown", cause: fmt.Errorf("remove orphaned update backup: %w", err)}
	}
	stageDir := filepath.Join(dataDir, "update")
	stagedBinary := filepath.Join(stageDir, ProjectName+".new")
	if _, err := os.Lstat(stageDir); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return &stagedUpdateFailure{version: "unknown", cause: fmt.Errorf("inspect update staging directory: %w", err)}
	}
	stagedOwner, err := expectedStagingOwner(startedElevated)
	if err != nil {
		return &stagedUpdateFailure{version: "unknown", cause: fmt.Errorf("resolve staged update owner: %w", err)}
	}
	if err := validateStagingDirectory(stageDir, stagedOwner); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return &stagedUpdateFailure{version: "unknown", cause: fmt.Errorf("validate update staging directory: %w", err)}
	}
	if _, err := os.Lstat(stagedBinary); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return &stagedUpdateFailure{version: "unknown", cause: fmt.Errorf("inspect staged update: %w", err)}
	}
	readMetadata := func(name string) (string, error) {
		return readOwnedStagingText(filepath.Join(stageDir, name), stagedOwner)
	}
	version, versionErr := readMetadata(ProjectName + ".new.version")
	oldVersion, previousErr := readMetadata(ProjectName + ".previous_version")
	expected, checksumErr := readMetadata(ProjectName + ".sha256")
	expected = strings.ToLower(expected)
	if versionErr != nil || previousErr != nil || checksumErr != nil || !validUpdateVersion(version) || !validUpdateVersion(oldVersion) || len(expected) != sha256.Size*2 {
		failure := &stagedUpdateFailure{version: firstNonEmpty(version, "unknown"), cause: errors.New("staged update metadata is incomplete")}
		removeStagedArtifacts(stageDir)
		return failure
	}
	if !isNewerUpdateVersion(version, Version) {
		removeStagedArtifacts(stageDir)
		return nil
	}
	for _, marker := range []string{version + ".ready", version + ".attempt", version + ".attempt.consumed"} {
		if err := os.Remove(filepath.Join(stageDir, marker)); err != nil && !errors.Is(err, os.ErrNotExist) {
			removeStagedArtifacts(stageDir)
			return &stagedUpdateFailure{version: version, cause: fmt.Errorf("clear stale update marker: %w", err)}
		}
	}
	stagedFile, err := openOwnedRegularFile(stagedBinary, stagedOwner)
	if err != nil {
		removeStagedArtifacts(stageDir)
		return &stagedUpdateFailure{version: version, cause: fmt.Errorf("open staged binary: %w", err)}
	}
	protectedPath, digest, err := copyToProtectedInstallTemp(currentPath, stagedFile)
	closeErr := stagedFile.Close()
	if err = firstError(err, closeErr); err != nil {
		removeStagedArtifacts(stageDir)
		return &stagedUpdateFailure{version: version, cause: fmt.Errorf("copy staged binary into protected install directory: %w", err)}
	}
	defer func() { _ = os.Remove(protectedPath) }()
	assetName := updateAssetName()
	officialDigest, err := fetchOfficialReleaseDigest(version, assetName)
	if err != nil {
		removeStagedArtifacts(stageDir)
		return &stagedUpdateFailure{version: version, cause: fmt.Errorf("fetch official release checksum: %w", err)}
	}
	if !strings.EqualFold(hex.EncodeToString(digest), officialDigest) || !strings.EqualFold(expected, officialDigest) {
		removeStagedArtifacts(stageDir)
		return &stagedUpdateFailure{version: version, cause: errors.New("staged update checksum does not match the official release")}
	}
	currentInfo, err := os.Stat(currentPath)
	if err == nil {
		err = preservePreviousBinary(currentPath, previousPath, currentInfo.Mode().Perm())
	}
	if err == nil {
		pending := stagedUpdatePending{PreviousVersion: oldVersion, AttemptedVersion: version, InstallPath: currentPath}
		if manual {
			pending.Attempt = version
		}
		var record []byte
		record, err = json.Marshal(pending)
		if err == nil {
			err = writePendingUpdateRecord(pendingPath, append(record, '\n'))
		}
	}
	if err == nil && manual {
		err = writeUpdateAttemptMarker(dataDir, version)
	}
	if err == nil {
		err = os.Chmod(protectedPath, currentInfo.Mode().Perm())
	}
	if err == nil {
		err = preserveInstallOwnership(currentPath, protectedPath)
	}
	if err == nil {
		err = replaceBinary(currentPath, protectedPath)
	}
	if err != nil {
		failure := &stagedUpdateFailure{version: version, cause: fmt.Errorf("replace running binary: %w", err)}
		_ = os.Remove(pendingPath)
		_ = os.Remove(previousPath)
		removeStagedArtifacts(stageDir)
		return failure
	}
	removeStagedArtifacts(stageDir)
	if manual && runtime.GOOS == "windows" && !startedElevated {
		return nil
	}
	if manual {
		restarted := false
		var restartErr error
		if runtime.GOOS == "windows" && startedElevated {
			restartErr = restartWindowsUpdateService()
			restarted = restartErr == nil
		} else if svcmgr.UserServiceInstalled() && !startedElevated {
			restartErr = svcmgr.UserServiceAction("restart")
			restarted = restartErr == nil
		} else if startedElevated {
			restartErr = svcmgr.RestartSystemService()
			restarted = restartErr == nil
		}
		if restarted {
			if err := waitForUpdateReady(dataDir, version, 90*time.Second); err != nil {
				return rollbackManualUpdate(dataDir, pendingPath, previousPath, currentPath, version, oldVersion, err)
			}
			if err := finalizePendingUpdate(dataDir, pendingPath, previousPath, version, oldVersion); err != nil {
				return &stagedUpdateFailure{version: version, cause: err}
			}
			return nil
		}
		if restartErr != nil && (startedElevated || svcmgr.UserServiceInstalled()) {
			return &stagedUpdateFailure{version: version, cause: fmt.Errorf("restart updated service: %w", restartErr)}
		}
		if err := execUpdatedBinaryServer(currentPath, version); err != nil {
			return &stagedUpdateFailure{version: version, cause: fmt.Errorf("start updated server: %w", err)}
		}
	}
	if err := execUpdatedBinary(currentPath, version); err != nil {
		return &stagedUpdateFailure{version: version, cause: fmt.Errorf("re-execute updated binary: %w", err)}
	}
	return nil
}

func markerMatches(path, value string) bool {
	data, err := os.ReadFile(path)
	return err == nil && strings.TrimSpace(string(data)) == value
}

func waitForUpdateReady(dataDir, version string, maximum time.Duration) error {
	deadline := time.Now().Add(maximum)
	ready := filepath.Join(dataDir, "update", version+".ready")
	for time.Now().Before(deadline) {
		if markerMatches(ready, version) {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return errors.New("updated server did not reach readiness before the deadline")
}

func finalizePendingUpdate(dataDir, pendingPath, previousPath, version, oldVersion string) error {
	if err := writeUpdateFile(filepath.Join(dataDir, "update_installed"), []byte(oldVersion+"\n"+version+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.Remove(pendingPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := syncUpdateDirectory(filepath.Dir(pendingPath)); err != nil {
		return err
	}
	cleanupUpdateArtifacts(previousPath, filepath.Join(dataDir, "update", version+".ready"), filepath.Join(dataDir, "update", version+".attempt"), filepath.Join(dataDir, "update", version+".attempt.consumed"))
	if err := syncUpdateDirectory(filepath.Dir(pendingPath)); err != nil {
		log.Printf("Warning: sync finalized update cleanup: %v", err)
	}
	if err := cleanupWindowsRunningBinaries(strings.TrimSuffix(pendingPath, ".update-pending.json")); err != nil {
		log.Printf("Warning: remove finalized update backup: %v", err)
	}
	if err := syncUpdateDirectory(filepath.Join(dataDir, "update")); err != nil {
		log.Printf("Warning: sync finalized update markers: %v", err)
	}
	return nil
}

func rollbackManualUpdate(dataDir, pendingPath, previousPath, currentPath, version, oldVersion string, cause error) *stagedUpdateFailure {
	details := updateRollbackAuditDetails(oldVersion, version, "readiness", cause.Error())
	if err := writeDataAudit(updateLogsDir, logging.DefaultLogManagerConfig(), "update.rollback_started", "operator", details); err != nil {
		log.Printf("Warning: could not audit update rollback start: %v", err)
	}
	rollbackFailure := func(stage string, failure error) *stagedUpdateFailure {
		failureDetails := updateRollbackAuditDetails(oldVersion, version, stage, failure.Error())
		if err := writeDataAudit(updateLogsDir, logging.DefaultLogManagerConfig(), "update.rollback_failed", "operator", failureDetails); err != nil {
			log.Printf("Warning: could not audit failed update rollback: %v", err)
		}
		return &stagedUpdateFailure{version: version, cause: failure, fatal: true}
	}
	var stopErr error
	if runtime.GOOS == "windows" {
		stopErr = stopWindowsUpdateService()
	} else if !svcmgr.IsElevated() && svcmgr.UserServiceInstalled() {
		stopErr = svcmgr.UserServiceAction("stop")
	} else {
		stopErr = svcmgr.StopSystemService()
	}
	if stopErr != nil {
		return rollbackFailure("stop", fmt.Errorf("stop service for rollback: %w", stopErr))
	}
	if err := restorePreviousBinary(currentPath, previousPath); err != nil {
		return rollbackFailure("restore", fmt.Errorf("restore previous binary: %w", err))
	}
	record := stagedUpdateRollback{PreviousVersion: oldVersion, AttemptedVersion: version, FailureStage: "readiness", Reason: cause.Error()}
	data, err := json.Marshal(record)
	if err != nil {
		return rollbackFailure("record", err)
	}
	rollbackMarker := filepath.Join(dataDir, "update_rolled_back")
	if runtime.GOOS == "windows" {
		rollbackMarker = filepath.Join(dataDir, "update", version+".rolled_back")
	}
	if err := writeUpdateFile(rollbackMarker, append(data, '\n'), 0o600); err != nil {
		return rollbackFailure("record", err)
	}
	if runtime.GOOS == "windows" {
		if err := setWindowsOwner(rollbackMarker, windowsServiceOwner); err != nil {
			return rollbackFailure("record", fmt.Errorf("assign rollback marker to service account: %w", err))
		}
	}
	if err := os.Remove(pendingPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return rollbackFailure("cleanup", fmt.Errorf("remove rollback pending record: %w", err))
	}
	if err := syncUpdateDirectory(filepath.Dir(pendingPath)); err != nil {
		return rollbackFailure("cleanup", fmt.Errorf("sync rollback pending removal: %w", err))
	}
	cleanupUpdateArtifacts(previousPath, filepath.Join(dataDir, "update", version+".ready"), filepath.Join(dataDir, "update", version+".attempt"), filepath.Join(dataDir, "update", version+".attempt.consumed"))
	if err := cleanupWindowsRunningBinaries(currentPath); err != nil {
		log.Printf("Warning: remove failed update binary: %v", err)
	}
	if err := syncUpdateDirectory(filepath.Dir(pendingPath)); err != nil {
		log.Printf("Warning: sync rollback cleanup: %v", err)
	}
	if err := syncUpdateDirectory(filepath.Join(dataDir, "update")); err != nil {
		log.Printf("Warning: sync rollback markers: %v", err)
	}
	var startErr error
	if runtime.GOOS == "windows" {
		startErr = startWindowsUpdateService()
	} else if !svcmgr.IsElevated() && svcmgr.UserServiceInstalled() {
		startErr = svcmgr.UserServiceAction("start")
	} else {
		startErr = svcmgr.StartSystemService()
	}
	if startErr != nil {
		return rollbackFailure("restart", fmt.Errorf("restart restored service: %w", startErr))
	}
	if err := writeDataAudit(updateLogsDir, logging.DefaultLogManagerConfig(), "update.rollback_completed", "operator", details); err != nil {
		log.Printf("Warning: could not audit completed update rollback: %v", err)
	}
	return &stagedUpdateFailure{version: version, cause: cause}
}

func updateRollbackAuditDetails(previousVersion, attemptedVersion, failureStage, reason string) string {
	return "previous_version=" + strconv.Quote(previousVersion) + " attempted_version=" + strconv.Quote(attemptedVersion) + " failure_stage=" + strconv.Quote(failureStage) + " reason=" + strconv.Quote(reason)
}

func preservePreviousBinary(source, destination string, mode os.FileMode) error {
	if _, err := os.Lstat(destination); err == nil {
		return errors.New("previous update backup exists without a finalized pending record")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	temporary, err := copyToProtectedInstallTempFromPath(source)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temporary) }()
	if err := os.Chmod(temporary, mode); err != nil {
		return err
	}
	if err := preserveInstallOwnership(source, temporary); err != nil {
		return err
	}
	if err := renameUpdateFile(temporary, destination); err != nil {
		return err
	}
	return syncUpdateDirectory(filepath.Dir(destination))
}

func removeOrphanedPreviousBinary(currentPath, previousPath string) error {
	changed := false
	if _, err := os.Lstat(previousPath); errors.Is(err, os.ErrNotExist) {
		return cleanupWindowsRunningBinaries(currentPath)
	} else if err != nil {
		return err
	}
	if err := os.Remove(previousPath); err == nil {
		changed = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := cleanupWindowsRunningBinaries(currentPath); err != nil {
		return err
	} else if runtime.GOOS == "windows" {
		changed = true
	}
	if changed {
		return syncUpdateDirectory(filepath.Dir(currentPath))
	}
	return nil
}

func cleanupWindowsRunningBinaries(currentPath string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	directory := filepath.Dir(currentPath)
	base := filepath.Base(currentPath)
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name != base+".running" && !strings.HasPrefix(name, base+".running-") {
			continue
		}
		if err := os.Remove(filepath.Join(directory, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func cleanupUpdateArtifacts(paths ...string) {
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("Warning: remove update artifact %s: %v", filepath.Base(path), err)
		}
	}
}

func writePendingUpdateRecord(path string, data []byte) error {
	if _, err := os.Lstat(path); err == nil {
		return errors.New("a previous update is still pending")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeUpdateFile(path, data, 0o600)
}

func removeStagedArtifacts(stageDir string) {
	for _, name := range []string{ProjectName + ".new", ProjectName + ".sha256", ProjectName + ".new.version", ProjectName + ".version", ProjectName + ".previous_version"} {
		_ = os.Remove(filepath.Join(stageDir, name))
	}
	_ = os.Remove(stageDir)
}

func updateAssetName() string {
	name := fmt.Sprintf("%s-%s-%s", ProjectName, runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

func validUpdateVersion(value string) bool {
	kind, _, _, ok := classifyReleaseVersion(value)
	return ok && kind != releaseVersionCommit
}

func fetchOfficialReleaseDigest(version, assetName string) (string, error) {
	endpoint := officialReleaseChecksumURL(version)
	parsed, err := url.Parse(endpoint)
	localTestEndpoint := err == nil && (parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1")
	validHost := err == nil && (parsed.Host == "github.com" || localTestEndpoint)
	validScheme := err == nil && (parsed.Scheme == "https" || localTestEndpoint && parsed.Scheme == "http")
	if !validHost || !validScheme {
		return "", errors.New("invalid official checksum endpoint")
	}
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many official checksum redirects")
			}
			if localTestEndpoint {
				if request.URL.Scheme != parsed.Scheme || !strings.EqualFold(request.URL.Host, parsed.Host) || request.URL.User != nil {
					return errors.New("untrusted official checksum redirect")
				}
				return nil
			}
			if !isOfficialReleaseHost(request.URL) {
				return errors.New("untrusted official checksum redirect")
			}
			return nil
		},
	}
	response, err := client.Get(parsed.String())
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK || response.Request == nil || response.Request.URL.Scheme != "https" && !localTestEndpoint {
		return "", fmt.Errorf("official checksum endpoint returned %s", response.Status)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		parts := strings.Fields(line)
		if len(parts) == 2 && parts[1] == assetName && len(parts[0]) == sha256.Size*2 {
			if _, err := hex.DecodeString(parts[0]); err == nil {
				return strings.ToLower(parts[0]), nil
			}
		}
	}
	return "", fmt.Errorf("official SHA256SUMS has no valid digest for %s", assetName)
}

func isOfficialReleaseHost(endpoint *url.URL) bool {
	if endpoint == nil || endpoint.Scheme != "https" || endpoint.User != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(endpoint.Hostname(), "."))
	if ip := net.ParseIP(host); ip != nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()) {
		return false
	}
	switch host {
	case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
		return true
	default:
		return false
	}
}

func writeUpdateFile(path string, data []byte, mode os.FileMode) error {
	temporary := path + ".tmp"
	if err := os.Remove(temporary); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale update marker: %w", err)
	}
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := firstError(writeErr, syncErr, closeErr); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	if err := renameUpdateFile(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return syncUpdateDirectory(filepath.Dir(path))
}

func syncUpdateDirectory(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	syncErr := directory.Sync()
	closeErr := directory.Close()
	return firstError(syncErr, closeErr)
}

func armUpdateReadinessWatchdog(dataDir, version string) {
	go func() {
		timer := time.NewTimer(60 * time.Second)
		defer timer.Stop()
		<-timer.C
		ready := filepath.Join(dataDir, "update", version+".ready")
		if _, err := os.Stat(ready); err != nil {
			log.Printf("update candidate %s failed readiness deadline", version)
			os.Exit(1)
		}
	}()
}

func markUpdateCandidateReady(dataDir string) error {
	version := os.Getenv("AIRPORTS_UPDATE_ATTEMPT")
	if version == "" || version != Version {
		return nil
	}
	stageDir := filepath.Join(dataDir, "update")
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return fmt.Errorf("create update readiness directory: %w", err)
	}
	if err := writeUpdateFile(filepath.Join(stageDir, version+".ready"), []byte(version+"\n"), 0o600); err != nil {
		return fmt.Errorf("write update readiness marker: %w", err)
	}
	_ = os.Remove(filepath.Join(stageDir, ProjectName+".previous_version"))
	return nil
}

func reportStagedUpdate(dataDir, logsDir, configDir string, cfg *config.ApplicationConfig, failure *stagedUpdateFailure) {
	installedMarker := filepath.Join(dataDir, "update_installed")
	if marker, err := os.ReadFile(installedMarker); err == nil {
		fields := strings.Fields(string(marker))
		if len(fields) == 2 && fields[1] == Version {
			if err := notify.Send(cfg, configDir, "update_installed", notifyRecipient(cfg), map[string]string{
				"old_version": fields[0],
				"new_version": fields[1],
			}); err != nil {
				log.Printf("Warning: failed to send update_installed notification email: %v", err)
			}
			if err := writeDataAudit(logsDir, toLoggingConfig(cfg.Server.Logging), "update.installed", "operator", "version="+strconv.Quote(fields[1])); err != nil {
				log.Printf("Warning: could not audit installed update: %v", err)
			}
		}
		_ = os.Remove(installedMarker)
	}
	rollbackPath := filepath.Join(dataDir, "update_rolled_back")
	if runtime.GOOS == "windows" {
		processWindowsRollbackMarkers(dataDir, logsDir, configDir, cfg)
	}
	if data, err := os.ReadFile(rollbackPath); err == nil {
		var rollback stagedUpdateRollback
		if json.Unmarshal(data, &rollback) == nil && rollback.PreviousVersion != "" && rollback.AttemptedVersion != "" {
			fields := "previous_version=" + strconv.Quote(rollback.PreviousVersion) + " attempted_version=" + strconv.Quote(rollback.AttemptedVersion) + " failure_stage=" + strconv.Quote(rollback.FailureStage) + " reason=" + strconv.Quote(rollback.Reason)
			for _, event := range []string{"update.rollback_started", "update.rolled_back"} {
				if auditErr := writeDataAudit(logsDir, toLoggingConfig(cfg.Server.Logging), event, "operator", fields); auditErr != nil {
					log.Printf("Warning: could not audit update rollback: %v", auditErr)
				}
			}
			if notifyErr := notify.Send(cfg, configDir, "update_failed", notifyRecipient(cfg), map[string]string{
				"previous_version": rollback.PreviousVersion, "attempted_version": rollback.AttemptedVersion,
				"failure_stage": rollback.FailureStage, "reason": rollback.Reason,
			}); notifyErr != nil {
				log.Printf("Warning: failed to send update_failed notification email: %v", notifyErr)
			}
		}
		_ = os.Remove(rollbackPath)
	}
	if failure != nil {
		failStagedUpdate(cfg, configDir, logsDir, failure.version, failure.cause)
	}
}

func processWindowsRollbackMarkers(dataDir, logsDir, configDir string, cfg *config.ApplicationConfig) {
	markers, err := filepath.Glob(filepath.Join(dataDir, "update", "*.rolled_back"))
	if err != nil {
		log.Printf("Warning: cannot enumerate update rollback markers: %v", err)
		return
	}
	for _, marker := range markers {
		data, readErr := os.ReadFile(marker)
		if readErr != nil {
			log.Printf("Warning: cannot read update rollback marker: %v", readErr)
			continue
		}
		var rollback stagedUpdateRollback
		if err := json.Unmarshal(data, &rollback); err != nil || rollback.PreviousVersion == "" || rollback.AttemptedVersion == "" {
			log.Printf("Warning: update rollback marker is invalid")
			continue
		}
		if err := notify.Send(cfg, configDir, "update_failed", notifyRecipient(cfg), map[string]string{
			"previous_version": rollback.PreviousVersion, "attempted_version": rollback.AttemptedVersion,
			"failure_stage": rollback.FailureStage, "reason": rollback.Reason,
		}); err != nil {
			log.Printf("Warning: failed to send update_failed notification email: %v", err)
			continue
		}
		if err := os.Remove(marker); err != nil {
			log.Printf("Warning: could not remove update rollback marker: %v", err)
		}
	}
}

func isNewerUpdateVersion(candidate, current string) bool {
	candidateKind, candidateNormalized, candidateTime, candidateOK := classifyReleaseVersion(candidate)
	currentKind, currentNormalized, currentTime, currentOK := classifyReleaseVersion(current)
	if !candidateOK || !currentOK || candidateKind != currentKind {
		return false
	}
	if candidateNormalized == currentNormalized {
		return false
	}
	switch candidateKind {
	case releaseVersionStable, releaseVersionSemVerBeta:
		return semver.Compare("v"+candidateNormalized, "v"+currentNormalized) > 0
	case releaseVersionTimestampBeta:
		return candidateTime.After(currentTime)
	}
	return false
}

func failStagedUpdate(cfg *config.ApplicationConfig, configDir, logsDir, version string, cause error) {
	log.Printf("ERROR: staged update %s failed: %v", version, cause)
	if err := notify.Send(cfg, configDir, "update_failed", notifyRecipient(cfg), map[string]string{
		"new_version": version,
		"error":       cause.Error(),
	}); err != nil {
		log.Printf("Warning: failed to send update_failed notification email: %v", err)
	}
	if err := writeDataAudit(logsDir, toLoggingConfig(cfg.Server.Logging), "update.failed", "operator", "version="+strconv.Quote(version)); err != nil {
		log.Printf("Warning: could not audit failed update: %v", err)
	}
}
