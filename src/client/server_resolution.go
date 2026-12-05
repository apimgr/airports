package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

const clientProjectName = "airports"

type serverCandidate struct {
	source   string
	value    string
	explicit bool
}

func defaultServerAddress(envPrimary, domain, port, configPrimary, officialSite string) string {
	candidates := serverAddressCandidates("", false, envPrimary, domain, port, configPrimary, officialSite)
	if len(candidates) == 0 {
		return ""
	}
	return candidates[0].value
}

type serverDiscovery struct {
	OK   bool `json:"ok"`
	Data struct {
		Name string `json:"name"`
	} `json:"data"`
}

func serverAddressCandidates(serverFlag string, serverFlagProvided bool, envPrimary, domain, port, configPrimary, officialSite string) []serverCandidate {
	if serverFlagProvided {
		return []serverCandidate{{source: "--server", value: serverFlag, explicit: true}}
	}
	candidates := make([]serverCandidate, 0, 4)
	if envPrimary != "" {
		candidates = append(candidates, serverCandidate{source: "AIRPORTS_SERVER_PRIMARY", value: envPrimary, explicit: true})
	}
	if value := domainServerURL(domain, port); value != "" {
		candidates = append(candidates, serverCandidate{source: "DOMAIN", value: value, explicit: true})
	}
	if configPrimary != "" {
		candidates = append(candidates, serverCandidate{source: "server.primary", value: configPrimary})
	}
	if officialSite != "" {
		candidates = append(candidates, serverCandidate{source: "OfficialSite", value: officialSite})
	}
	return candidates
}

func domainServerURL(domain, port string) string {
	domain = strings.TrimSpace(domain)
	if domain == "" {
		return ""
	}
	if parsed, err := url.Parse(domain); err == nil && parsed.IsAbs() {
		if parsed.Scheme == "http" || parsed.Scheme == "https" {
			return strings.TrimRight(domain, "/")
		}
	}

	scheme := "https"
	if strings.TrimSpace(port) == "80" {
		scheme = "http"
	}
	host := domain
	parsed, err := url.Parse("https://" + domain)
	if err == nil && parsed.Hostname() != "" {
		if parsed.Port() != "" {
			return scheme + "://" + domain
		}
		host = parsed.Hostname()
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil && strings.Contains(host, ":") {
		host = ip.String()
	}
	if strings.TrimSpace(port) != "" {
		host = net.JoinHostPort(strings.Trim(host, "[]"), strings.TrimSpace(port))
	} else if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil && strings.Contains(host, ":") {
		host = "[" + ip.String() + "]"
	}
	return scheme + "://" + host
}

func resolveServerAddress(candidates []serverCandidate, check func(string) error) (string, []string, error) {
	var tried []string
	for _, candidate := range candidates {
		value := strings.TrimRight(strings.TrimSpace(candidate.value), "/")
		var err error
		if value == "" {
			err = fmt.Errorf("empty URL")
		} else if err = validateServerURL(value); err == nil {
			err = check(value)
		}
		if err == nil {
			return value, tried, nil
		}
		attempt := fmt.Sprintf("%s %q: %v", candidate.source, value, err)
		tried = append(tried, attempt)
		if candidate.explicit {
			return "", tried, fmt.Errorf("%s server %q failed discovery: %w", candidate.source, value, err)
		}
	}
	return "", tried, nil
}

func checkServerAutodiscover(base string) error {
	if err := validateServerURL(base); err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	parsed, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil {
		return err
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/api/autodiscover"
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "airports-cli/"+Version)
	request.Header.Set("X-Request-ID", uuid.NewString())
	response, err := (&http.Client{Timeout: requestTimeout}).Do(request)
	if err != nil {
		return fmt.Errorf("autodiscover request failed: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("autodiscover returned HTTP %d", response.StatusCode)
	}
	var document serverDiscovery
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&document); err != nil {
		return fmt.Errorf("decode autodiscover response: %w", err)
	}
	if !document.OK || document.Data.Name != clientProjectName {
		return fmt.Errorf("autodiscover does not identify %s", clientProjectName)
	}
	return nil
}
