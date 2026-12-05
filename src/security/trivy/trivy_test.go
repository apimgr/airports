package trivy

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseReference(t *testing.T) {
	host, repository, tag, err := parseReference("ghcr.io/aquasecurity/trivy-db:2")
	if err != nil {
		t.Fatal(err)
	}
	if host != "ghcr.io" || repository != "aquasecurity/trivy-db" || tag != "2" {
		t.Fatalf("unexpected reference parts: %q %q %q", host, repository, tag)
	}
}

func TestUpdatePullsOCIImageAndKeepsLastGoodDB(t *testing.T) {
	nextUpdate := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	layer := makeDatabaseLayer(t, nextUpdate, []byte("first database"))
	var requests int
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch r.URL.Path {
		case "/auth-token":
			if r.URL.Query().Get("service") != "test-registry" || r.URL.Query().Get("scope") != "repository:owner/db:pull" {
				t.Errorf("unexpected token query: %v", r.URL.Query())
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "test-token"})
		case "/v2/owner/db/manifests/2":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				w.Header().Set("WWW-Authenticate", fmt.Sprintf("Bearer realm=%q,service=%q,scope=%q", server.URL+"/auth-token", "test-registry", "repository:owner/db:pull"))
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			_ = json.NewEncoder(w).Encode(manifest{Layers: []struct {
				MediaType string `json:"mediaType"`
				Digest    string `json:"digest"`
			}{{MediaType: layerMediaType, Digest: "sha256:test"}}})
		case "/v2/owner/db/blobs/sha256:test":
			_, _ = w.Write(layer)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	host := strings.TrimPrefix(server.URL, "https://")
	service, err := NewService(t.TempDir(), host+"/owner/db:2")
	if err != nil {
		t.Fatal(err)
	}
	service.client = server.Client()
	if err := service.Update(); err != nil {
		t.Fatalf("first update: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(service.dir, "trivy.db")); err != nil || string(got) != "first database" {
		t.Fatalf("installed database = %q, err = %v", got, err)
	}
	if status := service.HealthStatus(72*time.Hour, time.Now()); status != "ok" {
		t.Fatalf("health after update = %q", status)
	}

	if err := os.WriteFile(filepath.Join(service.dir, "metadata.json"), []byte(`{"NextUpdate":"2000-01-01T00:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	layer = makeDatabaseLayer(t, nextUpdate.Add(time.Hour), []byte("replacement database"))
	service.writeMarker = func(string, []byte) error { return fmt.Errorf("simulated marker write failure") }
	if err := service.Update(); err == nil || !strings.Contains(err.Error(), "freshness marker") {
		t.Fatalf("marker failure update error = %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(service.dir, "trivy.db")); err != nil || string(got) != "first database" {
		t.Fatalf("marker failure changed last-known database: %q, err = %v", got, err)
	}
	service.writeMarker = nil
	if err := service.Update(); err != nil {
		t.Fatalf("fresh database update: %v", err)
	}
	if requests != 12 {
		t.Fatalf("expected marker rollback and successful refresh requests, got %d", requests)
	}
	if err := service.Update(); err != nil {
		t.Fatalf("future database update: %v", err)
	}
	if requests != 12 {
		t.Fatalf("future NextUpdate should skip network; requests = %d", requests)
	}

	if err := os.WriteFile(filepath.Join(service.dir, "metadata.json"), []byte(`{"NextUpdate":"2000-01-01T00:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	layer = []byte("invalid gzip")
	if err := service.Update(); err == nil {
		t.Fatal("expected invalid database layer to fail")
	}
	if got, err := os.ReadFile(filepath.Join(service.dir, "trivy.db")); err != nil || string(got) != "replacement database" {
		t.Fatalf("failed update changed last-known database: %q, err = %v", got, err)
	}
}

func makeDatabaseLayer(t *testing.T, nextUpdate time.Time, database []byte) []byte {
	t.Helper()
	var output bytes.Buffer
	compressed := gzip.NewWriter(&output)
	archive := tar.NewWriter(compressed)
	files := map[string][]byte{
		"trivy.db":      database,
		"metadata.json": []byte(fmt.Sprintf(`{"NextUpdate":%q}`, nextUpdate.Format(time.RFC3339))),
	}
	for name, contents := range files {
		if err := archive.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(contents)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := archive.Write(contents); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}
