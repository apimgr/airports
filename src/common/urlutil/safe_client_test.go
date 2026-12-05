package urlutil

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestValidateRemoteURLRejectsProhibitedDestinations(t *testing.T) {
	for _, raw := range []string{
		"http://8.8.8.8/",
		"https://127.0.0.1/",
		"https://10.1.2.3/",
		"https://100.100.0.1/",
		"https://169.254.169.254/",
		"https://168.63.129.16/",
		"https://192.0.2.1/",
		"https://198.51.100.1/",
		"https://[fd00:ec2::254]/",
		"https://[2001:db8::1]/",
		"https://localhost/",
		"https://metadata.google.internal/",
		"https://user:secret@example.com/",
	} {
		t.Run(raw, func(t *testing.T) {
			if err := ValidateRemoteURL(raw, DefaultFetchRemoteImageConfig()); err == nil {
				t.Fatalf("ValidateRemoteURL(%q) unexpectedly succeeded", raw)
			}
		})
	}
}

func TestValidateRemoteURLRejectsDisallowedScheme(t *testing.T) {
	if err := ValidateRemoteURL("http://8.8.8.8/image.png", DefaultFetchRemoteImageConfig()); err == nil {
		t.Fatal("ValidateRemoteURL accepted HTTP")
	}
}

func TestSafeClientPinsValidatedAddress(t *testing.T) {
	var dialed string
	client := newSafeClient(time.Second, func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}, func(_ context.Context, _, address string) (net.Conn, error) {
		dialed = address
		clientConn, serverConn := net.Pipe()
		_ = serverConn.Close()
		return clientConn, nil
	})
	transport := client.Transport.(*http.Transport)
	connection, err := transport.DialContext(context.Background(), "tcp", "source.example:443")
	if err != nil {
		t.Fatal(err)
	}
	_ = connection.Close()
	if dialed != "8.8.8.8:443" {
		t.Fatalf("dialed %q, want the validated IP", dialed)
	}
}

func TestSafeClientRejectsPrivateDNSResult(t *testing.T) {
	client := newSafeClient(time.Second, func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("192.168.1.10")}, nil
	}, func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("dial must not be called")
	})
	transport := client.Transport.(*http.Transport)
	if _, err := transport.DialContext(context.Background(), "tcp", "source.example:443"); err == nil || !strings.Contains(err.Error(), "no permitted public address") {
		t.Fatalf("DialContext error = %v, want prohibited DNS result", err)
	}
}

func TestSafeClientRevalidatesRedirectDestination(t *testing.T) {
	lookup := func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}
	client := newSafeClient(time.Second, lookup, func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("unused")
	})
	from := httptest.NewRequest(http.MethodGet, "https://public.example/start", nil)
	to := httptest.NewRequest(http.MethodGet, "https://127.0.0.1/target", nil)
	err := client.CheckRedirect(to, []*http.Request{from})
	if err == nil || !strings.Contains(err.Error(), "redirect blocked") {
		t.Fatalf("CheckRedirect error = %v, want blocked redirect", err)
	}
}
