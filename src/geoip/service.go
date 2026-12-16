package geoip

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/apimgr/airports/src/common/datasource"
	"github.com/oschwald/maxminddb-golang"
)

var (
	errGeoIPRecoveryRequired = errors.New("GeoIP transaction recovery is required")
	cityIPv4URL              = "https://github.com/sapics/ip-location-db/releases/download/latest/dbip-city-ipv4.mmdb"
	cityIPv6URL              = "https://github.com/sapics/ip-location-db/releases/download/latest/dbip-city-ipv6.mmdb"
	countryURL               = "https://github.com/sapics/ip-location-db/releases/download/latest/user-country.mmdb"
	asnURL                   = "https://github.com/sapics/ip-location-db/releases/download/latest/origin-asn.mmdb"
)

const maxDatabaseDownload = 2 << 30

type databaseSpec struct {
	id       string
	filename string
	url      string
	typeName string
	address  net.IP
	record   any
}

func currentDatabaseSpecs() []databaseSpec {
	return []databaseSpec{
		{id: "asn", filename: "origin-asn.mmdb", url: asnURL, typeName: "ASN (compat=GeoLite2-ASN)", address: net.ParseIP("8.8.8.8"), record: new(mmdbASN)},
		{id: "country", filename: "user-country.mmdb", url: countryURL, typeName: "Country (compat=GeoLite2-Country)", address: net.ParseIP("8.8.8.8"), record: new(mmdbCountry)},
		{id: "city_ipv4", filename: "dbip-city-ipv4.mmdb", url: cityIPv4URL, typeName: "city ipv4", address: net.ParseIP("8.8.8.8"), record: new(mmdbCity)},
		{id: "city_ipv6", filename: "dbip-city-ipv6.mmdb", url: cityIPv6URL, typeName: "city ipv6", address: net.ParseIP("2001:4860:4860::8888"), record: new(mmdbCity)},
	}
}

// SourceURLs lists the built-in GeoIP database download endpoints.
func SourceURLs() []datasource.SourceURL {
	specs := currentDatabaseSpecs()
	urls := make([]datasource.SourceURL, 0, len(specs))
	for _, spec := range specs {
		urls = append(urls, datasource.SourceURL{ID: "geoip_" + spec.id, URL: spec.url})
	}
	return urls
}

type mmdbCity struct {
	City        string  `maxminddb:"city"`
	CountryCode string  `maxminddb:"country_code"`
	State1      string  `maxminddb:"state1"`
	State2      string  `maxminddb:"state2"`
	Postcode    string  `maxminddb:"postcode"`
	Latitude    float64 `maxminddb:"latitude"`
	Longitude   float64 `maxminddb:"longitude"`
	TimeZone    string  `maxminddb:"timezone"`
}

type mmdbCountry struct {
	Country struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
}

type mmdbASN struct {
	Number uint   `maxminddb:"autonomous_system_number"`
	Org    string `maxminddb:"autonomous_system_organization"`
}

type GeoIPService struct {
	mu              sync.RWMutex
	updateMu        sync.Mutex
	cityIPv4DB      *maxminddb.Reader
	cityIPv6DB      *maxminddb.Reader
	countryDB       *maxminddb.Reader
	asnDB           *maxminddb.Reader
	dataDir         string
	available       bool
	loaded          map[string]bool
	updateFailure   map[string]bool
	recoveryBlocked bool
}

// IsGeoIPAvailable reports whether the validated GeoIP databases are loaded.
func (s *GeoIPService) IsGeoIPAvailable() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.available
}

// DatabaseHealthStatus reports freshness by the stable database ID used in AI.md.
func (s *GeoIPService) DatabaseHealthStatus(databaseID string, maxAge time.Duration, now time.Time) string {
	if s == nil || maxAge <= 0 {
		return "error"
	}
	var spec *databaseSpec
	for _, candidate := range currentDatabaseSpecs() {
		if candidate.id == databaseID {
			copy := candidate
			spec = &copy
			break
		}
	}
	if spec == nil {
		return "error"
	}
	s.mu.RLock()
	available := s.loaded[databaseID]
	failed := s.updateFailure[databaseID]
	dataDir := s.dataDir
	s.mu.RUnlock()
	sourceID := "geoip_" + databaseID
	if datasource.IsGone(dataDir, sourceID) {
		return "error"
	}
	if !available || failed {
		return datasource.HealthStatus(dataDir, sourceID, "degraded")
	}
	updated, err := readDatabaseUpdateMarker(filepath.Join(dataDir, databaseID+".last_updated"))
	if err != nil || now.Before(updated) || now.Sub(updated) > maxAge {
		return "degraded"
	}
	if info, err := os.Stat(filepath.Join(dataDir, spec.filename)); err != nil || !info.Mode().IsRegular() {
		return "degraded"
	}
	return datasource.HealthStatus(dataDir, sourceID, "ok")
}

func readDatabaseUpdateMarker(path string) (time.Time, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, err
	}
	value := strings.TrimSpace(string(data))
	updated, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid GeoIP update marker")
	}
	return updated.UTC(), nil
}

// GeoLocation contains the public result fields used by API and UI callers.
type GeoLocation struct {
	IP          string  `json:"ip"`
	Country     string  `json:"country"`
	CountryName string  `json:"country_name"`
	Region      string  `json:"region,omitempty"`
	RegionName  string  `json:"region_name,omitempty"`
	City        string  `json:"city,omitempty"`
	Latitude    float64 `json:"latitude,omitempty"`
	Longitude   float64 `json:"longitude,omitempty"`
	TimeZone    string  `json:"timezone,omitempty"`
	PostalCode  string  `json:"postal_code,omitempty"`
	ASN         uint    `json:"asn,omitempty"`
	ASNOrg      string  `json:"asn_org,omitempty"`
}

// NewGeoIPService creates a fail-open GeoIP service and loads available files.
func NewGeoIPService(baseDir string) (*GeoIPService, error) {
	if baseDir == "" {
		return nil, fmt.Errorf("base directory is required")
	}
	geoipDir := filepath.Join(baseDir, "geoip")
	s := &GeoIPService{dataDir: geoipDir, updateFailure: make(map[string]bool)}
	if err := os.MkdirAll(geoipDir, 0o700); err != nil {
		log.Printf("Warning: failed to create GeoIP directory %s: %v", geoipDir, err)
		log.Println("GeoIP unavailable for this session; requests continue normally")
		return s, nil
	}
	if err := recoverInterruptedGeoIPUpdates(geoipDir); err != nil {
		log.Printf("Warning: failed to recover an interrupted GeoIP update: %v", err)
		s.recoveryBlocked = true
		for _, spec := range currentDatabaseSpecs() {
			s.updateFailure[spec.id] = true
		}
	}
	if !allDatabaseFilesExist(s.dataDir) {
		log.Println("GeoIP databases not found, downloading...")
		if err := s.DownloadDatabases(); err != nil {
			log.Printf("Warning: failed to download GeoIP databases: %v", err)
			log.Println("Unavailable GeoIP sources will retry on the next scheduled update; requests continue normally")
		}
	}
	if err := s.LoadDatabases(); err != nil {
		log.Printf("Warning: failed to load GeoIP databases: %v", err)
		log.Println("GeoIP unavailable until the databases can be loaded; requests continue normally")
	}
	return s, nil
}

func allDatabaseFilesExist(dir string) bool {
	for _, spec := range currentDatabaseSpecs() {
		if !fileExists(filepath.Join(dir, spec.filename)) {
			return false
		}
	}
	return true
}

// LoadDatabases validates each file before atomically replacing the active readers.
func (s *GeoIPService) LoadDatabases() error {
	if s == nil {
		return errors.New("GeoIP service is nil")
	}
	opened := make(map[string]*maxminddb.Reader)
	var loadErrors []error
	for _, spec := range currentDatabaseSpecs() {
		reader, err := maxminddb.Open(filepath.Join(s.dataDir, spec.filename))
		if err != nil {
			loadErrors = append(loadErrors, fmt.Errorf("failed to open %s: %w", spec.filename, err))
			continue
		}
		if err := validateDatabaseReader(reader, spec, time.Now()); err != nil {
			loadErrors = append(loadErrors, fmt.Errorf("invalid %s: %w", spec.filename, err), reader.Close())
			continue
		}
		opened[spec.id] = reader
	}

	s.mu.Lock()
	old := make(map[string]*maxminddb.Reader, len(opened))
	for id, reader := range opened {
		switch id {
		case "city_ipv4":
			old[id], s.cityIPv4DB = s.cityIPv4DB, reader
		case "city_ipv6":
			old[id], s.cityIPv6DB = s.cityIPv6DB, reader
		case "country":
			old[id], s.countryDB = s.countryDB, reader
		case "asn":
			old[id], s.asnDB = s.asnDB, reader
		}
	}
	if s.loaded == nil {
		s.loaded = make(map[string]bool)
	}
	s.loaded["city_ipv4"] = s.cityIPv4DB != nil
	s.loaded["city_ipv6"] = s.cityIPv6DB != nil
	s.loaded["country"] = s.countryDB != nil
	s.loaded["asn"] = s.asnDB != nil
	s.available = s.countryDB != nil || s.cityIPv4DB != nil || s.cityIPv6DB != nil
	s.mu.Unlock()
	return errors.Join(errors.Join(loadErrors...), closeReaders(old))
}

func closeReaders(readers map[string]*maxminddb.Reader) error {
	var errs []error
	for _, reader := range readers {
		if reader != nil {
			errs = append(errs, reader.Close())
		}
	}
	return errors.Join(errs...)
}

func validateDatabaseReader(reader *maxminddb.Reader, spec databaseSpec, now time.Time) error {
	if err := validateDatabaseMetadata(reader.Metadata, spec.typeName, now); err != nil {
		return err
	}
	if err := reader.Lookup(spec.address, spec.record); err != nil {
		return fmt.Errorf("known-address lookup failed: %w", err)
	}
	return nil
}

func validateDatabaseMetadata(metadata maxminddb.Metadata, expectedType string, now time.Time) error {
	if metadata.DatabaseType != expectedType {
		return fmt.Errorf("database_type %q does not match expected %q", metadata.DatabaseType, expectedType)
	}
	if metadata.BuildEpoch == 0 || time.Unix(int64(metadata.BuildEpoch), 0).After(now.Add(24*time.Hour)) || metadata.NodeCount == 0 || metadata.RecordSize != 24 && metadata.RecordSize != 28 && metadata.RecordSize != 32 {
		return errors.New("MMDB metadata is not sane")
	}
	if uint64(metadata.NodeCount) > uint64(1)<<32 {
		return errors.New("MMDB node_count exceeds the supported range")
	}
	return nil
}

// DownloadDatabases validates and installs each database independently.
func (s *GeoIPService) DownloadDatabases() error {
	return s.DownloadDatabasesContext(context.Background())
}

func (s *GeoIPService) DownloadDatabasesContext(ctx context.Context) error {
	return s.downloadAndInstall(ctx, currentDatabaseSpecs())
}

// UpdateDatabases atomically updates each source independently.
func (s *GeoIPService) UpdateDatabases() error {
	return s.UpdateDatabasesContext(context.Background())
}

func (s *GeoIPService) UpdateDatabasesContext(ctx context.Context) error {
	log.Println("Updating GeoIP databases...")
	if err := s.downloadAndInstall(ctx, currentDatabaseSpecs()); err != nil {
		return err
	}
	log.Println("GeoIP databases updated successfully")
	return nil
}

func (s *GeoIPService) downloadAndInstall(ctx context.Context, specs []databaseSpec) error {
	if s == nil {
		return errors.New("GeoIP service is nil")
	}
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	if s.recoveryBlocked {
		return errors.New("GeoIP update is blocked until the interrupted update can be recovered")
	}
	if err := os.MkdirAll(s.dataDir, 0o700); err != nil {
		return fmt.Errorf("create GeoIP directory: %w", err)
	}
	var updateErrors []error
	for _, spec := range specs {
		if err := ctx.Err(); err != nil {
			return errors.Join(errors.Join(updateErrors...), err)
		}
		log.Printf("  Downloading %s...", spec.filename)
		path, err := stageDatabase(ctx, s.dataDir, spec, time.Now())
		if err != nil {
			s.setUpdateFailure(spec.id, true)
			datasource.RecordFailure(s.dataDir, "geoip_"+spec.id)
			var statusErr datasource.HTTPStatusError
			if errors.As(err, &statusErr) {
				datasource.ReportHTTPStatus(s.dataDir, "geoip_"+spec.id, spec.url, statusErr.StatusCode, time.Now())
			}
			updateErrors = append(updateErrors, fmt.Errorf("failed to download %s: %w", spec.filename, err))
			continue
		}
		databasePath := filepath.Join(s.dataDir, spec.filename)
		markerPath := filepath.Join(s.dataDir, spec.id+".last_updated")
		if err := installGeoIPDatabase(path, databasePath, markerPath, time.Now().UTC()); err != nil {
			s.setUpdateFailure(spec.id, true)
			updateErrors = append(updateErrors, fmt.Errorf("install %s and its update marker: %w", spec.filename, err))
			if errors.Is(err, errGeoIPRecoveryRequired) {
				s.recoveryBlocked = true
				break
			}
			continue
		}
		s.setUpdateFailure(spec.id, false)
		datasource.MarkHealthy(s.dataDir, "geoip_"+spec.id)
	}
	if err := s.LoadDatabases(); err != nil {
		updateErrors = append(updateErrors, fmt.Errorf("reload GeoIP databases: %w", err))
	}
	return errors.Join(updateErrors...)
}

func (s *GeoIPService) setUpdateFailure(databaseID string, failed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.updateFailure == nil {
		s.updateFailure = make(map[string]bool)
	}
	if failed {
		s.updateFailure[databaseID] = true
	} else {
		delete(s.updateFailure, databaseID)
	}
}

func writeUpdateMarker(path string, updated time.Time) error {
	tempPath, err := stageUpdateMarker(path, updated)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tempPath) }()
	return os.Rename(tempPath, path)
}

func stageUpdateMarker(path string, updated time.Time) (string, error) {
	temp, err := os.CreateTemp(filepath.Dir(path), ".geoip-marker-*.tmp")
	if err != nil {
		return "", err
	}
	tempPath := temp.Name()
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		_ = os.Remove(tempPath)
		return "", err
	}
	if _, err := fmt.Fprintln(temp, updated.Format(time.RFC3339)); err != nil {
		_ = temp.Close()
		_ = os.Remove(tempPath)
		return "", err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		_ = os.Remove(tempPath)
		return "", err
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return "", err
	}
	return tempPath, nil
}

func installGeoIPDatabase(stagedDatabase, databasePath, markerPath string, updated time.Time) error {
	return installGeoIPDatabaseWithRename(stagedDatabase, databasePath, markerPath, updated, os.Rename)
}

func installGeoIPDatabaseWithRename(stagedDatabase, databasePath, markerPath string, updated time.Time, renameFile func(string, string) error) error {
	stagedMarker, err := stageUpdateMarker(markerPath, updated)
	if err != nil {
		_ = os.Remove(stagedDatabase)
		return fmt.Errorf("stage update marker: %w", err)
	}
	defer func() { _ = os.Remove(stagedMarker) }()

	rollbackDir, err := os.MkdirTemp(filepath.Dir(databasePath), ".geoip-rollback-*")
	if err != nil {
		_ = os.Remove(stagedDatabase)
		return fmt.Errorf("create rollback directory: %w", err)
	}
	keepRollback := false
	defer func() {
		if keepRollback {
			log.Printf("Warning: GeoIP rollback files preserved at %s", rollbackDir)
			return
		}
		if err := os.RemoveAll(rollbackDir); err != nil {
			log.Printf("Warning: failed to remove GeoIP rollback directory %s: %v", rollbackDir, err)
		} else if err := syncDirectory(filepath.Dir(rollbackDir)); err != nil {
			log.Printf("Warning: failed to sync GeoIP directory after cleanup: %v", err)
		}
	}()
	if err := syncDirectory(filepath.Dir(rollbackDir)); err != nil {
		_ = os.Remove(stagedDatabase)
		return fmt.Errorf("sync GeoIP directory before update: %w", err)
	}

	backupDatabase := filepath.Join(rollbackDir, "database.mmdb")
	backupMarker := filepath.Join(rollbackDir, "database.last_updated")
	databaseBackedUp, markerBackedUp := false, false
	if err := copyExistingFile(databasePath, backupDatabase); err != nil {
		_ = os.Remove(stagedDatabase)
		return fmt.Errorf("preserve previous database: %w", err)
	} else {
		databaseBackedUp = fileExists(backupDatabase)
	}
	if err := copyExistingFile(markerPath, backupMarker); err != nil {
		_ = os.Remove(stagedDatabase)
		return fmt.Errorf("preserve previous update marker: %w", err)
	} else {
		markerBackedUp = fileExists(backupMarker)
	}
	if err := syncDirectory(rollbackDir); err != nil {
		_ = os.Remove(stagedDatabase)
		return fmt.Errorf("sync GeoIP rollback files: %w", err)
	}
	manifest := geoIPRollbackManifest{DatabaseFile: filepath.Base(databasePath), MarkerFile: filepath.Base(markerPath), DatabaseExisted: databaseBackedUp, MarkerExisted: markerBackedUp}
	if err := writeGeoIPRollbackManifest(rollbackDir, manifest); err != nil {
		_ = os.Remove(stagedDatabase)
		return fmt.Errorf("write GeoIP rollback manifest: %w", err)
	}

	rollback := func(cause error) error {
		var rollbackErrors []error
		if databaseBackedUp {
			if err := restoreGeoIPFile(backupDatabase, databasePath, renameFile); err != nil {
				rollbackErrors = append(rollbackErrors, err)
			}
		} else if err := os.Remove(databasePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			rollbackErrors = append(rollbackErrors, err)
		}
		if markerBackedUp {
			if err := restoreGeoIPFile(backupMarker, markerPath, renameFile); err != nil {
				rollbackErrors = append(rollbackErrors, err)
			}
		} else if err := os.Remove(markerPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			rollbackErrors = append(rollbackErrors, err)
		}
		if err := syncDirectory(filepath.Dir(databasePath)); err != nil {
			rollbackErrors = append(rollbackErrors, err)
		}
		if len(rollbackErrors) > 0 {
			keepRollback = true
			return errors.Join(cause, errGeoIPRecoveryRequired, fmt.Errorf("rollback failed; recovery files preserved at %s", rollbackDir), errors.Join(rollbackErrors...))
		}
		return cause
	}
	if err := replaceGeoIPFile(stagedDatabase, databasePath, renameFile); err != nil {
		return rollback(fmt.Errorf("install database: %w", err))
	}
	if err := syncDirectory(filepath.Dir(databasePath)); err != nil {
		return rollback(fmt.Errorf("sync installed database: %w", err))
	}
	if err := replaceGeoIPFile(stagedMarker, markerPath, renameFile); err != nil {
		return rollback(fmt.Errorf("install update marker: %w", err))
	}
	if err := syncDirectory(filepath.Dir(databasePath)); err != nil {
		return rollback(fmt.Errorf("sync installed marker: %w", err))
	}
	return nil
}

func copyExistingFile(source, destination string) error {
	info, err := os.Lstat(source)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", source)
	}
	sourceFile, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = sourceFile.Close() }()
	destinationFile, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(destinationFile, sourceFile)
	syncErr := destinationFile.Sync()
	closeErr := destinationFile.Close()
	if err := errors.Join(copyErr, syncErr, closeErr); err != nil {
		_ = os.Remove(destination)
		return err
	}
	return nil
}

type geoIPRollbackManifest struct {
	DatabaseFile    string `json:"database_file"`
	MarkerFile      string `json:"marker_file"`
	DatabaseExisted bool   `json:"database_existed"`
	MarkerExisted   bool   `json:"marker_existed"`
}

func writeGeoIPRollbackManifest(dir string, manifest geoIPRollbackManifest) error {
	temp, err := os.CreateTemp(dir, ".manifest-*.tmp")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return err
	}
	if err := json.NewEncoder(temp).Encode(manifest); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, filepath.Join(dir, "manifest.json")); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func recoverInterruptedGeoIPUpdates(dataDir string) error {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return err
	}
	var recoveryErrors []error
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".geoip-rollback-") || !entry.IsDir() {
			continue
		}
		rollbackDir := filepath.Join(dataDir, entry.Name())
		manifestData, err := os.ReadFile(filepath.Join(rollbackDir, "manifest.json"))
		if errors.Is(err, os.ErrNotExist) {
			if removeErr := os.RemoveAll(rollbackDir); removeErr != nil {
				recoveryErrors = append(recoveryErrors, fmt.Errorf("remove incomplete GeoIP rollback directory %s: %w", rollbackDir, removeErr))
			}
			continue
		}
		if err != nil {
			recoveryErrors = append(recoveryErrors, fmt.Errorf("read GeoIP rollback manifest %s: %w", rollbackDir, err))
			continue
		}
		var manifest geoIPRollbackManifest
		if err := json.Unmarshal(manifestData, &manifest); err != nil {
			recoveryErrors = append(recoveryErrors, fmt.Errorf("parse GeoIP rollback manifest %s: %w", rollbackDir, err))
			continue
		}
		var spec *databaseSpec
		for _, candidate := range currentDatabaseSpecs() {
			if candidate.filename == manifest.DatabaseFile && candidate.id+".last_updated" == manifest.MarkerFile {
				copy := candidate
				spec = &copy
				break
			}
		}
		if spec == nil {
			recoveryErrors = append(recoveryErrors, fmt.Errorf("unknown GeoIP rollback manifest in %s", rollbackDir))
			continue
		}
		databasePath := filepath.Join(dataDir, spec.filename)
		markerPath := filepath.Join(dataDir, spec.id+".last_updated")
		if manifest.DatabaseExisted {
			err = restoreGeoIPFile(filepath.Join(rollbackDir, "database.mmdb"), databasePath, os.Rename)
		} else {
			err = removeIfExists(databasePath)
		}
		if err != nil {
			recoveryErrors = append(recoveryErrors, fmt.Errorf("restore GeoIP database %s: %w", spec.filename, err))
			continue
		}
		if manifest.MarkerExisted {
			err = restoreGeoIPFile(filepath.Join(rollbackDir, "database.last_updated"), markerPath, os.Rename)
		} else {
			err = removeIfExists(markerPath)
		}
		if err != nil {
			recoveryErrors = append(recoveryErrors, fmt.Errorf("restore GeoIP marker %s: %w", markerPath, err))
			continue
		}
		if err := syncDirectory(dataDir); err != nil {
			recoveryErrors = append(recoveryErrors, fmt.Errorf("sync GeoIP recovery: %w", err))
			continue
		}
		if err := os.RemoveAll(rollbackDir); err != nil {
			recoveryErrors = append(recoveryErrors, fmt.Errorf("remove recovered GeoIP rollback %s: %w", rollbackDir, err))
		} else if err := syncDirectory(dataDir); err != nil {
			recoveryErrors = append(recoveryErrors, fmt.Errorf("sync GeoIP directory after recovery cleanup: %w", err))
		}
	}
	return errors.Join(recoveryErrors...)
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func syncDirectory(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	syncErr := directory.Sync()
	closeErr := directory.Close()
	return errors.Join(syncErr, closeErr)
}

func replaceGeoIPFile(source, destination string, renameFile func(string, string) error) error {
	if err := renameFile(source, destination); err == nil {
		return nil
	} else if runtime.GOOS != "windows" {
		return err
	}
	if err := removeIfExists(destination); err != nil {
		return err
	}
	return renameFile(source, destination)
}

func restoreGeoIPFile(backupPath, destination string, renameFile func(string, string) error) error {
	temp, err := os.CreateTemp(filepath.Dir(destination), ".geoip-restore-*.tmp")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
	backup, err := os.Open(backupPath)
	if err != nil {
		_ = temp.Close()
		return err
	}
	_, copyErr := io.Copy(temp, backup)
	closeBackupErr := backup.Close()
	syncErr := temp.Sync()
	closeTempErr := temp.Close()
	if err := errors.Join(copyErr, closeBackupErr, syncErr, closeTempErr); err != nil {
		return err
	}
	if err := replaceGeoIPFile(tempPath, destination, renameFile); err != nil {
		return err
	}
	return nil
}

func stageDatabase(ctx context.Context, dir string, spec databaseSpec, now time.Time) (string, error) {
	temp, err := os.CreateTemp(dir, ".geoip-*.tmp")
	if err != nil {
		return "", err
	}
	path := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(path)
	}
	if err := temp.Chmod(0o600); err != nil {
		cleanup()
		return "", err
	}
	client := &http.Client{Timeout: 10 * time.Minute}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.url, nil)
	if err != nil {
		cleanup()
		return "", err
	}
	response, err := client.Do(req)
	if err != nil {
		cleanup()
		return "", err
	}
	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close()
		cleanup()
		return "", datasource.HTTPStatusError{StatusCode: response.StatusCode}
	}
	written, copyErr := io.Copy(temp, io.LimitReader(response.Body, maxDatabaseDownload+1))
	closeErr := response.Body.Close()
	if copyErr != nil || closeErr != nil {
		cleanup()
		return "", errors.Join(copyErr, closeErr)
	}
	if written > maxDatabaseDownload {
		cleanup()
		return "", errors.New("database exceeds the download size limit")
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return "", err
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	reader, err := maxminddb.Open(path)
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	validationErr := validateDatabaseReader(reader, spec, now)
	closeErr = reader.Close()
	if validationErr != nil || closeErr != nil {
		_ = os.Remove(path)
		return "", errors.Join(validationErr, closeErr)
	}
	return path, nil
}

// Lookup performs a fail-open GeoIP lookup for public IP addresses.
func (s *GeoIPService) Lookup(ip net.IP) (*GeoLocation, error) {
	if ip == nil {
		return nil, fmt.Errorf("invalid IP address")
	}
	if isNonPublicIP(ip) {
		return &GeoLocation{IP: ip.String()}, nil
	}
	if s == nil {
		return nil, errors.New("GeoIP unavailable: databases not loaded")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.available {
		return nil, errors.New("GeoIP unavailable: databases not loaded")
	}
	var cityDB *maxminddb.Reader
	if ip.To4() != nil {
		cityDB = s.cityIPv4DB
	} else {
		cityDB = s.cityIPv6DB
	}
	if cityDB != nil {
		var record mmdbCity
		if err := cityDB.Lookup(ip, &record); err == nil && (record.CountryCode != "" || record.City != "" || record.Latitude != 0 || record.Longitude != 0) {
			location := &GeoLocation{
				IP: ip.String(), Country: record.CountryCode, Region: record.State1,
				RegionName: record.State2, City: record.City, Latitude: record.Latitude,
				Longitude: record.Longitude, TimeZone: record.TimeZone, PostalCode: record.Postcode,
			}
			s.addASNInfo(ip, location)
			return location, nil
		}
	}
	if s.countryDB != nil {
		var countryRecord mmdbCountry
		if err := s.countryDB.Lookup(ip, &countryRecord); err == nil {
			location := &GeoLocation{IP: ip.String(), Country: countryRecord.Country.ISOCode}
			s.addASNInfo(ip, location)
			return location, nil
		}
	}
	return nil, fmt.Errorf("geolocation failed: no available database could resolve %s", ip)
}

func isNonPublicIP(ip net.IP) bool {
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified()
}

func (s *GeoIPService) addASNInfo(ip net.IP, location *GeoLocation) {
	if s.asnDB == nil {
		return
	}
	var record mmdbASN
	if err := s.asnDB.Lookup(ip, &record); err == nil {
		location.ASN = record.Number
		location.ASNOrg = record.Org
	}
}

// LookupString performs lookup for a string IP address.
func (s *GeoIPService) LookupString(ipStr string) (*GeoLocation, error) {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return nil, fmt.Errorf("invalid IP address: %s", ipStr)
	}
	return s.Lookup(ip)
}

// Close closes all GeoIP databases.
func (s *GeoIPService) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := map[string]*maxminddb.Reader{
		"city_ipv4": s.cityIPv4DB, "city_ipv6": s.cityIPv6DB,
		"country": s.countryDB, "asn": s.asnDB,
	}
	s.cityIPv4DB, s.cityIPv6DB, s.countryDB, s.asnDB = nil, nil, nil, nil
	s.available = false
	s.loaded = nil
	return closeReaders(old)
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
