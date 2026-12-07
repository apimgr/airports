package urlvars

import (
	"context"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apimgr/airports/src/config"
	"golang.org/x/net/publicsuffix"
)

const maxDomainSamples = 2048

type originalRequestHostKey struct{}

// WithOriginalRequestHost stores the HTTP Host value before trusted-proxy
// normalization so overlay-host checks retain priority over forwarded hosts.
func WithOriginalRequestHost(ctx context.Context, host string) context.Context {
	return context.WithValue(ctx, originalRequestHostKey{}, host)
}

// OriginalRequestHost returns the captured pre-normalization Host value.
func OriginalRequestHost(r *http.Request) string {
	if r == nil {
		return ""
	}
	if host, ok := r.Context().Value(originalRequestHostKey{}).(string); ok && host != "" {
		return host
	}
	return r.Host
}

// URLResolverOptions supplies URL sources and trust checks to a resolver.
type URLResolverOptions struct {
	DomainEnv    string
	Hostname     string
	HostEnv      string
	ListenPort   string
	TLSEnabled   bool
	OnionAddress string
	I2PAddress   string
	ProjectName  string
	Development  bool
	Detection    config.URLDetectionConfig
	TrustedPeer  func(*http.Request) bool
	BaseURL      func(*http.Request) string
}

type domainSample struct {
	host string
	at   time.Time
}

// URLResolverManager resolves request URL variables and learns domains only from trusted
// reverse-proxy observations.
type URLResolverManager struct {
	mu                  sync.RWMutex
	options             URLResolverOptions
	samples             []domainSample
	baseDomain          string
	wildcard            string
	primaryHost         string
	lastProto           string
	lastHost            string
	lastConflictWarning time.Time
}

// NewManager creates a resolver with the configured URL-detection policy.
func NewURLResolverManager(options URLResolverOptions) *URLResolverManager {
	options.DomainEnv = normalizeDomainEntries(options.DomainEnv)
	if options.Hostname == "" {
		options.Hostname, _ = os.Hostname()
	}
	if options.HostEnv == "" {
		options.HostEnv = os.Getenv("HOSTNAME")
	}
	if options.Detection.MinSamples <= 0 {
		options.Detection.MinSamples = 3
	}
	if options.Detection.SampleWindow == "" {
		options.Detection.SampleWindow = "5m"
	}
	if _, err := time.ParseDuration(options.Detection.SampleWindow); err != nil {
		options.Detection.SampleWindow = "5m"
	}
	m := &URLResolverManager{options: options}
	m.seedConfiguredDomains()
	return m
}

// UpdateOptions replaces runtime URL settings while preserving observations
// that remain within the configured sample window.
func (m *URLResolverManager) UpdateOptions(options URLResolverOptions) {
	m.mu.Lock()
	if options.Hostname == "" {
		options.Hostname = m.options.Hostname
	}
	if options.HostEnv == "" {
		options.HostEnv = m.options.HostEnv
	}
	if options.DomainEnv == "" {
		options.DomainEnv = m.options.DomainEnv
	}
	options.DomainEnv = normalizeDomainEntries(options.DomainEnv)
	if options.Detection.MinSamples <= 0 {
		options.Detection.MinSamples = 3
	}
	if _, err := time.ParseDuration(options.Detection.SampleWindow); err != nil {
		options.Detection.SampleWindow = "5m"
	}
	m.options = options
	m.pruneSamplesLocked(time.Now())
	m.recalculateLocked()
	m.mu.Unlock()
}

func (m *URLResolverManager) seedConfiguredDomains() {
	valid := m.configuredDomains()
	if len(valid) == 0 {
		return
	}
	m.baseDomain, _ = baseDomain(valid[0])
	m.primaryHost = valid[0]
	if len(valid) > 1 {
		for _, host := range valid[1:] {
			base, ok := baseDomain(host)
			if !ok || base != m.baseDomain {
				return
			}
		}
		m.wildcard = "*." + m.baseDomain
	}
}

func (m *URLResolverManager) configuredDomains() []string {
	m.mu.RLock()
	options := m.options
	m.mu.RUnlock()
	return configuredDomains(options)
}

func configuredDomains(options URLResolverOptions) []string {
	values := strings.Split(options.DomainEnv, ",")
	seen := make(map[string]bool)
	var result []string
	for _, value := range values {
		host := NormalizeDomainEntry(value)
		if host == "" {
			continue
		}
		_, _, ok := parseHostPort(host)
		if !ok || !IsValidHost(host, options.Development, options.ProjectName) || isOverlayHost(host) {
			continue
		}
		host = strings.ToLower(host)
		if !seen[host] {
			seen[host] = true
			result = append(result, host)
		}
	}
	return result
}

// GetRequestURLVariables resolves protocol, FQDN, and non-default port for a request.
func (m *URLResolverManager) GetRequestURLVariables(r *http.Request) (proto, fqdn, port string) {
	m.mu.RLock()
	options := m.options
	m.mu.RUnlock()
	if r == nil {
		m.mu.RLock()
		primary := m.primaryHost
		m.mu.RUnlock()
		if primary == "" {
			primary = configuredPrimary(options)
		}
		if primary == "" {
			primary = automaticFallbackHost(options)
		}
		proto := configuredProto(options)
		port := listenPort(options.ListenPort, proto)
		if port == "80" || port == "443" {
			port = ""
		}
		return proto, primary, port
	}
	requestHost, requestPort, _ := parseHostPort(r.Host)
	originalHost, _, _ := parseHostPort(OriginalRequestHost(r))
	if onion := normalizeHost(options.OnionAddress); onion != "" && strings.EqualFold(originalHost, onion) {
		return "http", onion, ""
	}
	if i2p := normalizeHost(options.I2PAddress); i2p != "" && strings.EqualFold(originalHost, i2p) {
		return "http", i2p, ""
	}
	trusted := options.TrustedPeer != nil && options.TrustedPeer(r)
	proto = requestProto(r, trusted)
	proxyHost, proxyPort := "", ""
	if trusted {
		for _, name := range []string{"X-Forwarded-Host", "X-Real-Host", "X-Original-Host"} {
			if value := firstHeaderValue(r.Header.Get(name)); value != "" {
				host, hostPort, ok := parseHostPort(value)
				if ok && IsValidHost(host, options.Development, options.ProjectName) && validObservedHost(host, options) {
					proxyHost, proxyPort = strings.ToLower(host), hostPort
					break
				}
			}
		}
	}
	if proxyHost != "" {
		// A single configured DOMAIN remains eligible for subdomain learning,
		// as specified; an explicit multi-domain list already defines the
		// domain set and needs no further learning.
		if options.Detection.Learning && (options.DomainEnv == "" || len(configuredDomains(options)) == 1) {
			m.observeDomain(proxyHost, time.Now())
		}
		if options.Detection.LiveReload {
			fqdn = proxyHost
		} else {
			fqdn = configuredPrimary(options)
		}
	}
	if proxyHost == "" && IsValidHost(requestHost, options.Development, options.ProjectName) && validObservedHost(requestHost, options) {
		allowed := strings.TrimSpace(options.DomainEnv) == ""
		if !allowed {
			for _, configured := range configuredDomains(options) {
				if strings.EqualFold(requestHost, configured) {
					allowed = true
					break
				}
			}
			if !allowed {
				wildcard := m.GetWildcardDomain()
				if strings.HasPrefix(wildcard, "*.") && strings.HasSuffix(requestHost, wildcard[1:]) && requestHost != wildcard[2:] {
					allowed = true
				}
			}
		}
		if allowed {
			fqdn = strings.ToLower(requestHost)
		}
	}
	if fqdn == "" {
		m.mu.RLock()
		fqdn = m.primaryHost
		m.mu.RUnlock()
	}
	if fqdn == "" {
		fqdn = configuredPrimary(options)
	}
	if fqdn == "" {
		fqdn = automaticFallbackHost(options)
	}
	port = firstHeaderValue(r.Header.Get("X-Forwarded-Port"))
	if !trusted {
		port = ""
	}
	if !validPort(port) {
		port = proxyPort
	}
	if port == "" && trusted {
		port = requestPort
	}
	if port == "" && !trusted && strings.EqualFold(requestHost, fqdn) {
		port = requestPort
	}
	if port == "" {
		port = listenPort(options.ListenPort, proto)
	}
	if port == "80" || port == "443" || !validPort(port) {
		port = ""
	}
	if trusted && proxyHost != "" && options.Detection.LiveReload && options.Detection.LogChanges {
		m.observeResolution(proto, proxyHost)
	}
	return proto, fqdn, port
}

// BuildURL builds an absolute URL using the current request and configured base path.
func (m *URLResolverManager) BuildURL(r *http.Request, path string) string {
	proto, fqdn, port := m.GetRequestURLVariables(r)
	base := ""
	m.mu.RLock()
	baseURL := m.options.BaseURL
	m.mu.RUnlock()
	if r != nil && baseURL != nil {
		base = strings.TrimSuffix(baseURL(r), "/")
	}
	if path != "" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	host := fqdn
	if port != "" {
		host = net.JoinHostPort(fqdn, port)
	} else if ip := net.ParseIP(fqdn); ip != nil && ip.To4() == nil {
		host = "[" + fqdn + "]"
	}
	if fqdn == "" {
		return base + path
	}
	return proto + "://" + host + base + path
}

// BuildAbsoluteURL returns a URL only when a host can be resolved safely.
func (m *URLResolverManager) BuildAbsoluteURL(r *http.Request, path string) (string, bool) {
	_, fqdn, _ := m.GetRequestURLVariables(r)
	if fqdn == "" {
		return "", false
	}
	return m.BuildURL(r, path), true
}

// BuildStartupURL builds an absolute URL without request-derived values.
func (m *URLResolverManager) BuildStartupURL(path string) (string, bool) {
	return m.BuildAbsoluteURL(nil, path)
}

// GetBaseDomain returns the configured or inferred registrable domain.
func (m *URLResolverManager) GetBaseDomain() string {
	m.mu.Lock()
	m.pruneSamplesLocked(time.Now())
	m.recalculateLocked()
	base := m.baseDomain
	m.mu.Unlock()
	return base
}

// GetWildcardDomain returns the inferred wildcard domain, if available.
func (m *URLResolverManager) GetWildcardDomain() string {
	m.mu.Lock()
	m.pruneSamplesLocked(time.Now())
	m.recalculateLocked()
	wildcard := m.wildcard
	m.mu.Unlock()
	return wildcard
}

// GetLearnedHosts returns the distinct trusted reverse-proxy hosts observed
// within the configured sample window, in stable sorted order.
func (m *URLResolverManager) GetLearnedHosts() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	m.pruneSamplesLocked(time.Now())
	seen := make(map[string]struct{}, len(m.samples))
	for _, sample := range m.samples {
		if sample.host != "" {
			seen[sample.host] = struct{}{}
		}
	}
	m.mu.Unlock()
	hosts := make([]string, 0, len(seen))
	for host := range seen {
		hosts = append(hosts, host)
	}
	sort.Strings(hosts)
	return hosts
}

func (m *URLResolverManager) observeDomain(host string, now time.Time) {
	m.mu.Lock()
	beforeBase, beforeWildcard, beforePrimary := m.baseDomain, m.wildcard, m.primaryHost
	m.pruneSamplesLocked(now)
	m.samples = append(m.samples, domainSample{host: host, at: now})
	if len(m.samples) > maxDomainSamples {
		copy(m.samples, m.samples[len(m.samples)-maxDomainSamples:])
		m.samples = m.samples[:maxDomainSamples]
	}
	m.recalculateLocked()
	changed := beforeBase != m.baseDomain || beforeWildcard != m.wildcard || beforePrimary != m.primaryHost
	logChanges := m.options.Detection.LogChanges
	base, wildcard, primary := m.baseDomain, m.wildcard, m.primaryHost
	m.mu.Unlock()
	if changed && logChanges {
		log.Printf("URL domain learning updated: fqdn=%q base_domain=%q wildcard=%q", primary, base, wildcard)
	}
}

func (m *URLResolverManager) pruneSamplesLocked(now time.Time) {
	window, err := time.ParseDuration(m.options.Detection.SampleWindow)
	if err != nil || window <= 0 {
		window = 5 * time.Minute
	}
	cutoff := now.Add(-window)
	kept := m.samples[:0]
	for _, sample := range m.samples {
		if !sample.at.Before(cutoff) {
			kept = append(kept, sample)
		}
	}
	m.samples = kept
}

func (m *URLResolverManager) recalculateLocked() {
	configured := configuredDomains(m.options)
	explicitBase, explicitWildcard := "", ""
	if m.options.DomainEnv != "" && len(configured) > 0 {
		explicitBase, _ = baseDomain(configured[0])
		if len(configured) > 1 {
			sameBase := true
			for _, host := range configured[1:] {
				base, ok := baseDomain(host)
				if !ok || base != explicitBase {
					sameBase = false
					break
				}
			}
			if sameBase && explicitBase != "" {
				explicitWildcard = "*." + explicitBase
			}
		}
	}
	if len(m.samples) < m.options.Detection.MinSamples {
		if explicitBase == "" && len(configured) > 0 {
			explicitBase, _ = baseDomain(configured[0])
		}
		m.baseDomain, m.wildcard = explicitBase, explicitWildcard
		m.primaryHost = ""
		if len(configured) > 0 {
			m.primaryHost = configured[0]
		}
		return
	}
	baseCounts := make(map[string]int)
	distinct := make(map[string]map[string]bool)
	for _, sample := range m.samples {
		base, ok := baseDomain(sample.host)
		if !ok {
			continue
		}
		baseCounts[base]++
		if distinct[base] == nil {
			distinct[base] = make(map[string]bool)
		}
		distinct[base][sample.host] = true
	}
	type baseCandidate struct {
		name   string
		count  int
		latest time.Time
	}
	var bases []baseCandidate
	for base, count := range baseCounts {
		latest := time.Time{}
		for _, sample := range m.samples {
			if sampleBase, ok := baseDomain(sample.host); ok && sampleBase == base && sample.at.After(latest) {
				latest = sample.at
			}
		}
		bases = append(bases, baseCandidate{name: base, count: count, latest: latest})
	}
	sort.Slice(bases, func(i, j int) bool {
		if bases[i].count == bases[j].count {
			if bases[i].latest.Equal(bases[j].latest) {
				return bases[i].name < bases[j].name
			}
			return bases[i].latest.After(bases[j].latest)
		}
		return bases[i].count > bases[j].count
	})
	if len(bases) == 0 {
		m.baseDomain, m.wildcard = explicitBase, explicitWildcard
		m.primaryHost = ""
		if len(configured) > 0 {
			m.primaryHost = configured[0]
		}
		return
	}
	base := bases[0].name
	if len(bases) > 1 && m.options.Detection.LogChanges && time.Since(m.lastConflictWarning) >= time.Minute {
		m.lastConflictWarning = time.Now()
		log.Printf("Warning: URL domain learning observed conflicting domains; using %q", base)
	}
	if explicitBase != "" {
		base = explicitBase
	}
	m.baseDomain, m.wildcard = base, explicitWildcard
	if explicitBase != "" && len(configured) > 0 {
		m.primaryHost = configured[0]
	} else if distinct[base][base] {
		m.primaryHost = base
	} else {
		hosts := make([]string, 0, len(distinct[base]))
		for host := range distinct[base] {
			hosts = append(hosts, host)
		}
		sort.Slice(hosts, func(i, j int) bool {
			if strings.HasPrefix(hosts[i], "www.") != strings.HasPrefix(hosts[j], "www.") {
				return !strings.HasPrefix(hosts[i], "www.")
			}
			return hosts[i] < hosts[j]
		})
		if len(hosts) > 0 {
			m.primaryHost = hosts[0]
		}
	}
	if len(distinct[base]) >= 2 && baseCounts[base] >= m.options.Detection.MinSamples {
		for host := range distinct[base] {
			if host != base && strings.HasSuffix(host, "."+base) {
				m.wildcard = "*." + base
				break
			}
		}
	}
}

func (m *URLResolverManager) observeResolution(proto, host string) {
	m.mu.Lock()
	changed := m.lastProto != "" && (m.lastProto != proto || m.lastHost != host)
	m.lastProto, m.lastHost = proto, host
	m.mu.Unlock()
	if changed {
		log.Printf("URL detection changed: proto=%q host=%q", proto, host)
	}
}

func configuredPrimary(options URLResolverOptions) string {
	for _, candidate := range strings.Split(options.DomainEnv, ",") {
		host := NormalizeDomainEntry(candidate)
		_, _, ok := parseHostPort(host)
		if ok && IsValidHost(host, options.Development, options.ProjectName) && !isOverlayHost(host) {
			return strings.ToLower(host)
		}
	}
	return ""
}

func automaticFallbackHost(options URLResolverOptions) string {
	for _, candidate := range []string{options.Hostname, options.HostEnv} {
		candidate = strings.ToLower(strings.TrimSpace(candidate))
		if candidate != "" && !isLoopbackHost(candidate) && IsValidHost(candidate, options.Development, options.ProjectName) {
			return candidate
		}
	}
	for _, wantIPv6 := range []bool{true, false} {
		if host := DiscoveredPublicIP(wantIPv6); host != "" {
			return host
		}
	}
	return ""
}

func configuredProto(options URLResolverOptions) string {
	if options.TLSEnabled {
		return "https"
	}
	ports := strings.Split(options.ListenPort, ",")
	for _, value := range ports {
		if strings.TrimSpace(value) == "443" {
			return "https"
		}
	}
	if len(ports) > 1 && strings.TrimSpace(ports[1]) != "" {
		return "https"
	}
	return "http"
}

// NormalizeDomainEntry strips URL components and normalizes a DOMAIN value.
// It rejects unsupported schemes, userinfo, and entries without a host.
func NormalizeDomainEntry(entry string) string {
	value := strings.TrimSpace(entry)
	if value == "" {
		return ""
	}
	if strings.Contains(value, "://") {
		if !strings.HasPrefix(strings.ToLower(value), "http://") && !strings.HasPrefix(strings.ToLower(value), "https://") {
			return ""
		}
		parsed, err := url.Parse(value)
		if err != nil || parsed.User != nil || parsed.Host == "" {
			return ""
		}
		value = parsed.Host
	} else {
		if strings.Contains(value, "\\") || strings.Contains(value, "@") {
			return ""
		}
		if index := strings.IndexAny(value, "/?#"); index >= 0 {
			value = value[:index]
		}
	}
	if strings.Contains(value, "@") {
		return ""
	}
	if host, _, err := net.SplitHostPort(value); err == nil {
		value = host
	} else if strings.Contains(value, ":") {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(value)), ".")
}

func normalizeDomainEntries(value string) string {
	seen := make(map[string]struct{})
	entries := strings.Split(value, ",")
	clean := make([]string, 0, len(entries))
	for _, entry := range entries {
		host := NormalizeDomainEntry(entry)
		if host == "" {
			if strings.TrimSpace(entry) != "" {
				log.Printf("Warning: invalid DOMAIN entry %q", strings.TrimSpace(entry))
			}
			continue
		}
		if host != strings.TrimSpace(entry) {
			log.Printf("Info: normalized DOMAIN entry %q to %q", strings.TrimSpace(entry), host)
		}
		if _, exists := seen[host]; exists {
			continue
		}
		seen[host] = struct{}{}
		clean = append(clean, host)
	}
	return strings.Join(clean, ",")
}

func isLoopbackHost(host string) bool {
	host = strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func publicInterfaceIP(wantIPv6 bool) string {
	interfaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			var ip net.IP
			switch value := address.(type) {
			case *net.IPNet:
				ip = value.IP
			case *net.IPAddr:
				ip = value.IP
			}
			if ip == nil || !IsPublicIP(ip) || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
				continue
			}
			if (ip.To4() == nil) == wantIPv6 {
				return ip.String()
			}
		}
	}
	return ""
}

func validObservedHost(host string, options URLResolverOptions) bool {
	if !isOverlayHost(host) {
		return true
	}
	return (options.OnionAddress != "" && strings.EqualFold(strings.TrimSuffix(host, "."), strings.TrimSuffix(options.OnionAddress, "."))) ||
		(normalizeHost(options.I2PAddress) != "" && strings.EqualFold(strings.TrimSuffix(host, "."), normalizeHost(options.I2PAddress)))
}

func baseDomain(host string) (string, bool) {
	if isOverlayHost(host) || net.ParseIP(host) != nil {
		return "", false
	}
	base, err := publicsuffix.EffectiveTLDPlusOne(host)
	return base, err == nil
}

func isOverlayHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	return strings.HasSuffix(host, ".onion") || strings.HasSuffix(host, ".i2p") || strings.HasSuffix(host, ".exit")
}

func normalizeHost(host string) string {
	host, _, ok := parseHostPort(host)
	if !ok {
		return ""
	}
	return strings.ToLower(host)
}

func parseHostPort(value string) (host, port string, ok bool) {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, "/\\@?#\r\n\t ") {
		return "", "", false
	}
	if ip := net.ParseIP(strings.Trim(value, "[]")); ip != nil && ip.To4() == nil {
		return strings.Trim(value, "[]"), "", true
	}
	if parsedHost, parsedPort, err := net.SplitHostPort(value); err == nil {
		if !validPort(parsedPort) {
			return "", "", false
		}
		return strings.Trim(strings.TrimSpace(parsedHost), "[]"), parsedPort, parsedHost != ""
	}
	if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
		value = strings.Trim(value, "[]")
	}
	if strings.Contains(value, ":") {
		return "", "", false
	}
	return strings.TrimSuffix(value, "."), "", true
}

func validPort(value string) bool {
	port, err := strconv.Atoi(value)
	return err == nil && port > 0 && port <= 65535
}

func firstHeaderValue(value string) string {
	if index := strings.IndexByte(value, ','); index >= 0 {
		value = value[:index]
	}
	return strings.TrimSpace(value)
}

func requestProto(r *http.Request, trusted bool) string {
	if trusted {
		if proto := validProtocol(firstHeaderValue(r.Header.Get("X-Forwarded-Proto"))); proto != "" {
			return proto
		}
		switch strings.ToLower(firstHeaderValue(r.Header.Get("X-Forwarded-Ssl"))) {
		case "on", "true", "1", "https":
			return "https"
		case "off", "false", "0", "http":
			return "http"
		}
		if proto := validProtocol(firstHeaderValue(r.Header.Get("X-Url-Scheme"))); proto != "" {
			return proto
		}
		if strings.EqualFold(firstHeaderValue(r.Header.Get("Front-End-Https")), "on") {
			return "https"
		}
	}
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

// ResolveProto applies the shared trusted-proxy/TLS protocol priority.
func ResolveProto(r *http.Request, trusted bool) string {
	return requestProto(r, trusted)
}

func validProtocol(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "http", "https":
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return ""
	}
}

func listenPort(value, proto string) string {
	parts := strings.Split(value, ",")
	index := 0
	if proto == "https" && len(parts) > 1 {
		index = 1
	}
	if len(parts) == 0 {
		return ""
	}
	port := strings.TrimSpace(parts[index])
	if validPort(port) {
		return port
	}
	return ""
}

var (
	defaultMu      sync.RWMutex
	defaultManager = NewURLResolverManager(URLResolverOptions{DomainEnv: os.Getenv("DOMAIN")})
)

// SetDefaultURLResolverManager changes the process-wide resolver used by package helpers.
func SetDefaultURLResolverManager(manager *URLResolverManager) {
	if manager == nil {
		manager = NewURLResolverManager(URLResolverOptions{DomainEnv: os.Getenv("DOMAIN")})
	}
	defaultMu.Lock()
	defaultManager = manager
	defaultMu.Unlock()
}

// GetRequestURLVariables resolves URL variables using the current process resolver.
func GetRequestURLVariables(r *http.Request) (string, string, string) {
	defaultMu.RLock()
	manager := defaultManager
	defaultMu.RUnlock()
	return manager.GetRequestURLVariables(r)
}

// BuildURL builds an absolute URL using the current process resolver.
func BuildURL(r *http.Request, path string) string {
	defaultMu.RLock()
	manager := defaultManager
	defaultMu.RUnlock()
	return manager.BuildURL(r, path)
}

// BuildAbsoluteURL returns an absolute URL only when a safe host is available.
func BuildAbsoluteURL(r *http.Request, path string) (string, bool) {
	defaultMu.RLock()
	manager := defaultManager
	defaultMu.RUnlock()
	return manager.BuildAbsoluteURL(r, path)
}

// BuildStartupURL builds an absolute URL using configured sources only.
func BuildStartupURL(path string) (string, bool) {
	defaultMu.RLock()
	manager := defaultManager
	defaultMu.RUnlock()
	return manager.BuildStartupURL(path)
}

// GetBaseDomain returns the current process resolver's inferred base domain.
func GetBaseDomain() string {
	defaultMu.RLock()
	manager := defaultManager
	defaultMu.RUnlock()
	return manager.GetBaseDomain()
}

// GetWildcardDomain returns the current process resolver's inferred wildcard.
func GetWildcardDomain() string {
	defaultMu.RLock()
	manager := defaultManager
	defaultMu.RUnlock()
	return manager.GetWildcardDomain()
}
