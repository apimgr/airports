package graphql

import (
	"strings"
	"testing"
)

// TestSchemaContents ensures the hand-maintained Schema string stays in
// sync with the resolvers it documents — a regression here means someone
// edited resolvers.go without updating schema.go (or vice versa).
func TestSchemaContents(t *testing.T) {
	if Schema == "" {
		t.Fatal("Schema is empty")
	}

	required := []string{
		"type Airport",
		"type AirportWithDistance",
		"state: String",
		"elevation: Int",
		"lat: Float",
		"lon: Float",
		"tz: String",
		"type: String",
		"distanceUnit: String",
		"type NearbyAirportsResult",
		"type BoundingBoxResult",
		"type AutocompleteResult",
		"type APIInfo",
		"type Stats",
		"type GeoLocation",
		"type HomepageItem",
		"type HomepageAction",
		"type HomepageSection",
		"type Homepage",
		"type Settings",
		"type GeoIPAirportsNearby",
		"type Query",
		"homepage: Homepage!",
		"actions: [HomepageAction!]!",
		"items: [HomepageItem!]",
		"component: String",
		"settings: Settings!",
		"airport(ident: String!): Airport",
		"airports(limit: Int = 250, page: Int = 1): [Airport!]!",
		"searchAirports(q: String!, limit: Int = 50, page: Int = 1): [Airport!]!",
		"nearbyAirports(lat: Float!, lon: Float!, radius: Float = 50, limit: Int = 20, units: String): NearbyAirportsResult!",
		"airportsWithin(latMin: Float!, latMax: Float!, lonMin: Float!, lonMax: Float!): BoundingBoxResult!",
		"autocompleteAirports(q: String!, limit: Int = 10): AutocompleteResult!",
		"countries: [NamedCount!]!",
		"statesCountry(country: String!): [NamedCount!]!",
		"airportStats: Stats",
		"geoipCaller: GeoLocation",
		"geoipLookup(ip: String!): GeoLocation",
		"geoipAirportsNearby(ip: String, radius: Float = 100, limit: Int = 10, units: String): GeoIPAirportsNearby",
		"apiAutodiscover: Autodiscover!",
		"health: Health!",
		"get: APIInfo!",
		"serverSecurity: ServerSecurity!",
	}
	for _, want := range required {
		if !strings.Contains(Schema, want) {
			t.Errorf("Schema missing expected fragment: %q", want)
		}
	}
	for _, excluded := range []string{"airportsIdentTxt", "airportsSearchTxt", "airportsNearbyTxt", "countriesTxt", "geoipTxt", "geoipIpTxt", "statsTxt"} {
		if strings.Contains(Schema, excluded) {
			t.Errorf("GraphQL schema must not define a separate field for the %s text representation", excluded)
		}
	}
	if strings.Contains(Schema, "JSON") {
		t.Error("GraphQL schema must use concrete object and key/value entry types, not a JSON scalar")
	}
}
