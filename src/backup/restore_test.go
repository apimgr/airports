package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testAppSecrets(context.Context) ([]byte, error) {
	return []byte(`{"installation_secret":"test-secret"}`), nil
}

func TestAuthorizeRestore_EmptyDB(t *testing.T) {
	auth, err := AuthorizeRestore(true, false, "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if auth != RestoreAllowedEmptyDB {
		t.Fatalf("got %v, want RestoreAllowedEmptyDB", auth)
	}
}

func TestAuthorizeRestore_Root(t *testing.T) {
	auth, err := AuthorizeRestore(false, true, "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if auth != RestoreAllowedRoot {
		t.Fatalf("got %v, want RestoreAllowedRoot", auth)
	}
}

func TestAuthorizeRestore_ValidToken(t *testing.T) {
	auth, err := AuthorizeRestore(false, false, "tok_abc123", "tok_abc123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if auth != RestoreRequiresToken {
		t.Fatalf("got %v, want RestoreRequiresToken", auth)
	}
}

func TestAuthorizeRestore_WrongToken(t *testing.T) {
	auth, err := AuthorizeRestore(false, false, "tok_wrong", "tok_abc123")
	if auth != RestoreDenied {
		t.Fatalf("got %v, want RestoreDenied", auth)
	}
	if !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken, got %v", err)
	}
}

func TestAuthorizeRestore_NoToken(t *testing.T) {
	auth, err := AuthorizeRestore(false, false, "", "tok_abc123")
	if auth != RestoreDenied {
		t.Fatalf("got %v, want RestoreDenied", auth)
	}
	if !errors.Is(err, ErrRestoreDenied) {
		t.Fatalf("expected ErrRestoreDenied, got %v", err)
	}
}

func TestAuthorizeRestore_NoConfiguredToken(t *testing.T) {
	auth, err := AuthorizeRestore(false, false, "anything", "")
	if auth != RestoreDenied {
		t.Fatalf("got %v, want RestoreDenied", auth)
	}
	if !errors.Is(err, ErrRestoreDenied) {
		t.Fatalf("expected ErrRestoreDenied, got %v", err)
	}
}

func TestRestore_RoundTrip(t *testing.T) {
	configDir, dataDir := newFakeSourceTree(t)
	destDir := testTempDir(t)
	archive := filepath.Join(destDir, "airports_backup_2025-01-15.tar.gz")

	if err := CreateBackupArchive(archive, BackupArchiveOptions{
		ConfigDir:  configDir,
		DataDir:    dataDir,
		AppVersion: "1.2.3",
		AppSecrets: testAppSecrets,
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	restoreRoot := testTempDir(t)
	restoreConfig := filepath.Join(restoreRoot, "config")
	restoreData := filepath.Join(restoreRoot, "data")

	err := RestoreBackupArchive(archive, BackupRestoreOptions{
		ConfigDir:  restoreConfig,
		DataDir:    restoreData,
		AppVersion: "1.2.3",
	})
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if _, statErr := os.Stat(filepath.Join(restoreConfig, "server.yml")); statErr != nil {
		t.Fatalf("expected server.yml restored: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(restoreData, "db", "sqlite", "server.db")); statErr != nil {
		t.Fatalf("expected server.db restored: %v", statErr)
	}
}

func TestRestoreSecuresReferencedSyslogClientKey(t *testing.T) {
	configDir, dataDir := newFakeSourceTree(t)
	sslDir := filepath.Join(configDir, "ssl")
	if err := os.MkdirAll(sslDir, 0o700); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(sslDir, "syslog-client.key")
	if err := os.WriteFile(key, []byte("private key"), 0o644); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(testTempDir(t), "syslog.tar.gz")
	if err := CreateBackupArchive(archive, BackupArchiveOptions{
		ConfigDir: configDir, DataDir: dataDir, AppSecrets: testAppSecrets,
		ConnectionTLSFiles: []string{"syslog-client.key"},
	}); err != nil {
		t.Fatalf("CreateBackupArchive() error = %v", err)
	}
	restoreRoot := testTempDir(t)
	restoreConfig := filepath.Join(restoreRoot, "config")
	restoreData := filepath.Join(restoreRoot, "data")
	if err := RestoreBackupArchive(archive, BackupRestoreOptions{
		ConfigDir: restoreConfig, DataDir: restoreData, TLSClientKeyFile: "syslog-client.key",
	}); err != nil {
		t.Fatalf("RestoreBackupArchive() error = %v", err)
	}
	info, err := os.Stat(filepath.Join(restoreConfig, "ssl", "syslog-client.key"))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("restored syslog client key mode = %04o, want 0600", got)
	}
}

func TestRestoreRehomesExternalTLSFilesAndRewritesConfig(t *testing.T) {
	configDir, dataDir := newFakeSourceTree(t)
	cert := filepath.Join(testTempDir(t), "external-cert.pem")
	key := filepath.Join(testTempDir(t), "external-key.pem")
	if err := os.WriteFile(cert, []byte("certificate"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, []byte("private key"), 0o644); err != nil {
		t.Fatal(err)
	}
	config := "server:\n  ssl:\n    cert: " + cert + "\n    key: " + key + "\n"
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(testTempDir(t), "external-tls.tar.gz")
	if err := CreateBackupArchive(archive, BackupArchiveOptions{
		ConfigDir: configDir, DataDir: dataDir, AppSecrets: testAppSecrets,
		ExternalTLSFiles: map[string]string{"cert": cert, "key": key},
	}); err != nil {
		t.Fatalf("CreateBackupArchive() error = %v", err)
	}
	restoreConfig := filepath.Join(testTempDir(t), "restore-config")
	if err := RestoreBackupArchive(archive, BackupRestoreOptions{
		ConfigDir: restoreConfig, DataDir: filepath.Join(testTempDir(t), "restore-data"),
	}); err != nil {
		t.Fatalf("RestoreBackupArchive() error = %v", err)
	}
	for name, expected := range map[string]string{"cert": "certificate", "key": "private key"} {
		path := filepath.Join(restoreConfig, "ssl", "backup-external-"+name)
		actual, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read restored %s: %v", name, err)
		}
		if string(actual) != expected {
			t.Errorf("restored %s = %q, want %q", name, actual, expected)
		}
		if name == "key" {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != 0o600 {
				t.Errorf("restored private key mode = %04o, want 0600", got)
			}
		}
	}
	serverYAML, err := os.ReadFile(filepath.Join(restoreConfig, "server.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cert", "key"} {
		want := "ssl/backup-external-" + name
		if !strings.Contains(string(serverYAML), want) {
			t.Errorf("restored server.yml does not point ssl.%s to %q", name, want)
		}
	}
}

func TestRestoreRewritesExternalTLSPathsFromDropIns(t *testing.T) {
	configDir, dataDir := newFakeSourceTree(t)
	dropInDir := filepath.Join(configDir, "server.d")
	if err := os.MkdirAll(dropInDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cert := filepath.Join(testTempDir(t), "external-cert.pem")
	key := filepath.Join(testTempDir(t), "external-key.pem")
	if err := os.WriteFile(cert, []byte("certificate"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, []byte("private key"), 0o600); err != nil {
		t.Fatal(err)
	}
	dropIn := "ssl:\n  cert: " + cert + "\n  key: " + key + "\n"
	if err := os.WriteFile(filepath.Join(dropInDir, "tls.yaml"), []byte(dropIn), 0o600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(testTempDir(t), "external-tls-dropin.tar.gz")
	if err := CreateBackupArchive(archive, BackupArchiveOptions{
		ConfigDir: configDir, DataDir: dataDir, AppSecrets: testAppSecrets,
		ExternalTLSFiles: map[string]string{"cert": cert, "key": key},
	}); err != nil {
		t.Fatalf("CreateBackupArchive() error = %v", err)
	}
	restoreConfig := filepath.Join(testTempDir(t), "restore-config")
	if err := RestoreBackupArchive(archive, BackupRestoreOptions{
		ConfigDir: restoreConfig, DataDir: filepath.Join(testTempDir(t), "restore-data"),
	}); err != nil {
		t.Fatalf("RestoreBackupArchive() error = %v", err)
	}
	got, err := os.ReadFile(filepath.Join(restoreConfig, "server.d", "tls.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cert", "key"} {
		if !strings.Contains(string(got), "ssl/backup-external-"+name) {
			t.Errorf("restored drop-in does not point ssl.%s to its rehomed file: %s", name, got)
		}
	}
}

func TestRestore_RequiresAppSecretsExport(t *testing.T) {
	configDir, dataDir := newFakeSourceTree(t)
	archive := filepath.Join(testTempDir(t), "missing-secrets.tar.gz")
	if err := CreateBackupArchive(archive, BackupArchiveOptions{ConfigDir: configDir, DataDir: dataDir}); err != nil {
		t.Fatal(err)
	}
	err := RestoreBackupArchive(archive, BackupRestoreOptions{
		ConfigDir: filepath.Join(testTempDir(t), "config"),
		DataDir:   filepath.Join(testTempDir(t), "data"),
	})
	if !errors.Is(err, ErrMissingAppSecrets) {
		t.Fatalf("RestoreBackupArchive() error = %v, want %v", err, ErrMissingAppSecrets)
	}
}

func TestRestore_AppSecretsUsesCallbackAndIsNotExtracted(t *testing.T) {
	configDir, dataDir := newFakeSourceTree(t)
	archive := filepath.Join(testTempDir(t), "secrets.tar.gz")
	secretJSON := `{"installation_secret":"encoded-secret"}`
	if err := CreateBackupArchive(archive, BackupArchiveOptions{
		ConfigDir: configDir,
		DataDir:   dataDir,
		AppSecrets: func(context.Context) ([]byte, error) {
			return []byte(secretJSON), nil
		},
	}); err != nil {
		t.Fatalf("CreateBackupArchive() error = %v", err)
	}

	restoreRoot := testTempDir(t)
	called := false
	err := RestoreBackupArchive(archive, BackupRestoreOptions{
		ConfigDir: filepath.Join(restoreRoot, "config"),
		DataDir:   filepath.Join(restoreRoot, "data"),
		RestoreAppSecrets: func(_ context.Context, got []byte) error {
			called = true
			if string(got) != secretJSON {
				t.Fatalf("restored app secrets = %s, want %s", got, secretJSON)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("RestoreBackupArchive() error = %v", err)
	}
	if !called {
		t.Fatal("RestoreAppSecrets callback was not called")
	}
	if _, err := os.Stat(filepath.Join(restoreRoot, "data", "db", "app_secrets.json")); !os.IsNotExist(err) {
		t.Fatalf("app_secrets.json was extracted to runtime data, stat err = %v", err)
	}
}

func TestRestorePlanPreservesLiveKeyFiles(t *testing.T) {
	configDir, dataDir := newFakeSourceTree(t)
	keyDir := filepath.Join(configDir, "security")
	if err := os.MkdirAll(keyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(keyDir, "pgp.pub.asc"), []byte("archived-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(testTempDir(t), "key-material.tar.gz")
	if err := CreateBackupArchive(archive, BackupArchiveOptions{ConfigDir: configDir, DataDir: dataDir, AppSecrets: testAppSecrets}); err != nil {
		t.Fatal(err)
	}
	restoreRoot := testTempDir(t)
	err := RestoreBackupArchive(archive, BackupRestoreOptions{
		ConfigDir: filepath.Join(restoreRoot, "config"),
		DataDir:   filepath.Join(restoreRoot, "data"),
		PrepareRestore: func(_ context.Context, _ *Manifest, read func(string) ([]byte, error)) (RestorePlan, error) {
			got, err := read("config/security/pgp.pub.asc")
			if err != nil || string(got) != "archived-key" {
				return RestorePlan{}, errors.New("restore preparation did not read the archived key")
			}
			return RestorePlan{SkipPaths: []string{"config/security/pgp."}}, nil
		},
	})
	if err != nil {
		t.Fatalf("RestoreBackupArchive() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(restoreRoot, "config", "security", "pgp.pub.asc")); !os.IsNotExist(err) {
		t.Fatalf("archived key was installed despite restore plan, stat err = %v", err)
	}
}

func TestRestoreSQLiteSeedDoesNotWriteLiveDatabase(t *testing.T) {
	configDir, dataDir := newFakeSourceTree(t)
	archive := filepath.Join(testTempDir(t), "sqlite-seed.tar.gz")
	if err := CreateBackupArchive(archive, BackupArchiveOptions{
		ConfigDir:    configDir,
		DataDir:      dataDir,
		SourceDriver: "sqlite",
		AppSecrets:   testAppSecrets,
	}); err != nil {
		t.Fatal(err)
	}
	restoreRoot := testTempDir(t)
	seeded := false
	err := RestoreBackupArchive(archive, BackupRestoreOptions{
		ConfigDir: filepath.Join(restoreRoot, "config"),
		DataDir:   filepath.Join(restoreRoot, "data"),
		PrepareRestore: func(context.Context, *Manifest, func(string) ([]byte, error)) (RestorePlan, error) {
			return RestorePlan{SeedSQLite: true}, nil
		},
		SeedSQLiteToRemote: func(_ context.Context, snapshot []byte) error {
			seeded = true
			if !strings.HasPrefix(string(snapshot), "SQLite format 3") {
				return errors.New("seed callback received invalid SQLite bytes")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("RestoreBackupArchive() error = %v", err)
	}
	if !seeded {
		t.Fatal("SQLite seed callback was not called")
	}
	if _, err := os.Stat(filepath.Join(restoreRoot, "data", "db", "sqlite", "server.db")); !os.IsNotExist(err) {
		t.Fatalf("remote restore left a local server.db, stat err = %v", err)
	}
}

func TestRestore_VersionMismatchWarning(t *testing.T) {
	configDir, dataDir := newFakeSourceTree(t)
	destDir := testTempDir(t)
	archive := filepath.Join(destDir, "airports_backup_2025-01-15.tar.gz")

	if err := CreateBackupArchive(archive, BackupArchiveOptions{
		ConfigDir:  configDir,
		DataDir:    dataDir,
		AppVersion: "1.0.0",
		AppSecrets: testAppSecrets,
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	restoreRoot := testTempDir(t)
	err := RestoreBackupArchive(archive, BackupRestoreOptions{
		ConfigDir:  filepath.Join(restoreRoot, "config"),
		DataDir:    filepath.Join(restoreRoot, "data"),
		AppVersion: "2.0.0",
	})
	if err == nil {
		t.Fatalf("expected a VersionMismatchWarning, got nil")
	}
	var mismatch *VersionMismatchWarning
	if !errors.As(err, &mismatch) {
		t.Fatalf("expected *VersionMismatchWarning, got %T: %v", err, err)
	}
	if mismatch.BackupVersion != "1.0.0" || mismatch.RunningVersion != "2.0.0" {
		t.Fatalf("unexpected mismatch fields: %+v", mismatch)
	}

	// Even though a warning was returned, the restore itself must have
	// actually happened.
	if _, statErr := os.Stat(filepath.Join(restoreRoot, "config", "server.yml")); statErr != nil {
		t.Fatalf("expected files to be restored despite version mismatch: %v", statErr)
	}
}

func TestRestore_EncryptedRequiresPassword(t *testing.T) {
	configDir, dataDir := newFakeSourceTree(t)
	destDir := testTempDir(t)
	archive := filepath.Join(destDir, "airports_backup_2025-01-15.tar.gz.enc")

	if err := CreateBackupArchive(archive, BackupArchiveOptions{
		ConfigDir:          configDir,
		DataDir:            dataDir,
		EncryptionPassword: "correct-password",
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	restoreRoot := testTempDir(t)
	err := RestoreBackupArchive(archive, BackupRestoreOptions{
		ConfigDir: filepath.Join(restoreRoot, "config"),
		DataDir:   filepath.Join(restoreRoot, "data"),
	})
	if !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("expected ErrPasswordRequired, got %v", err)
	}
}

// buildMaliciousContainer hand-crafts a container whose tar payload contains
// a path-traversal entry, bypassing CreateBackupArchive() entirely so the zip-slip guard
// in extractTarGzTo/extractRestoreArchive is what has to catch it.
func buildMaliciousContainer(t *testing.T, path string) {
	t.Helper()

	var tarBuf bytes.Buffer
	gz := gzip.NewWriter(&tarBuf)
	tw := tar.NewWriter(gz)

	evil := []byte("pwned")
	hdr := &tar.Header{
		Name: "config/../../../../etc/passwd",
		Mode: 0o644,
		Size: int64(len(evil)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	if _, err := tw.Write(evil); err != nil {
		t.Fatalf("Write: %v", err)
	}
	secrets := []byte(`{"installation_secret":"test-secret"}`)
	if err := tw.WriteHeader(&tar.Header{Name: "data/db/app_secrets.json", Mode: 0o600, Size: int64(len(secrets)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatalf("WriteHeader app_secrets.json: %v", err)
	}
	if _, err := tw.Write(secrets); err != nil {
		t.Fatalf("Write app_secrets.json: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar Close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip Close: %v", err)
	}

	payload := tarBuf.Bytes()
	fileDigest := sha256.Sum256(evil)
	secretDigest := sha256.Sum256(secrets)
	files := []BackupFile{
		{Path: "config/../../../../etc/passwd", Size: int64(len(evil)), SHA256: hex.EncodeToString(fileDigest[:])},
		{Path: "data/db/app_secrets.json", Size: int64(len(secrets)), SHA256: hex.EncodeToString(secretDigest[:])},
	}
	checksum := sha256.Sum256([]byte(files[0].SHA256 + "  " + files[0].Path + "\n" + files[1].SHA256 + "  " + files[1].Path + "\n"))
	manifest := &Manifest{
		Version:    ManifestVersion,
		CreatedBy:  "test",
		Type:       "full",
		SnapshotAt: "2025-01-15T10:30:00Z",
		Files:      files,
		Checksum:   hex.EncodeToString(checksum[:]),
	}
	manifestJSON, err := manifest.Marshal()
	if err != nil {
		t.Fatalf("Marshal manifest: %v", err)
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatalf("create container: %v", err)
	}
	defer func() { _ = f.Close() }()

	if _, err := f.Write(containerMagic[:]); err != nil {
		t.Fatalf("write container magic: %v", err)
	}
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(manifestJSON)))
	for _, data := range [][]byte{lenBuf[:], manifestJSON, payload} {
		if _, err := f.Write(data); err != nil {
			t.Fatalf("write container data: %v", err)
		}
	}
}

func TestRestore_RejectsZipSlip(t *testing.T) {
	dir := testTempDir(t)
	archive := filepath.Join(dir, "malicious.tar.gz")
	buildMaliciousContainer(t, archive)

	restoreRoot := testTempDir(t)
	restoreConfig := filepath.Join(restoreRoot, "config")
	restoreData := filepath.Join(restoreRoot, "data")

	err := RestoreBackupArchive(archive, BackupRestoreOptions{
		ConfigDir: restoreConfig,
		DataDir:   restoreData,
	})
	if err == nil {
		t.Fatalf("expected zip-slip entry to be rejected")
	}

	if _, statErr := os.Stat("/etc/passwd-pwned"); statErr == nil {
		t.Fatalf("zip-slip entry escaped the target directory")
	}
}

func TestExtractTarGzRejectsSymlinkedDestinationAncestor(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	outsideDir := filepath.Join(root, "outside")
	for _, dir := range []string{configDir, dataDir, outsideDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outsideDir, filepath.Join(configDir, "linked")); err != nil {
		t.Fatal(err)
	}

	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	content := []byte("must not escape")
	if err := tw.WriteHeader(&tar.Header{Name: "config/linked/secret.txt", Mode: 0o600, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	_, err := extractTarGzTo(archive.Bytes(), func(name string) (string, string, bool) {
		if strings.HasPrefix(name, "config/") {
			return filepath.Join(configDir, strings.TrimPrefix(name, "config/")), configDir, true
		}
		return "", "", false
	})
	if err == nil {
		t.Fatal("extraction through a symlinked ancestor succeeded")
	}
	if _, err := os.Stat(filepath.Join(outsideDir, "secret.txt")); !os.IsNotExist(err) {
		t.Fatalf("symlink target was modified, stat error = %v", err)
	}
}

func TestValidateExpandedArchiveLimits(t *testing.T) {
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	for _, entry := range []struct{ name, data string }{{"config/a", "abc"}, {"data/b", "def"}} {
		if err := tw.WriteHeader(&tar.Header{Name: entry.name, Mode: 0o600, Size: int64(len(entry.data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(entry.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	data := archive.Bytes()
	base := RestoreLimits{MaxArchiveSize: 1 << 20, MaxExpandedSize: 16, MaxFiles: 2, MaxFileSize: 3, MaxRatio: 100}
	if err := validateExpandedArchive(data, 1<<20, base); err != nil {
		t.Fatalf("valid archive: %v", err)
	}
	if err := validateExpandedArchive(data, 1<<20, RestoreLimits{MaxExpandedSize: 16, MaxFiles: 1, MaxFileSize: 3, MaxRatio: 100}); err == nil {
		t.Fatal("max_files limit was not enforced")
	}
	if err := validateExpandedArchive(data, 1<<20, RestoreLimits{MaxExpandedSize: 5, MaxFiles: 2, MaxFileSize: 3, MaxRatio: 100}); err == nil {
		t.Fatal("max_expanded_size limit was not enforced")
	}
	if err := validateExpandedArchive(data, 1<<20, RestoreLimits{MaxExpandedSize: 16, MaxFiles: 2, MaxFileSize: 2, MaxRatio: 100}); err == nil {
		t.Fatal("max_file_size limit was not enforced")
	}
	if err := validateExpandedArchive(data, 1, RestoreLimits{MaxExpandedSize: 16, MaxFiles: 2, MaxFileSize: 3, MaxRatio: 1}); err == nil {
		t.Fatal("max_ratio limit was not enforced")
	}
}

func TestValidateExpandedArchiveRejectsUnsafeEntries(t *testing.T) {
	cases := []tar.Header{
		{Name: "", Typeflag: tar.TypeReg},
		{Name: "/absolute", Typeflag: tar.TypeReg},
		{Name: "../escape", Typeflag: tar.TypeReg},
		{Name: "C:/drive", Typeflag: tar.TypeReg},
		{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "target"},
		{Name: "hardlink", Typeflag: tar.TypeLink, Linkname: "target"},
		{Name: "device", Typeflag: tar.TypeChar},
		{Name: "pipe", Typeflag: tar.TypeFifo},
		{Name: "setuid", Typeflag: tar.TypeReg, Mode: 0o4755},
	}
	for _, header := range cases {
		var archive bytes.Buffer
		gz := gzip.NewWriter(&archive)
		tarWriter := tar.NewWriter(gz)
		if err := tarWriter.WriteHeader(&header); err != nil {
			t.Fatal(err)
		}
		if err := tarWriter.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		if err := validateExpandedArchive(archive.Bytes(), 1<<20, RestoreLimits{}); err == nil {
			t.Errorf("unsafe entry %q was accepted", header.Name)
		}
	}
}
