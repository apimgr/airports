package httputil

import (
	"mime"
	"net/http"
	"strconv"
	"strings"
)

func IsOurCLIClient(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("User-Agent"), "airports-cli/")
}

func IsTextBrowser(r *http.Request) bool {
	ua := strings.ToLower(r.Header.Get("User-Agent"))
	for _, marker := range []string{"lynx/", "w3m/", "links ", "links/", "elinks/", "browsh/", "carbonyl/", "netsurf"} {
		if strings.Contains(ua, marker) {
			return true
		}
	}
	return false
}

func IsHTTPTool(r *http.Request) bool {
	ua := strings.ToLower(r.Header.Get("User-Agent"))
	for _, marker := range []string{"curl/", "wget/", "httpie/"} {
		if strings.Contains(ua, marker) {
			return true
		}
	}
	return false
}

func IsNonInteractiveClient(r *http.Request) bool {
	if IsOurCLIClient(r) || IsTextBrowser(r) {
		return false
	}
	return IsHTTPTool(r)
}

func GetAPIResponseFormat(r *http.Request) string {
	if strings.HasSuffix(r.URL.Path, ".txt") {
		return "text"
	}
	accept := strings.Join(r.Header.Values("Accept"), ",")
	if acceptsExplicit(accept, "application/json") {
		return "json"
	}
	if acceptsExplicit(accept, "text/plain") {
		return "text"
	}
	if IsNonInteractiveClient(r) {
		return "text"
	}
	return "json"
}

func GetFrontendResponseFormat(r *http.Request) string {
	format := detectClientType(r)
	if format == "html" && IsTextBrowser(r) {
		return "nojs"
	}
	return format
}

func detectClientType(r *http.Request) string {
	accept := strings.Join(r.Header.Values("Accept"), ",")
	if acceptsExplicit(accept, "application/json") {
		return "json"
	}
	if acceptsExplicit(accept, "text/html") {
		return "html"
	}
	if acceptsExplicit(accept, "text/plain") {
		return "text"
	}
	if IsOurCLIClient(r) {
		return "json"
	}
	if IsTextBrowser(r) {
		return "html"
	}
	if IsHTTPTool(r) {
		return "text"
	}
	return "html"
}

func acceptsExplicit(header, mediaType string) bool {
	for _, value := range strings.Split(header, ",") {
		parsedType, parameters, err := mime.ParseMediaType(strings.TrimSpace(value))
		if err != nil || !strings.EqualFold(parsedType, mediaType) {
			continue
		}
		quality := 1.0
		if raw, ok := parameters["q"]; ok {
			parsed, err := strconv.ParseFloat(raw, 64)
			if err != nil || parsed < 0 || parsed > 1 {
				quality = 0
			} else {
				quality = parsed
			}
		}
		if quality > 0 {
			return true
		}
	}
	return false
}
