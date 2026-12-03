package graphql

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/graphql-go/graphql"
)

func TestQueryHandlerPublicReadUsesArgumentsAndAddsRESTErrorExtensions(t *testing.T) {
	handler := QueryHandler(newFakeSource(), newFakeGeoIPSource(), QueryOptions{
		PublicReads: map[string]PublicRead{
			"airport": func(_ *http.Request, args map[string]interface{}) PublicReadResult {
				if args["ident"] == "missing" {
					return PublicReadResult{Code: "NOT_FOUND", Status: http.StatusNotFound}
				}
				return PublicReadResult{Data: map[string]interface{}{"icao": args["ident"], "name": "John F. Kennedy International Airport"}, Status: http.StatusOK}
			},
		},
	})

	request := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewBufferString(
		`{"query":"query Lookup($ident: String!) { selected: airport(ident: $ident) { icao } }","variables":{"ident":"KJFK"}}`,
	))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	var got response
	if err := json.Unmarshal(recorder.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	data, ok := got.Data.(map[string]interface{})
	if !ok || data["selected"] == nil {
		t.Fatalf("data = %#v, want aliased airport result", got.Data)
	}
	result := data["selected"].(map[string]interface{})
	if result["icao"] != "KJFK" {
		t.Fatalf("selected.icao = %#v, want KJFK", result["icao"])
	}
	if _, exists := result["name"]; exists {
		t.Fatalf("selection returned unrequested name field: %#v", result)
	}

	request = httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewBufferString(
		`{"query":"{ airport(ident: \"missing\") { icao } }"}`,
	))
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if err := json.Unmarshal(recorder.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	data = got.Data.(map[string]interface{})
	if data["airport"] != nil || len(got.Errors) != 1 {
		t.Fatalf("failed read response = %+v, want null field and one error", got)
	}
	if got.Errors[0].Extensions["code"] != "NOT_FOUND" || got.Errors[0].Extensions["status"] != float64(http.StatusNotFound) {
		t.Fatalf("error extensions = %#v, want NOT_FOUND/404", got.Errors[0].Extensions)
	}
}

func TestGraphQLCachePolicySeparatesCallerAndLanguageVariants(t *testing.T) {
	reads := map[string]PublicRead{
		"geoipCaller": func(_ *http.Request, _ map[string]interface{}) PublicReadResult {
			return PublicReadResult{Data: map[string]interface{}{"ip": "203.0.113.9"}, Status: http.StatusOK}
		},
		"geoipAirportsNearby": func(_ *http.Request, _ map[string]interface{}) PublicReadResult {
			return PublicReadResult{Data: map[string]interface{}{"radius": 100}, Status: http.StatusOK}
		},
		"airport": func(_ *http.Request, _ map[string]interface{}) PublicReadResult {
			return PublicReadResult{Data: map[string]interface{}{"icao": "KJFK"}, Status: http.StatusOK}
		},
	}
	handler := QueryHandler(nil, nil, QueryOptions{PublicReads: reads})
	for _, test := range []struct {
		name       string
		query      string
		variables  map[string]interface{}
		wantPolicy string
	}{
		{name: "caller geoip", query: `{ geoipCaller { ip } }`, wantPolicy: "private, no-store"},
		{name: "nearby implicit ip", query: `{ geoipAirportsNearby { radius } }`, wantPolicy: "private, no-store"},
		{name: "nearby empty variable ip", query: `query Nearby($ip: String) { geoipAirportsNearby(ip: $ip) { radius } }`, variables: map[string]interface{}{"ip": ""}, wantPolicy: "private, no-store"},
		{name: "nearby explicit ip", query: `{ geoipAirportsNearby(ip: "203.0.113.9") { radius } }`, wantPolicy: "public, max-age=60"},
		{name: "public airport", query: `{ airport(ident: "KJFK") { icao } }`, wantPolicy: "public, max-age=60"},
	} {
		t.Run(test.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]interface{}{"query": test.query, "variables": test.variables})
			if err != nil {
				t.Fatal(err)
			}
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader(body))
			request.Header.Set("Accept-Language", "es")
			handler.ServeHTTP(recorder, request)
			if got := recorder.Header().Get("Cache-Control"); got != test.wantPolicy {
				t.Errorf("Cache-Control = %q, want %q", got, test.wantPolicy)
			}
			if got := recorder.Header().Get("Vary"); got != "Cookie, Accept-Language" {
				t.Errorf("Vary = %q, want Cookie, Accept-Language", got)
			}
		})
	}
}

func TestGraphQLSchemaIntrospectionHasTranslatedDescriptions(t *testing.T) {
	schema, err := schemaForLanguage("es")
	if err != nil {
		t.Fatal(err)
	}
	result := graphql.Do(graphql.Params{
		Schema:        schema,
		RequestString: `{ __type(name: "Query") { description fields { name description } } }`,
	})
	if len(result.Errors) != 0 {
		t.Fatalf("introspection errors = %+v", result.Errors)
	}
	data := result.Data.(map[string]interface{})
	queryType := data["__type"].(map[string]interface{})
	if !strings.Contains(queryType["description"].(string), "Datos públicos") {
		t.Fatalf("Query description = %q, want translated Spanish description", queryType["description"])
	}
	for _, rawField := range queryType["fields"].([]interface{}) {
		field := rawField.(map[string]interface{})
		if field["name"] == "airport" {
			if !strings.Contains(field["description"].(string), "campo GraphQL") {
				t.Fatalf("airport description = %q, want translated Spanish description", field["description"])
			}
			return
		}
	}
	t.Fatal("airport field missing from schema introspection")
}

func TestQueryHandlerGetMissingQueryAndMutationAreRejected(t *testing.T) {
	for _, test := range []struct {
		name       string
		method     string
		path       string
		body       string
		wantStatus int
		wantType   string
	}{
		{name: "missing GET query", method: http.MethodGet, path: "/api/graphql", wantStatus: http.StatusUnprocessableEntity, wantType: "application/graphql-response+json"},
		{name: "GET mutation", method: http.MethodGet, path: "/api/graphql?query=mutation%20%7B%20write%20%7D", wantStatus: http.StatusMethodNotAllowed, wantType: "application/json"},
		{name: "POST mutation", method: http.MethodPost, path: "/api/graphql", body: `{"query":"mutation { write }"}`, wantStatus: http.StatusBadRequest, wantType: "application/json"},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(test.method, test.path, bytes.NewBufferString(test.body))
			QueryHandler(newFakeSource(), newFakeGeoIPSource()).ServeHTTP(recorder, request)
			if recorder.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d: %s", recorder.Code, test.wantStatus, recorder.Body.String())
			}
			if got := recorder.Header().Get("Content-Type"); got != test.wantType {
				t.Fatalf("Content-Type = %q, want %q", got, test.wantType)
			}
			if got := recorder.Header().Get("Cache-Control"); got != "public, max-age=60" {
				t.Fatalf("Cache-Control = %q, want public max-age=60", got)
			}
		})
	}
}

func TestWithinGraphQLLimits(t *testing.T) {
	if !withinGraphQLLimits(`{ airport(ident: "KJFK") { icao name } }`) {
		t.Fatal("small query was rejected")
	}
	if withinGraphQLLimits("{" + string(bytes.Repeat([]byte("x { "), 13)) + "}") {
		t.Fatal("deep query was accepted")
	}
}

func TestGraphQLDynamicMapsBecomeOrderedEntriesAndPreserveKeys(t *testing.T) {
	output := graphqlOutput(map[string]interface{}{
		"countries": map[string]interface{}{"A_and_B": float64(3), "C_D": float64(1)},
		"apiAutodiscover": map[string]interface{}{
			"cli_versions": map[string]interface{}{"1.2.0": map[string]interface{}{"sha256": "abc"}},
		},
	})
	root := output.(map[string]interface{})
	countries := root["countries"].([]map[string]interface{})
	if len(countries) != 2 || countries[0]["key"] != "A_and_B" || countries[0]["value"] != 3 {
		t.Fatalf("countries = %#v, want sorted key/value entries preserving map keys", countries)
	}
	discovery := root["apiAutodiscover"].(map[string]interface{})
	versions := discovery["cliVersions"].([]map[string]interface{})
	if len(versions) != 1 || versions[0]["key"] != "1.2.0" {
		t.Fatalf("cliVersions = %#v, want a version-keyed entry", versions)
	}
	release := versions[0]["value"].(map[string]interface{})
	if release["sha256"] != "abc" {
		t.Fatalf("CLI release fields = %#v, want typed release data", release)
	}
}
