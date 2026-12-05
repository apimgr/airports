// Package datasource tracks runtime health for downloaded remote sources.
package datasource

import (
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// HTTPStatusError records an unsuccessful response from a remote data source.
type HTTPStatusError struct {
	StatusCode int
}

// SourceURL identifies a built-in remote source checked by the test suite.
type SourceURL struct {
	ID  string
	URL string
}

func (err HTTPStatusError) Error() string {
	return fmt.Sprintf("remote source returned HTTP %d", err.StatusCode)
}

func (err HTTPStatusError) NonRetryable() bool {
	return err.StatusCode == 404 || err.StatusCode == 410
}

var sourceStates = struct {
	sync.Mutex
	statuses map[string]string
	warned   map[string]string
}{statuses: make(map[string]string), warned: make(map[string]string)}

// RecordFailure marks the named source degraded until its next successful update.
func RecordFailure(markerDir, id string) {
	sourceStates.Lock()
	defer sourceStates.Unlock()
	if validSourceID(id) {
		sourceStates.statuses[sourceKey(markerDir, id)] = "degraded"
		writeStatus(markerDir, id, "degraded")
	}
}

// ReportHTTPStatus records gone-source state and logs 404/410 once per UTC day.
func ReportHTTPStatus(markerDir, id, sourceURL string, status int, now time.Time) bool {
	if status != 404 && status != 410 || !validSourceID(id) {
		return false
	}
	day := now.UTC().Format("2006-01-02")
	key := sourceKey(markerDir, id)
	sourceStates.Lock()
	defer sourceStates.Unlock()
	sourceStates.statuses[key] = "error"
	writeStatus(markerDir, id, "error")
	if markerDir == "" {
		if sourceStates.warned[key] == day {
			return true
		}
		sourceStates.warned[key] = day
		log.Printf("WARN Data source %s is gone: HTTP %d for %s", id, status, safeURL(sourceURL))
		return true
	}
	marker := filepath.Join(markerDir, ".source-warning-"+id)
	if contents, err := os.ReadFile(marker); err == nil && strings.TrimSpace(string(contents)) == day {
		sourceStates.warned[key] = day
		return true
	}
	sourceStates.warned[key] = day
	writeMarker(marker, day)
	log.Printf("WARN Data source %s is gone: HTTP %d for %s", id, status, safeURL(sourceURL))
	return true
}

// MarkHealthy clears a persisted failure after a complete source update.
func MarkHealthy(markerDir, id string) {
	sourceStates.Lock()
	defer sourceStates.Unlock()
	delete(sourceStates.statuses, sourceKey(markerDir, id))
	if validSourceID(id) && markerDir != "" {
		_ = os.Remove(filepath.Join(markerDir, ".source-status-"+id))
	}
}

// IsGone reports whether the source's most recent failure was HTTP 404 or 410.
func IsGone(markerDir, id string) bool {
	sourceStates.Lock()
	defer sourceStates.Unlock()
	return sourceStatus(markerDir, id) == "error"
}

// HealthStatus returns a recorded status or the supplied fallback.
func HealthStatus(markerDir, id, fallback string) string {
	sourceStates.Lock()
	defer sourceStates.Unlock()
	if status := sourceStatus(markerDir, id); status != "" {
		return status
	}
	return fallback
}

func sourceStatus(markerDir, id string) string {
	if status := sourceStates.statuses[sourceKey(markerDir, id)]; status != "" {
		return status
	}
	if !validSourceID(id) || markerDir == "" {
		return ""
	}
	contents, err := os.ReadFile(filepath.Join(markerDir, ".source-status-"+id))
	if err != nil {
		return ""
	}
	status := strings.TrimSpace(string(contents))
	if status == "error" || status == "degraded" {
		return status
	}
	return ""
}

func sourceKey(markerDir, id string) string {
	return filepath.Clean(markerDir) + "\x00" + id
}

func writeStatus(markerDir, id, status string) {
	if markerDir == "" {
		return
	}
	if err := os.MkdirAll(markerDir, 0o700); err == nil {
		_ = os.WriteFile(filepath.Join(markerDir, ".source-status-"+id), []byte(status+"\n"), 0o600)
	}
}

func writeMarker(path, value string) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
		_ = os.WriteFile(path, []byte(value+"\n"), 0o600)
	}
}

func safeURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "[invalid URL]"
	}
	if parsed.User != nil {
		parsed.User = url.UserPassword(parsed.User.Username(), "xxxxx")
	}
	query := parsed.Query()
	for key := range query {
		query.Set(key, "xxxxx")
	}
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func validSourceID(id string) bool {
	if id == "" {
		return false
	}
	for _, char := range id {
		if char < 'a' || char > 'z' {
			if (char < '0' || char > '9') && char != '_' && char != '-' {
				return false
			}
		}
	}
	return true
}
