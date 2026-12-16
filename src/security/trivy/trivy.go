package trivy

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/apimgr/airports/src/common/datasource"
	"github.com/apimgr/airports/src/common/urlutil"
)

const layerMediaType = "application/vnd.aquasec.trivy.db.layer.v1.tar+gzip"

type Service struct {
	dir         string
	source      string
	client      *http.Client
	now         func() time.Time
	writeMarker func(string, []byte) error
}

type metadata struct {
	NextUpdate time.Time `json:"NextUpdate"`
}

type manifest struct {
	Layers []struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
	} `json:"layers"`
}

func NewService(securityDir, source string) (*Service, error) {
	if strings.TrimSpace(securityDir) == "" {
		return nil, fmt.Errorf("security directory is required")
	}
	if strings.TrimSpace(source) == "" {
		source = "ghcr.io/aquasecurity/trivy-db:2"
	}
	dir := filepath.Join(securityDir, "trivy")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Service{dir: dir, source: source, client: urlutil.NewSafeClient(5 * time.Minute), now: time.Now}, nil
}

func SourceURL() string { return "https://ghcr.io/v2/aquasecurity/trivy-db/manifests/2" }

func (s *Service) Update() (result error) {
	return s.UpdateContext(context.Background())
}

func (s *Service) UpdateContext(ctx context.Context) (result error) {
	defer func() {
		if s == nil || s.dir == "" {
			return
		}
		if result == nil {
			datasource.MarkHealthy(filepath.Dir(s.dir), "trivy_db")
		} else {
			datasource.RecordFailure(filepath.Dir(s.dir), "trivy_db")
		}
	}()
	if s == nil || s.dir == "" {
		return fmt.Errorf("trivy service is not initialized")
	}
	var old metadata
	if data, err := os.ReadFile(filepath.Join(s.dir, "metadata.json")); err == nil && json.Unmarshal(data, &old) == nil && s.now().Before(old.NextUpdate) {
		return nil
	}
	host, repository, tag, err := parseReference(s.source)
	if err != nil {
		return err
	}
	token, err := s.registryToken(ctx, host, repository, tag)
	if err != nil {
		return err
	}
	manifestURL := "https://" + host + "/v2/" + repository + "/manifests/" + url.PathEscape(tag)
	body, contentType, err := s.get(ctx, manifestURL, token, "application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json")
	if err != nil {
		return err
	}
	_ = contentType
	var image manifest
	if err := json.Unmarshal(body, &image); err != nil {
		return fmt.Errorf("decode trivy OCI manifest: %w", err)
	}
	var digest string
	for _, layer := range image.Layers {
		if layer.MediaType == layerMediaType {
			digest = layer.Digest
			break
		}
	}
	if digest == "" {
		return fmt.Errorf("trivy OCI manifest has no database layer")
	}
	layer, _, err := s.get(ctx, "https://"+host+"/v2/"+repository+"/blobs/"+digest, token, "")
	if err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp(filepath.Dir(s.dir), ".trivy-update-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	if err := extractLayer(layer, tmpDir); err != nil {
		return err
	}
	metaBytes, err := os.ReadFile(filepath.Join(tmpDir, "metadata.json"))
	if err != nil {
		return fmt.Errorf("trivy layer has no metadata.json: %w", err)
	}
	var validated metadata
	if err := json.Unmarshal(metaBytes, &validated); err != nil || validated.NextUpdate.IsZero() {
		return fmt.Errorf("trivy metadata.json is invalid")
	}
	if info, err := os.Stat(filepath.Join(tmpDir, "trivy.db")); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return fmt.Errorf("trivy layer has no valid trivy.db")
	}
	backup := fmt.Sprintf("%s.old-%d", s.dir, s.now().UnixNano())
	if err := os.Rename(s.dir, backup); err != nil {
		return fmt.Errorf("preserve previous Trivy database: %w", err)
	}
	if err := os.Rename(tmpDir, s.dir); err != nil {
		_ = os.Rename(backup, s.dir)
		return fmt.Errorf("install Trivy database: %w", err)
	}
	marker := []byte(s.now().UTC().Format(time.RFC3339) + "\n")
	markerPath := filepath.Join(s.dir, ".last_updated")
	var markerErr error
	if s.writeMarker != nil {
		markerErr = s.writeMarker(markerPath, marker)
	} else {
		markerErr = os.WriteFile(markerPath, marker, 0o600)
	}
	if markerErr != nil {
		removeErr := os.RemoveAll(s.dir)
		restoreErr := os.Rename(backup, s.dir)
		if removeErr != nil || restoreErr != nil {
			return fmt.Errorf("write Trivy freshness marker: %w (rollback failed: remove new database: %v; restore previous database: %v)", markerErr, removeErr, restoreErr)
		}
		return fmt.Errorf("write Trivy freshness marker: %w", markerErr)
	}
	if err := os.RemoveAll(backup); err != nil {
		log.Printf("trivy: unable to remove previous database directory: %v", err)
	}
	return nil
}

func (s *Service) HealthStatus(maxAge time.Duration, now time.Time) string {
	if s == nil || s.dir == "" || maxAge <= 0 {
		return "error"
	}
	for _, name := range []string{"trivy.db", "metadata.json"} {
		if _, err := os.Stat(filepath.Join(s.dir, name)); err != nil {
			return "error"
		}
	}
	if status := datasource.HealthStatus(filepath.Dir(s.dir), "trivy_db", ""); status != "" {
		return "degraded"
	}
	marker, err := os.ReadFile(filepath.Join(s.dir, ".last_updated"))
	if err != nil {
		return "degraded"
	}
	updated, err := time.Parse(time.RFC3339, strings.TrimSpace(string(marker)))
	if err != nil || now.Before(updated) || now.Sub(updated) > maxAge {
		return "degraded"
	}
	return "ok"
}

func parseReference(source string) (host, repository, tag string, err error) {
	parts := strings.SplitN(source, "/", 2)
	if len(parts) != 2 || parts[0] == "" {
		return "", "", "", fmt.Errorf("invalid Trivy OCI source")
	}
	host = parts[0]
	repoTag := strings.SplitN(parts[1], "@", 2)[0]
	lastSlash := strings.LastIndex(repoTag, "/")
	colon := strings.LastIndex(repoTag, ":")
	if colon > lastSlash {
		tag = repoTag[colon+1:]
		repository = repoTag[:colon]
	} else {
		repository = repoTag
		tag = "latest"
	}
	if repository == "" || tag == "" {
		return "", "", "", fmt.Errorf("invalid Trivy OCI source")
	}
	return host, repository, tag, nil
}

func (s *Service) registryToken(ctx context.Context, host, repository, tag string) (string, error) {
	manifestURL := "https://" + host + "/v2/" + repository + "/manifests/" + url.PathEscape(tag)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("Accept", "application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json")
	response, err := s.client.Do(request)
	if err != nil {
		return "", fmt.Errorf("request Trivy registry authentication challenge: %w", err)
	}
	_ = response.Body.Close()
	if response.StatusCode == http.StatusOK {
		return "", nil
	}
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone {
		datasource.ReportHTTPStatus(filepath.Dir(s.dir), "trivy_db", manifestURL, response.StatusCode, s.now())
		return "", datasource.HTTPStatusError{StatusCode: response.StatusCode}
	}
	if response.StatusCode != http.StatusUnauthorized {
		return "", fmt.Errorf("trivy registry returned HTTP %d while requesting authentication challenge", response.StatusCode)
	}
	challenge, ok := bearerChallenge(response.Header.Values("WWW-Authenticate"))
	if !ok {
		return "", fmt.Errorf("trivy registry returned no supported bearer authentication challenge")
	}
	realm, err := url.Parse(challenge["realm"])
	if err != nil || realm.Scheme != "https" || realm.Host == "" {
		return "", fmt.Errorf("trivy registry returned an invalid bearer token realm")
	}
	query := realm.Query()
	if service := challenge["service"]; service != "" {
		query.Set("service", service)
	}
	scope := challenge["scope"]
	if scope == "" {
		scope = "repository:" + repository + ":pull"
	}
	query.Set("scope", scope)
	realm.RawQuery = query.Encode()
	data, _, err := s.get(ctx, realm.String(), "", "application/json")
	if err != nil {
		return "", err
	}
	var tokenResponse struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(data, &tokenResponse); err != nil {
		return "", fmt.Errorf("decode registry token response: %w", err)
	}
	if tokenResponse.Token == "" {
		tokenResponse.Token = tokenResponse.AccessToken
	}
	if tokenResponse.Token == "" {
		return "", fmt.Errorf("registry returned an empty access token")
	}
	return tokenResponse.Token, nil
}

func bearerChallenge(headers []string) (map[string]string, bool) {
	for _, header := range headers {
		scheme, parameters, ok := strings.Cut(strings.TrimSpace(header), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") {
			continue
		}
		values := make(map[string]string)
		for _, parameter := range splitAuthParameters(parameters) {
			key, value, ok := strings.Cut(strings.TrimSpace(parameter), "=")
			if !ok {
				continue
			}
			value = strings.TrimSpace(value)
			if strings.HasPrefix(value, `"`) {
				unquoted, err := strconv.Unquote(value)
				if err != nil {
					continue
				}
				value = unquoted
			}
			values[strings.ToLower(strings.TrimSpace(key))] = value
		}
		if values["realm"] != "" {
			return values, true
		}
	}
	return nil, false
}

func splitAuthParameters(parameters string) []string {
	var parts []string
	start := 0
	quoted := false
	escaped := false
	for index := 0; index < len(parameters); index++ {
		switch character := parameters[index]; {
		case escaped:
			escaped = false
		case quoted && character == '\\':
			escaped = true
		case character == '"':
			quoted = !quoted
		case character == ',' && !quoted:
			parts = append(parts, parameters[start:index])
			start = index + 1
		}
	}
	return append(parts, parameters[start:])
}

func (s *Service) get(ctx context.Context, endpoint, token, accept string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("request Trivy registry: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
			datasource.ReportHTTPStatus(filepath.Dir(s.dir), "trivy_db", endpoint, resp.StatusCode, s.now())
			return nil, "", datasource.HTTPStatusError{StatusCode: resp.StatusCode}
		}
		return nil, "", fmt.Errorf("trivy registry returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (1<<30)+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > 1<<30 {
		return nil, "", fmt.Errorf("trivy registry response exceeds 1 GiB")
	}
	return data, resp.Header.Get("Content-Type"), nil
}

func extractLayer(data []byte, dir string) error {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("open Trivy database layer: %w", err)
	}
	defer func() { _ = gz.Close() }()
	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if header.Typeflag != tar.TypeReg || (header.Name != "trivy.db" && header.Name != "metadata.json") || header.Size < 0 || header.Size > 1<<30 {
			continue
		}
		path := filepath.Join(dir, header.Name)
		out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, copyErr := io.CopyN(out, reader, header.Size)
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}
