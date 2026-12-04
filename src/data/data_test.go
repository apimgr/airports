package data

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestReadFile_Existing(t *testing.T) {
	got, err := ReadFile("airports.json")
	if err != nil {
		t.Fatalf("ReadFile(airports.json): unexpected error: %v", err)
	}
	if len(got) == 0 {
		t.Fatal("ReadFile(airports.json) returned empty data")
	}
	if !json.Valid(got) {
		t.Error("ReadFile(airports.json) did not return valid JSON")
	}
}

func TestReadFile_Missing(t *testing.T) {
	_, err := ReadFile("does-not-exist.json")
	if err == nil {
		t.Fatal("ReadFile(does-not-exist.json): expected error, got nil")
	}
}

func TestReadFile_EmptyName(t *testing.T) {
	_, err := ReadFile("")
	if err == nil {
		t.Fatal("ReadFile(\"\"): expected error, got nil")
	}
}

func TestReadFile_PathTraversalRejected(t *testing.T) {
	// embed.FS rejects paths that escape the embedded root.
	_, err := ReadFile("../data.go")
	if err == nil {
		t.Fatal("ReadFile with a traversal path: expected error, got nil")
	}
}

func TestEmbeddedDataDirect(t *testing.T) {
	entries, err := EmbeddedData.ReadDir(".")
	if err != nil {
		t.Fatalf("EmbeddedData.ReadDir: unexpected error: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("EmbeddedData.ReadDir(\".\") returned no entries")
	}

	found := false
	for _, e := range entries {
		if e.Name() == "airports.json" {
			found = true
			break
		}
	}
	if !found {
		t.Error("airports.json not present in EmbeddedData")
	}
}

func TestAirportDatasetHasCurrentProvenance(t *testing.T) {
	type transformation struct {
		Records           int    `json:"records"`
		TimezoneRecords   int    `json:"timezone_records"`
		AirportJSONSHA256 string `json:"airport_json_sha256"`
		PublicIDMapping   struct {
			Version string `json:"mapping_version"`
			Epoch   string `json:"mapping_epoch"`
		} `json:"public_id_mapping"`
	}
	var provenance struct {
		AirportSource struct {
			Version     string `json:"version"`
			RetrievedAt string `json:"retrieved_at"`
		} `json:"airport_source"`
		TimezoneSource struct {
			Version     string `json:"version"`
			RetrievedAt string `json:"retrieved_at"`
		} `json:"timezone_source"`
		Transformation transformation `json:"transformation"`
	}
	provenanceJSON, err := EmbeddedData.ReadFile("airports.provenance.json")
	if err != nil {
		t.Fatalf("read airport provenance: %v", err)
	}
	if err := json.Unmarshal(provenanceJSON, &provenance); err != nil {
		t.Fatalf("decode airport provenance: %v", err)
	}
	if provenance.AirportSource.Version == "" || provenance.AirportSource.RetrievedAt == "" || provenance.TimezoneSource.Version == "" || provenance.TimezoneSource.RetrievedAt == "" {
		t.Fatal("airport provenance is missing a source version or retrieval date")
	}
	digest := sha256.Sum256(AirportsJSON)
	if got := hex.EncodeToString(digest[:]); got != provenance.Transformation.AirportJSONSHA256 {
		t.Fatalf("embedded airport data SHA-256 = %s, provenance records %s", got, provenance.Transformation.AirportJSONSHA256)
	}
	type record struct {
		ID       string `json:"id"`
		SourceID int64  `json:"source_id"`
		Type     string `json:"type"`
		TZ       string `json:"tz"`
		Source   string `json:"source"`
	}
	var records map[string]record
	if err := json.Unmarshal(AirportsJSON, &records); err != nil {
		t.Fatalf("decode embedded airport data: %v", err)
	}
	if len(records) != 48069 {
		t.Fatalf("embedded airport count = %d, want 48069 for the pinned snapshot", len(records))
	}
	if provenance.Transformation.Records != len(records) {
		t.Fatalf("provenance record count = %d, want %d", provenance.Transformation.Records, len(records))
	}
	timezoneRecords := 0
	publicIDs := make(map[string]struct{}, len(records))
	sourceIDs := make(map[int64]struct{}, len(records))
	for ident, airport := range records {
		parsedID, err := uuid.Parse(airport.ID)
		if err != nil || parsedID.Version() != uuid.Version(7) || parsedID.Variant() != uuid.RFC4122 {
			t.Errorf("%s has invalid public UUIDv7 %q", ident, airport.ID)
		}
		if _, exists := publicIDs[airport.ID]; exists {
			t.Errorf("%s has duplicate public ID %q", ident, airport.ID)
		}
		publicIDs[airport.ID] = struct{}{}
		if airport.SourceID <= 0 {
			t.Errorf("%s has invalid internal source ID %d", ident, airport.SourceID)
		}
		if _, exists := sourceIDs[airport.SourceID]; exists {
			t.Errorf("%s has duplicate internal source ID %d", ident, airport.SourceID)
		}
		sourceIDs[airport.SourceID] = struct{}{}
		mappingEpoch, err := time.Parse(time.RFC3339, provenance.Transformation.PublicIDMapping.Epoch)
		if err != nil {
			t.Fatalf("parse public ID mapping epoch: %v", err)
		}
		idDigest := sha256.Sum256([]byte(provenance.Transformation.PublicIDMapping.Version + ":" + strconv.FormatInt(airport.SourceID, 10)))
		expectedID := make([]byte, 16)
		timestamp := mappingEpoch.UnixMilli()
		for index := 5; index >= 0; index-- {
			expectedID[index] = byte(timestamp)
			timestamp >>= 8
		}
		expectedID[6] = 0x70 | (idDigest[0] & 0x0f)
		expectedID[7] = idDigest[1]
		expectedID[8] = 0x80 | (idDigest[2] & 0x3f)
		copy(expectedID[9:], idDigest[3:10])
		if string(expectedID) != string(parsedID[:]) {
			t.Errorf("%s public ID %q does not match the provenance mapping", ident, airport.ID)
		}
		if airport.Type != "small_airport" && airport.Type != "medium_airport" && airport.Type != "large_airport" {
			t.Errorf("%s has excluded airport type %q", ident, airport.Type)
		}
		if airport.Source != "OurAirports" && airport.Source != "OurAirports; mwgg/Airports (timezone)" {
			t.Errorf("%s has invalid provenance source %q", ident, airport.Source)
		}
		if airport.TZ == "" && strings.Contains(airport.Source, "mwgg/Airports") {
			t.Errorf("%s names a timezone source but has no timezone value", ident)
		}
		if airport.TZ != "" && !strings.Contains(airport.Source, "mwgg/Airports") {
			t.Errorf("%s has a timezone without naming its source", ident)
		}
		if airport.TZ != "" {
			timezoneRecords++
		}
	}
	if provenance.Transformation.PublicIDMapping.Version == "" || provenance.Transformation.PublicIDMapping.Epoch == "" {
		t.Fatal("airport provenance is missing the stable public ID mapping version or epoch")
	}
	if provenance.Transformation.TimezoneRecords != timezoneRecords {
		t.Fatalf("provenance timezone record count = %d, want %d", provenance.Transformation.TimezoneRecords, timezoneRecords)
	}
}
