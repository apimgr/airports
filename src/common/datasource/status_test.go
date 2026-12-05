package datasource

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHTTPGoneStatusIsPermanentAndWarnedOncePerDay(t *testing.T) {
	dir := t.TempDir()
	id := "datasource_test_gone"
	day := time.Date(2026, time.December, 4, 12, 0, 0, 0, time.UTC)
	MarkHealthy(dir, id)
	if !ReportHTTPStatus(dir, id, "https://source.example/data?token=secret", 404, day) {
		t.Fatal("ReportHTTPStatus() did not identify HTTP 404 as permanent")
	}
	if got := HealthStatus(dir, id, "ok"); got != "error" {
		t.Fatalf("HealthStatus() = %q, want error", got)
	}
	if !ReportHTTPStatus(dir, id, "https://source.example/data", 410, day) {
		t.Fatal("ReportHTTPStatus() did not identify HTTP 410 as permanent")
	}
	contents, err := os.ReadFile(filepath.Join(dir, ".source-warning-"+id))
	if err != nil || string(contents) != "2026-12-04\n" {
		t.Fatalf("warning marker = %q, %v", contents, err)
	}
	status, err := os.ReadFile(filepath.Join(dir, ".source-status-"+id))
	if err != nil || string(status) != "error\n" {
		t.Fatalf("status marker = %q, %v", status, err)
	}
	if ReportHTTPStatus(dir, id, "https://source.example/data", 500, day) {
		t.Fatal("ReportHTTPStatus() treated HTTP 500 as permanent")
	}
	nextDay := day.Add(24 * time.Hour)
	ReportHTTPStatus(dir, id, "https://source.example/data", 404, nextDay)
	contents, err = os.ReadFile(filepath.Join(dir, ".source-warning-"+id))
	if err != nil || string(contents) != "2026-12-05\n" {
		t.Fatalf("next-day warning marker = %q, %v", contents, err)
	}
}

func TestMarkHealthyClearsSourceFailure(t *testing.T) {
	id := "datasource_test_healthy"
	dir := t.TempDir()
	RecordFailure(dir, id)
	if got := HealthStatus(dir, id, "ok"); got != "degraded" {
		t.Fatalf("failure health = %q, want degraded", got)
	}
	MarkHealthy(dir, id)
	if got := HealthStatus(dir, id, "ok"); got != "ok" {
		t.Fatalf("healthy health = %q, want ok", got)
	}
}
