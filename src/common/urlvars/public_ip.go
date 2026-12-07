package urlvars

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

var publicIPState = struct {
	sync.RWMutex
	ipv4 string
	ipv6 string
}{}

var publicIPProviders = []string{
	"ifcfg.us",
	"ifconfig.co",
	"ifconfig.me",
	"api.ipify.org",
	"icanhazip.com",
	"checkip.amazonaws.com",
}

// DiscoveredPublicIP returns the most recently discovered address for a family.
func DiscoveredPublicIP(wantIPv6 bool) string {
	publicIPState.RLock()
	defer publicIPState.RUnlock()
	if wantIPv6 {
		return publicIPState.ipv6
	}
	return publicIPState.ipv4
}

// SetDiscoveredPublicIPs updates the process-wide public address fallback.
func SetDiscoveredPublicIPs(ipv4, ipv6 string) {
	parsedIPv4 := net.ParseIP(strings.TrimSpace(ipv4))
	parsedIPv6 := net.ParseIP(strings.TrimSpace(ipv6))
	publicIPState.Lock()
	defer publicIPState.Unlock()
	if parsedIPv4 != nil && parsedIPv4.To4() != nil && IsPublicIP(parsedIPv4) {
		publicIPState.ipv4 = parsedIPv4.String()
	}
	if parsedIPv6 != nil && parsedIPv6.To4() == nil && IsPublicIP(parsedIPv6) {
		publicIPState.ipv6 = parsedIPv6.String()
	}
}

// RefreshPublicIPs discovers public addresses over IPv4 and IPv6 independently.
// An IPv6 interface address is used only when external IPv6 lookup has no answer.
func RefreshPublicIPs(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	type result struct {
		ipv6 bool
		ip   string
	}
	results := make(chan result, 2)
	for _, wantIPv6 := range []bool{true, false} {
		go func(wantIPv6 bool) {
			lookupCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()
			ip := lookupPublicIP(lookupCtx, wantIPv6, publicIPProviders)
			if wantIPv6 && ip == "" {
				ip = publicInterfaceIP(true)
			}
			results <- result{ipv6: wantIPv6, ip: ip}
		}(wantIPv6)
	}
	var ipv4, ipv6 string
	for index := 0; index < 2; index++ {
		result := <-results
		if result.ip == "" {
			continue
		}
		ip := net.ParseIP(result.ip)
		if ip == nil || !IsPublicIP(ip) {
			continue
		}
		if result.ipv6 {
			ipv6 = ip.String()
		} else if ip.To4() != nil {
			ipv4 = ip.String()
		}
	}
	SetDiscoveredPublicIPs(ipv4, ipv6)
}

func lookupPublicIP(ctx context.Context, wantIPv6 bool, providers []string) string {
	client := publicIPClient(wantIPv6)
	defer client.CloseIdleConnections()
	return lookupPublicIPWithClient(ctx, wantIPv6, providers, client)
}

func publicIPClient(wantIPv6 bool) *http.Client {
	return &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
				network := "tcp4"
				if wantIPv6 {
					network = "tcp6"
				}
				return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, address)
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func lookupPublicIPWithClient(ctx context.Context, wantIPv6 bool, providers []string, client *http.Client) string {
	for _, provider := range providers {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+provider, nil)
		if err != nil {
			continue
		}
		response, err := client.Do(request)
		if err != nil {
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, 129))
		closeErr := response.Body.Close()
		if response.StatusCode != http.StatusOK || readErr != nil || closeErr != nil || len(body) > 128 {
			continue
		}
		value := strings.TrimSpace(string(body))
		ip := net.ParseIP(value)
		if ip == nil || !IsPublicIP(ip) || (ip.To4() == nil) != wantIPv6 {
			continue
		}
		return ip.String()
	}
	return ""
}
