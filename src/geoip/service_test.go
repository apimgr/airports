package geoip

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/oschwald/maxminddb-golang"
)

func TestInstallGeoIPDatabaseRestoresFilesWhenMarkerCommitFails(t *testing.T) {
	dir := t.TempDir()
	databasePath := filepath.Join(dir, "user-country.mmdb")
	markerPath := filepath.Join(dir, "country.last_updated")
	stagedPath := filepath.Join(dir, ".geoip-staged.mmdb")
	oldMarker := "2026-11-01T00:00:00Z\n"
	for path, data := range map[string]string{
		databasePath: "previous database",
		markerPath:   oldMarker,
		stagedPath:   "new database",
	} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	updated := time.Date(2026, time.December, 3, 12, 0, 0, 0, time.UTC)
	markerCommitFailed := false
	renameFile := func(source, destination string) error {
		if destination == markerPath && !markerCommitFailed {
			markerCommitFailed = true
			return errors.New("simulated marker replacement failure")
		}
		return os.Rename(source, destination)
	}
	if err := installGeoIPDatabaseWithRename(stagedPath, databasePath, markerPath, updated, renameFile); err == nil {
		t.Fatal("marker replacement failure was ignored")
	}
	gotDatabase, err := os.ReadFile(databasePath)
	if err != nil || string(gotDatabase) != "previous database" {
		t.Fatalf("database after rollback = %q, err=%v; want previous database", gotDatabase, err)
	}
	gotMarker, err := os.ReadFile(markerPath)
	if err != nil || string(gotMarker) != oldMarker {
		t.Fatalf("marker after rollback = %q, err=%v; want previous marker", gotMarker, err)
	}
}

func TestRecoverInterruptedGeoIPUpdateRestoresPriorFiles(t *testing.T) {
	dir := t.TempDir()
	rollbackDir := filepath.Join(dir, ".geoip-rollback-test")
	if err := os.Mkdir(rollbackDir, 0o700); err != nil {
		t.Fatal(err)
	}
	databasePath := filepath.Join(dir, "user-country.mmdb")
	markerPath := filepath.Join(dir, "country.last_updated")
	files := map[string]string{
		databasePath: "updated database",
		markerPath:   "2026-12-03T12:00:00Z\n",
		filepath.Join(rollbackDir, "database.mmdb"):         "previous database",
		filepath.Join(rollbackDir, "database.last_updated"): "2026-11-01T00:00:00Z\n",
	}
	for path, data := range files {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	manifest := geoIPRollbackManifest{
		DatabaseFile:    "user-country.mmdb",
		MarkerFile:      "country.last_updated",
		DatabaseExisted: true,
		MarkerExisted:   true,
	}
	if err := writeGeoIPRollbackManifest(rollbackDir, manifest); err != nil {
		t.Fatal(err)
	}
	if err := recoverInterruptedGeoIPUpdates(dir); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		databasePath: "previous database",
		markerPath:   "2026-11-01T00:00:00Z\n",
	} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Errorf("recovered %s = %q, err=%v; want %q", path, got, err, want)
		}
	}
	if _, err := os.Stat(rollbackDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rollback directory still exists after recovery: err=%v", err)
	}
}

func TestStageDatabaseRejectsInvalidMMDBWithoutReplacingLiveFile(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintln(w, "not an MMDB")
	}))
	defer server.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "origin-asn.mmdb")
	if err := os.WriteFile(dest, []byte("live database"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := currentDatabaseSpecs()[0]
	spec.url = server.URL + "/database"
	if _, err := stageDatabase(context.Background(), dir, spec, time.Now()); err == nil {
		t.Fatal("invalid MMDB download was accepted")
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != "live database" {
		t.Fatalf("invalid download replaced live database: data=%q err=%v", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "origin-asn.mmdb" {
		t.Fatalf("failed stage left temporary files: %v", entries)
	}
}

func TestValidateDatabaseMetadata(t *testing.T) {
	now := time.Date(2026, time.December, 3, 0, 0, 0, 0, time.UTC)
	valid := maxminddb.Metadata{DatabaseType: "ASN (compat=GeoLite2-ASN)", BuildEpoch: uint(now.Unix()), NodeCount: 1, RecordSize: 28}
	if err := validateDatabaseMetadata(valid, "ASN (compat=GeoLite2-ASN)", now); err != nil {
		t.Fatalf("valid MMDB metadata rejected: %v", err)
	}
	for _, test := range []struct {
		name     string
		metadata maxminddb.Metadata
	}{
		{name: "wrong database type", metadata: maxminddb.Metadata{DatabaseType: "Country", BuildEpoch: valid.BuildEpoch, NodeCount: 1, RecordSize: 28}},
		{name: "missing build time", metadata: maxminddb.Metadata{DatabaseType: valid.DatabaseType, NodeCount: 1, RecordSize: 28}},
		{name: "missing node count", metadata: maxminddb.Metadata{DatabaseType: valid.DatabaseType, BuildEpoch: valid.BuildEpoch, RecordSize: 28}},
		{name: "unsupported record size", metadata: maxminddb.Metadata{DatabaseType: valid.DatabaseType, BuildEpoch: valid.BuildEpoch, NodeCount: 1, RecordSize: 16}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := validateDatabaseMetadata(test.metadata, valid.DatabaseType, now); err == nil {
				t.Fatal("invalid MMDB metadata was accepted")
			}
		})
	}
}

func TestNewGeoIPService(t *testing.T) {
	tmpDir := t.TempDir()
	geoipDir := filepath.Join(tmpDir, "geoip")
	if err := os.MkdirAll(geoipDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"dbip-city-ipv4.mmdb", "dbip-city-ipv6.mmdb", "user-country.mmdb", "origin-asn.mmdb"} {
		if err := os.WriteFile(filepath.Join(geoipDir, name), []byte("invalid database"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	svc, err := NewGeoIPService(tmpDir)
	if err != nil || svc == nil {
		t.Fatalf("NewGeoIPService must return a non-nil service when stored databases cannot be loaded: svc=%v err=%v", svc, err)
	}
	if svc.IsGeoIPAvailable() {
		t.Fatal("service with invalid local databases must be unavailable")
	}
}

func TestDatabaseHealthStatusUsesPerDatabaseUpdateMarker(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, time.December, 3, 12, 0, 0, 0, time.UTC)
	s := &GeoIPService{dataDir: dir, available: true, loaded: map[string]bool{"asn": true}}
	if err := os.WriteFile(filepath.Join(dir, "origin-asn.mmdb"), []byte("loaded"), 0o600); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "asn.last_updated")
	if err := writeUpdateMarker(marker, now.Add(-20*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := s.DatabaseHealthStatus("asn", 21*24*time.Hour, now); got != "ok" {
		t.Fatalf("fresh database status = %q, want ok", got)
	}
	if err := writeUpdateMarker(marker, now.Add(-22*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := s.DatabaseHealthStatus("asn", 21*24*time.Hour, now); got != "degraded" {
		t.Fatalf("stale database status = %q, want degraded", got)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if got := s.DatabaseHealthStatus("asn", 21*24*time.Hour, now); got != "degraded" {
		t.Fatalf("missing marker status = %q, want degraded", got)
	}
	if got := s.DatabaseHealthStatus("unknown", 21*24*time.Hour, now); got != "error" {
		t.Fatalf("unknown database status = %q, want error", got)
	}
}

func TestLookup(t *testing.T) {
	svc := &GeoIPService{}
	if _, err := svc.Lookup(net.ParseIP("8.8.8.8")); err == nil {
		t.Fatal("Lookup must report unavailable databases")
	}
}

func TestLookupSkipsNonPublicAddresses(t *testing.T) {
	for _, address := range []string{"10.0.0.1", "172.16.0.1", "192.168.0.1", "127.0.0.1", "169.254.1.1", "fc00::1", "fe80::1", "::1"} {
		t.Run(address, func(t *testing.T) {
			location, err := (&GeoIPService{}).Lookup(net.ParseIP(address))
			if err != nil {
				t.Fatalf("Lookup(%q) error = %v, want no lookup for private/internal IP", address, err)
			}
			if location == nil || location.IP != address || location.Country != "" {
				t.Fatalf("Lookup(%q) = %#v, want IP only", address, location)
			}
		})
	}
}

func TestLookupString(t *testing.T) {
	svc := &GeoIPService{}
	if _, err := svc.LookupString("8.8.8.8"); err == nil {
		t.Fatal("LookupString must report unavailable databases")
	}
}

func TestNewGeoIPServiceFailOpen(t *testing.T) {
	// Per AI.md PART 19, GeoIP is a risk signal only — a database download
	// failure must never be fatal. Point the download URLs at an address
	// that cannot resolve/connect and confirm NewGeoIPService still succeeds
	// with a non-nil, degraded (unavailable) GeoIPService.
	origCityIPv4URL, origCityIPv6URL, origCountryURL, origASNURL := cityIPv4URL, cityIPv6URL, countryURL, asnURL
	defer func() {
		cityIPv4URL, cityIPv6URL, countryURL, asnURL = origCityIPv4URL, origCityIPv6URL, origCountryURL, origASNURL
	}()

	unreachable := "http://127.0.0.1:1/unreachable.mmdb"
	cityIPv4URL, cityIPv6URL, countryURL, asnURL = unreachable, unreachable, unreachable, unreachable

	tmpDir := t.TempDir()
	svc, err := NewGeoIPService(tmpDir)
	if err != nil {
		t.Fatalf("NewGeoIPService must fail open (nil error) on download failure, got: %v", err)
	}
	if svc == nil {
		t.Fatal("NewGeoIPService must return a non-nil GeoIPService even when downloads fail")
	}
	defer func() { _ = svc.Close() }()

	if svc.IsGeoIPAvailable() {
		t.Error("GeoIPService.IsGeoIPAvailable() must be false when databases failed to download")
	}

	if _, err := svc.Lookup(net.ParseIP("8.8.8.8")); err == nil {
		t.Error("Lookup() must return an error (not panic or succeed) when GeoIP is unavailable")
	}

	if _, err := svc.LookupString("8.8.8.8"); err == nil {
		t.Error("LookupString() must return an error (not panic or succeed) when GeoIP is unavailable")
	}

	// Directory must still be created with 0700 permissions (AI.md PART 23/31).
	geoipDir := filepath.Join(tmpDir, "geoip")
	info, statErr := os.Stat(geoipDir)
	if statErr != nil {
		t.Fatalf("GeoIP directory not created: %v", statErr)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Errorf("GeoIP directory permissions = %o, want 0700", perm)
	}
}

func BenchmarkLookup(b *testing.B) {
	if testing.Short() {
		b.Skip("requires network: downloads GeoIP databases")
	}
	tmpDir := b.TempDir()
	svc, err := NewGeoIPService(tmpDir)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	ip := net.ParseIP("8.8.8.8")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := svc.Lookup(ip)
		if err != nil {
			b.Fatal(err)
		}
	}
}
