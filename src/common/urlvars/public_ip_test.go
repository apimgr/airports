package urlvars

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type publicIPRoundTripper func(*http.Request) (*http.Response, error)

func (roundTrip publicIPRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTrip(request)
}

func TestLookupPublicIPUsesProviderOrderAndBarePublicAddress(t *testing.T) {
	var requested []string
	client := &http.Client{Transport: publicIPRoundTripper(func(request *http.Request) (*http.Response, error) {
		if request.URL.Scheme != "http" {
			t.Errorf("provider URL scheme = %q, want http", request.URL.Scheme)
		}
		requested = append(requested, request.URL.Host)
		body := "403 Forbidden"
		status := http.StatusForbidden
		if request.URL.Host == "second.example" {
			body = "8.8.8.8\n"
			status = http.StatusOK
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}

	got := lookupPublicIPWithClient(context.Background(), false, []string{"first.example", "second.example", "third.example"}, client)
	if got != "8.8.8.8" {
		t.Fatalf("lookupPublicIPWithClient() = %q, want 8.8.8.8", got)
	}
	if strings.Join(requested, ",") != "first.example,second.example" {
		t.Fatalf("provider order = %v, want first then second only", requested)
	}
}

func TestLookupPublicIPRejectsNonBarePrivateAndWrongFamilyAnswers(t *testing.T) {
	for _, test := range []struct {
		name    string
		body    string
		wantIPv6 bool
	}{
		{name: "formatted response", body: `{"ip":"8.8.8.8"}`},
		{name: "private address", body: "10.0.0.1"},
		{name: "wrong address family", body: "8.8.8.8", wantIPv6: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &http.Client{Transport: publicIPRoundTripper(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(test.body)), Header: make(http.Header)}, nil
			})}
			if got := lookupPublicIPWithClient(context.Background(), test.wantIPv6, []string{"provider.example"}, client); got != "" {
				t.Fatalf("lookupPublicIPWithClient() = %q, want no answer", got)
			}
		})
	}
}

func TestSetDiscoveredPublicIPsRejectsInvalidValuesAndStoresFamilies(t *testing.T) {
	publicIPState.Lock()
	previousIPv4, previousIPv6 := publicIPState.ipv4, publicIPState.ipv6
	publicIPState.ipv4, publicIPState.ipv6 = "", ""
	publicIPState.Unlock()
	t.Cleanup(func() {
		publicIPState.Lock()
		publicIPState.ipv4, publicIPState.ipv6 = previousIPv4, previousIPv6
		publicIPState.Unlock()
	})

	if got := DiscoveredPublicIP(false); got != "" {
		t.Fatalf("empty IPv4 state = %q", got)
	}
	if got := DiscoveredPublicIP(true); got != "" {
		t.Fatalf("empty IPv6 state = %q", got)
	}
	SetDiscoveredPublicIPs("10.0.0.1", "fe80::1")
	if got := DiscoveredPublicIP(false); got != "" {
		t.Fatalf("invalid IPv4 state = %q, want empty", got)
	}
	if got := DiscoveredPublicIP(true); got != "" {
		t.Fatalf("invalid IPv6 state = %q, want empty", got)
	}
	SetDiscoveredPublicIPs("8.8.8.8", "2001:4860:4860::8888")
	if got := DiscoveredPublicIP(false); got != "8.8.8.8" {
		t.Fatalf("IPv4 state = %q, want 8.8.8.8", got)
	}
	if got := DiscoveredPublicIP(true); got != "2001:4860:4860::8888" {
		t.Fatalf("IPv6 state = %q, want 2001:4860:4860::8888", got)
	}
}
