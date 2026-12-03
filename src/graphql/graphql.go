// Package graphql serves the GraphQL endpoint and GraphiQL UI.
//
// Per AI.md PART 14 ("Swagger & GraphQL Sync") this package is the
// canonical home for the GraphQL handler, schema, resolvers, and UI
// theming. Its pinned UI libraries are vendored in the server's static
// tree, embedded into the binary, and never fetched from a CDN.
package graphql

import (
	"net/http"

	"github.com/apimgr/airports/src/airports"
	"github.com/apimgr/airports/src/geoip"
)

// AirportSource is the minimal surface the GraphQL resolvers need from
// the airport service. Defining it as an interface keeps the graphql
// package free of any cyclic dependency on the server package.
//
// Per AI.md PART 14 ("Swagger & GraphQL Sync"), GraphQL must expose the
// same functionality as the REST API, so this mirrors every read
// capability REST exposes via src/server/handlers.go.
type AirportSource interface {
	GetByCode(code string) (*airports.Airport, error)
	GetNearbyWithDistance(lat, lon, radiusKm float64, limit int, units string) []airports.AirportWithDistance
	GetAll(limit, offset int) []*airports.Airport
	Search(query string, limit, offset int) []*airports.Airport
	GetInBoundingBox(minLat, maxLat, minLon, maxLon float64) []*airports.Airport
	GetCountries() map[string]int
	GetStatesInCountry(country string) map[string]int
	Stats() map[string]interface{}
}

// GeoIPSource is the minimal surface the GraphQL `geoip` resolver needs
// from the GeoIP service, mirroring handleGeoIPLookup/handleGeoIPLookupIP.
type GeoIPSource interface {
	LookupString(ipStr string) (*geoip.GeoLocation, error)
}

// QueryOptions supplies project-specific public data and trusted request metadata.
type QueryOptions struct {
	Homepage    func(*http.Request) interface{}
	Settings    func() interface{}
	ClientIP    func(*http.Request) string
	PublicReads map[string]PublicRead
}

// PublicReadResult is the result of a public, read-only REST operation.
type PublicReadResult struct {
	Data    interface{}
	Code    string
	Message string
	Status  int
}

// PublicRead executes one public REST read using the GraphQL request context.
type PublicRead func(*http.Request, map[string]interface{}) PublicReadResult

// request is the standard GraphQL-over-HTTP request shape
// (https://graphql.org/learn/serving-over-http/#post-request).
type request struct {
	Query         string                 `json:"query"`
	OperationName string                 `json:"operationName,omitempty"`
	Variables     map[string]interface{} `json:"variables,omitempty"`
}

// response is the standard GraphQL-over-HTTP response shape.
type response struct {
	Data   interface{}    `json:"data,omitempty"`
	Errors []errorMessage `json:"errors,omitempty"`
}

type errorMessage struct {
	Message    string                 `json:"message"`
	Extensions map[string]interface{} `json:"extensions,omitempty"`
}

// QueryHandler returns the query-only GraphQL HTTP handler. Production
// servers pass public REST reads through QueryOptions; the AirportSource
// and GeoIPSource resolvers remain available for standalone use and tests.
// geo may be nil when GeoIP is disabled; GeoIP reads then return a structured
// error instead of panicking.
func QueryHandler(src AirportSource, geo GeoIPSource, options ...QueryOptions) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=60")
		w.Header().Set("Vary", "Cookie, Accept-Language")
		var configured QueryOptions
		if len(options) > 0 {
			configured = options[0]
		}
		serveQuery(w, r, src, geo, configured)
	}
}
