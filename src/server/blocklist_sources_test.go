package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apimgr/airports/src/config"
)

func TestLoadConfiguredHostsBlocklistProtectsLocalAddresses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.txt")
	contents := "203.0.113.7 bad.example.com alt.example.com\n127.0.0.1 localhost\n"
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewBlockStore(nil)
	if err := store.LoadConfiguredBlocklist(path, "test_hosts", "ip", "hosts"); err != nil {
		t.Fatal(err)
	}
	if blocked, _ := store.IsBlocked("203.0.113.7"); !blocked {
		t.Fatal("hosts address should be loaded")
	}
	if blocked, _ := store.IsBlocked("127.0.0.1"); blocked {
		t.Fatal("loopback must never be blocked")
	}
}

func TestLoadConfiguredDomainBlocklistNormalizesAndMatchesWildcards(t *testing.T) {
	path := filepath.Join(t.TempDir(), "domains.txt")
	contents := "*.example.com\n*.com\nBÜCHER.example.\n"
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewBlockStore(nil)
	if err := store.LoadConfiguredBlocklist(path, "test_domains", "domain", "auto"); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"https://api.example.com:443/path", "xn--bcher-kva.example"} {
		if blocked, _ := store.IsDomainBlocked(value); !blocked {
			t.Errorf("expected %q to match", value)
		}
	}
	for _, value := range []string{"https://example.com", "https://a.com"} {
		if blocked, _ := store.IsDomainBlocked(value); blocked {
			t.Errorf("unexpected match for %q", value)
		}
	}
}

func TestBlocklistMiddlewareChecksOriginAndHonorsDisabledSetting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "domains.txt")
	if err := os.WriteFile(path, []byte("blocked.example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewBlockStore(nil)
	if err := store.LoadConfiguredBlocklist(path, "test_domains", "domain", "plain"); err != nil {
		t.Fatal(err)
	}
	nextCalled := false
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { nextCalled = true })
	request := httptest.NewRequest(http.MethodPost, "/submit", nil)
	request.Header.Set("Origin", "https://blocked.example")
	recorder := httptest.NewRecorder()
	BlocklistMiddleware(store)(next).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden || nextCalled {
		t.Fatalf("blocked origin: status=%d nextCalled=%t", recorder.Code, nextCalled)
	}
	store.ConfigureBlocklists(config.BlocklistsConfig{Enabled: false})
	nextCalled = false
	request = httptest.NewRequest(http.MethodPost, "/submit", nil)
	request.Header.Set("Origin", "https://blocked.example")
	recorder = httptest.NewRecorder()
	BlocklistMiddleware(store)(next).ServeHTTP(recorder, request)
	if !nextCalled {
		t.Fatal("disabled blocklists must not reject domain targets")
	}
}

func TestRequestBlocklistTargetsPreservesJSONBody(t *testing.T) {
	body := `{"url":"https://destination.example/path","email":"person@sender.example"}`
	request := httptest.NewRequest(http.MethodPost, "/submit", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	targets := requestBlocklistTargets(request)
	if !slices.Contains(targets, "https://destination.example/path") || !slices.Contains(targets, "sender.example") {
		t.Fatalf("missing JSON URL or email target: %v", targets)
	}
	data, err := io.ReadAll(request.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != body {
		t.Fatalf("request body changed: %q", data)
	}
}

func TestRequestBlocklistTargetsSkipsEmptyJSONBody(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/submit", nil)
	request.Header.Set("Content-Type", "application/json")
	if targets := requestBlocklistTargets(request); len(targets) != 0 {
		t.Fatalf("empty request should have no targets: %v", targets)
	}
}

func TestBlocklistMarkerFailureKeepsLastGoodCopy(t *testing.T) {
	securityDir := t.TempDir()
	blocklistDir := filepath.Join(securityDir, "blocklists")
	if err := os.MkdirAll(blocklistDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const id = "test_source"
	path := filepath.Join(blocklistDir, id+".txt")
	if err := os.WriteFile(path, []byte("203.0.113.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewBlockStore(nil)
	if err := store.LoadConfiguredBlocklist(path, id, "ip", "plain"); err != nil {
		t.Fatal(err)
	}
	markerPath := filepath.Join(blocklistDir, id+".last_updated")
	if err := os.Mkdir(markerPath, 0o700); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("198.51.100.9\n"))
	}))
	defer upstream.Close()

	err := updateBlocklistSource(context.Background(), store, securityDir, id, "ip", "plain", upstream.URL, true)
	if err == nil {
		t.Fatal("expected the invalid freshness marker destination to fail the update")
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil || string(data) != "203.0.113.7\n" {
		t.Fatalf("last-good file = %q, err = %v", data, readErr)
	}
	if blocked, _ := store.IsBlocked("203.0.113.7"); !blocked {
		t.Fatal("last-good in-memory entries were not retained")
	}
	if blocked, _ := store.IsBlocked("198.51.100.9"); blocked {
		t.Fatal("failed update entries became active")
	}
}
