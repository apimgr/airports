package logging

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateLokiURL(t *testing.T) {
	for _, test := range []struct {
		url   string
		valid bool
	}{
		{"https://logs.example/loki/api/v1/push", true},
		{"http://127.0.0.1:3100/loki/api/v1/push", true},
		{"http://logs.example/loki/api/v1/push", true},
		{"https://logs.example/loki/api/v1/query", false},
		{"https://user:pass@logs.example/loki/api/v1/push", false},
	} {
		err := validateLokiURL(test.url)
		if (err == nil) != test.valid {
			t.Errorf("validateLokiURL(%q) error = %v", test.url, err)
		}
	}
}

func TestPinLokiClientRejectsPublicHTTPHost(t *testing.T) {
	if _, err := pinLokiClient(nil, "http://8.8.8.8/loki/api/v1/push"); err == nil {
		t.Fatal("pinLokiClient() accepted HTTP for a public host")
	}
}

func TestPinLokiClientAllowsPrivateHTTPSHost(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()
	if _, err := pinLokiClient(server.Client(), server.URL+"/loki/api/v1/push"); err != nil {
		t.Fatalf("pinLokiClient() rejected private HTTPS destination: %v", err)
	}
}

func TestSSLConfigPathRejectsSymlinks(t *testing.T) {
	configDir := t.TempDir()
	sslDir := filepath.Join(configDir, "ssl")
	if err := os.Mkdir(sslDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(configDir, "outside.key")
	if err := os.WriteFile(outside, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(sslDir, "client.key")); err != nil {
		t.Skipf("symlink creation is unavailable: %v", err)
	}
	if _, err := sslConfigPath(configDir, "client.key"); err == nil {
		t.Fatal("sslConfigPath() accepted a symlink to a file outside config_dir/ssl")
	}
}

func TestRemoteDeliveryCloseDrainsQueuedEvents(t *testing.T) {
	var got int
	sink := newRemoteSink(4, func(_ context.Context, events []RemoteEvent) error {
		got += len(events)
		return nil
	})
	shutdownCtx, shutdownCancel := context.WithCancel(context.Background())
	defer shutdownCancel()
	delivery := &RemoteDelivery{loki: sink, stop: make(chan struct{}), shutdownCtx: shutdownCtx, shutdownCancel: shutdownCancel}
	delivery.workers.Add(1)
	go delivery.run(sink)
	delivery.Enqueue("server", "info", "queued", time.Now())
	delivery.Close()
	if got != 1 {
		t.Fatalf("delivered event count = %d, want 1", got)
	}
}

func TestRemoteDeliveryCloseStopsAfterFlushDeadline(t *testing.T) {
	shutdownCtx, shutdownCancel := context.WithCancel(context.Background())
	delivery := &RemoteDelivery{stop: make(chan struct{}), shutdownCtx: shutdownCtx, shutdownCancel: shutdownCancel}
	delivery.loki = newRemoteSink(2, func(ctx context.Context, _ []RemoteEvent) error {
		<-ctx.Done()
		return ctx.Err()
	})
	delivery.workers.Add(1)
	go delivery.run(delivery.loki)
	delivery.Enqueue("server", "info", "queued", time.Now())
	started := time.Now()
	delivery.Close()
	if elapsed := time.Since(started); elapsed > 2500*time.Millisecond {
		t.Fatalf("Close() took %s, want no more than the 2-second log flush deadline plus scheduling overhead", elapsed)
	}
}

func TestPushLokiUsesPushContract(t *testing.T) {
	now := time.Unix(1, 234).UTC()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/loki/api/v1/push" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-Scope-OrgID") != "tenant" {
			t.Errorf("missing Loki headers")
		}
		user, pass, ok := r.BasicAuth()
		if !ok || user != "user" || pass != "pass" {
			t.Errorf("missing Basic credentials")
		}
		var body struct {
			Streams []struct {
				Stream map[string]string `json:"stream"`
				Values [][]string        `json:"values"`
			} `json:"streams"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if len(body.Streams) != 1 || len(body.Streams[0].Values) != 1 {
			t.Fatalf("unexpected payload: %#v", body)
		}
		if body.Streams[0].Values[0][0] != "1000000234" || body.Streams[0].Values[0][1] != "hello" {
			t.Errorf("unexpected values: %#v", body.Streams[0].Values)
		}
		if body.Streams[0].Stream["service"] != "airports" {
			t.Errorf("missing service label")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	cfg := LokiConfig{URL: server.URL + "/loki/api/v1/push", Tenant: "tenant", Username: "user", Password: "pass"}
	if err := pushLoki(context.Background(), server.Client(), cfg, []RemoteEvent{{Level: "info", Line: "hello", Time: now}}); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteDeliveryDropsNewestAndRedacts(t *testing.T) {
	gate := make(chan struct{})
	shutdownCtx, shutdownCancel := context.WithCancel(context.Background())
	defer shutdownCancel()
	d := &RemoteDelivery{secrets: []string{"private"}, stop: make(chan struct{}), shutdownCtx: shutdownCtx, shutdownCancel: shutdownCancel}
	d.loki = newRemoteSink(1, func(context.Context, []RemoteEvent) error { <-gate; return nil })
	d.Enqueue("server", "info", "private one", time.Now())
	d.Enqueue("server", "info", "private two", time.Now())
	if got := d.DroppedEvents(); got != 1 {
		t.Fatalf("dropped = %d, want 1", got)
	}
	if got := <-d.loki.queue; strings.Contains(got.Line, "private") {
		t.Fatalf("secret was not redacted: %q", got.Line)
	}
}

func TestFormatRFC5424(t *testing.T) {
	got := formatRFC5424(SyslogConfig{AppName: "airports", Facility: 1}, RemoteEvent{
		Level: "error", Line: "event\nnext", Time: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
	})
	if !strings.HasPrefix(got, "<11>1 2025-01-02T03:04:05Z ") || !strings.Contains(got, " airports ") || !strings.Contains(got, " ERROR - event next") || strings.Contains(got, "\n") {
		t.Fatalf("unexpected RFC 5424 message: %q", got)
	}
}
