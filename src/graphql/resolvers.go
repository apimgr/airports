package graphql

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/apimgr/airports/src/airports"
	"github.com/apimgr/airports/src/common/i18n"
	gqlast "github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

// graphQLArgPattern builds a regex that matches `field(... name: VALUE ...)`.
// The argument value is captured in group 1. This is a minimalist parser —
// it intentionally does not aspire to be a real GraphQL grammar.
func graphQLArgPattern(field, arg, valueRE string) *regexp.Regexp {
	return regexp.MustCompile(
		`\b` + regexp.QuoteMeta(field) + `\s*\([^)]*\b` + regexp.QuoteMeta(arg) + `\s*:\s*` + valueRE + `[^)]*\)`,
	)
}

// extractStringArg parses a quoted string argument out of
// `field(arg: "value", ...)`. Returns "" when not found.
func extractStringArg(query, field, arg string) string {
	m := graphQLArgPattern(field, arg, `"([^"]*)"`).FindStringSubmatch(query)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

// extractFloatArg parses a numeric argument out of
// `field(arg: 12.34, ...)`. Returns (0, false) when not found.
func extractFloatArg(query, field, arg string) (float64, bool) {
	m := graphQLArgPattern(field, arg, `(-?\d+(?:\.\d+)?)`).FindStringSubmatch(query)
	if len(m) < 2 {
		return 0, false
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// extractIntArg parses an integer argument out of `field(arg: 12, ...)`.
// Returns (0, false) when not found. Reuses extractFloatArg's number
// grammar since GraphQL Int literals are a subset of Float literals.
func extractIntArg(query, field, arg string) (int, bool) {
	v, ok := extractFloatArg(query, field, arg)
	if !ok {
		return 0, false
	}
	return int(v), true
}

// fieldPresent reports whether the query contains a call to the given
// field name, either with arguments (`field(...)`) or a bare selection
// set (`field { ... }`). Used for no-arg or optional-arg fields where
// extractStringArg/extractFloatArg can't anchor on a required argument.
func fieldPresent(query, field string) bool {
	depth := 0
	tokens := tokenizeGraphQL(query)
	for i, token := range tokens {
		if token.kind == '{' {
			depth++
			continue
		}
		if token.kind == '}' {
			depth--
			continue
		}
		if depth != 1 || token.kind != 'n' || token.value != field || i+1 >= len(tokens) {
			continue
		}
		if tokens[i+1].kind == '(' || tokens[i+1].kind == '{' {
			return true
		}
	}
	return false
}

type graphQLToken struct {
	kind       byte
	value      string
	start, end int
}

type graphQLRange struct{ start, end int }

func tokenizeGraphQL(query string) []graphQLToken {
	tokens := make([]graphQLToken, 0, len(query)/4)
	for i := 0; i < len(query); {
		switch c := query[i]; {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == ',':
			i++
		case c == '#':
			for i < len(query) && query[i] != '\n' && query[i] != '\r' {
				i++
			}
		case c == '"':
			start := i
			if strings.HasPrefix(query[i:], `"""`) {
				i += 3
				for i < len(query) {
					if strings.HasPrefix(query[i:], `\"""`) {
						i += 4
						continue
					}
					if strings.HasPrefix(query[i:], `"""`) {
						i += 3
						break
					}
					i++
				}
			} else {
				i++
				for i < len(query) {
					if query[i] == '\\' {
						if i+1 < len(query) {
							i += 2
						} else {
							i++
						}
						continue
					}
					if query[i] == '"' {
						i++
						break
					}
					i++
				}
			}
			tokens = append(tokens, graphQLToken{kind: 's', value: query[start:i], start: start, end: i})
		case isGraphQLNameStart(c):
			start := i
			for i < len(query) && isGraphQLNameContinue(query[i]) {
				i++
			}
			tokens = append(tokens, graphQLToken{kind: 'n', value: query[start:i], start: start, end: i})
		default:
			tokens = append(tokens, graphQLToken{kind: c, value: string(c), start: i, end: i + 1})
			i++
		}
	}
	return tokens
}

func isGraphQLNameStart(c byte) bool {
	return c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}

func isGraphQLNameContinue(c byte) bool {
	return isGraphQLNameStart(c) || c >= '0' && c <= '9'
}

func graphQLVariableDefinitionRanges(tokens []graphQLToken) []graphQLRange {
	var ranges []graphQLRange
	braceDepth, parenDepth, bracketDepth := 0, 0, 0
	for i := 0; i < len(tokens); i++ {
		token := tokens[i]
		if token.kind == 'n' && braceDepth == 0 && parenDepth == 0 && bracketDepth == 0 &&
			(token.value == "query" || token.value == "mutation" || token.value == "subscription") {
			j := i + 1
			if j < len(tokens) && tokens[j].kind == 'n' {
				j++
			}
			if j < len(tokens) && tokens[j].kind == '(' {
				depth := 1
			definition:
				for k := j + 1; k < len(tokens); k++ {
					switch tokens[k].kind {
					case '(':
						depth++
					case ')':
						depth--
						if depth == 0 {
							ranges = append(ranges, graphQLRange{start: tokens[j].start, end: tokens[k].end})
							i = k
							break definition
						}
					}
				}
			}
		}
		switch token.kind {
		case '{':
			braceDepth++
		case '}':
			braceDepth--
		case '(':
			parenDepth++
		case ')':
			parenDepth--
		case '[':
			bracketDepth++
		case ']':
			bracketDepth--
		}
	}
	return ranges
}

func applyGraphQLVariables(query string, variables map[string]interface{}) (string, error) {
	tokens := tokenizeGraphQL(query)
	definitions := graphQLVariableDefinitionRanges(tokens)
	var output strings.Builder
	output.Grow(len(query))
	last := 0
	for i := 0; i+1 < len(tokens); i++ {
		dollar, name := tokens[i], tokens[i+1]
		if dollar.kind != '$' || name.kind != 'n' || dollar.end != name.start || inGraphQLRange(dollar.start, definitions) {
			continue
		}
		value, ok := variables[name.value]
		if !ok {
			return "", fmt.Errorf("missing variable %s", name.value)
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return "", fmt.Errorf("invalid variable %s", name.value)
		}
		output.WriteString(query[last:dollar.start])
		output.Write(encoded)
		last = name.end
		i++
	}
	output.WriteString(query[last:])
	return output.String(), nil
}

func inGraphQLRange(position int, ranges []graphQLRange) bool {
	for _, current := range ranges {
		if position >= current.start && position < current.end {
			return true
		}
	}
	return false
}

// serveQuery is the resolver entry point invoked by QueryHandler.
func serveQuery(w http.ResponseWriter, r *http.Request, src AirportSource, geo GeoIPSource, options QueryOptions) {
	lang := i18n.FromContext(r.Context())

	var req request
	if r.Method == http.MethodGet {
		values := r.URL.Query()
		for key := range values {
			if key != "query" && key != "variables" && key != "operationName" {
				writeJSON(w, http.StatusBadRequest, response{Errors: []errorMessage{{Message: i18n.TranslateFormattedText(lang, "graphql.err_invalid_get_parameter", "parameter", key)}}})
				return
			}
		}
		req.Query = values.Get("query")
		req.OperationName = values.Get("operationName")
		if raw := values.Get("variables"); raw != "" {
			if len(raw) > 64*1024 || json.Unmarshal([]byte(raw), &req.Variables) != nil {
				writeJSON(w, http.StatusBadRequest, response{Errors: []errorMessage{{Message: i18n.TranslateText(lang, "graphql.err_invalid_variables")}}})
				return
			}
		}
	} else {
		// Cap request bodies to protect against unbounded JSON input.
		r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, response{
				Errors: []errorMessage{{Message: i18n.TranslateFormattedText(lang, "graphql.err_invalid_body", "error", err.Error())}},
			})
			return
		}
	}

	q := strings.TrimSpace(req.Query)
	if queryUsesCallerIP(req) {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	if q != "" && len(options.PublicReads) == 0 {
		var err error
		q, err = applyGraphQLVariables(q, req.Variables)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, response{
				Errors: []errorMessage{{Message: i18n.TranslateText(lang, "graphql.err_invalid_variables")}},
			})
			return
		}
	}
	if q == "" {
		status := http.StatusBadRequest
		message := i18n.TranslateText(lang, "graphql.err_query_required")
		if r.Method == http.MethodGet {
			status = http.StatusUnprocessableEntity
			message = "Missing required query parameter: query"
			w.Header().Set("Content-Type", "application/graphql-response+json")
		}
		writeJSON(w, status, response{Errors: []errorMessage{{
			Message:    message,
			Extensions: map[string]interface{}{"code": "GRAPHQL_QUERY_REQUIRED", "status": status},
		}}})
		return
	}
	if isGraphQLMutation(q) {
		status := http.StatusBadRequest
		if r.Method == http.MethodGet {
			status = http.StatusMethodNotAllowed
		}
		writeJSON(w, status, response{Errors: []errorMessage{{
			Message:    "GraphQL operations are read-only",
			Extensions: map[string]interface{}{"code": "GRAPHQL_VALIDATION_FAILED", "status": status},
		}}})
		return
	}
	if !withinGraphQLLimits(q) {
		writeJSON(w, http.StatusBadRequest, response{Errors: []errorMessage{{
			Message:    "GraphQL query exceeds the complexity limit",
			Extensions: map[string]interface{}{"code": "GRAPHQL_COMPLEXITY_LIMIT", "status": http.StatusBadRequest},
		}}})
		return
	}
	if len(options.PublicReads) > 0 {
		req.Query = q
		executePublicQuery(w, r, lang, req, options)
		return
	}

	if fieldPresent(q, "homepage") && options.Homepage != nil {
		writeJSON(w, http.StatusOK, response{Data: map[string]interface{}{"homepage": options.Homepage(r)}})
		return
	}
	if fieldPresent(q, "settings") && options.Settings != nil {
		writeJSON(w, http.StatusOK, response{Data: map[string]interface{}{"settings": options.Settings()}})
		return
	}

	// `airport(ident: "XXXX") { ... }` mirrors GET /airports/{ident}.
	if ident := extractStringArg(q, "airport", "ident"); ident != "" {
		apt, err := src.GetByCode(ident)
		if err != nil {
			writeJSON(w, http.StatusOK, response{
				Data: map[string]interface{}{"airport": nil},
				Errors: []errorMessage{{
					Message:    i18n.TranslateFormattedText(lang, "graphql.err_airport_not_found", "code", ident),
					Extensions: map[string]interface{}{"code": "NOT_FOUND", "status": http.StatusNotFound},
				}},
			})
			return
		}
		writeJSON(w, http.StatusOK, response{
			Data: map[string]interface{}{"airport": apt},
		})
		return
	}

	// `nearbyAirports` returns the complete REST data object.
	if fieldPresent(q, "nearbyAirports") {
		lat, latOK := extractFloatArg(q, "nearbyAirports", "lat")
		lon, lonOK := extractFloatArg(q, "nearbyAirports", "lon")
		if !latOK || !lonOK {
			writeGraphQLError(w, "nearbyAirports", i18n.TranslateText(lang, "graphql.err_nearby_requires_lon"), "BAD_REQUEST", http.StatusBadRequest)
			return
		}
		if math.IsNaN(lat) || math.IsInf(lat, 0) || lat < -90 || lat > 90 || math.IsNaN(lon) || math.IsInf(lon, 0) || lon < -180 || lon > 180 {
			writeGraphQLError(w, "nearbyAirports", "Invalid coordinates", "BAD_REQUEST", http.StatusBadRequest)
			return
		}
		radius, ok := extractFloatArg(q, "nearbyAirports", "radius")
		if !ok {
			radius = 50
		}
		// Bounds-check the caller-supplied radius: keep it positive and
		// capped so a single query can't scan the whole dataset.
		if !(radius > 0) {
			radius = 50
		}
		if radius > 500 {
			radius = 500
		}
		limit, ok := extractIntArg(q, "nearbyAirports", "limit")
		if !ok || limit <= 0 || limit > 100 {
			limit = 20
		}
		units := airports.ParseUnits(extractStringArg(q, "nearbyAirports", "units"))
		results := src.GetNearbyWithDistance(lat, lon, radius, limit, units)
		displayRadius, radiusUnit := airports.ConvertDistance(radius, units)
		writeJSON(w, http.StatusOK, response{
			Data: map[string]interface{}{"nearbyAirports": map[string]interface{}{
				"data": results, "center": map[string]float64{"lat": lat, "lon": lon},
				"radius": displayRadius, "radius_unit": radiusUnit, "units": units, "count": len(results),
			}},
		})
		return
	}

	// `airports(limit: N, page: N)` — paginated list, mirrors
	// GET /api/{api_version}/airports.
	if fieldPresent(q, "airports") {
		limit, ok := extractIntArg(q, "airports", "limit")
		if !ok || limit <= 0 || limit > 1000 {
			limit = 250
		}
		page, ok := extractIntArg(q, "airports", "page")
		if !ok || page < 1 {
			page = 1
		}
		// Guard against integer overflow: a very large page makes
		// (page-1)*limit overflow to a negative int, which would panic the
		// slice inside GetAll. Compute the offset in 64-bit space and, when it
		// lands outside the valid int range, return an empty list instead.
		offset := int64(page-1) * int64(limit)
		var results interface{} = []interface{}{}
		if offset >= 0 && offset <= int64(int(^uint(0)>>1)) {
			results = src.GetAll(limit, int(offset))
		}
		writeJSON(w, http.StatusOK, response{
			Data: map[string]interface{}{"airports": results},
		})
		return
	}

	// `searchAirports(q: "...", limit: N, page: N)` — mirrors
	// GET /api/{api_version}/airports/search.
	if term := extractStringArg(q, "searchAirports", "q"); term != "" {
		limit, ok := extractIntArg(q, "searchAirports", "limit")
		if !ok || limit <= 0 || limit > 1000 {
			limit = 50
		}
		page, ok := extractIntArg(q, "searchAirports", "page")
		if !ok || page < 1 {
			page = 1
		}
		// Guard against integer overflow: a very large page makes
		// (page-1)*limit overflow to a negative int, which would panic the
		// slice inside Search. Compute the offset in 64-bit space and, when it
		// lands outside the valid int range, return an empty list instead.
		offset := int64(page-1) * int64(limit)
		var results interface{} = []interface{}{}
		if offset >= 0 && offset <= int64(int(^uint(0)>>1)) {
			results = src.Search(term, limit, int(offset))
		}
		writeJSON(w, http.StatusOK, response{
			Data: map[string]interface{}{"searchAirports": results},
		})
		return
	}

	// `airportsWithin(latMin:, latMax:, lonMin:, lonMax:)` — bounding-box lookup,
	// mirrors GET /api/{api_version}/airports/within.
	if fieldPresent(q, "airportsWithin") {
		latMin, latMinOK := extractFloatArg(q, "airportsWithin", "latMin")
		latMax, latMaxOK := extractFloatArg(q, "airportsWithin", "latMax")
		lonMin, lonMinOK := extractFloatArg(q, "airportsWithin", "lonMin")
		lonMax, lonMaxOK := extractFloatArg(q, "airportsWithin", "lonMax")
		if !latMinOK || !latMaxOK || !lonMinOK || !lonMaxOK {
			writeGraphQLError(w, "airportsWithin", i18n.TranslateText(lang, "graphql.err_within_requires_bounds"), "BAD_REQUEST", http.StatusBadRequest)
			return
		}
		results := src.GetInBoundingBox(latMin, latMax, lonMin, lonMax)
		writeJSON(w, http.StatusOK, response{
			Data: map[string]interface{}{"airportsWithin": map[string]interface{}{"data": results, "count": len(results)}},
		})
		return
	}

	// `autocompleteAirports(q: "...", limit: N)` — mirrors
	// GET /api/{api_version}/airports/autocomplete.
	if fieldPresent(q, "autocompleteAirports") {
		term := extractStringArg(q, "autocompleteAirports", "q")
		if len(term) < 2 {
			writeGraphQLError(w, "autocompleteAirports", i18n.TranslateText(lang, "graphql.err_query_too_short"), "BAD_REQUEST", http.StatusBadRequest)
			return
		}
		limit, ok := extractIntArg(q, "autocompleteAirports", "limit")
		if !ok || limit <= 0 || limit > 50 {
			limit = 10
		}
		results := src.Search(term, limit, 0)
		writeJSON(w, http.StatusOK, response{
			Data: map[string]interface{}{"autocompleteAirports": map[string]interface{}{"suggestions": results, "query": term}},
		})
		return
	}

	// `countries` — mirrors GET /api/{api_version}/countries.
	if fieldPresent(q, "countries") {
		writeJSON(w, http.StatusOK, response{
			Data: map[string]interface{}{"countries": src.GetCountries()},
		})
		return
	}

	// `statesCountry(country: "...")` — mirrors GET /api/{api_version}/states/{country}.
	if fieldPresent(q, "statesCountry") {
		country := extractStringArg(q, "statesCountry", "country")
		if country == "" {
			writeGraphQLError(w, "statesCountry", i18n.TranslateText(lang, "graphql.err_query_required"), "BAD_REQUEST", http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, response{
			Data: map[string]interface{}{"statesCountry": src.GetStatesInCountry(country)},
		})
		return
	}

	// `airportStats` — mirrors GET /api/{api_version}/stats.
	if fieldPresent(q, "airportStats") {
		raw := src.Stats()
		stats := map[string]interface{}{
			"totalAirports": raw["total_airports"],
			"countries":     raw["countries"],
			"cities":        raw["cities"],
			"withIata":      raw["with_iata"],
		}
		writeJSON(w, http.StatusOK, response{
			Data: map[string]interface{}{"airportStats": stats},
		})
		return
	}

	// `geoipCaller` and `geoipLookup(ip: "...")` mirror the caller and IP routes.
	if fieldPresent(q, "geoipCaller") || fieldPresent(q, "geoipLookup") {
		field := "geoipLookup"
		if fieldPresent(q, "geoipCaller") {
			field = "geoipCaller"
		}
		ipArg := extractStringArg(q, field, "ip")
		if field == "geoipCaller" {
			ipArg = requestClientIP(r, options)
		} else if ipArg == "" {
			writeJSON(w, http.StatusOK, response{
				Errors: []errorMessage{{Message: i18n.TranslateText(lang, "graphql.err_query_required")}},
			})
			return
		}
		if geo == nil {
			writeJSON(w, http.StatusOK, response{
				Errors: []errorMessage{{Message: i18n.TranslateFormattedText(lang, "graphql.err_geoip_lookup_failed", "ip", ipArg)}},
			})
			return
		}
		location, err := geo.LookupString(ipArg)
		if err != nil {
			writeJSON(w, http.StatusOK, response{
				Errors: []errorMessage{{Message: i18n.TranslateFormattedText(lang, "graphql.err_geoip_lookup_failed", "ip", ipArg)}},
			})
			return
		}
		writeJSON(w, http.StatusOK, response{
			Data: map[string]interface{}{field: location},
		})
		return
	}

	if fieldPresent(q, "geoipAirportsNearby") {
		ipArg := extractStringArg(q, "geoipAirportsNearby", "ip")
		if ipArg == "" {
			ipArg = requestClientIP(r, options)
		}
		radius, ok := extractFloatArg(q, "geoipAirportsNearby", "radius")
		if !ok || radius <= 0 {
			radius = 100
		}
		if radius > 500 {
			radius = 500
		}
		limit, ok := extractIntArg(q, "geoipAirportsNearby", "limit")
		if !ok || limit <= 0 || limit > 100 {
			limit = 10
		}
		units := airports.ParseUnits(extractStringArg(q, "geoipAirportsNearby", "units"))
		if geo == nil {
			writeJSON(w, http.StatusOK, response{Errors: []errorMessage{{Message: i18n.TranslateFormattedText(lang, "graphql.err_geoip_lookup_failed", "ip", ipArg)}}})
			return
		}
		location, err := geo.LookupString(ipArg)
		if err != nil {
			writeJSON(w, http.StatusOK, response{Errors: []errorMessage{{Message: i18n.TranslateFormattedText(lang, "graphql.err_geoip_lookup_failed", "ip", ipArg)}}})
			return
		}
		results := src.GetNearbyWithDistance(location.Latitude, location.Longitude, radius, limit, units)
		displayRadius, radiusUnit := airports.ConvertDistance(radius, units)
		writeJSON(w, http.StatusOK, response{Data: map[string]interface{}{"geoipAirportsNearby": map[string]interface{}{
			"location": location, "nearbyAirports": results, "radius": displayRadius,
			"radiusUnit": radiusUnit, "units": units,
		}}})
		return
	}

	writeJSON(w, http.StatusOK, response{
		Errors: []errorMessage{{Message: i18n.TranslateText(lang, "graphql.err_unsupported_query")}},
	})
}

func queryUsesCallerIP(req request) bool {
	document, err := parser.ParseQuery(&gqlast.Source{Input: req.Query})
	if err != nil {
		return false
	}
	fragments := make(map[string]*gqlast.FragmentDefinition, len(document.Fragments))
	for _, fragment := range document.Fragments {
		fragments[fragment.Name] = fragment
	}
	var selected []*gqlast.OperationDefinition
	for _, operation := range document.Operations {
		if req.OperationName == "" || operation.Name == req.OperationName {
			selected = append(selected, operation)
		}
	}
	for _, operation := range selected {
		if selectionUsesCallerIP(operation.SelectionSet, fragments, req.Variables, make(map[string]bool)) {
			return true
		}
	}
	return false
}

func selectionUsesCallerIP(selection gqlast.SelectionSet, fragments map[string]*gqlast.FragmentDefinition, variables map[string]interface{}, visited map[string]bool) bool {
	for _, item := range selection {
		switch current := item.(type) {
		case *gqlast.Field:
			if current.Name == "geoipCaller" {
				return true
			}
			if current.Name == "geoipAirportsNearby" {
				ip := current.Arguments.ForName("ip")
				if ip == nil {
					return true
				}
				value, err := ip.Value.Value(variables)
				if err != nil || value == nil || value == "" {
					return true
				}
			}
			if selectionUsesCallerIP(current.SelectionSet, fragments, variables, visited) {
				return true
			}
		case *gqlast.InlineFragment:
			if selectionUsesCallerIP(current.SelectionSet, fragments, variables, visited) {
				return true
			}
		case *gqlast.FragmentSpread:
			if !visited[current.Name] {
				visited[current.Name] = true
				if fragment := fragments[current.Name]; fragment != nil && selectionUsesCallerIP(fragment.SelectionSet, fragments, variables, visited) {
					return true
				}
			}
		}
	}
	return false
}

func isGraphQLMutation(query string) bool {
	tokens := tokenizeGraphQL(query)
	return len(tokens) > 0 && tokens[0].kind == 'n' && tokens[0].value == "mutation"
}

func withinGraphQLLimits(query string) bool {
	if len(query) > 64*1024 {
		return false
	}
	depth, maxDepth, selections := 0, 0, 0
	for _, token := range tokenizeGraphQL(query) {
		if token.kind == '{' {
			depth++
			if depth > maxDepth {
				maxDepth = depth
			}
		} else if token.kind == '}' {
			depth--
		} else if token.kind == 'n' && depth > 0 && token.value != "true" && token.value != "false" && token.value != "null" {
			selections++
		}
		if depth < 0 || selections > 500 {
			return false
		}
	}
	return depth == 0 && maxDepth <= 12
}

func requestClientIP(r *http.Request, options QueryOptions) string {
	if options.ClientIP != nil {
		return options.ClientIP(r)
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func writeGraphQLError(w http.ResponseWriter, field, message, code string, status int) {
	writeJSON(w, http.StatusOK, response{
		Data: map[string]interface{}{field: nil},
		Errors: []errorMessage{{
			Message:    message,
			Extensions: map[string]interface{}{"code": code, "status": status},
		}},
	})
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	if value, ok := v.(response); ok && len(value.Errors) > 0 {
		for i := range value.Errors {
			if value.Errors[i].Extensions != nil {
				continue
			}
			errorStatus := status
			if errorStatus < http.StatusBadRequest {
				errorStatus = http.StatusBadRequest
			}
			value.Errors[i].Extensions = map[string]interface{}{"code": "GRAPHQL_ERROR", "status": errorStatus}
		}
		v = value
	}
	if value, ok := v.(response); ok {
		value.Data = graphqlOutput(value.Data)
		v = value
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func graphqlOutput(value interface{}) interface{} {
	encoded, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var decoded interface{}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		return value
	}
	return graphQLMapEntries(camelGraphQLKeys(decoded, ""))
}

func graphQLMapEntries(value interface{}) interface{} {
	root, ok := value.(map[string]interface{})
	if !ok {
		return value
	}
	for _, field := range []string{"countries", "statesCountry"} {
		if counts, ok := root[field].(map[string]interface{}); ok {
			root[field] = namedCountEntries(counts)
		}
	}
	if autodiscover, ok := root["apiAutodiscover"].(map[string]interface{}); ok {
		if releases, ok := autodiscover["cliVersions"].(map[string]interface{}); ok {
			keys := sortedMapKeys(releases)
			entries := make([]map[string]interface{}, 0, len(keys))
			for _, key := range keys {
				entries = append(entries, map[string]interface{}{"key": key, "value": releases[key]})
			}
			autodiscover["cliVersions"] = entries
		}
	}
	for _, field := range []string{"apiSwagger", "serverSwagger"} {
		if document, ok := root[field].(map[string]interface{}); ok {
			root[field] = graphQLOpenAPIDocument(document)
		}
	}
	return root
}

func graphQLOpenAPIDocument(document map[string]interface{}) map[string]interface{} {
	if paths, ok := document["paths"].(map[string]interface{}); ok {
		document["paths"] = graphQLOpenAPIEntries(paths, func(value interface{}) interface{} {
			item, _ := value.(map[string]interface{})
			for _, method := range []string{"get", "post", "put", "patch", "delete", "head", "options"} {
				if operation, ok := item[method].(map[string]interface{}); ok {
					graphQLOpenAPIOperation(operation)
				}
			}
			return item
		})
	}
	if components, ok := document["components"].(map[string]interface{}); ok {
		if schemas, ok := components["schemas"].(map[string]interface{}); ok {
			components["schemas"] = graphQLOpenAPIEntries(schemas, graphQLOpenAPISchema)
		}
		if schemes, ok := components["securitySchemes"].(map[string]interface{}); ok {
			components["securitySchemes"] = graphQLOpenAPIEntries(schemes, func(value interface{}) interface{} { return value })
		}
	}
	if security, ok := document["security"].([]interface{}); ok {
		for index, requirement := range security {
			if requirementMap, ok := requirement.(map[string]interface{}); ok {
				security[index] = map[string]interface{}{"schemes": graphQLOpenAPIEntries(requirementMap, func(value interface{}) interface{} { return value })}
			}
		}
	}
	return document
}

func graphQLOpenAPIOperation(operation map[string]interface{}) {
	if responses, ok := operation["responses"].(map[string]interface{}); ok {
		operation["responses"] = graphQLOpenAPIEntries(responses, func(value interface{}) interface{} {
			response, _ := value.(map[string]interface{})
			graphQLOpenAPIContent(response)
			return response
		})
	}
	if body, ok := operation["requestBody"].(map[string]interface{}); ok {
		graphQLOpenAPIContent(body)
	}
	if security, ok := operation["security"].([]interface{}); ok {
		for index, requirement := range security {
			if requirementMap, ok := requirement.(map[string]interface{}); ok {
				security[index] = map[string]interface{}{"schemes": graphQLOpenAPIEntries(requirementMap, func(value interface{}) interface{} { return value })}
			}
		}
	}
}

func graphQLOpenAPIContent(value map[string]interface{}) {
	content, ok := value["content"].(map[string]interface{})
	if !ok {
		return
	}
	value["content"] = graphQLOpenAPIEntries(content, func(value interface{}) interface{} {
		media, _ := value.(map[string]interface{})
		if schema, ok := media["schema"].(map[string]interface{}); ok {
			media["schema"] = graphQLOpenAPISchema(schema)
		}
		return media
	})
}

func graphQLOpenAPISchema(value interface{}) interface{} {
	schema, ok := value.(map[string]interface{})
	if !ok {
		return value
	}
	if reference, ok := schema["$ref"]; ok {
		schema["ref"] = reference
		delete(schema, "$ref")
	}
	if properties, ok := schema["properties"].(map[string]interface{}); ok {
		schema["properties"] = graphQLOpenAPIEntries(properties, graphQLOpenAPISchema)
	}
	if items, ok := schema["items"]; ok {
		schema["items"] = graphQLOpenAPISchema(items)
	}
	if additional, ok := schema["additionalProperties"]; ok {
		if nested, ok := additional.(map[string]interface{}); ok {
			schema["additionalProperties"] = graphQLOpenAPISchema(nested)
		} else if allowed, ok := additional.(bool); ok {
			schema["additionalPropertiesAllowed"] = allowed
			delete(schema, "additionalProperties")
		}
	}
	return schema
}

func graphQLOpenAPIEntries(values map[string]interface{}, convert func(interface{}) interface{}) []map[string]interface{} {
	keys := sortedMapKeys(values)
	entries := make([]map[string]interface{}, 0, len(keys))
	for _, key := range keys {
		entries = append(entries, map[string]interface{}{"key": key, "value": convert(values[key])})
	}
	return entries
}

func namedCountEntries(counts map[string]interface{}) []map[string]interface{} {
	keys := sortedMapKeys(counts)
	entries := make([]map[string]interface{}, 0, len(keys))
	for _, key := range keys {
		value, ok := counts[key].(float64)
		if !ok {
			continue
		}
		entries = append(entries, map[string]interface{}{"key": key, "value": int(value)})
	}
	return entries
}

func sortedMapKeys(values map[string]interface{}) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func camelGraphQLKeys(value interface{}, parent string) interface{} {
	switch item := value.(type) {
	case map[string]interface{}:
		converted := make(map[string]interface{}, len(item))
		for key, child := range item {
			field := camelGraphQLKey(key)
			if dynamicGraphQLMap(parent, key) {
				converted[key] = camelGraphQLKeys(child, field)
			} else {
				converted[field] = camelGraphQLKeys(child, field)
			}
		}
		return converted
	case []interface{}:
		converted := make([]interface{}, len(item))
		for i, child := range item {
			converted[i] = camelGraphQLKeys(child, parent)
		}
		return converted
	default:
		return value
	}
}

func dynamicGraphQLMap(parent, field string) bool {
	switch parent {
	case "countries", "statesCountry", "cliVersions", "paths", "schemas", "securitySchemes", "responses", "content", "properties", "security":
		return true
	default:
		return false
	}
}

func camelGraphQLKey(key string) string {
	var result strings.Builder
	result.Grow(len(key))
	upperNext := false
	for _, char := range key {
		if char == '_' || char == '-' {
			upperNext = true
			continue
		}
		if upperNext {
			if char >= 'a' && char <= 'z' {
				char -= 'a' - 'A'
			}
			upperNext = false
		}
		result.WriteRune(char)
	}
	return result.String()
}
