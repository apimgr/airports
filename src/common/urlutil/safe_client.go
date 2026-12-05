package urlutil

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type lookupIPFunc func(context.Context, string) ([]netip.Addr, error)
type dialContextFunc func(context.Context, string, string) (net.Conn, error)

// FetchRemoteImageConfig limits the size and media types accepted by image
// fetches. An empty scheme list defaults to HTTPS.
type FetchRemoteImageConfig struct {
	MaxSize        int64
	Timeout        time.Duration
	AllowedTypes   []string
	AllowedSchemes []string
}

// DefaultFetchRemoteImageConfig returns the standard remote image limits.
func DefaultFetchRemoteImageConfig() FetchRemoteImageConfig {
	return FetchRemoteImageConfig{
		MaxSize:        10 << 20,
		Timeout:        30 * time.Second,
		AllowedTypes:   []string{"image/png", "image/jpeg", "image/gif", "image/webp", "image/x-icon"},
		AllowedSchemes: []string{"https"},
	}
}

var blockedRanges = mustParsePrefixes(
	"0.0.0.0/8",
	"10.0.0.0/8",
	"100.64.0.0/10",
	"127.0.0.0/8",
	"169.254.0.0/16",
	"172.16.0.0/12",
	"192.0.0.0/24",
	"192.0.2.0/24",
	"192.168.0.0/16",
	"198.18.0.0/15",
	"198.51.100.0/24",
	"203.0.113.0/24",
	"240.0.0.0/4",
	"::/128",
	"::1/128",
	"fc00::/7",
	"fe80::/10",
	"2001:db8::/32",
	"168.63.129.16/32",
)

func mustParsePrefixes(values ...string) []netip.Prefix {
	prefixes := make([]netip.Prefix, 0, len(values))
	for _, value := range values {
		prefixes = append(prefixes, netip.MustParsePrefix(value))
	}
	return prefixes
}

// NewSafeClient creates an HTTPS client that pins each connection to a
// resolved public address and revalidates every redirect destination.
func NewSafeClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return newSafeClient(timeout, func(ctx context.Context, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}, (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext)
}

func newSafeClient(timeout time.Duration, lookup lookupIPFunc, dial dialContextFunc) *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, fmt.Errorf("invalid remote address")
			}
			if err := validateHost(host); err != nil {
				return nil, err
			}
			portNumber, err := strconv.Atoi(port)
			if err != nil || portNumber < 1 || portNumber > 65535 {
				return nil, fmt.Errorf("invalid remote port")
			}
			addresses, err := lookup(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("resolve remote host: %w", err)
			}
			var lastErr error
			for _, ip := range addresses {
				if !isPublicAddress(ip) {
					continue
				}
				connection, err := dial(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return connection, nil
				}
				lastErr = err
			}
			if lastErr != nil {
				return nil, fmt.Errorf("connect to validated remote address: %w", lastErr)
			}
			return nil, fmt.Errorf("remote host has no permitted public address")
		},
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			if _, err := validateURLSyntax(request.URL.String(), []string{"https"}); err != nil {
				return fmt.Errorf("redirect blocked: %w", err)
			}
			if len(via) > 0 && !strings.EqualFold(request.URL.Host, via[len(via)-1].URL.Host) {
				request.Header.Del("Authorization")
				request.Header.Del("Proxy-Authorization")
				request.Header.Del("Cookie")
			}
			return nil
		},
	}
}

// ValidateRemoteURL checks that a destination uses an allowed scheme and
// cannot resolve to a local or private network.
func ValidateRemoteURL(rawURL string, config FetchRemoteImageConfig) error {
	schemes := config.AllowedSchemes
	if len(schemes) == 0 {
		schemes = []string{"https"}
	}
	host, err := validateURLSyntax(rawURL, schemes)
	if err != nil {
		return err
	}
	return validateHostAddress(context.Background(), host, func(ctx context.Context, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	})
}

func validateURLSyntax(rawURL string, schemes []string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid remote URL")
	}
	allowed := false
	for _, scheme := range schemes {
		if strings.EqualFold(parsed.Scheme, scheme) && strings.EqualFold(parsed.Scheme, "https") {
			allowed = true
			break
		}
	}
	if !allowed || parsed.User != nil || parsed.Hostname() == "" {
		return "", fmt.Errorf("remote URL must use HTTPS and contain no user information")
	}
	if port := parsed.Port(); port != "" {
		if number, err := strconv.Atoi(port); err != nil || number < 1 || number > 65535 {
			return "", fmt.Errorf("invalid remote URL port")
		}
	}
	host := parsed.Hostname()
	if err := validateHost(host); err != nil {
		return "", err
	}
	if ip, err := netip.ParseAddr(host); err == nil && !isPublicAddress(ip) {
		return "", fmt.Errorf("remote host resolves to a prohibited address")
	}
	return host, nil
}

func validateHostAddress(ctx context.Context, host string, lookup lookupIPFunc) error {
	if ip, err := netip.ParseAddr(host); err == nil {
		if !isPublicAddress(ip) {
			return fmt.Errorf("remote host resolves to a prohibited address")
		}
		return nil
	}
	addresses, err := lookup(ctx, host)
	if err != nil {
		return fmt.Errorf("resolve remote host: %w", err)
	}
	for _, ip := range addresses {
		if isPublicAddress(ip) {
			return nil
		}
	}
	return fmt.Errorf("remote host has no permitted public address")
}

// FetchRemoteImage downloads an untrusted image after validating its URL,
// redirect destinations, response type, and size.
func FetchRemoteImage(ctx context.Context, rawURL string, config FetchRemoteImageConfig) ([]byte, string, error) {
	if config.MaxSize <= 0 {
		config.MaxSize = 10 << 20
	}
	if config.Timeout <= 0 {
		config.Timeout = 30 * time.Second
	}
	if len(config.AllowedTypes) == 0 {
		config.AllowedTypes = DefaultFetchRemoteImageConfig().AllowedTypes
	}
	schemes := config.AllowedSchemes
	if len(schemes) == 0 {
		schemes = []string{"https"}
	}
	if _, err := validateURLSyntax(rawURL, schemes); err != nil {
		return nil, "", fmt.Errorf("URL validation failed: %w", err)
	}
	client := NewSafeClient(config.Timeout)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", fmt.Errorf("create remote image request: %w", err)
	}
	request.Header.Set("User-Agent", "airports/1.0")
	request.Header.Set("Accept", strings.Join(config.AllowedTypes, ", "))
	response, err := client.Do(request)
	if err != nil {
		return nil, "", fmt.Errorf("fetch remote image: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("remote image returned HTTP %d", response.StatusCode)
	}
	contentType := strings.ToLower(strings.TrimSpace(strings.SplitN(response.Header.Get("Content-Type"), ";", 2)[0]))
	allowedType := false
	for _, candidate := range config.AllowedTypes {
		if strings.EqualFold(contentType, candidate) {
			allowedType = true
			break
		}
	}
	if !allowedType {
		return nil, "", fmt.Errorf("remote image content type is not allowed")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, config.MaxSize+1))
	if err != nil {
		return nil, "", fmt.Errorf("read remote image: %w", err)
	}
	if int64(len(data)) > config.MaxSize {
		return nil, "", fmt.Errorf("remote image exceeds the configured size limit")
	}
	if len(data) == 0 {
		return nil, "", fmt.Errorf("remote image is empty")
	}
	return data, contentType, nil
}

func validateHost(host string) error {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || host == "metadata" || strings.HasSuffix(host, ".metadata") || strings.HasSuffix(host, ".metadata.google.internal") {
		return fmt.Errorf("remote host is local or internal")
	}
	return nil
}

func isPublicAddress(address netip.Addr) bool {
	address = address.Unmap()
	if !address.IsValid() || !address.IsGlobalUnicast() || address.IsPrivate() || address.IsLoopback() || address.IsLinkLocalUnicast() || address.IsLinkLocalMulticast() || address.IsMulticast() || address.IsUnspecified() {
		return false
	}
	for _, prefix := range blockedRanges {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}
