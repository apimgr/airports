package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
)

var reportPrivateIP = regexp.MustCompile(`(?:10\.|127\.|169\.254\.|192\.168\.|172\.(?:1[6-9]|2[0-9]|3[01])\.)[0-9.]+`)

func (s *Server) handleServerReport(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if name != "csp" && name != "nel" && name != "default" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	mediaType, valid := reportContentTypeForRoute(name, r.Header.Get("Content-Type"))
	if !valid {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	summary := summarizeReports(name, body)
	if summary.cspCount > 0 && s.securityLog != nil {
		blockedURI, directive := cspReportFields(body)
		line := fmt.Sprintf("security.csp_violation ip=%q blocked-uri=%q violated-directive=%q", realIP(r), blockedURI, directive)
		if err := s.securityLog.Write(line); err != nil {
			log.Printf("Warning: failed to write CSP report event to security log: %v", err)
		}
	}
	if summary.otherCount > 0 && s.securityLog != nil {
		line := fmt.Sprintf("security.browser_report ip=%q route=%q media-type=%q report-count=%d", realIP(r), name, mediaType, summary.otherCount)
		if err := s.securityLog.Write(line); err != nil {
			log.Printf("Warning: failed to write browser report event to security log: %v", err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

type reportSummary struct {
	cspCount   int
	otherCount int
}

func summarizeReports(route string, payload []byte) reportSummary {
	var value any
	if json.Unmarshal(payload, &value) != nil {
		return reportSummary{}
	}
	if route == "csp" {
		report, ok := value.(map[string]any)
		if !ok {
			return reportSummary{}
		}
		if _, ok := report["csp-report"].(map[string]any); ok {
			return reportSummary{cspCount: 1}
		}
		return reportSummary{}
	}
	reports, ok := value.([]any)
	if !ok {
		return reportSummary{}
	}
	var summary reportSummary
	for _, value := range reports {
		report, ok := value.(map[string]any)
		if !ok {
			continue
		}
		typeName, ok := report["type"].(string)
		if !ok || typeName == "" {
			continue
		}
		body, ok := report["body"].(map[string]any)
		if !ok || len(body) == 0 {
			continue
		}
		if route == "default" && typeName == "csp-violation" {
			summary.cspCount++
		} else {
			summary.otherCount++
		}
	}
	return summary
}

func reportContentTypeForRoute(name, value string) (string, bool) {
	mediaType, _, err := mime.ParseMediaType(value)
	if err != nil {
		return "", false
	}
	mediaType = strings.ToLower(mediaType)
	if name == "csp" {
		return mediaType, mediaType == "application/csp-report"
	}
	return mediaType, mediaType == "application/reports+json"
}

func cspReportFields(payload []byte) (string, string) {
	var value any
	if json.Unmarshal(payload, &value) != nil {
		return "", ""
	}
	var report map[string]any
	switch decoded := value.(type) {
	case map[string]any:
		if nested, ok := decoded["csp-report"].(map[string]any); ok {
			report = nested
		} else {
			report = decoded
		}
	case []any:
		for _, value := range decoded {
			if item, ok := value.(map[string]any); ok && item["type"] == "csp-violation" {
				report, _ = item["body"].(map[string]any)
				if report != nil {
					break
				}
			}
		}
	}
	if report == nil {
		return "", ""
	}
	blocked := stringReportField(report, "blocked-uri", "blockedURL", "blockedURL")
	directive := stringReportField(report, "violated-directive", "effectiveDirective", "effective-directive")
	return sanitizeReportURL(blocked), sanitizeReportText(directive, 200)
}

func stringReportField(report map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := report[key].(string); ok {
			return value
		}
	}
	return ""
}

func sanitizeReportURL(value string) string {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" {
		return "[redacted]"
	}
	if parsed.Scheme == "http" || parsed.Scheme == "https" {
		host := parsed.Hostname()
		if host == "" {
			return "[redacted]"
		}
		if ip := net.ParseIP(host); ip != nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()) {
			host = "[redacted]"
		} else {
			host = reportPrivateIP.ReplaceAllString(host, "[redacted]")
		}
		if parsed.Port() != "" {
			host += ":" + parsed.Port()
		}
		return parsed.Scheme + "://" + host
	}
	return parsed.Scheme + ":[redacted]"
}

func sanitizeReportText(value string, limit int) string {
	value = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, value)
	if runes := []rune(value); len(runes) > limit {
		value = string(runes[:limit])
	}
	return value
}
