package server

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/apimgr/airports/src/common/datasource"
	"github.com/apimgr/airports/src/common/i18n"
	"github.com/apimgr/airports/src/common/urlutil"
	"github.com/apimgr/airports/src/config"
	"github.com/apimgr/airports/src/paths"
	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

// BlockType distinguishes a temporary (rate-limit/abuse, auto-released) IP
// block from a permanent (config-file only, manual release) one, per AI.md
// PART 11 "IP Block Management".
type BlockType string

const (
	BlockTypeTemporary BlockType = "temporary"
	BlockTypePermanent BlockType = "permanent"
)

// IPBlock is a single blocked IP/CIDR entry, matching the data model in
// AI.md PART 11 "IP Block Management".
type IPBlock struct {
	IP           string     `json:"ip"`
	CIDR         string     `json:"cidr,omitempty"`
	Type         BlockType  `json:"type"`
	Reason       string     `json:"reason"`
	BlockedAt    time.Time  `json:"blocked_at"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	OffenseCount int        `json:"offense_count"`
	AutoBlocked  bool       `json:"auto_blocked"`
}

// defaultTemporaryBlockDuration and defaultTemporaryBlockReason are applied
// by AddTemporary when the caller does not specify them, per AI.md's
// "Temporary | Configurable (default 1h) | ... | Rate limit abuse" table.
const (
	defaultTemporaryBlockDuration = time.Hour
	defaultTemporaryBlockReason   = "rate_limit_abuse"
)

// minAllowedIPv4PrefixBits and minAllowedIPv6PrefixBits enforce AI.md's
// "Reject overly broad ranges" validation rule: IPv4 /0-/7 and IPv6 /0-/15
// are rejected (logged + skipped, never a fatal error).
const (
	minAllowedIPv4PrefixBits = 8
	minAllowedIPv6PrefixBits = 16
)

// parseCIDROrIP parses a config-supplied CIDR or bare IP per AI.md's
// allowlist/blocklist validation rules: single IPs auto-expand to /32
// (IPv4) or /128 (IPv6), and overly broad ranges are rejected. On any
// problem it logs a warning (tagged with the given context label) and
// returns ok=false — callers must skip the entry, never fail startup.
func parseCIDROrIP(raw, context string) (prefix netip.Prefix, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return netip.Prefix{}, false
	}

	if strings.Contains(raw, "/") {
		p, err := netip.ParsePrefix(raw)
		if err != nil {
			log.Printf("%s: invalid CIDR %q: %v (skipped)", context, raw, err)
			return netip.Prefix{}, false
		}
		prefix = p.Masked()
	} else {
		addr, err := netip.ParseAddr(raw)
		if err != nil {
			log.Printf("%s: invalid IP/CIDR %q: %v (skipped)", context, raw, err)
			return netip.Prefix{}, false
		}
		bits := 32
		if addr.Is6() && !addr.Is4In6() {
			bits = 128
		}
		prefix = netip.PrefixFrom(addr, bits)
	}

	minBits := minAllowedIPv4PrefixBits
	if prefix.Addr().Is6() && !prefix.Addr().Is4In6() {
		minBits = minAllowedIPv6PrefixBits
	}
	if prefix.Bits() < minBits {
		log.Printf("%s: %q is broader than the minimum allowed prefix (/%d) — rejected", context, raw, minBits)
		return netip.Prefix{}, false
	}

	return prefix, true
}

// allowlistPrefix pairs a parsed CIDR with its human-readable description.
type allowlistPrefix struct {
	prefix      netip.Prefix
	description string
}

// AllowlistLookup holds the parsed set of trusted IP/CIDR entries from
// server.security.allowlist. It is safe for concurrent use.
type AllowlistLookup struct {
	mu      sync.RWMutex
	entries []allowlistPrefix
}

// NewAllowlistLookup builds an AllowlistLookup from the raw config entries.
// Malformed or overly broad entries are logged and skipped, never fatal.
func NewAllowlistLookup(entries []config.AllowlistEntry) *AllowlistLookup {
	al := &AllowlistLookup{}
	for _, e := range entries {
		prefix, ok := parseCIDROrIP(e.CIDR, "server.security.allowlist")
		if !ok {
			continue
		}
		al.entries = append(al.entries, allowlistPrefix{prefix: prefix, description: e.Description})
	}
	return al
}

// Contains reports whether ip matches any entry in the allowlist.
func (al *AllowlistLookup) Contains(ip string) bool {
	if al == nil {
		return false
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}

	al.mu.RLock()
	defer al.mu.RUnlock()
	for _, e := range al.entries {
		if e.prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// permanentBlock pairs a parsed CIDR (from server.security.blocked_ips)
// with its IPBlock metadata.
type permanentBlock struct {
	prefix netip.Prefix
	block  *IPBlock
}

// BlockStore holds every source of IP blocks: permanent entries from the
// config file, temporary entries auto-added by rate-limiting/abuse
// detection, and the downloaded FireHOL netset. It is safe for concurrent
// use.
type BlockStore struct {
	mu         sync.RWMutex
	permanent  []permanentBlock
	temporary  map[string]*IPBlock
	downloaded map[string][]netip.Prefix
	domains    map[string][]string
	trusted    []netip.Prefix
	enabled    bool
	action     string
	rejectText string
	logBlocked bool
}

// NewBlockStore builds a BlockStore from the config-file permanent block
// list. Malformed entries are logged and skipped, never fatal.
func NewBlockStore(entries []config.BlockedIPEntry, trustedRanges ...string) *BlockStore {
	bs := &BlockStore{
		temporary:  make(map[string]*IPBlock),
		downloaded: make(map[string][]netip.Prefix),
		domains:    make(map[string][]string),
		enabled:    true,
		action:     "reject",
		logBlocked: true,
	}
	for _, e := range entries {
		prefix, ok := parseCIDROrIP(e.CIDR, "server.security.blocked_ips")
		if !ok {
			continue
		}
		reason := e.Reason
		if reason == "" {
			reason = "config"
		}
		bs.permanent = append(bs.permanent, permanentBlock{
			prefix: prefix,
			block: &IPBlock{
				IP:     e.CIDR,
				CIDR:   prefix.String(),
				Type:   BlockTypePermanent,
				Reason: reason,
			},
		})
	}
	for _, raw := range trustedRanges {
		prefix, err := netip.ParsePrefix(strings.TrimSpace(raw))
		if err == nil {
			bs.trusted = append(bs.trusted, prefix.Masked())
		}
	}
	return bs
}

// IsBlocked reports whether ip is currently blocked by any source
// (temporary, permanent config, or the downloaded blocklist), and returns
// the matching block's metadata for internal logging (never exposed to
// the client — see BlocklistMiddleware).
func (bs *BlockStore) IsBlocked(ip string) (bool, *IPBlock) {
	if bs == nil {
		return false, nil
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false, nil
	}

	bs.mu.RLock()
	defer bs.mu.RUnlock()

	if b, ok := bs.temporary[ip]; ok {
		if b.ExpiresAt == nil || time.Now().Before(*b.ExpiresAt) {
			return true, b
		}
		// Expired — treated as not-blocked here; ReleaseExpired performs
		// the actual cleanup on its own schedule.
	}

	for _, pb := range bs.permanent {
		if pb.prefix.Contains(addr) {
			return true, pb.block
		}
	}

	if bs.enabled {
		for source, prefixes := range bs.downloaded {
			for _, prefix := range prefixes {
				if prefix.Contains(addr) {
					return true, &IPBlock{IP: ip, CIDR: prefix.String(), Type: BlockTypePermanent, Reason: source + "_blocklist", AutoBlocked: true}
				}
			}
		}
	}

	return false, nil
}

func (bs *BlockStore) ConfigureBlocklists(cfg config.BlocklistsConfig) {
	if bs == nil {
		return
	}
	bs.mu.Lock()
	bs.enabled = cfg.Enabled
	bs.action = cfg.Action
	bs.rejectText = cfg.RejectMessage
	bs.logBlocked = cfg.LogBlocked
	if bs.action == "" {
		bs.action = "reject"
	}
	allowed := map[string]bool{"firehol_level1": true}
	for _, source := range cfg.ExtraSources {
		if source.Enabled {
			allowed[source.ID] = true
		}
	}
	for id := range bs.downloaded {
		if !allowed[id] {
			delete(bs.downloaded, id)
			delete(bs.domains, id)
		}
	}
	bs.mu.Unlock()
}

func (bs *BlockStore) IsDomainBlocked(value string) (bool, string) {
	if bs == nil {
		return false, ""
	}
	domain := normalizeBlocklistDomain(value)
	if domain == "" {
		return false, ""
	}
	bs.mu.RLock()
	defer bs.mu.RUnlock()
	if !bs.enabled {
		return false, ""
	}
	for source, entries := range bs.domains {
		for _, entry := range entries {
			if entry == domain || (strings.HasPrefix(entry, "*.") && strings.HasSuffix(domain, strings.TrimPrefix(entry, "*")) && domain != strings.TrimPrefix(entry, "*.")) {
				return true, source
			}
		}
	}
	return false, ""
}

func normalizeBlocklistDomain(raw string) string {
	raw = strings.TrimSpace(strings.TrimSuffix(raw, "."))
	if parsed, err := url.Parse(raw); err == nil && parsed.Host != "" {
		raw = parsed.Hostname()
	} else if host, _, err := net.SplitHostPort(raw); err == nil {
		raw = host
	}
	raw = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if raw == "" || net.ParseIP(strings.Trim(raw, "[]")) != nil {
		return ""
	}
	ascii, err := idna.Lookup.ToASCII(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(ascii)
}

func (bs *BlockStore) LoadConfiguredBlocklist(path, id, sourceType, format string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	var prefixes []netip.Prefix
	var domains []string
	skipped := 0
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if sourceType == "ip" {
			candidate := fields[0]
			if format == "cidr" && !strings.Contains(candidate, "/") {
				skipped++
				continue
			}
			if format == "hosts" || (format == "auto" && len(fields) > 1 && net.ParseIP(candidate) != nil) {
				if net.ParseIP(candidate) == nil {
					skipped++
					continue
				}
				if strings.Contains(fields[0], ".") {
					candidate = fields[0] + "/32"
				} else {
					candidate = fields[0] + "/128"
				}
			} else {
				candidate = strings.SplitN(strings.SplitN(candidate, "#", 2)[0], ";", 2)[0]
			}
			prefix, ok := parseCIDROrIP(candidate, "blocklist_"+id)
			if !ok || blocklistPrefixProtected(prefix, bs.trusted) {
				skipped++
				continue
			}
			prefixes = append(prefixes, prefix)
			continue
		}
		candidate := strings.SplitN(strings.SplitN(fields[0], "#", 2)[0], ";", 2)[0]
		wildcard := strings.HasPrefix(candidate, "*.")
		base := candidate
		if wildcard {
			base = strings.TrimPrefix(candidate, "*.")
		}
		domain := normalizeBlocklistDomain(base)
		if domain == "" {
			skipped++
			continue
		}
		if wildcard {
			publicSuffix, _ := publicsuffix.PublicSuffix(domain)
			if publicSuffix == domain {
				skipped++
				continue
			}
			domain = "*." + domain
		}
		domains = append(domains, domain)
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if len(prefixes)+len(domains) == 0 {
		return fmt.Errorf("blocklist_%s contains no valid entries", id)
	}
	bs.mu.Lock()
	bs.downloaded[id] = prefixes
	bs.domains[id] = domains
	bs.mu.Unlock()
	if skipped > 0 {
		log.Printf("blocklist_%s: skipped %d invalid or protected entries", id, skipped)
	}
	return nil
}

// AddTemporary adds (or refreshes) a temporary block for ip. duration<=0
// falls back to the default (1h); reason=="" falls back to
// "rate_limit_abuse", per AI.md's IP Block Management table.
func (bs *BlockStore) AddTemporary(ip, reason string, duration time.Duration) {
	if bs == nil {
		return
	}
	if duration <= 0 {
		duration = defaultTemporaryBlockDuration
	}
	if reason == "" {
		reason = defaultTemporaryBlockReason
	}

	now := time.Now()
	expires := now.Add(duration)

	bs.mu.Lock()
	defer bs.mu.Unlock()

	if existing, ok := bs.temporary[ip]; ok {
		existing.OffenseCount++
		existing.Reason = reason
		existing.ExpiresAt = &expires
		return
	}

	bs.temporary[ip] = &IPBlock{
		IP:           ip,
		Type:         BlockTypeTemporary,
		Reason:       reason,
		BlockedAt:    now,
		ExpiresAt:    &expires,
		OffenseCount: 1,
		AutoBlocked:  true,
	}
}

// ReleaseExpired releases every temporary block whose duration has expired
// or whose IP now matches the allowlist, per AI.md's "Auto-Release" rules.
// It returns the number of blocks released. Intended to be called every
// minute by the scheduler.
func (bs *BlockStore) ReleaseExpired(allowlist *AllowlistLookup) int {
	if bs == nil {
		return 0
	}
	now := time.Now()

	bs.mu.Lock()
	defer bs.mu.Unlock()

	released := 0
	for ip, b := range bs.temporary {
		expired := b.ExpiresAt != nil && now.After(*b.ExpiresAt)
		nowAllowlisted := allowlist.Contains(ip)
		if expired || nowAllowlisted {
			delete(bs.temporary, ip)
			released++
		}
	}
	return released
}

// LoadDownloadedNetset (re)loads a plain-text, one-CIDR-per-line netset
// file (comments and blank lines ignored) into the store's downloaded
// block list, replacing whatever was previously loaded. Used both by the
// blocklist_update scheduler task and at server startup if a previously
// downloaded file already exists on disk.
func (bs *BlockStore) LoadDownloadedNetset(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	var prefixes []netip.Prefix
	skipped := 0
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		prefix, ok := parseCIDROrIP(line, "blocklist_update")
		if !ok {
			skipped++
			continue
		}
		if !prefix.Addr().Is4() || blocklistPrefixProtected(prefix, bs.trusted) {
			skipped++
			continue
		}
		prefixes = append(prefixes, prefix)
	}
	if err := scanner.Err(); err != nil {
		return err
	}

	bs.mu.Lock()
	if len(prefixes) == 0 {
		bs.mu.Unlock()
		return fmt.Errorf("blocklist_update: downloaded netset contains no usable IPv4 entries")
	}
	if bs.downloaded == nil {
		bs.downloaded = make(map[string][]netip.Prefix)
	}
	bs.downloaded["firehol_level1"] = prefixes
	bs.enabled = true
	bs.mu.Unlock()
	if skipped > 0 {
		log.Printf("blocklist_update: skipped %d invalid, non-IPv4, or protected entries", skipped)
	}

	return nil
}

// BlocklistHealthStatus reports only a safe status for the built-in list.
func (bs *BlockStore) BlocklistHealthStatus(securityDir string, maxAge time.Duration, now time.Time) string {
	return bs.BlocklistSourceHealthStatus(securityDir, "firehol_level1", maxAge, now)
}

func (bs *BlockStore) BlocklistSourceHealthStatus(securityDir, id string, maxAge time.Duration, now time.Time) string {
	if bs == nil {
		return "degraded"
	}
	sourceDir := filepath.Join(securityDir, "blocklists")
	sourceID := "blocklist_" + id
	if datasource.IsGone(sourceDir, sourceID) {
		return "degraded"
	}
	if datasource.HealthStatus(sourceDir, sourceID, "") != "" {
		return "degraded"
	}
	bs.mu.RLock()
	loaded := len(bs.downloaded[id]) > 0 || len(bs.domains[id]) > 0
	bs.mu.RUnlock()
	if !loaded {
		return "degraded"
	}
	updated, err := os.ReadFile(filepath.Join(sourceDir, id+".last_updated"))
	if err != nil {
		return "degraded"
	}
	when, err := time.Parse(time.RFC3339, strings.TrimSpace(string(updated)))
	if err != nil || when.IsZero() || now.Sub(when) > maxAge || when.After(now.Add(time.Minute)) {
		return "degraded"
	}
	return datasource.HealthStatus(sourceDir, sourceID, "ok")
}

// fireholLevel1URL is the FireHOL level1 netset feed (aggregates Spamhaus
// DROP/EDROP + Dshield, public and free to use, no license restriction).
// Declared as a var (not a const) so tests can point it at an unreachable
// URL to exercise the fail-open download-failure path.
var fireholLevel1URL = "https://raw.githubusercontent.com/firehol/blocklist-ipsets/master/firehol_level1.netset"

// SourceURLs lists built-in and optional remote service endpoints.
func SourceURLs() []datasource.SourceURL {
	return []datasource.SourceURL{
		{ID: "blocklist_firehol_level1", URL: fireholLevel1URL},
		{ID: "captcha_recaptcha", URL: "https://www.google.com/recaptcha/api/siteverify"},
		{ID: "captcha_hcaptcha", URL: "https://api.hcaptcha.com/siteverify"},
		{ID: "trivy_db", URL: "https://ghcr.io/v2/aquasecurity/trivy-db/manifests/2"},
	}
}

var blocklistProtectedRanges = []string{
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8",
	"169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16",
	"::/128", "::1/128", "fc00::/7", "fe80::/10",
}

var errBlocklistTooLarge = errors.New("blocklist transfer or expansion limit exceeded")

func blocklistPrefixProtected(candidate netip.Prefix, configuredTrusted []netip.Prefix) bool {
	protected := append(append([]string(nil), blocklistProtectedRanges...), defaultTrustedProxyCIDRs...)
	for _, raw := range protected {
		trusted, err := netip.ParsePrefix(raw)
		if err != nil || trusted.Addr().Is4() != candidate.Addr().Is4() {
			continue
		}
		if candidate.Contains(trusted.Addr()) || trusted.Contains(candidate.Addr()) {
			return true
		}
	}
	for _, trusted := range configuredTrusted {
		if trusted.Addr().Is4() == candidate.Addr().Is4() && (candidate.Contains(trusted.Addr()) || trusted.Contains(candidate.Addr())) {
			return true
		}
	}
	return false
}

func downloadNetsetFileContext(ctx context.Context, dest, url string) error {
	client := urlutil.NewSafeClient(5 * time.Minute)
	transport := client.Transport.(*http.Transport)
	transport.DisableCompression = true
	defer transport.CloseIdleConnections()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "airports-server/blocklist-updater")
	req.Header.Set("Accept-Encoding", "gzip")

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return datasource.HTTPStatusError{StatusCode: resp.StatusCode}
	}
	transferred, err := io.ReadAll(io.LimitReader(resp.Body, (64<<20)+1))
	if err != nil {
		return err
	}
	if len(transferred) > 64<<20 {
		return errBlocklistTooLarge
	}
	if (len(transferred) >= 2 && transferred[0] == 0x1f && transferred[1] == 0x8b) || strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		reader, err := gzip.NewReader(bytes.NewReader(transferred))
		if err != nil {
			return fmt.Errorf("open compressed blocklist: %w", err)
		}
		transferred, err = io.ReadAll(io.LimitReader(reader, (256<<20)+1))
		_ = reader.Close()
		if err != nil {
			return err
		}
		if len(transferred) > 256<<20 {
			return errBlocklistTooLarge
		}
	}
	if len(transferred) > 256<<20 {
		return errBlocklistTooLarge
	}
	return os.WriteFile(dest, transferred, 0o600)
}

// UpdateBlocklist is the real implementation of the blocklist_update
// scheduled task (AI.md PART 18/PART 27, "Download/update IP/domain
// blocklists"). It downloads the FireHOL level1 netset to a temp file,
// atomically installs it, and reloads it into store. On download failure
// it logs a warning and keeps using the last-downloaded file if one
// exists (fail-open — a stale list is safer than blocking all traffic);
// it only returns an error when there is no previous list to fall back
// on, so the scheduler's retry_on_fail can kick in.
func UpdateBlocklist(store *BlockStore, projectName string) error {
	return UpdateBlocklistInDir(store, paths.GetSecurityDir(projectName), projectName)
}

// UpdateBlocklistInDir downloads, validates, then atomically installs the
// built-in FireHOL list under the configured data directory.
func UpdateBlocklistInDir(store *BlockStore, securityDir, projectName string) error {
	return updateBlocklistSource(context.Background(), store, securityDir, "firehol_level1", "ip", "plain", fireholLevel1URL, true)
}

func UpdateConfiguredBlocklists(store *BlockStore, securityDir string, cfg config.BlocklistsConfig, force bool) error {
	return UpdateConfiguredBlocklistsContext(context.Background(), store, securityDir, cfg, force)
}

func UpdateConfiguredBlocklistsContext(ctx context.Context, store *BlockStore, securityDir string, cfg config.BlocklistsConfig, force bool) error {
	if !cfg.Enabled {
		return nil
	}
	var sources = []config.BlocklistSourceConfig{{ID: "firehol_level1", Type: "ip", Format: "plain", URL: fireholLevel1URL, Enabled: true}}
	sources = append(sources, cfg.ExtraSources...)
	var failures []error
	for _, source := range sources {
		if !source.Enabled {
			continue
		}
		if err := updateBlocklistSource(ctx, store, securityDir, source.ID, source.Type, source.Format, source.URL, force); err != nil {
			failures = append(failures, fmt.Errorf("blocklist_%s: %w", source.ID, err))
		}
	}
	return errors.Join(failures...)
}

func updateBlocklistSource(ctx context.Context, store *BlockStore, securityDir, id, sourceType, format, sourceURL string, force bool) error {
	dir := filepath.Join(securityDir, "blocklists")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("failed to create blocklist directory: %w", err)
	}
	if store == nil {
		return fmt.Errorf("block store is unavailable")
	}
	finalPath := filepath.Join(dir, id+".txt")
	markerPath := filepath.Join(dir, id+".last_updated")
	if !force {
		if marker, err := os.ReadFile(markerPath); err == nil {
			if updated, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(string(marker))); parseErr == nil && time.Since(updated) < time.Hour {
				return nil
			}
		}
	}
	tempFile, err := os.CreateTemp(dir, "."+id+"-update-*.tmp")
	if err != nil {
		return err
	}
	tempPath := tempFile.Name()
	if err := tempFile.Close(); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	if err := downloadNetsetFileContext(ctx, tempPath, sourceURL); err != nil {
		_ = os.Remove(tempPath)
		sourceID := "blocklist_" + id
		datasource.RecordFailure(dir, sourceID)
		writeBlocklistLastError(dir, id, blocklistErrorKind(err))
		var statusErr datasource.HTTPStatusError
		if errors.As(err, &statusErr) {
			datasource.ReportHTTPStatus(dir, sourceID, sourceURL, statusErr.StatusCode, time.Now())
		}
		if _, statErr := os.Stat(finalPath); statErr == nil {
			loadErr := store.LoadConfiguredBlocklist(finalPath, id, sourceType, format)
			return errors.Join(err, loadErr)
		}
		return err
	}
	store.mu.RLock()
	trusted := append([]netip.Prefix(nil), store.trusted...)
	store.mu.RUnlock()
	validation := &BlockStore{trusted: trusted, downloaded: make(map[string][]netip.Prefix), domains: make(map[string][]string)}
	if id == "firehol_level1" {
		err = validation.LoadDownloadedNetset(tempPath)
	} else {
		err = validation.LoadConfiguredBlocklist(tempPath, id, sourceType, format)
	}
	if err != nil {
		_ = os.Remove(tempPath)
		datasource.RecordFailure(dir, "blocklist_"+id)
		writeBlocklistLastError(dir, id, "invalid")
		return err
	}
	markerTemp, err := os.CreateTemp(dir, "."+id+"-marker-*.tmp")
	if err != nil {
		_ = os.Remove(tempPath)
		datasource.RecordFailure(dir, "blocklist_"+id)
		writeBlocklistLastError(dir, id, "marker_failed")
		return err
	}
	markerTempPath := markerTemp.Name()
	defer func() { _ = os.Remove(markerTempPath) }()
	if _, err := markerTemp.Write([]byte(time.Now().UTC().Format(time.RFC3339) + "\n")); err != nil {
		_ = markerTemp.Close()
		_ = os.Remove(tempPath)
		datasource.RecordFailure(dir, "blocklist_"+id)
		writeBlocklistLastError(dir, id, "marker_failed")
		return err
	}
	if err := markerTemp.Close(); err != nil {
		_ = os.Remove(tempPath)
		datasource.RecordFailure(dir, "blocklist_"+id)
		writeBlocklistLastError(dir, id, "marker_failed")
		return err
	}
	backupPath := tempPath + ".previous"
	hadPrevious := false
	if _, err := os.Stat(finalPath); err == nil {
		if err := os.Rename(finalPath, backupPath); err != nil {
			_ = os.Remove(tempPath)
			datasource.RecordFailure(dir, "blocklist_"+id)
			writeBlocklistLastError(dir, id, "install_failed")
			return fmt.Errorf("preserve previous blocklist: %w", err)
		}
		hadPrevious = true
	} else if !os.IsNotExist(err) {
		_ = os.Remove(tempPath)
		datasource.RecordFailure(dir, "blocklist_"+id)
		writeBlocklistLastError(dir, id, "install_failed")
		return fmt.Errorf("inspect previous blocklist: %w", err)
	}
	rollback := func(cause error) error {
		removeErr := os.Remove(finalPath)
		if os.IsNotExist(removeErr) {
			removeErr = nil
		}
		var restoreErr error
		if hadPrevious {
			restoreErr = os.Rename(backupPath, finalPath)
		}
		return errors.Join(cause, removeErr, restoreErr)
	}
	if err := os.Rename(tempPath, finalPath); err != nil {
		var restoreErr error
		if hadPrevious {
			restoreErr = os.Rename(backupPath, finalPath)
		}
		datasource.RecordFailure(dir, "blocklist_"+id)
		writeBlocklistLastError(dir, id, "install_failed")
		return errors.Join(fmt.Errorf("install validated list: %w", err), restoreErr)
	}
	if err := os.Rename(markerTempPath, markerPath); err != nil {
		err = rollback(fmt.Errorf("write freshness marker: %w", err))
		datasource.RecordFailure(dir, "blocklist_"+id)
		writeBlocklistLastError(dir, id, "marker_failed")
		return err
	}
	store.mu.Lock()
	store.downloaded[id] = validation.downloaded[id]
	store.domains[id] = validation.domains[id]
	if id == "firehol_level1" {
		store.enabled = true
	}
	store.mu.Unlock()
	if hadPrevious {
		if err := os.Remove(backupPath); err != nil {
			log.Printf("WARN Could not remove previous blocklist copy for %s: %v", id, err)
		}
	}
	if err := os.Remove(filepath.Join(dir, id+".last_error")); err != nil && !os.IsNotExist(err) {
		log.Printf("WARN Could not clear blocklist error marker for %s: %v", id, err)
	}
	datasource.MarkHealthy(dir, "blocklist_"+id)
	return nil
}

func blocklistErrorKind(err error) string {
	if errors.Is(err, errBlocklistTooLarge) {
		return "too_large"
	}
	var status datasource.HTTPStatusError
	if errors.As(err, &status) {
		if status.StatusCode == http.StatusNotFound || status.StatusCode == http.StatusGone {
			return "gone"
		}
		return "http_error"
	}
	return "download_failed"
}

func writeBlocklistLastError(dir, id, kind string) {
	_ = os.WriteFile(filepath.Join(dir, id+".last_error"), []byte(kind+"\n"), 0o600)
}

// ctxKeyAllowlisted is the context key AllowlistMiddleware sets when the
// client IP matches server.security.allowlist. Downstream middleware
// (blocklist, rate limit, geoip, auto-block) checks IsAllowlisted and
// skips enforcement; auth middleware deliberately ignores it.
type ctxKeyAllowlistedType struct{}

var ctxKeyAllowlisted = ctxKeyAllowlistedType{}

// IsAllowlisted reports whether AllowlistMiddleware marked this request's
// client IP as allowlisted.
func IsAllowlisted(ctx context.Context) bool {
	v, _ := ctx.Value(ctxKeyAllowlisted).(bool)
	return v
}

// AllowlistMiddleware sets a context flag if the client IP is allowlisted,
// per AI.md PART 11 "IP Block Management" — Middleware.
func AllowlistMiddleware(allowlist *AllowlistLookup) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := getClientIP(r)
			if allowlist.Contains(ip) {
				r = r.WithContext(context.WithValue(r.Context(), ctxKeyAllowlisted, true))
			}
			next.ServeHTTP(w, r)
		})
	}
}

// blockedPageHTML is a minimal, self-contained themed error page for
// browser requests to a blocked IP. It never reveals the block reason or
// expiry (Tier 1 — internal-only per AI.md PART 9 backend rules); those
// details are logged server-side only. Follows the project's dark-default
// theme convention using CSS custom properties, no external assets.
const blockedPageHTML = `<!doctype html>
<html lang="{{LANG}}" dir="{{DIR}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{TITLE}}</title>
<style>
  :root { --bg: #0f1115; --fg: #e6e6e6; --accent: #e0555f; }
  @media (prefers-color-scheme: light) {
    :root { --bg: #f7f7f8; --fg: #16181d; --accent: #c22b35; }
  }
  html, body {
    margin: 0; height: 100%;
    background: var(--bg); color: var(--fg);
    font-family: system-ui, sans-serif;
    display: flex; align-items: center; justify-content: center;
  }
  main { max-width: 32rem; text-align: center; padding: 2rem; }
  h1 { color: var(--accent); font-size: 1.5rem; margin-bottom: 0.5rem; }
  p { line-height: 1.5; }
</style>
</head>
<body>
<main>
<h1>{{TITLE}}</h1>
<p>{{MESSAGE}}</p>
</main>
</body>
</html>
`

// respondBlocked sends the 403 response for a blocked IP, following the
// same Accept-header content negotiation used elsewhere in this package
// (e.g. handleServerHealthz): text/html for browsers, JSON otherwise. The
// block reason/expiry are never included in the response body.
func respondBlocked(w http.ResponseWriter, r *http.Request) {
	respondBlockedMessage(w, r, "")
}

func respondBlockedMessage(w http.ResponseWriter, r *http.Request, message string) {
	accept := r.Header.Get("Accept")
	if strings.Contains(accept, "text/html") {
		lang := i18n.FromContext(r.Context())
		title := i18n.TranslateFormattedText(lang, "errors.status_title", "code", http.StatusForbidden)
		page := strings.NewReplacer(
			"{{LANG}}", html.EscapeString(lang),
			"{{DIR}}", html.EscapeString(i18n.Direction(lang)),
			"{{TITLE}}", html.EscapeString(title),
			"{{MESSAGE}}", html.EscapeString(firstNonEmpty(message, i18n.TranslateText(lang, "errors.forbidden"))),
		).Replace(blockedPageHTML)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(page))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	lang := i18n.FromContext(r.Context())
	resp := ErrorResponse{
		OK:      false,
		Error:   "IP_BLOCKED",
		Message: firstNonEmpty(message, i18n.TranslateText(lang, "errors.forbidden")),
		Details: map[string]interface{}{},
	}
	if err := encodeJSON(w, resp); err != nil {
		log.Printf("respondBlocked: encode failed: %v", err)
	}
}

// BlocklistMiddleware rejects requests from blocked IPs with 403, unless
// the request was already marked allowlisted upstream by
// AllowlistMiddleware. The block reason/expiry are logged internally but
// never exposed to the client, per AI.md PART 9 backend Tier 1 rules.
func BlocklistMiddleware(store *BlockStore) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if IsAllowlisted(r.Context()) {
				next.ServeHTTP(w, r)
				return
			}

			ip := getClientIP(r)
			if blocked, block := store.IsBlocked(ip); blocked {
				store.respondBlock(w, r, block.Reason, block.Type)
				return
			}
			for _, target := range requestBlocklistTargets(r) {
				if blocked, source := store.IsDomainBlocked(target); blocked {
					store.respondBlock(w, r, source+"_domain_blocklist", BlockTypePermanent)
					return
				}
			}

			next.ServeHTTP(w, r)
		})
	}
}

func (bs *BlockStore) respondBlock(w http.ResponseWriter, r *http.Request, reason string, blockType BlockType) {
	bs.mu.RLock()
	action, message, shouldLog := bs.action, bs.rejectText, bs.logBlocked
	bs.mu.RUnlock()
	if shouldLog {
		log.Printf("security.blocked: rejected request reason=%s type=%s path=%s", reason, blockType, r.URL.Path)
	}
	if action == "drop" {
		if hijacker, ok := w.(http.Hijacker); ok {
			if connection, _, err := hijacker.Hijack(); err == nil {
				_ = connection.Close()
				return
			}
		}
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	respondBlockedMessage(w, r, message)
}

func requestBlocklistTargets(r *http.Request) []string {
	var targets []string
	if raw := r.Header.Get("Origin"); raw != "" {
		targets = append(targets, raw)
	} else if raw := r.Header.Get("Referer"); raw != "" {
		targets = append(targets, raw)
	}
	if err := r.ParseForm(); err == nil {
		for key, values := range r.Form {
			lower := strings.ToLower(key)
			for _, value := range values {
				if strings.Contains(lower, "email") {
					if _, domain, ok := strings.Cut(value, "@"); ok {
						targets = append(targets, domain)
					}
				}
				if strings.Contains(lower, "url") || strings.Contains(lower, "target") || strings.Contains(lower, "link") || strings.Contains(lower, "webhook") {
					targets = append(targets, value)
				}
			}
		}
	}
	if strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") && r.Body != nil && r.Body != http.NoBody && (r.ContentLength > 0 || len(r.TransferEncoding) > 0) {
		data := readJSONRequestBody(r)
		if len(data) <= 10<<20 {
			var body interface{}
			if json.Unmarshal(data, &body) == nil {
				targets = append(targets, jsonBlocklistTargets(body)...)
			}
		}
	}
	return targets
}

func readJSONRequestBody(r *http.Request) (data []byte) {
	body := r.Body
	defer func() {
		if recover() != nil {
			data = nil
			r.Body = body
		}
	}()
	data, _ = io.ReadAll(io.LimitReader(body, (10<<20)+1))
	r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(data), body))
	return data
}

func jsonBlocklistTargets(value interface{}) []string {
	var targets []string
	switch typed := value.(type) {
	case map[string]interface{}:
		for key, child := range typed {
			lower := strings.ToLower(key)
			if raw, ok := child.(string); ok && (strings.Contains(lower, "url") || strings.Contains(lower, "target") || strings.Contains(lower, "link") || strings.Contains(lower, "webhook")) {
				targets = append(targets, raw)
			}
			if raw, ok := child.(string); ok && strings.Contains(lower, "email") {
				if _, domain, ok := strings.Cut(raw, "@"); ok {
					targets = append(targets, domain)
				}
			}
			targets = append(targets, jsonBlocklistTargets(child)...)
		}
	case []interface{}:
		for _, child := range typed {
			targets = append(targets, jsonBlocklistTargets(child)...)
		}
	}
	return targets
}
