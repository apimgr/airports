package swagger

import (
	"encoding/json"
	"net/http"
	"strings"
	"unicode"

	"github.com/apimgr/airports/src/common/i18n"
)

// BuildSpec returns the annotated OpenAPI 3.0 operation metadata for the
// Airports API. The running router supplies the authoritative route and
// method set through BuildSpecWithRoutes.
// version is injected at runtime from the build-time Version variable so
// the spec always reflects the running binary version. apiVersion is the
// configured API path segment (server.api_version, default "v1") and must
// never be hardcoded (PART 14, "NEVER hardcode v1"). lang selects the
// translated description/summary text (PART 30) — an empty lang falls
// back to English via i18n's own fallback chain.
func BuildSpec(version, apiVersion string, lang string, baseURL ...string) map[string]interface{} {
	if version == "" {
		version = "dev"
	}
	if apiVersion == "" {
		apiVersion = "v1"
	}
	t := func(key string) string { return i18n.TranslateText(lang, key) }
	prefix := ""
	if len(baseURL) > 0 {
		prefix = strings.TrimSuffix(baseURL[0], "/")
	}
	return map[string]interface{}{
		"openapi": "3.0.0",
		"info": map[string]interface{}{
			"title":       "Airports API",
			"description": t("swagger.info_description"),
			"version":     version,
			"contact": map[string]string{
				"name": "Airports API",
				"url":  "https://github.com/apimgr/airports",
			},
			"license": map[string]string{
				"name": "MIT",
				"url":  "https://opensource.org/licenses/MIT",
			},
		},
		"servers": []map[string]string{
			{"url": prefix + "/api/" + apiVersion, "description": "API " + apiVersion},
		},
		"tags": []map[string]string{
			{"name": "airports", "description": t("swagger.tag_airports")},
			{"name": "geoip", "description": t("swagger.tag_geoip")},
			{"name": "server", "description": t("swagger.tag_server")},
		},
		"paths": map[string]interface{}{
			// Airport endpoints
			"/airports": map[string]interface{}{
				"get": map[string]interface{}{
					"tags":        []string{"airports"},
					"operationId": "listAirports",
					"summary":     t("swagger.list_airports_summary"),
					"description": t("swagger.list_airports_description"),
					"parameters": []map[string]interface{}{
						{"name": "page", "in": "query", "description": t("swagger.param_page"), "schema": map[string]string{"type": "integer"}},
						{"name": "limit", "in": "query", "description": t("swagger.param_limit_250"), "schema": map[string]string{"type": "integer"}},
					},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{"description": t("swagger.resp_airports_list")},
					},
				},
			},
			"/airports/{ident}": map[string]interface{}{
				"get": map[string]interface{}{
					"tags":        []string{"airports"},
					"operationId": "getAirport",
					"summary":     t("swagger.get_airport_summary"),
					"parameters": []map[string]interface{}{
						{"name": "ident", "in": "path", "required": true, "description": t("swagger.param_ident"), "schema": map[string]string{"type": "string"}},
					},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{"description": t("swagger.resp_airport_object")},
						"404": map[string]interface{}{"description": t("swagger.resp_airport_not_found")},
					},
				},
			},
			"/airports/search": map[string]interface{}{
				"get": map[string]interface{}{
					"tags":        []string{"airports"},
					"operationId": "searchAirports",
					"summary":     t("swagger.search_airports_summary"),
					"description": t("swagger.search_airports_description"),
					"parameters": []map[string]interface{}{
						{"name": "q", "in": "query", "required": true, "description": t("swagger.param_query"), "schema": map[string]string{"type": "string"}},
						{"name": "limit", "in": "query", "description": t("swagger.param_limit_50"), "schema": map[string]string{"type": "integer"}},
						{"name": "page", "in": "query", "description": t("swagger.param_page"), "schema": map[string]string{"type": "integer"}},
					},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{"description": t("swagger.resp_airports_matching")},
					},
				},
			},
			"/airports/nearby": map[string]interface{}{
				"get": map[string]interface{}{
					"tags":        []string{"airports"},
					"operationId": "nearbyAirports",
					"summary":     t("swagger.nearby_summary"),
					"description": t("swagger.nearby_description"),
					"parameters": []map[string]interface{}{
						{"name": "lat", "in": "query", "required": true, "description": t("swagger.param_lat"), "schema": map[string]string{"type": "number"}},
						{"name": "lon", "in": "query", "required": true, "description": t("swagger.param_lon"), "schema": map[string]string{"type": "number"}},
						{"name": "radius", "in": "query", "description": t("swagger.param_radius"), "schema": map[string]string{"type": "number"}},
						{"name": "limit", "in": "query", "description": t("swagger.param_limit_20"), "schema": map[string]string{"type": "integer"}},
						{"name": "units", "in": "query", "description": t("swagger.param_units"), "schema": map[string]string{"type": "string"}},
					},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{"description": t("swagger.resp_airports_by_distance")},
					},
				},
			},
			"/airports/within": map[string]interface{}{
				"get": map[string]interface{}{
					"tags":        []string{"airports"},
					"operationId": "airportsWithin",
					"summary":     t("swagger.within_summary"),
					"description": t("swagger.within_description"),
					"parameters": []map[string]interface{}{
						{"name": "lat_min", "in": "query", "required": true, "description": t("swagger.param_lat_min"), "schema": map[string]string{"type": "number"}},
						{"name": "lat_max", "in": "query", "required": true, "description": t("swagger.param_lat_max"), "schema": map[string]string{"type": "number"}},
						{"name": "lon_min", "in": "query", "required": true, "description": t("swagger.param_lon_min"), "schema": map[string]string{"type": "number"}},
						{"name": "lon_max", "in": "query", "required": true, "description": t("swagger.param_lon_max"), "schema": map[string]string{"type": "number"}},
					},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{"description": t("swagger.resp_airports_within_box")},
					},
				},
			},
			"/airports/autocomplete": map[string]interface{}{
				"get": map[string]interface{}{
					"tags":        []string{"airports"},
					"operationId": "autocompleteAirports",
					"summary":     t("swagger.autocomplete_summary"),
					"description": t("swagger.autocomplete_description"),
					"parameters": []map[string]interface{}{
						{"name": "q", "in": "query", "required": true, "description": t("swagger.param_prefix_query"), "schema": map[string]string{"type": "string"}},
						{"name": "limit", "in": "query", "description": t("swagger.param_limit_10"), "schema": map[string]string{"type": "integer"}},
					},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{"description": t("swagger.resp_autocomplete_suggestions")},
					},
				},
			},
			// Country endpoints
			"/countries": map[string]interface{}{
				"get": map[string]interface{}{
					"tags":        []string{"airports"},
					"operationId": "listCountries",
					"summary":     t("swagger.list_countries_summary"),
					"description": t("swagger.list_countries_description"),
					"responses": map[string]interface{}{
						"200": map[string]interface{}{"description": t("swagger.resp_countries_list")},
					},
				},
			},
			// GeoIP endpoints
			"/geoip": map[string]interface{}{
				"get": map[string]interface{}{
					"tags":        []string{"geoip"},
					"operationId": "geoipCaller",
					"summary":     t("swagger.geoip_caller_summary"),
					"description": t("swagger.geoip_caller_description"),
					"responses": map[string]interface{}{
						"200": map[string]interface{}{"description": t("swagger.resp_geoip_result")},
					},
				},
			},
			"/geoip/{ip}": map[string]interface{}{
				"get": map[string]interface{}{
					"tags":        []string{"geoip"},
					"operationId": "geoipLookup",
					"summary":     t("swagger.geoip_lookup_summary"),
					"parameters": []map[string]interface{}{
						{"name": "ip", "in": "path", "required": true, "description": t("swagger.param_ip"), "schema": map[string]string{"type": "string"}},
					},
					"responses": map[string]interface{}{
						"200": map[string]interface{}{"description": t("swagger.resp_geoip_result")},
					},
				},
			},
			// Stats endpoint
			"/stats": map[string]interface{}{
				"get": map[string]interface{}{
					"tags":        []string{"airports"},
					"operationId": "airportStats",
					"summary":     t("swagger.stats_summary"),
					"description": t("swagger.stats_description"),
					"responses": map[string]interface{}{
						"200": map[string]interface{}{"description": t("swagger.resp_stats_object")},
					},
				},
			},
			// Server endpoints
			"/homepage": map[string]interface{}{
				"get": map[string]interface{}{
					"tags":        []string{"server"},
					"operationId": "getHomepage",
					"summary":     t("swagger.homepage_summary"),
					"responses": map[string]interface{}{
						"200": map[string]interface{}{
							"description": t("swagger.homepage_description"),
							"content": map[string]interface{}{
								"application/json": map[string]interface{}{
									"schema": map[string]interface{}{"$ref": "#/components/schemas/HomepageResponse"},
								},
							},
						},
					},
				},
			},
			"/server/healthz": map[string]interface{}{
				"get": map[string]interface{}{
					"tags":        []string{"server"},
					"operationId": "healthCheck",
					"summary":     t("swagger.health_summary"),
					"description": t("swagger.health_description"),
					"responses": map[string]interface{}{
						"200": map[string]interface{}{"description": t("swagger.resp_health_status")},
					},
				},
			},
			"/server/about": map[string]interface{}{
				"get": map[string]interface{}{
					"tags":        []string{"server"},
					"operationId": "serverAbout",
					"summary":     t("swagger.about_summary"),
					"description": t("swagger.about_description"),
					"responses": map[string]interface{}{
						"200": map[string]interface{}{"description": t("swagger.resp_server_metadata")},
					},
				},
			},
		},
		"components": map[string]interface{}{
			"schemas": map[string]interface{}{
				"HomepageResponse": map[string]interface{}{
					"type":     "object",
					"required": []string{"ok", "data"},
					"properties": map[string]interface{}{
						"ok":   map[string]string{"type": "boolean"},
						"data": map[string]interface{}{"$ref": "#/components/schemas/HomepageData"},
					},
				},
				"HomepageData": map[string]interface{}{
					"type":     "object",
					"required": []string{"title", "description", "actions", "sections"},
					"properties": map[string]interface{}{
						"title":       map[string]string{"type": "string"},
						"description": map[string]string{"type": "string"},
						"actions": map[string]interface{}{
							"type": "array", "maxItems": 2, "description": "At most two actions; only the first may be primary.",
							"items": map[string]interface{}{"$ref": "#/components/schemas/HomepageAction"},
						},
						"sections": map[string]interface{}{
							"type": "array", "items": map[string]interface{}{"$ref": "#/components/schemas/HomepageSection"},
						},
					},
				},
				"HomepageAction": map[string]interface{}{
					"type": "object", "required": []string{"id", "label", "url", "primary"},
					"properties": map[string]interface{}{
						"id": map[string]string{"type": "string"}, "label": map[string]string{"type": "string"},
						"url":     map[string]string{"type": "string", "format": "uri-reference"},
						"primary": map[string]string{"type": "boolean"},
					},
				},
				"HomepageSection": map[string]interface{}{
					"oneOf": []interface{}{
						map[string]interface{}{"$ref": "#/components/schemas/HomepageItemsSection"},
						map[string]interface{}{"$ref": "#/components/schemas/HomepageComponentSection"},
					},
				},
				"HomepageItemsSection": map[string]interface{}{
					"type": "object", "required": []string{"id", "title", "description", "items"},
					"properties": map[string]interface{}{
						"id": map[string]string{"type": "string"}, "title": map[string]string{"type": "string"},
						"description": map[string]string{"type": "string"},
						"items":       map[string]interface{}{"type": "array", "items": map[string]interface{}{"$ref": "#/components/schemas/HomepageItem"}},
					},
					"additionalProperties": false,
				},
				"HomepageComponentSection": map[string]interface{}{
					"type": "object", "required": []string{"id", "title", "description", "component"},
					"properties": map[string]interface{}{
						"id": map[string]string{"type": "string"}, "title": map[string]string{"type": "string"},
						"description": map[string]string{"type": "string"}, "component": map[string]string{"type": "string"},
					},
					"additionalProperties": false,
				},
				"HomepageItem": map[string]interface{}{
					"type": "object", "required": []string{"id", "label", "url", "description"},
					"properties": map[string]interface{}{
						"id": map[string]string{"type": "string"}, "label": map[string]string{"type": "string"},
						"url":         map[string]string{"type": "string", "format": "uri-reference"},
						"description": map[string]string{"type": "string"},
					},
				},
				"Airport": map[string]interface{}{
					"type":     "object",
					"required": []string{"id", "icao", "iata", "name", "city", "state", "country", "elevation", "lat", "lon", "type"},
					"properties": map[string]interface{}{
						"id":        map[string]string{"type": "string", "format": "uuid", "description": "Immutable public airport identifier"},
						"icao":      map[string]string{"type": "string"},
						"iata":      map[string]string{"type": "string"},
						"name":      map[string]string{"type": "string"},
						"city":      map[string]string{"type": "string"},
						"state":     map[string]string{"type": "string"},
						"country":   map[string]string{"type": "string"},
						"elevation": map[string]string{"type": "integer"},
						"lat":       map[string]string{"type": "number", "format": "double"},
						"lon":       map[string]string{"type": "number", "format": "double"},
						"type":      map[string]string{"type": "string"},
						"tz":        map[string]string{"type": "string", "description": "IANA timezone when available; omitted when unknown"},
					},
				},
				"Pagination": map[string]interface{}{
					"type":     "object",
					"required": []string{"page", "limit", "total", "pages"},
					"properties": map[string]interface{}{
						"page":  map[string]string{"type": "integer"},
						"limit": map[string]string{"type": "integer"},
						"total": map[string]string{"type": "integer"},
						"pages": map[string]string{"type": "integer"},
					},
				},
				"AirportListResponse": map[string]interface{}{
					"type":     "object",
					"required": []string{"ok", "data", "pagination"},
					"properties": map[string]interface{}{
						"ok":         map[string]string{"type": "boolean"},
						"data":       map[string]interface{}{"type": "array", "items": map[string]string{"$ref": "#/components/schemas/Airport"}},
						"pagination": map[string]string{"$ref": "#/components/schemas/Pagination"},
					},
				},
				"AirportItemResponse": map[string]interface{}{
					"type":     "object",
					"required": []string{"ok", "data"},
					"properties": map[string]interface{}{
						"ok":   map[string]string{"type": "boolean"},
						"data": map[string]string{"$ref": "#/components/schemas/Airport"},
					},
				},
				"AirportDataset": map[string]interface{}{
					"type":                 "object",
					"additionalProperties": map[string]string{"$ref": "#/components/schemas/Airport"},
				},
				"AirportWithDistance": map[string]interface{}{
					"allOf": []map[string]interface{}{
						{"$ref": "#/components/schemas/Airport"},
						{"type": "object", "required": []string{"distance", "distance_unit"}, "properties": map[string]interface{}{
							"distance":      map[string]string{"type": "number", "format": "double"},
							"distance_unit": map[string]string{"type": "string"},
						}},
					},
				},
				"Coordinate": map[string]interface{}{
					"type":     "object",
					"required": []string{"lat", "lon"},
					"properties": map[string]interface{}{
						"lat": map[string]string{"type": "number", "format": "double"},
						"lon": map[string]string{"type": "number", "format": "double"},
					},
				},
				"NearbyAirportsResult": map[string]interface{}{
					"type":     "object",
					"required": []string{"data", "center", "radius", "radius_unit", "units", "count"},
					"properties": map[string]interface{}{
						"data":        map[string]interface{}{"type": "array", "items": map[string]string{"$ref": "#/components/schemas/AirportWithDistance"}},
						"center":      map[string]string{"$ref": "#/components/schemas/Coordinate"},
						"radius":      map[string]string{"type": "number", "format": "double"},
						"radius_unit": map[string]string{"type": "string"},
						"units":       map[string]string{"type": "string"},
						"count":       map[string]string{"type": "integer"},
					},
				},
				"BoundingBoxResult": map[string]interface{}{
					"type":     "object",
					"required": []string{"data", "count"},
					"properties": map[string]interface{}{
						"data":  map[string]interface{}{"type": "array", "items": map[string]string{"$ref": "#/components/schemas/Airport"}},
						"count": map[string]string{"type": "integer"},
					},
				},
				"NearbyAirportsResponse": map[string]interface{}{
					"type": "object", "required": []string{"ok", "data"},
					"properties": map[string]interface{}{
						"ok":   map[string]string{"type": "boolean"},
						"data": map[string]string{"$ref": "#/components/schemas/NearbyAirportsResult"},
					},
				},
				"BoundingBoxResponse": map[string]interface{}{
					"type": "object", "required": []string{"ok", "data"},
					"properties": map[string]interface{}{
						"ok":   map[string]string{"type": "boolean"},
						"data": map[string]string{"$ref": "#/components/schemas/BoundingBoxResult"},
					},
				},
			},
		},
	}
}

// OpenAPIRoute is route metadata collected from the live HTTP router.
type OpenAPIRoute struct {
	Method      string
	Path        string
	Summary     string
	Auth        bool
	AuthType    string
	OperationID string
	Listed      bool
	Internal    bool
	Request     any
	Response    any
	Primary     string
	Message     string
	Binary      string
	MountedWhen string
	Mounted     bool
}

// BuildSpecWithRoutes combines operation annotations with the running route
// table so optional routes and compatibility surfaces stay in sync with the
// handlers actually mounted for this process.
func BuildSpecWithRoutes(version, apiVersion, lang string, routes []OpenAPIRoute, baseURL ...string) map[string]interface{} {
	spec := BuildSpec(version, apiVersion, lang, baseURL...)
	addPublicResponseSchemas(spec)
	paths := spec["paths"].(map[string]interface{})
	for _, route := range routes {
		if route.Internal {
			continue
		}
		method := strings.ToLower(route.Method)
		if method != "get" && method != "post" && method != "put" && method != "patch" && method != "delete" && method != "head" && method != "options" {
			continue
		}
		pathItem, ok := paths[route.Path].(map[string]interface{})
		if !ok {
			pathItem = map[string]interface{}{}
			paths[route.Path] = pathItem
		}
		operation, ok := pathItem[method].(map[string]interface{})
		if !ok {
			operation = map[string]interface{}{
				"tags":        []string{openAPITag(route.Path)},
				"operationId": openAPIOperationID(method, route.Path),
				"summary":     route.Summary,
				"description": i18n.TranslateText(lang, "swagger.route_description"),
				"responses": map[string]interface{}{
					"200": map[string]interface{}{"description": "Successful response"},
					"400": map[string]interface{}{"description": "Invalid request"},
				},
			}
			if parameters := openAPIPathParameters(route.Path); len(parameters) > 0 {
				operation["parameters"] = parameters
			}
			if method == "get" && (route.Path == "/server/graphql" || route.Path == "/api/graphql") {
				operation["parameters"] = []map[string]interface{}{
					{"name": "query", "in": "query", "required": true, "schema": map[string]interface{}{"type": "string"}},
					{"name": "variables", "in": "query", "required": false, "schema": map[string]interface{}{"type": "string"}},
					{"name": "operationName", "in": "query", "required": false, "schema": map[string]interface{}{"type": "string"}},
				}
			}
			if method == "post" || method == "put" || method == "patch" {
				operation["requestBody"] = map[string]interface{}{
					"required": method == "post" || method == "put",
					"content": map[string]interface{}{
						"application/json": map[string]interface{}{"schema": map[string]interface{}{"type": "object", "additionalProperties": true}},
					},
				}
			}
			pathItem[method] = operation
		}
		if route.Request != nil {
			operation["requestBody"] = cloneJSONValue(route.Request)
		}
		if route.Response != nil {
			applyOpenAPIRouteSchema(operation, route.Path, method)
			operation["responses"] = cloneJSONValue(route.Response)
			if method == "get" && strings.HasSuffix(route.Path, ".txt") {
				setOpenAPITextResponse(operation)
			}
		} else {
			applyOpenAPIRouteSchema(operation, route.Path, method)
		}
		if route.OperationID != "" {
			operation["operationId"] = route.OperationID
		}
		if route.Binary != "" {
			operation["x-binary"] = route.Binary
		}
		if route.Auth {
			operation["security"] = []map[string][]string{{"BearerAuth": {}}}
		}
		if route.MountedWhen != "" {
			operation["x-mounted-when"] = route.MountedWhen
		}
		if method == "get" && strings.HasSuffix(route.Path, ".txt") {
			if basePath, ok := paths[strings.TrimSuffix(route.Path, ".txt")].(map[string]interface{}); ok {
				if baseOperation, ok := basePath["get"].(map[string]interface{}); ok {
					mergeOpenAPIParameters(operation, baseOperation["parameters"])
				}
			}
		}
	}
	components := spec["components"].(map[string]interface{})
	components["securitySchemes"] = map[string]interface{}{
		"BearerAuth": map[string]string{"type": "http", "scheme": "bearer"},
	}
	return spec
}

// CanonicalRouteModels extracts the established operation contract for one
// route so the server registry can own and reuse its OpenAPI models.
func CanonicalRouteModels(version, apiVersion, lang, method, path string) (operationID, summary string, request, response any) {
	spec := BuildSpec(version, apiVersion, lang)
	paths, _ := spec["paths"].(map[string]interface{})
	pathItem, _ := paths[path].(map[string]interface{})
	operation, _ := pathItem[strings.ToLower(method)].(map[string]interface{})
	if operation == nil {
		operation = map[string]interface{}{
			"operationId": openAPIOperationID(method, path),
			"summary":     method + " " + path,
			"responses": map[string]interface{}{
				"200": map[string]interface{}{"description": "Successful response"},
				"400": map[string]interface{}{"description": "Invalid request"},
			},
		}
		if method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch {
			operation["requestBody"] = map[string]interface{}{
				"required": method == http.MethodPost || method == http.MethodPut,
				"content": map[string]interface{}{
					"application/json": map[string]interface{}{"schema": map[string]interface{}{"type": "object", "additionalProperties": true}},
				},
			}
		}
	}
	applyOpenAPIRouteSchema(operation, path, strings.ToLower(method))
	operationID, _ = operation["operationId"].(string)
	summary, _ = operation["summary"].(string)
	request = cloneJSONValue(operation["requestBody"])
	response = cloneJSONValue(operation["responses"])
	return operationID, summary, request, response
}

func cloneJSONValue(value any) any {
	if value == nil {
		return nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var clone any
	if err := json.Unmarshal(encoded, &clone); err != nil {
		return value
	}
	return clone
}

func openAPIPathParameters(path string) []map[string]interface{} {
	var parameters []map[string]interface{}
	for {
		start := strings.Index(path, "{")
		if start < 0 {
			break
		}
		end := strings.Index(path[start:], "}")
		if end < 0 {
			break
		}
		name := path[start+1 : start+end]
		parameters = append(parameters, map[string]interface{}{
			"name": name, "in": "path", "required": true,
			"schema": map[string]string{"type": "string"},
		})
		path = path[start+end+1:]
	}
	return parameters
}

func applyOpenAPIRouteSchema(operation map[string]interface{}, path, method string) {
	if method == "get" && strings.HasSuffix(path, ".txt") {
		responses := operation["responses"]
		applyOpenAPIRouteSchema(operation, strings.TrimSuffix(path, ".txt"), method)
		operation["responses"] = responses
		setOpenAPITextResponse(operation)
		return
	}
	if method == "post" && path == "/server/reports/{name}" {
		operation["requestBody"] = map[string]interface{}{
			"required": true,
			"content": map[string]interface{}{
				"application/csp-report":   map[string]interface{}{"schema": map[string]interface{}{"type": "object", "additionalProperties": true}},
				"application/reports+json": map[string]interface{}{"schema": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "object", "additionalProperties": true}}},
			},
		}
		operation["responses"] = map[string]interface{}{
			"204": map[string]interface{}{"description": "Report accepted"},
			"404": map[string]interface{}{"description": "Unsupported report name"},
			"413": map[string]interface{}{"description": "Report body exceeds the configured size limit"},
			"415": map[string]interface{}{"description": "Unsupported report content type"},
		}
	}
	if method == "get" && path == "/server/auth/check" {
		responses, _ := operation["responses"].(map[string]interface{})
		if responses == nil {
			responses = make(map[string]interface{})
			operation["responses"] = responses
		}
		responses["401"] = map[string]interface{}{"description": "Missing or invalid Bearer token"}
	}
	if method == "get" {
		if strings.HasSuffix(path, ".txt") {
			setOpenAPITextResponse(operation)
		}
		switch path {
		case "/":
			setOpenAPIJSONResponse(operation, "#/components/schemas/APIInfoResponse")
		case "/airports", "/airports/search":
			setOpenAPIJSONResponse(operation, "#/components/schemas/AirportListResponse")
		case "/airports/autocomplete":
			setOpenAPIJSONResponse(operation, "#/components/schemas/AutocompleteResponse")
		case "/airports/nearby":
			setOpenAPIJSONResponse(operation, "#/components/schemas/NearbyAirportsResponse")
		case "/airports/within":
			setOpenAPIJSONResponse(operation, "#/components/schemas/BoundingBoxResponse")
		case "/airports/{ident}":
			setOpenAPIJSONResponse(operation, "#/components/schemas/AirportItemResponse")
		case "/airports.json":
			setOpenAPIJSONResponse(operation, "#/components/schemas/AirportDataset")
		case "/countries":
			setOpenAPIJSONResponse(operation, "#/components/schemas/CountryCountsResponse")
		case "/states/{country}":
			setOpenAPIJSONResponse(operation, "#/components/schemas/StateCountsResponse")
		case "/stats":
			setOpenAPIJSONResponse(operation, "#/components/schemas/StatsResponse")
		case "/geoip", "/geoip/{ip}":
			setOpenAPIJSONResponse(operation, "#/components/schemas/GeoLocationResponse")
		case "/geoip/airports/nearby":
			setOpenAPIJSONResponse(operation, "#/components/schemas/GeoIPAirportsNearbyResponse")
			setOpenAPIQueryParameters(operation, []map[string]interface{}{
				{"name": "ip", "in": "query", "required": false, "schema": map[string]string{"type": "string"}},
				{"name": "radius", "in": "query", "required": false, "schema": map[string]string{"type": "number"}},
				{"name": "limit", "in": "query", "required": false, "schema": map[string]string{"type": "integer"}},
				{"name": "units", "in": "query", "required": false, "schema": map[string]string{"type": "string"}},
			})
		case "/settings":
			setOpenAPIJSONResponse(operation, "#/components/schemas/SettingsResponse")
		case "/api/autodiscover":
			setOpenAPIJSONResponse(operation, "#/components/schemas/AutodiscoverResponse")
		case "/api/healthz", "/healthz", "/server/healthz":
			setOpenAPIJSONResponse(operation, "#/components/schemas/HealthResponse")
		case "/api/swagger", "/server/swagger":
			setOpenAPIJSONResponse(operation, "#/components/schemas/OpenAPIDocument")
		case "/.well-known/llms.txt", "/.well-known/security.txt", "/llms.txt":
			setOpenAPITextResponse(operation)
		case "/server/about", "/server/terms":
			setOpenAPIJSONResponse(operation, "#/components/schemas/ServerDocumentResponse")
		case "/server/contact":
			setOpenAPIJSONResponse(operation, "#/components/schemas/ServerContactResponse")
			setOpenAPIQueryParameters(operation, []map[string]interface{}{
				{"name": "security_id", "in": "query", "required": false, "schema": map[string]string{"type": "string"}},
				{"name": "type", "in": "query", "required": false, "schema": map[string]string{"type": "string"}},
			})
		case "/server/dpo":
			setOpenAPIJSONResponse(operation, "#/components/schemas/DPOContactResponse")
		case "/server/help":
			setOpenAPIJSONResponse(operation, "#/components/schemas/ServerHelpResponse")
		case "/server/help/mcp":
			setOpenAPIJSONResponse(operation, "#/components/schemas/ServerMCPHelpResponse")
		case "/server/preferences":
			setOpenAPIJSONResponse(operation, "#/components/schemas/PreferenceDataResponse")
		case "/server/preferences/sync":
			setOpenAPIJSONResponse(operation, "#/components/schemas/PreferenceSyncResponse")
		case "/server/preferences/sync/import":
			setOpenAPIJSONResponse(operation, "#/components/schemas/PreferenceImportResponse")
			setOpenAPIQueryParameters(operation, []map[string]interface{}{
				{"name": "code", "in": "query", "required": false, "schema": map[string]string{"type": "string"}},
			})
		case "/server/privacy":
			setOpenAPIJSONResponse(operation, "#/components/schemas/PublicPrivacyResponse")
		case "/server/security":
			setOpenAPIJSONResponse(operation, "#/components/schemas/ServerSecurityResponse")
		case "/server/security/policy":
			setOpenAPIJSONResponse(operation, "#/components/schemas/ServerSecurityPolicyResponse")
		case "/server/security/thanks":
			setOpenAPIJSONResponse(operation, "#/components/schemas/ServerSecurityThanksResponse")
		}
	}
	if method == "post" && path == "/server/graphql" {
		operation["requestBody"] = map[string]interface{}{
			"required": true,
			"content": map[string]interface{}{"application/json": map[string]interface{}{
				"schema": map[string]interface{}{
					"type": "object", "required": []string{"query"},
					"properties": map[string]interface{}{
						"query":         map[string]string{"type": "string"},
						"operationName": map[string]string{"type": "string"},
						"variables":     map[string]string{"type": "object"},
					}, "additionalProperties": false,
				},
			}},
		}
	}
	if method == "post" && path == "/server/preferences" {
		operation["requestBody"] = map[string]interface{}{
			"required": true,
			"content": map[string]interface{}{"application/json": map[string]interface{}{
				"schema": map[string]interface{}{
					"type": "object", "properties": map[string]interface{}{
						"theme": map[string]string{"type": "string"},
						"lang":  map[string]string{"type": "string"},
					}, "additionalProperties": true,
				},
			}},
		}
	}
	if method == "post" && path == "/server/contact" {
		fields := strings.Fields("name email type reported_url reason copyrighted_work good_faith accuracy signature request_kind subject message captcha_id captcha_answer captcha captcha_response g-recaptcha-response h-captcha-response website form_token step review_token confirmed security_id component endpoint severity summary steps_to_reproduce impact suggested_fix cve_requested timeline_days credit_preference credit_handle researcher_gpg disclosure_agreement")
		properties := make(map[string]interface{}, len(fields))
		for _, field := range fields {
			properties[field] = map[string]string{"type": "string"}
		}
		operation["requestBody"] = map[string]interface{}{
			"required": true,
			"content": map[string]interface{}{"application/json": map[string]interface{}{
				"schema": map[string]interface{}{"type": "object", "properties": properties, "additionalProperties": false},
			}},
		}
	}
}

func addPublicResponseSchemas(spec map[string]interface{}) {
	components := spec["components"].(map[string]interface{})
	schemas := components["schemas"].(map[string]interface{})
	ref := func(name string) map[string]string { return map[string]string{"$ref": "#/components/schemas/" + name} }
	stringSchema := map[string]string{"type": "string"}
	object := func(properties map[string]interface{}, required ...string) map[string]interface{} {
		result := map[string]interface{}{"type": "object", "properties": properties}
		if len(required) > 0 {
			result["required"] = required
		}
		return result
	}
	envelope := func(name string) map[string]interface{} {
		return object(map[string]interface{}{"ok": map[string]string{"type": "boolean"}, "data": ref(name)}, "ok", "data")
	}
	stringObject := map[string]interface{}{"type": "object", "additionalProperties": stringSchema}
	stringList := map[string]interface{}{"type": "array", "items": stringSchema}
	booleanSchema := map[string]string{"type": "boolean"}
	integerSchema := map[string]string{"type": "integer"}
	arrayOf := func(item interface{}) map[string]interface{} {
		return map[string]interface{}{"type": "array", "items": item}
	}
	for name, schema := range map[string]interface{}{
		"APIInfoEndpoints": object(map[string]interface{}{
			"airports": stringSchema, "search": stringSchema, "nearby": stringSchema, "within": stringSchema,
			"autocomplete": stringSchema, "airport": stringSchema, "geoip": stringSchema, "stats": stringSchema,
			"countries": stringSchema, "swagger": stringSchema, "graphql": stringSchema, "healthz": stringSchema, "autodiscover": stringSchema,
		}, "airports", "search", "nearby", "within", "autocomplete", "airport", "geoip", "stats", "countries", "swagger", "graphql", "healthz", "autodiscover"),
		"APIInfoData": object(map[string]interface{}{
			"name": stringSchema, "version": stringSchema, "description": stringSchema,
			"endpoints": ref("APIInfoEndpoints"), "documentation": stringSchema,
		}, "name", "version", "description", "endpoints", "documentation"),
		"APIInfoResponse": envelope("APIInfoData"),
		"AutocompleteData": object(map[string]interface{}{
			"suggestions": map[string]interface{}{"type": "array", "items": ref("Airport")}, "query": stringSchema,
		}, "suggestions", "query"),
		"AutocompleteResponse":  envelope("AutocompleteData"),
		"CountryCountsData":     map[string]interface{}{"type": "object", "additionalProperties": map[string]string{"type": "integer"}},
		"CountryCountsResponse": envelope("CountryCountsData"),
		"StateCountsData":       map[string]interface{}{"type": "object", "additionalProperties": map[string]string{"type": "integer"}},
		"StateCountsResponse":   envelope("StateCountsData"),
		"StatsData": object(map[string]interface{}{
			"total_airports": map[string]string{"type": "integer"}, "countries": map[string]string{"type": "integer"},
			"cities": map[string]string{"type": "integer"}, "with_iata": map[string]string{"type": "integer"},
		}, "total_airports", "countries", "cities", "with_iata"),
		"StatsResponse": envelope("StatsData"),
		"GeoLocationData": object(map[string]interface{}{
			"ip": stringSchema, "country": stringSchema, "country_name": stringSchema, "region": stringSchema,
			"region_name": stringSchema, "city": stringSchema, "latitude": map[string]string{"type": "number"},
			"longitude": map[string]string{"type": "number"}, "timezone": stringSchema, "postal_code": stringSchema,
			"asn": map[string]string{"type": "integer"}, "asn_org": stringSchema,
		}, "ip", "country", "country_name"),
		"GeoLocationResponse": envelope("GeoLocationData"),
		"GeoIPAirportsNearbyData": object(map[string]interface{}{
			"location": ref("GeoLocationData"), "nearby_airports": map[string]interface{}{"type": "array", "items": ref("AirportWithDistance")},
			"radius": map[string]string{"type": "number"}, "radius_unit": stringSchema, "units": stringSchema,
		}, "location", "nearby_airports", "radius", "radius_unit", "units"),
		"GeoIPAirportsNearbyResponse": envelope("GeoIPAirportsNearbyData"),
		"SettingsData": object(map[string]interface{}{
			"theme": stringSchema, "cors": stringList, "metrics": map[string]string{"type": "boolean"},
		}, "theme", "cors", "metrics"),
		"SettingsResponse": envelope("SettingsData"),
		"CLIRelease":       object(map[string]interface{}{"version": stringSchema, "url": stringSchema, "sha256": stringSchema}, "version", "url", "sha256"),
		"AutodiscoverAPI":  object(map[string]interface{}{"current_version": stringSchema}, "current_version"),
		"AutodiscoverData": object(map[string]interface{}{
			"name": stringSchema, "version": stringSchema, "api": ref("AutodiscoverAPI"), "cli_versions": map[string]interface{}{"type": "object", "additionalProperties": ref("CLIRelease")},
			"cli_min_version": stringSchema, "urls": map[string]interface{}{"type": "array", "items": stringSchema}, "onion": stringSchema, "i2p": stringSchema,
		}, "name", "version", "api", "cli_versions", "cli_min_version", "urls"),
		"AutodiscoverResponse": envelope("AutodiscoverData"),
		"HealthCheckEntry":     object(map[string]interface{}{"name": stringSchema, "status": stringSchema, "message": stringSchema}, "name", "status"),
		"HealthStatEntry":      object(map[string]interface{}{"name": stringSchema, "value": integerSchema}, "name", "value"),
		"HealthProject":        object(map[string]interface{}{"name": stringSchema, "tagline": stringSchema, "description": stringSchema}, "name", "tagline", "description"),
		"HealthBuild":          object(map[string]interface{}{"commit": stringSchema, "date": stringSchema}, "commit", "date"),
		"HealthCache":          object(map[string]interface{}{"fallback": booleanSchema}, "fallback"),
		"HealthTor":            object(map[string]interface{}{"enabled": booleanSchema, "running": booleanSchema, "status": stringSchema, "hostname": stringSchema}, "enabled", "running", "status", "hostname"),
		"HealthI2P":            object(map[string]interface{}{"enabled": booleanSchema, "running": booleanSchema, "status": stringSchema, "state": stringSchema, "hostname": stringSchema, "provider": stringSchema}, "enabled", "running", "status", "state", "hostname", "provider"),
		"HealthFeatures": object(map[string]interface{}{
			"tor": ref("HealthTor"), "i2p": ref("HealthI2P"), "geoip": stringSchema, "cache": ref("HealthCache"),
		}, "tor", "i2p", "geoip", "cache"),
		"HealthSelfHealing": object(map[string]interface{}{
			"enabled": booleanSchema, "exhausted": booleanSchema, "attempts": integerSchema, "last_attempt": stringSchema, "next_attempt": stringSchema,
		}, "enabled", "exhausted", "attempts", "next_attempt"),
		"HealthMaintenance": object(map[string]interface{}{
			"reason": stringSchema, "message": stringSchema, "since": stringSchema, "self_healing": ref("HealthSelfHealing"),
		}, "reason", "message", "since", "self_healing"),
		"HealthResponse": object(map[string]interface{}{
			"project": ref("HealthProject"), "status": stringSchema, "degraded_reasons": stringList, "pending_restart": booleanSchema,
			"restart_reason": stringList, "maintenance": ref("HealthMaintenance"), "version": stringSchema,
			"go_version": stringSchema, "build": ref("HealthBuild"), "uptime": stringSchema, "mode": stringSchema,
			"timestamp": stringSchema, "features": ref("HealthFeatures"), "checks": arrayOf(ref("HealthCheckEntry")),
			"stats": arrayOf(ref("HealthStatEntry")),
		}, "project", "status", "version", "go_version", "build", "uptime", "mode", "timestamp", "features", "checks", "stats"),
		"OpenAPIDocument": object(map[string]interface{}{
			"openapi": stringSchema, "info": ref("OpenAPIInfo"), "servers": arrayOf(ref("OpenAPIServer")),
			"paths":      map[string]interface{}{"type": "object", "additionalProperties": ref("OpenAPIPathItem")},
			"components": ref("OpenAPIComponents"), "security": arrayOf(ref("OpenAPISecurityRequirement")), "tags": arrayOf(ref("OpenAPITag")),
		}, "openapi", "info", "servers", "paths", "components"),
		"OpenAPIInfo":   object(map[string]interface{}{"title": stringSchema, "version": stringSchema, "description": stringSchema, "termsOfService": stringSchema}, "title", "version"),
		"OpenAPIServer": object(map[string]interface{}{"url": stringSchema, "description": stringSchema}, "url"),
		"OpenAPIPathItem": object(map[string]interface{}{
			"get": ref("OpenAPIOperation"), "post": ref("OpenAPIOperation"), "put": ref("OpenAPIOperation"), "patch": ref("OpenAPIOperation"),
			"delete": ref("OpenAPIOperation"), "head": ref("OpenAPIOperation"), "options": ref("OpenAPIOperation"),
			"summary": stringSchema, "description": stringSchema, "parameters": arrayOf(ref("OpenAPIParameter")),
		}),
		"OpenAPIComponents": object(map[string]interface{}{
			"schemas":         map[string]interface{}{"type": "object", "additionalProperties": ref("OpenAPISchema")},
			"securitySchemes": map[string]interface{}{"type": "object", "additionalProperties": ref("OpenAPISecurityScheme")},
		}, "schemas", "securitySchemes"),
		"OpenAPIParameter": object(map[string]interface{}{"name": stringSchema, "in": stringSchema, "required": booleanSchema, "description": stringSchema, "schema": ref("OpenAPISchema")}, "name", "in"),
		"OpenAPISchema": map[string]interface{}{"type": "object", "properties": map[string]interface{}{
			"$ref": stringSchema, "type": stringSchema, "format": stringSchema, "description": stringSchema, "enum": stringList,
			"properties": map[string]interface{}{"type": "object", "additionalProperties": ref("OpenAPISchema")}, "required": stringList,
			"items": ref("OpenAPISchema"), "additionalProperties": ref("OpenAPISchema"), "nullable": booleanSchema,
		}},
		"OpenAPISecurityScheme": object(map[string]interface{}{"type": stringSchema, "scheme": stringSchema, "bearerFormat": stringSchema, "description": stringSchema}, "type"),
		"OpenAPIContent":        object(map[string]interface{}{"schema": ref("OpenAPISchema")}),
		"OpenAPIResponse": object(map[string]interface{}{
			"description": stringSchema, "content": map[string]interface{}{"type": "object", "additionalProperties": ref("OpenAPIContent")},
		}, "description"),
		"OpenAPIRequestBody": object(map[string]interface{}{
			"description": stringSchema, "required": booleanSchema,
			"content": map[string]interface{}{"type": "object", "additionalProperties": ref("OpenAPIContent")},
		}, "content"),
		"OpenAPIOperation": object(map[string]interface{}{
			"tags": stringList, "summary": stringSchema, "description": stringSchema, "operationId": stringSchema,
			"parameters": arrayOf(ref("OpenAPIParameter")), "requestBody": ref("OpenAPIRequestBody"),
			"responses":  map[string]interface{}{"type": "object", "additionalProperties": ref("OpenAPIResponse")},
			"deprecated": booleanSchema, "security": arrayOf(ref("OpenAPISecurityRequirement")), "x-mounted-when": stringSchema, "x-binary": stringSchema,
		}),
		"OpenAPISecurityRequirement": map[string]interface{}{"type": "object", "additionalProperties": stringList},
		"OpenAPITag":                 object(map[string]interface{}{"name": stringSchema, "description": stringSchema}, "name"),
		"ServerDocumentData":         object(map[string]interface{}{"title": stringSchema, "content": stringSchema, "format": stringSchema}, "title", "content", "format"),
		"ServerDocumentResponse":     envelope("ServerDocumentData"),
		"DPOContactData":             object(map[string]interface{}{"name": stringSchema, "email": stringSchema, "privacy_url": stringSchema}, "name", "email", "privacy_url"),
		"DPOContactResponse":         envelope("DPOContactData"),
		"ServerContactData": object(map[string]interface{}{
			"fields": arrayOf(ref("ServerContactField")), "captcha": ref("ServerContactCaptcha"),
			"form_token": stringSchema, "types": map[string]interface{}{"type": "array", "items": stringSchema},
			"security_url": stringSchema, "abuse_email": stringSchema,
		}, "fields", "captcha", "form_token", "types"),
		"ServerContactField": object(map[string]interface{}{
			"name": stringSchema, "type": stringSchema, "required": booleanSchema, "max_length": integerSchema,
			"required_when": ref("ContactCondition"), "max_length_when": arrayOf(ref("ContactLengthCondition")),
			"options": stringList, "label": stringSchema,
		}, "name", "type", "required"),
		"ContactCondition": map[string]interface{}{"type": "object", "properties": map[string]interface{}{
			"field": stringSchema, "in": stringList, "equals": stringSchema,
		}},
		"ContactLengthCondition": object(map[string]interface{}{"prefix": stringSchema, "max_length": integerSchema}, "prefix", "max_length"),
		"ServerContactCaptcha": map[string]interface{}{"type": "object", "properties": map[string]interface{}{
			"provider": stringSchema, "captcha_id": stringSchema, "question": stringSchema, "site_key": stringSchema,
			"fallback": map[string]interface{}{"type": "object", "properties": map[string]interface{}{"provider": stringSchema, "captcha_id": stringSchema, "question": stringSchema}},
		}},
		"ServerContactResponse": envelope("ServerContactData"),
		"HelpPage":              object(map[string]interface{}{"title": stringSchema, "path": stringSchema}, "title", "path"),
		"ServerHelpData": object(map[string]interface{}{
			"title": stringSchema, "content": stringSchema, "format": stringSchema,
			"pages": map[string]interface{}{"type": "array", "items": ref("HelpPage")},
		}, "title", "content", "format", "pages"),
		"ServerHelpResponse": envelope("ServerHelpData"),
		"ServerMCPHelpData": object(map[string]interface{}{
			"enabled": map[string]string{"type": "boolean"}, "url": stringSchema,
			"aliases": map[string]interface{}{"type": "array", "items": stringSchema}, "auth": ref("MCPAuth"),
			"tools": arrayOf(ref("MCPTool")), "project": stringSchema,
		}, "enabled", "url", "aliases", "auth", "tools", "project"),
		"MCPAuth":                object(map[string]interface{}{"scheme": stringSchema}, "scheme"),
		"MCPTool":                object(map[string]interface{}{"name": stringSchema, "description": stringSchema}, "name", "description"),
		"ServerMCPHelpResponse":  envelope("ServerMCPHelpData"),
		"PreferenceData":         object(map[string]interface{}{"theme": stringSchema, "lang": stringSchema, "prefs": stringObject}, "theme", "lang", "prefs"),
		"PreferenceDataResponse": envelope("PreferenceData"),
		"PreferenceSyncData":     object(map[string]interface{}{"theme": stringSchema, "lang": stringSchema, "prefs": stringObject, "url": stringSchema, "code": stringSchema}, "theme", "lang", "prefs", "url", "code"),
		"PreferenceSyncResponse": envelope("PreferenceSyncData"),
		"PreferenceImportData": object(map[string]interface{}{
			"theme": stringSchema, "lang": stringSchema, "prefs": stringObject,
			"applied": map[string]interface{}{"type": "array", "items": stringSchema}, "ignored": map[string]interface{}{"type": "array", "items": stringSchema},
		}, "theme", "lang", "prefs", "applied", "ignored"),
		"PreferenceImportResponse": envelope("PreferenceImportData"),
		"PublicPrivacyData": object(map[string]interface{}{
			"summary": ref("PrivacySummary"), "cookies": ref("PrivacyCookies"), "data": ref("PrivacyData"),
			"tracking": ref("PrivacyTracking"), "retention": ref("PrivacyRetention"),
			"third_party": ref("PrivacyThirdParty"), "ccpa": ref("PrivacyCCPA"), "content": ref("PrivacyContent"),
		}, "summary", "cookies", "data", "tracking", "retention", "third_party", "ccpa", "content"),
		"PrivacySummary":        object(map[string]interface{}{"data_stored_on_server": booleanSchema, "data_sold": booleanSchema, "user_control": booleanSchema}, "data_stored_on_server", "data_sold", "user_control"),
		"PrivacyCookieCategory": object(map[string]interface{}{"enabled": booleanSchema, "description": stringSchema}, "enabled", "description"),
		"PrivacyCookies":        object(map[string]interface{}{"essential": ref("PrivacyCookieCategory"), "preferences": ref("PrivacyCookieCategory"), "analytics": ref("PrivacyCookieCategory")}, "essential", "preferences", "analytics"),
		"PrivacySharing":        object(map[string]interface{}{"condition": stringSchema, "when": stringSchema, "data": stringSchema, "description": stringSchema}, "condition", "when", "data", "description"),
		"PrivacyData":           object(map[string]interface{}{"sold": booleanSchema, "stored_on_server": booleanSchema, "sharing": arrayOf(ref("PrivacySharing"))}, "sold", "stored_on_server", "sharing"),
		"PrivacyTracking":       object(map[string]interface{}{"enabled": booleanSchema, "type": stringSchema, "type_name": stringSchema}, "enabled", "type", "type_name"),
		"PrivacyRetention":      object(map[string]interface{}{"period": stringSchema, "export_available": booleanSchema, "deletion_available": booleanSchema}, "period", "export_available", "deletion_available"),
		"PrivacyService":        object(map[string]interface{}{"name": stringSchema, "purpose": stringSchema, "data_sent": stringSchema, "policy_url": stringSchema}, "name", "purpose", "data_sent"),
		"PrivacyThirdParty":     object(map[string]interface{}{"services": arrayOf(ref("PrivacyService"))}, "services"),
		"PrivacyCCPA":           object(map[string]interface{}{"applicable": booleanSchema, "opt_out_url": stringSchema, "user_opted_out": booleanSchema}, "applicable", "opt_out_url", "user_opted_out"),
		"PrivacyContent":        object(map[string]interface{}{"consent_message": stringSchema, "data_usage": stringSchema, "data_security": stringSchema}, "consent_message", "data_usage", "data_security"),
		"PublicPrivacyResponse": envelope("PublicPrivacyData"),
		"ServerSecurityData": object(map[string]interface{}{
			"contacts": arrayOf(ref("ServerSecurityContact")), "expires": stringSchema, "pgp": ref("ServerSecurityPGP"),
			"policy_url": stringSchema, "thanks_url": stringSchema, "report_url": stringSchema,
		}, "contacts", "expires", "pgp", "policy_url", "thanks_url"),
		"ServerSecurityContact":        object(map[string]interface{}{"type": stringSchema, "value": stringSchema}, "type", "value"),
		"ServerSecurityPGP":            object(map[string]interface{}{"available": booleanSchema, "url": map[string]interface{}{"type": "string", "nullable": true}, "fingerprint": map[string]interface{}{"type": "string", "nullable": true}}, "available"),
		"ServerSecurityResponse":       envelope("ServerSecurityData"),
		"ServerSecurityPolicyData":     object(map[string]interface{}{"policy": stringSchema}, "policy"),
		"ServerSecurityPolicyResponse": envelope("ServerSecurityPolicyData"),
		"SecurityAcknowledgment":       object(map[string]interface{}{"credit": stringSchema, "date": stringSchema, "severity": stringSchema}, "credit", "date", "severity"),
		"ServerSecurityThanksData":     object(map[string]interface{}{"entries": arrayOf(ref("SecurityAcknowledgment"))}, "entries"),
		"ServerSecurityThanksResponse": envelope("ServerSecurityThanksData"),
	} {
		schemas[name] = schema
	}
}

func setOpenAPITextResponse(operation map[string]interface{}) {
	responses, _ := operation["responses"].(map[string]interface{})
	response, _ := responses["200"].(map[string]interface{})
	if response == nil {
		return
	}
	response["content"] = map[string]interface{}{"text/plain": map[string]interface{}{"schema": map[string]string{"type": "string"}}}
}

func setOpenAPIQueryParameters(operation map[string]interface{}, parameters []map[string]interface{}) {
	existing, _ := operation["parameters"].([]map[string]interface{})
	operation["parameters"] = append(existing, parameters...)
}

func mergeOpenAPIParameters(operation map[string]interface{}, inherited interface{}) {
	parameters, _ := operation["parameters"].([]map[string]interface{})
	if parameters == nil {
		if items, ok := operation["parameters"].([]interface{}); ok {
			for _, item := range items {
				if parameter, ok := item.(map[string]interface{}); ok {
					parameters = append(parameters, parameter)
				}
			}
		}
	}
	var inheritedParameters []map[string]interface{}
	switch items := inherited.(type) {
	case []map[string]interface{}:
		inheritedParameters = items
	case []interface{}:
		for _, item := range items {
			if parameter, ok := item.(map[string]interface{}); ok {
				inheritedParameters = append(inheritedParameters, parameter)
			}
		}
	}
	seen := make(map[string]struct{}, len(parameters))
	for _, parameter := range parameters {
		name, _ := parameter["name"].(string)
		location, _ := parameter["in"].(string)
		seen[location+":"+name] = struct{}{}
	}
	for _, parameter := range inheritedParameters {
		name, _ := parameter["name"].(string)
		location, _ := parameter["in"].(string)
		key := location + ":" + name
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		parameters = append(parameters, parameter)
	}
	if len(parameters) > 0 {
		operation["parameters"] = parameters
	}
}

func setOpenAPIJSONResponse(operation map[string]interface{}, schemaRef string) {
	responses, _ := operation["responses"].(map[string]interface{})
	response, _ := responses["200"].(map[string]interface{})
	if response == nil {
		return
	}
	content, _ := response["content"].(map[string]interface{})
	if content == nil {
		content = make(map[string]interface{})
		response["content"] = content
	}
	content["application/json"] = map[string]interface{}{"schema": map[string]string{"$ref": schemaRef}}
}

func FilterMountedRoutes(spec map[string]interface{}, routes []OpenAPIRoute) {
	paths, _ := spec["paths"].(map[string]interface{})
	registered := make(map[string]OpenAPIRoute, len(routes))
	for _, route := range routes {
		if route.Internal {
			continue
		}
		registered[strings.ToLower(route.Method)+" "+route.Path] = route
	}
	for path, rawPathItem := range paths {
		pathItem, _ := rawPathItem.(map[string]interface{})
		for method := range pathItem {
			if _, ok := registered[strings.ToLower(method)+" "+path]; !ok {
				delete(pathItem, method)
			}
		}
		if len(pathItem) == 0 {
			delete(paths, path)
		}
	}
	for _, route := range routes {
		if route.MountedWhen == "" {
			continue
		}
		pathItem, ok := paths[route.Path].(map[string]interface{})
		if !ok {
			continue
		}
		method := strings.ToLower(route.Method)
		if !route.Mounted {
			delete(pathItem, method)
		} else if operation, ok := pathItem[method].(map[string]interface{}); ok {
			delete(operation, "x-mounted-when")
		}
		if len(pathItem) == 0 {
			delete(paths, route.Path)
		}
	}
}

func openAPITag(path string) string {
	first := strings.Trim(strings.SplitN(strings.TrimPrefix(path, "/"), "/", 2)[0], "{}")
	switch first {
	case "geoip":
		return "geoip"
	case "airports", "countries", "states", "stats", "settings":
		return "airports"
	default:
		return "server"
	}
}

func openAPIOperationID(method, path string) string {
	var b strings.Builder
	b.WriteString(strings.ToLower(method))
	upper := true
	for _, r := range path {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			if upper {
				r = unicode.ToUpper(r)
				upper = false
			}
			b.WriteRune(r)
		} else {
			upper = true
		}
	}
	return b.String()
}
