package datasource_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/apimgr/airports/src/app"
	"github.com/apimgr/airports/src/common/datasource"
	"github.com/apimgr/airports/src/geoip"
	"github.com/apimgr/airports/src/security/cve"
	"github.com/apimgr/airports/src/server"
)

func TestRemoteSourceURLs(t *testing.T) {
	connection, err := net.DialTimeout("tcp", "github.com:443", 3*time.Second)
	if err != nil {
		t.Skipf("remote source URL checks skipped: network unavailable: %v", err)
	}
	_ = connection.Close()

	sources := append([]datasource.SourceURL{}, geoip.SourceURLs()...)
	sources = append(sources, cve.SourceURLs()...)
	sources = append(sources, server.SourceURLs()...)
	sources = append(sources, app.SourceURLs()...)
	client := &http.Client{Timeout: 15 * time.Second}
	for _, source := range sources {
		t.Run(source.ID, func(t *testing.T) {
			if err := verifyRemoteSource(client, source.URL); err != nil {
				t.Fatalf("remote source %s (%s): %v", source.ID, source.URL, err)
			}
		})
	}
}

func verifyRemoteSource(client *http.Client, sourceURL string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, sourceURL, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	status := response.StatusCode
	_ = response.Body.Close()
	if status == http.StatusNotFound || status == http.StatusGone {
		return fmt.Errorf("HEAD returned HTTP %d", status)
	}
	if status >= 200 && status < 300 {
		return nil
	}

	request, err = http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Range", "bytes=0-15")
	response, err = client.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone {
		return fmt.Errorf("ranged GET returned HTTP %d", response.StatusCode)
	}
	return nil
}
