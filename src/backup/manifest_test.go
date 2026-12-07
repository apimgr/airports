package backup

import (
	"encoding/json"
	"testing"
)

func TestManifestMarshalUnmarshalRoundTrip(t *testing.T) {
	m := &Manifest{
		Version:          ManifestVersion,
		CreatedAt:        "2025-01-15T10:30:00Z",
		CreatedBy:        "operator",
		AppVersion:       "1.2.3",
		Contents:         []string{"server.yml", "server.db", "template/", "ssl/"},
		SourceDriver:     "libsql",
		Encrypted:        true,
		EncryptionMethod: "AES-256-GCM",
		Type:             "full",
		SnapshotAt:       "2025-01-15T10:30:00Z",
		Checksum:         "abc123",
	}

	data, err := m.Marshal()
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	got, err := UnmarshalManifest(data)
	if err != nil {
		t.Fatalf("UnmarshalManifest: %v", err)
	}

	if got.Version != m.Version || got.CreatedBy != m.CreatedBy || got.AppVersion != m.AppVersion ||
		got.Encrypted != m.Encrypted || got.EncryptionMethod != m.EncryptionMethod || got.Checksum != m.Checksum || got.SourceDriver != m.SourceDriver {
		t.Fatalf("round trip mismatch: got %+v want %+v", got, m)
	}
	if len(got.Contents) != len(m.Contents) {
		t.Fatalf("contents length mismatch: got %v want %v", got.Contents, m.Contents)
	}
}

func TestUnmarshalManifestInfersLegacySQLiteSource(t *testing.T) {
	data := []byte(`{"version":"1.0.0","created_at":"2025-01-15T10:30:00Z","contents":["server.db"],"checksum":"abc123"}`)
	manifest, err := UnmarshalManifest(data)
	if err != nil {
		t.Fatalf("UnmarshalManifest: %v", err)
	}
	if manifest.SourceDriver != "sqlite" {
		t.Fatalf("SourceDriver = %q, want sqlite", manifest.SourceDriver)
	}
}

func TestUnmarshalManifestRejectsUnknownSourceDriver(t *testing.T) {
	data := []byte(`{"type":"full","snapshot_at":"2025-01-15T10:30:00Z","sha256":"abc123","source_driver":"oracle"}`)
	if _, err := UnmarshalManifest(data); err == nil {
		t.Fatal("expected unsupported source_driver to be rejected")
	}
}

func TestUnmarshalManifestInvalidJSON(t *testing.T) {
	if _, err := UnmarshalManifest([]byte("not json")); err == nil {
		t.Fatalf("expected error unmarshaling invalid JSON")
	}
}

func TestManifestUnencryptedOmitsEncryptionMethod(t *testing.T) {
	m := &Manifest{
		Version:    ManifestVersion,
		Encrypted:  false,
		Type:       "full",
		SnapshotAt: "2025-01-15T10:30:00Z",
		Checksum:   "xyz",
	}
	data, err := m.Marshal()
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	got, err := UnmarshalManifest(data)
	if err != nil {
		t.Fatalf("UnmarshalManifest: %v", err)
	}
	if got.EncryptionMethod != "" {
		t.Fatalf("expected empty encryption_method, got %q", got.EncryptionMethod)
	}
}

func TestUnmarshalLegacyManifest(t *testing.T) {
	data := []byte(`{"version":"1.0.0","created_at":"2025-01-15T10:30:00Z","checksum":"sha256:abc123"}`)
	manifest, err := UnmarshalManifest(data)
	if err != nil {
		t.Fatalf("UnmarshalManifest(legacy): %v", err)
	}
	if !manifest.legacy || manifest.Type != "full" || manifest.SnapshotAt != manifest.CreatedAt || manifest.Checksum != "sha256:abc123" {
		t.Fatalf("legacy manifest normalization = %+v", manifest)
	}
	if _, err := json.Marshal(manifest); err != nil {
		t.Fatalf("Marshal normalized legacy manifest: %v", err)
	}
}
