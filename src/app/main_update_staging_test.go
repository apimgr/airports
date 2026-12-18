package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/apimgr/airports/src/config"
	"github.com/apimgr/airports/src/svcmgr"
)

func TestStageReleaseBinaryVerifiesAndPublishesArtifacts(t *testing.T) {
	binary := []byte("verified staged update")
	digest := sha256.Sum256(binary)
	assetName := fmt.Sprintf("%s-%s-%s", ProjectName, runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		assetName += ".exe"
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/checksums":
			_, _ = fmt.Fprintf(w, "%s  %s\n", hex.EncodeToString(digest[:]), assetName)
		case "/binary":
			_, _ = w.Write(binary)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	dataDir := t.TempDir()
	release := &releaseInfo{TagName: "V2.4.0", Assets: []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	}{
		{Name: assetName, BrowserDownloadURL: server.URL + "/binary"},
		{Name: "SHA256SUMS", BrowserDownloadURL: server.URL + "/checksums"},
	}}
	if err := stageReleaseBinary(server.Client(), release, dataDir); err != nil {
		t.Fatalf("stageReleaseBinary: %v", err)
	}

	stageDir := filepath.Join(dataDir, "update")
	for name, want := range map[string]string{
		ProjectName + ".new":              string(binary),
		ProjectName + ".sha256":           hex.EncodeToString(digest[:]) + "\n",
		ProjectName + ".new.version":      "2.4.0\n",
		ProjectName + ".previous_version": Version + "\n",
	} {
		got, err := os.ReadFile(filepath.Join(stageDir, name))
		if err != nil {
			t.Fatalf("read staged %s: %v", name, err)
		}
		if string(got) != want {
			t.Errorf("staged %s = %q, want %q", name, got, want)
		}
	}
	if info, err := os.Stat(stageDir); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("staging directory permissions = %v, error = %v; want 0700", info, err)
	}
}

func TestStageReleaseBinaryRejectsMissingAndInvalidChecksums(t *testing.T) {
	dataDir := t.TempDir()
	if err := stageReleaseBinary(http.DefaultClient, &releaseInfo{}, dataDir); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing assets error = %v, want missing asset error", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/checksums" {
			_, _ = fmt.Fprintln(w, "not-a-digest")
			return
		}
		_, _ = w.Write([]byte("binary"))
	}))
	defer server.Close()
	assetName := fmt.Sprintf("%s-%s-%s", ProjectName, runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		assetName += ".exe"
	}
	release := &releaseInfo{TagName: "v2.4.0", Assets: []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	}{
		{Name: assetName, BrowserDownloadURL: server.URL + "/binary"},
		{Name: "SHA256SUMS", BrowserDownloadURL: server.URL + "/checksums"},
	}}
	if err := stageReleaseBinary(server.Client(), release, dataDir); err == nil || !strings.Contains(err.Error(), "no valid digest") {
		t.Fatalf("invalid checksum error = %v, want invalid digest error", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "update")); !os.IsNotExist(err) {
		t.Fatalf("invalid release created staging artifacts: stat error = %v", err)
	}
}

func TestStageReleaseBinaryRejectsHTTPAndChecksumFailures(t *testing.T) {
	binary := []byte("release binary")
	digest := sha256.Sum256(binary)
	assetName := fmt.Sprintf("%s-%s-%s", ProjectName, runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		assetName += ".exe"
	}
	for _, test := range []struct {
		name       string
		checksum   int
		binaryCode int
		checksumOK bool
		want       string
	}{
		{"checksum endpoint status", http.StatusServiceUnavailable, http.StatusOK, true, "SHA256SUMS: HTTP 503"},
		{"binary endpoint status", http.StatusOK, http.StatusServiceUnavailable, true, "binary: HTTP 503"},
		{"checksum mismatch", http.StatusOK, http.StatusOK, false, "checksum mismatch"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/checksums" {
					if test.checksum != http.StatusOK {
						w.WriteHeader(test.checksum)
						return
					}
					if !test.checksumOK {
						_, _ = fmt.Fprintf(w, "%s  %s\n", strings.Repeat("0", sha256.Size*2), assetName)
						return
					}
					_, _ = fmt.Fprintf(w, "%s  %s\n", hex.EncodeToString(digest[:]), assetName)
					return
				}
				if test.binaryCode != http.StatusOK {
					w.WriteHeader(test.binaryCode)
					return
				}
				_, _ = w.Write(binary)
			}))
			defer server.Close()
			release := &releaseInfo{TagName: "v2.4.0", Assets: []struct {
				Name               string `json:"name"`
				BrowserDownloadURL string `json:"browser_download_url"`
			}{
				{Name: assetName, BrowserDownloadURL: server.URL + "/binary"},
				{Name: "SHA256SUMS", BrowserDownloadURL: server.URL + "/checksums"},
			}}
			if err := stageReleaseBinary(server.Client(), release, t.TempDir()); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("stageReleaseBinary error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestFetchOfficialReleaseDigestRejectsUntrustedRedirects(t *testing.T) {
	var destinationRequests int
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		destinationRequests++
		_, _ = fmt.Fprintln(w, "unexpected checksum response")
	}))
	defer destination.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		http.Redirect(w, request, destination.URL+"/checksums", http.StatusFound)
	}))
	defer origin.Close()
	previousEndpoint := officialReleaseChecksumURL
	officialReleaseChecksumURL = func(string) string { return origin.URL + "/checksums" }
	t.Cleanup(func() { officialReleaseChecksumURL = previousEndpoint })
	if _, err := fetchOfficialReleaseDigest("2.4.0", "airports-linux-amd64"); err == nil || !strings.Contains(err.Error(), "untrusted official checksum redirect") {
		t.Fatalf("fetchOfficialReleaseDigest error = %v, want untrusted redirect rejection", err)
	}
	if destinationRequests != 0 {
		t.Fatalf("untrusted redirect destination was contacted %d times", destinationRequests)
	}
}

func TestOfficialReleaseRedirectHostAllowlist(t *testing.T) {
	for _, test := range []struct {
		endpoint string
		want     bool
	}{
		{"https://github.com/apimgr/airports/releases/download/v1/SHA256SUMS", true},
		{"https://release-assets.githubusercontent.com/object", true},
		{"https://objects.githubusercontent.com/object", true},
		{"https://127.0.0.1/object", false},
		{"https://[::1]/object", false},
		{"https://attacker.example/object", false},
		{"http://github.com/object", false},
		{"https://user@github.com/object", false},
	} {
		parsed, err := url.Parse(test.endpoint)
		if err != nil {
			t.Fatal(err)
		}
		if got := isOfficialReleaseHost(parsed); got != test.want {
			t.Errorf("isOfficialReleaseHost(%q) = %t, want %t", test.endpoint, got, test.want)
		}
	}
}

func TestStagedUpdateHelpers(t *testing.T) {
	tests := []struct {
		candidate string
		current   string
		want      bool
	}{
		{"v2.0.0", "1.9.9", true},
		{"1.0.0", "v1.0.0", false},
		{"devel", "devel", false},
		{"devel-next", "devel", false},
		{"V2.0.0", "1.9.9", true},
		{"v2.0.0-beta", "v1.9.9-beta", true},
		{"20260101000000-beta", "20251231000000-beta", true},
		{"", "devel", false},
	}
	for _, test := range tests {
		if got := isNewerUpdateVersion(test.candidate, test.current); got != test.want {
			t.Errorf("isNewerUpdateVersion(%q, %q) = %v, want %v", test.candidate, test.current, got, test.want)
		}
	}
	if got := firstError(nil, fmt.Errorf("first"), fmt.Errorf("second")); got == nil || got.Error() != "first" {
		t.Errorf("firstError = %v, want first error", got)
	}
	if got := firstError(nil, nil); got != nil {
		t.Errorf("firstError with no errors = %v, want nil", got)
	}
	for manager, want := range map[svcmgr.ServiceType]string{
		svcmgr.ServiceOpenRC:   "rc-service " + ProjectName + " restart",
		svcmgr.ServiceSysVinit: "service " + ProjectName + " restart",
		svcmgr.ServiceBSDRC:    "service " + ProjectName + " restart",
		svcmgr.ServiceSystemd:  ProjectName + " --service restart",
	} {
		if got := stagedUpdateRestartCommand(manager); got != want {
			t.Errorf("stagedUpdateRestartCommand(%v) = %q, want %q", manager, got, want)
		}
	}
}

func TestMarkUpdateCandidateReadyRecordsSuccessfulReadiness(t *testing.T) {
	dataDir := t.TempDir()
	stageDir := filepath.Join(dataDir, "update")
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, ProjectName+".previous_version"), []byte("1.2.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	previousVersion := Version
	Version = "2.0.0"
	t.Cleanup(func() { Version = previousVersion })
	t.Setenv("AIRPORTS_UPDATE_ATTEMPT", Version)
	if err := markUpdateCandidateReady(dataDir); err != nil {
		t.Fatalf("markUpdateCandidateReady: %v", err)
	}
	for path, want := range map[string]string{
		filepath.Join(stageDir, "2.0.0.ready"): "2.0.0\n",
	} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Errorf("marker %s = %q, error %v; want %q", path, got, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir, "update_installed")); !os.IsNotExist(err) {
		t.Fatalf("candidate readiness reported installation before finalization: %v", err)
	}
}

func TestMarkUpdateCandidateReadyIgnoresUnmatchedAttempt(t *testing.T) {
	dataDir := t.TempDir()
	previousVersion := Version
	Version = "2.0.0"
	t.Cleanup(func() { Version = previousVersion })
	t.Setenv("AIRPORTS_UPDATE_ATTEMPT", "1.9.0")
	if err := markUpdateCandidateReady(dataDir); err != nil {
		t.Fatalf("markUpdateCandidateReady: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "update")); !os.IsNotExist(err) {
		t.Fatalf("unmatched attempt created update state: %v", err)
	}
}

func TestApplyStagedUpdateRejectsIneligibleAndCorruptUpdates(t *testing.T) {
	previousVersion := Version
	Version = "1.0.0"
	t.Cleanup(func() { Version = previousVersion })
	checksumServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "%s  %s\n", strings.Repeat("0", sha256.Size*2), updateAssetName())
	}))
	defer checksumServer.Close()
	previousEndpoint := officialReleaseChecksumURL
	officialReleaseChecksumURL = func(string) string { return checksumServer.URL + "/SHA256SUMS" }
	t.Cleanup(func() { officialReleaseChecksumURL = previousEndpoint })
	dataDir := t.TempDir()
	if failure := applyStagedUpdate(dataDir, false); failure != nil {
		t.Fatalf("unprivileged staged update = %+v, want no action", failure)
	}
	stageDir := filepath.Join(dataDir, "update")
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, ProjectName+".new"), []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, ProjectName+".new.version"), []byte("99.0.0"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, ProjectName+".previous_version"), []byte("1.0.0"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, ProjectName+".sha256"), []byte(strings.Repeat("0", sha256.Size*2)), 0o600); err != nil {
		t.Fatal(err)
	}
	failure := applyStagedUpdate(dataDir, false)
	if failure == nil || !strings.Contains(failure.cause.Error(), "does not match the official release") {
		t.Fatalf("corrupt staged update = %+v, want checksum failure", failure)
	}
	if _, err := os.Stat(stageDir); !os.IsNotExist(err) {
		t.Errorf("corrupt staging directory remains: stat error = %v", err)
	}
}

func TestApplyStagedUpdateCleansIncompleteAndCurrentVersion(t *testing.T) {
	for _, test := range []struct {
		name    string
		version string
	}{
		{name: "incomplete metadata", version: "2.0.0"},
		{name: "already current", version: Version},
	} {
		t.Run(test.name, func(t *testing.T) {
			dataDir := t.TempDir()
			stageDir := filepath.Join(dataDir, "update")
			if err := os.MkdirAll(stageDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stageDir, ProjectName+".new"), []byte("staged"), 0o600); err != nil {
				t.Fatal(err)
			}
			_ = os.WriteFile(filepath.Join(stageDir, ProjectName+".new.version"), []byte(test.version), 0o600)
			if test.name == "already current" {
				_ = os.WriteFile(filepath.Join(stageDir, ProjectName+".previous_version"), []byte("1.0.0"), 0o600)
				_ = os.WriteFile(filepath.Join(stageDir, ProjectName+".sha256"), []byte(strings.Repeat("0", sha256.Size*2)), 0o600)
			}
			failure := applyStagedUpdate(dataDir, false)
			if test.name == "incomplete metadata" && (failure == nil || !strings.Contains(failure.cause.Error(), "metadata is incomplete")) {
				t.Fatalf("incomplete metadata failure = %+v", failure)
			}
			if test.name == "already current" && failure != nil {
				t.Fatalf("current version update failure = %+v, want no-op", failure)
			}
			if _, err := os.Stat(stageDir); !os.IsNotExist(err) {
				t.Errorf("staging directory remains after %s: %v", test.name, err)
			}
		})
	}
}

func TestReportStagedUpdateRemovesCompletionMarker(t *testing.T) {
	dataDir, logsDir, configDir := t.TempDir(), t.TempDir(), t.TempDir()
	marker := filepath.Join(dataDir, "update_installed")
	if err := os.WriteFile(marker, []byte("1.0.0\n"+Version+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultApplicationConfig()
	reportStagedUpdate(dataDir, logsDir, configDir, cfg, nil)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("completion marker remains after reporting: %v", err)
	}
	if err := os.WriteFile(marker, []byte("1.0.0\nstale-version\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reportStagedUpdate(dataDir, logsDir, configDir, cfg, nil)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("stale completion marker remains after reporting: %v", err)
	}
	reportStagedUpdate(dataDir, logsDir, configDir, cfg, &stagedUpdateFailure{version: "2.0.0", cause: errors.New("verification failed")})
}
