package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"

	graphqlpkg "github.com/apimgr/airports/src/graphql"
	"github.com/go-chi/chi/v5"
)

func (s *Server) graphqlPublicReads() map[string]graphqlpkg.PublicRead {
	api := s.APIBasePath()
	reads := map[string]graphqlpkg.PublicRead{
		"get":                  s.graphqlPublicRead(api+"/", http.HandlerFunc(s.handleAPIInfo)),
		"airports":             s.graphqlPublicRead(api+"/airports", http.HandlerFunc(s.handleGetAirports)),
		"airport":              s.graphqlPublicRead(api+"/airports/{ident}", http.HandlerFunc(s.handleGetAirportByIdent)),
		"searchAirports":       s.graphqlPublicRead(api+"/airports/search", http.HandlerFunc(s.handleSearchAirports)),
		"nearbyAirports":       s.graphqlPublicRead(api+"/airports/nearby", http.HandlerFunc(s.handleNearbyAirports)),
		"airportsWithin":       s.graphqlPublicRead(api+"/airports/within", http.HandlerFunc(s.handleBBoxAirports)),
		"autocompleteAirports": s.graphqlPublicRead(api+"/airports/autocomplete", http.HandlerFunc(s.handleAutocomplete)),
		"countries":            s.graphqlPublicRead(api+"/countries", http.HandlerFunc(s.handleGetCountries)),
		"statesCountry":        s.graphqlPublicRead(api+"/states/{country}", http.HandlerFunc(s.handleGetStates)),
		"airportStats":         s.graphqlPublicRead(api+"/stats", http.HandlerFunc(s.handleAirportStats)),
		"geoipCaller":          s.graphqlPublicRead(api+"/geoip", http.HandlerFunc(s.handleGeoIPLookup)),
		"geoipLookup":          s.graphqlPublicRead(api+"/geoip/{ip}", http.HandlerFunc(s.handleGeoIPLookupIP)),
		"geoipAirportsNearby":  s.graphqlPublicRead(api+"/geoip/airports/nearby", http.HandlerFunc(s.handleGeoIPNearbyAirports)),
		"homepage":             s.graphqlPublicRead(api+"/homepage", http.HandlerFunc(s.handleHomepageAPI)),
		"settings":             s.graphqlPublicRead(api+"/settings", http.HandlerFunc(s.handleGetSettings)),
		"apiAutodiscover":      s.graphqlPublicRead("/api/autodiscover", http.HandlerFunc(s.handleAutodiscover)),
		"wellKnownLlmsTxt":     s.graphqlPublicRead("/.well-known/llms.txt", http.HandlerFunc(s.handleLLMSTxt)),
		"securityTxt":          s.graphqlPublicRead("/.well-known/security.txt", http.HandlerFunc(s.handleSecurityTxt)),
		"llmsTxt":              s.graphqlPublicRead("/llms.txt", http.HandlerFunc(s.handleLLMSTxt)),
		"health":               s.graphqlPublicRead(api+"/server/healthz", http.HandlerFunc(s.handleServerHealthz)),
		"serverAbout":          s.graphqlPublicRead(api+"/server/about", http.HandlerFunc(s.handleServerAboutAPI)),
		"serverDpo":            s.graphqlPublicRead(api+"/server/dpo", http.HandlerFunc(s.handleServerDPOAPI)),
		"serverHelp":           s.graphqlPublicRead(api+"/server/help", http.HandlerFunc(s.handleServerHelpAPI)),
		"serverHelpMcp":        s.graphqlPublicRead(api+"/server/help/mcp", http.HandlerFunc(s.handleServerMCPHelpAPI)),
		"serverPrivacy":        s.graphqlPublicRead(api+"/server/privacy", http.HandlerFunc(s.handleServerPrivacyAPI)),
		"serverSecurity":       s.graphqlPublicRead(api+"/server/security", http.HandlerFunc(s.handleServerSecurityAPI)),
		"serverSecurityPolicy": s.graphqlPublicRead(api+"/server/security/policy", http.HandlerFunc(s.handleServerSecurityPolicyAPI)),
		"serverSecurityThanks": s.graphqlPublicRead(api+"/server/security/thanks", http.HandlerFunc(s.handleServerSecurityThanksAPI)),
		"serverTerms":          s.graphqlPublicRead(api+"/server/terms", http.HandlerFunc(s.handleServerTermsAPI)),
	}
	return reads
}

func (s *Server) graphqlPublicRead(path string, handler http.Handler) graphqlpkg.PublicRead {
	return func(request *http.Request, args map[string]interface{}) graphqlpkg.PublicReadResult {
		clone := request.Clone(request.Context())
		requestURL := *request.URL
		requestURL.Path = path
		values := make(url.Values, len(args))
		routeContext := chi.NewRouteContext()
		for key, value := range args {
			if value != nil {
				name := restQueryName(key)
				argument := fmt.Sprint(value)
				placeholder := "{" + name + "}"
				if strings.Contains(requestURL.Path, placeholder) {
					requestURL.Path = strings.Replace(requestURL.Path, placeholder, argument, 1)
					routeContext.URLParams.Add(name, argument)
				} else {
					values.Set(name, argument)
				}
			}
		}
		requestURL.RawQuery = values.Encode()
		clone.URL = &requestURL
		clone = clone.WithContext(context.WithValue(clone.Context(), chi.RouteCtxKey, routeContext))
		clone.Method = http.MethodGet
		clone.Header = clone.Header.Clone()
		clone.Header.Set("Accept", "application/json")

		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, clone)
		status := recorder.Code
		body := recorder.Body.Bytes()
		healthRead := strings.Contains(path, "healthz")
		if status >= http.StatusBadRequest && !healthRead {
			return graphqlpkg.PublicReadResult{Code: publicReadErrorCode(body), Message: publicReadErrorMessage(body), Status: status}
		}
		if !strings.Contains(recorder.Header().Get("Content-Type"), "json") {
			return graphqlpkg.PublicReadResult{Data: string(body), Status: status}
		}

		var payload map[string]interface{}
		if err := json.Unmarshal(body, &payload); err != nil {
			return graphqlpkg.PublicReadResult{Code: "INVALID_REST_RESPONSE", Status: http.StatusBadGateway}
		}
		if ok, exists := payload["ok"].(bool); exists && !ok {
			return graphqlpkg.PublicReadResult{Code: publicReadErrorCode(body), Message: publicReadErrorMessage(body), Status: status}
		}
		if data, exists := payload["data"]; exists {
			if strings.Contains(path, "healthz") {
				data = graphQLHealthData(data)
			}
			if healthRead {
				status = http.StatusOK
			}
			return graphqlpkg.PublicReadResult{Data: data, Status: status}
		}
		if strings.Contains(path, "healthz") {
			payload = graphQLHealthData(payload).(map[string]interface{})
		}
		if healthRead {
			status = http.StatusOK
		}
		return graphqlpkg.PublicReadResult{Data: payload, Status: status}
	}
}

func restQueryName(name string) string {
	var result strings.Builder
	result.Grow(len(name) + 4)
	for _, char := range name {
		if char >= 'A' && char <= 'Z' {
			result.WriteByte('_')
			char += 'a' - 'A'
		}
		result.WriteRune(char)
	}
	return result.String()
}

func graphQLHealthData(value interface{}) interface{} {
	data, ok := value.(map[string]interface{})
	if !ok {
		return value
	}
	checks, _ := data["checks"].(map[string]interface{})
	checkNames := make([]string, 0, len(checks))
	for name := range checks {
		checkNames = append(checkNames, name)
	}
	sort.Strings(checkNames)
	checkList := make([]map[string]interface{}, 0, len(checkNames))
	for _, name := range checkNames {
		checkList = append(checkList, map[string]interface{}{"name": name, "status": checks[name], "message": ""})
	}
	data["checks"] = checkList

	stats, _ := data["stats"].(map[string]interface{})
	statNames := make([]string, 0, len(stats))
	for name := range stats {
		statNames = append(statNames, name)
	}
	sort.Strings(statNames)
	statList := make([]map[string]interface{}, 0, len(statNames))
	for _, name := range statNames {
		value, valid := stats[name].(float64)
		if !valid {
			continue
		}
		statList = append(statList, map[string]interface{}{"name": name, "value": value})
	}
	data["stats"] = statList
	return data
}

func publicReadErrorCode(body []byte) string {
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "REST_READ_FAILED"
	}
	if code, ok := payload["error"].(string); ok && code != "" {
		return code
	}
	if err, ok := payload["error"].(map[string]interface{}); ok {
		if code, ok := err["code"].(string); ok && code != "" {
			return code
		}
	}
	return "REST_READ_FAILED"
}

func publicReadErrorMessage(body []byte) string {
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "REST read failed"
	}
	if message, ok := payload["message"].(string); ok && message != "" {
		return message
	}
	if err, ok := payload["error"].(map[string]interface{}); ok {
		if message, ok := err["message"].(string); ok && message != "" {
			return message
		}
	}
	return publicReadErrorCode(body)
}
