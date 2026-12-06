package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"

	"github.com/apimgr/airports/src/airports"
	"github.com/apimgr/airports/src/common/i18n"
	"github.com/go-chi/chi/v5"
)

// handleHome serves the homepage (now using template)
func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	homepage := localizedHomepage(r.Context())
	if err := validateHomepage(homepage); err != nil {
		s.renderErrorPage(w, r, http.StatusInternalServerError)
		return
	}
	leadComponent := ""
	if homepage.LeadComponent != nil {
		leadComponent = *homepage.LeadComponent
	}
	s.renderTemplate(w, r, "home", map[string]interface{}{
		"Title":         homepage.Title,
		"Homepage":      homepage,
		"LeadComponent": leadComponent,
		"Description":   homepage.Description,
		"APIBase":       "/api/" + s.config.Server.APIVersion,
		"MainClass":     "site-main page-home",
	})
}

func (s *Server) handleHomepageAPI(w http.ResponseWriter, r *http.Request) {
	homepage := localizedHomepage(r.Context())
	if err := validateHomepage(homepage); err != nil {
		s.respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "errors.internal_error")
		return
	}
	s.respondItem(w, http.StatusOK, homepage)
}

// handleAirportList renders the public, paginated airport directory.
func (s *Server) handleAirportList(w http.ResponseWriter, r *http.Request) {
	const limit = 25
	page, err := strconv.Atoi(r.URL.Query().Get("page"))
	if err != nil || page < 1 {
		page = 1
	}
	all := s.filterAirports(r, s.airports.GetAll(100000, 0))
	total := len(all)
	maxPage := (total + limit - 1) / limit
	if maxPage == 0 {
		maxPage = 1
	}
	if page > maxPage {
		page = maxPage
	}
	start := (page - 1) * limit
	items := []*airports.Airport{}
	if start < len(all) {
		end := start + limit
		if end > len(all) {
			end = len(all)
		}
		items = all[start:end]
	}
	s.renderTemplate(w, r, "airport_list", map[string]interface{}{
		"Title": i18n.TranslateText(i18n.FromContext(r.Context()), "airport_list.title"), "Airports": items, "Page": page, "Limit": limit,
		"Total": total, "Pages": maxPage, "HasPrevious": page > 1, "HasNext": page < maxPage,
		"PreviousPage": page - 1, "NextPage": page + 1,
		"PageLinks": paginationPages(page, maxPage, "/airports", r.URL.Query()),
	})
}

// handleSearch serves the search page. Reads "q" and "limit" from the query
// string so the page works as a plain GET form with JavaScript disabled
// (AI.md PART 16 "No JavaScript-Disabled Broken State") — the JS-enhanced
// search-results select posts back the same "limit" param.
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("q")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	page, err := strconv.Atoi(r.URL.Query().Get("page"))
	if err != nil || page < 1 {
		page = 1
	}
	var results []*airports.Airport
	total := 0
	pages := 0
	var all []*airports.Airport

	if query != "" {
		all = s.filterAirports(r, s.airports.Search(query, 100000, 0))
		total = len(all)
		pages = (total + limit - 1) / limit
		if pages > 0 && page > pages {
			page = pages
		}
		start := (page - 1) * limit
		if start < total {
			end := min(start+limit, total)
			results = all[start:end]
		}
	}
	pageQuery := make(url.Values, len(r.URL.Query()))
	for key, values := range r.URL.Query() {
		if key != "page" {
			pageQuery[key] = append([]string(nil), values...)
		}
	}

	data := map[string]interface{}{
		"Title":        "Search",
		"Query":        query,
		"Limit":        limit,
		"Results":      results,
		"Total":        total,
		"Page":         page,
		"Pages":        pages,
		"PageLinks":    paginationPages(page, pages, "/airports/search", pageQuery),
		"HasPrevious":  page > 1 && pages > 0,
		"HasNext":      page < pages,
		"PreviousPage": page - 1,
		"NextPage":     page + 1,
		"PreviousURL":  paginationURL("/airports/search", pageQuery, page-1),
		"NextURL":      paginationURL("/airports/search", pageQuery, page+1),
		"MapJSON":      mapPointsJSON(results),
	}
	s.renderTemplate(w, r, "search", data)
}

// handleNearby serves the nearby airports page
func (s *Server) handleNearby(w http.ResponseWriter, r *http.Request) {
	latStr := r.URL.Query().Get("lat")
	lonStr := r.URL.Query().Get("lon")
	radiusStr := r.URL.Query().Get("radius")
	limitStr := r.URL.Query().Get("limit")
	unitsParam := r.URL.Query().Get("units")

	data := map[string]interface{}{
		"Title": "Find Nearby",
		"Units": airports.ParseUnits(unitsParam),
	}

	bboxKeys := []string{"minLat", "maxLat", "minLon", "maxLon"}
	bboxRequested := true
	for _, key := range bboxKeys {
		if r.URL.Query().Get(key) == "" {
			bboxRequested = false
			break
		}
	}
	if bboxRequested {
		data["BBoxSearch"] = true
		values := make([]float64, len(bboxKeys))
		valid := true
		for i, key := range bboxKeys {
			value, err := strconv.ParseFloat(r.URL.Query().Get(key), 64)
			if err != nil {
				valid = false
				break
			}
			values[i] = value
		}
		if valid && values[0] >= -90 && values[1] <= 90 && values[0] <= values[1] &&
			values[2] >= -180 && values[3] <= 180 && values[2] <= values[3] {
			results := s.filterAirports(r, s.airports.GetInBoundingBox(values[0], values[1], values[2], values[3]))
			total := len(results)
			limit := 100
			if limitStr != "" {
				if requested, err := strconv.Atoi(limitStr); err == nil && requested > 0 {
					limit = requested
				}
			}
			if limit > 100 {
				limit = 100
			}
			if len(results) > limit {
				results = results[:limit]
			}
			data["BBoxResults"] = results
			data["BBoxTotal"] = total
			data["MapJSON"] = mapPointsJSON(results)
			data["Limit"] = limit
		}
	} else if latStr != "" && lonStr != "" {
		lat, latErr := strconv.ParseFloat(latStr, 64)
		lon, lonErr := strconv.ParseFloat(lonStr, 64)
		radius := 50.0
		var radiusErr error
		if radiusStr != "" {
			radius, radiusErr = strconv.ParseFloat(radiusStr, 64)
		}
		if latErr == nil && lonErr == nil && radiusErr == nil &&
			lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180 && radius >= 1 && radius <= 500 {
			limit := 20
			if limitStr != "" {
				if requested, err := strconv.Atoi(limitStr); err == nil && requested > 0 {
					limit = requested
				}
			}
			if limit > 100 {
				limit = 100
			}
			units := airports.ParseUnits(unitsParam)
			airportsNearby := s.filterNearbyAirports(r, s.airports.GetNearbyWithDistance(lat, lon, radius, 100000, units))
			if len(airportsNearby) > limit {
				airportsNearby = airportsNearby[:limit]
			}
			displayRadius, radiusUnit := airports.ConvertDistance(radius, units)
			data["Lat"] = lat
			data["Lon"] = lon
			data["Radius"] = radius
			data["DisplayRadius"] = displayRadius
			data["RadiusUnit"] = radiusUnit
			data["Limit"] = limit
			data["Airports"] = airportsNearby
			data["MapJSON"] = nearbyMapPointsJSON(airportsNearby)
		}

	}

	s.renderTemplate(w, r, "nearby", data)
}

// handleAirportDetail serves the airport detail page
func (s *Server) handleAirportDetail(w http.ResponseWriter, r *http.Request) {
	code := chi.URLParam(r, "ident")

	airport, err := s.airports.GetByCode(code)
	if err != nil {
		s.renderErrorPage(w, r, http.StatusNotFound)
		return
	}
	if s.airportDenied(r, airport) {
		s.renderErrorPage(w, r, http.StatusNotFound)
		return
	}

	data := map[string]interface{}{
		"Title": code,
		"Code":  code,
	}

	// Calculate elevation in meters
	elevMeters := float64(airport.Elevation) * 0.3048

	// Convert airport to JSON for display
	jsonBytes, _ := json.MarshalIndent(airport, "", "  ")

	data["Airport"] = airport
	data["ElevationMeters"] = int(elevMeters)
	data["JSON"] = string(jsonBytes)
	data["MapJSON"] = mapPointsJSON([]*airports.Airport{airport})

	s.renderTemplate(w, r, "airport", data)
}

type airportMapPoint struct {
	Code string  `json:"code"`
	Name string  `json:"name"`
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
}

func mapPointsJSON(airportsList []*airports.Airport) string {
	points := make([]airportMapPoint, 0, len(airportsList))
	for _, airport := range airportsList {
		if airport == nil {
			continue
		}
		code := airport.ICAO
		if code == "" {
			code = airport.IATA
		}
		points = append(points, airportMapPoint{Code: code, Name: airport.Name, Lat: airport.Lat, Lon: airport.Lon})
	}
	data, err := json.Marshal(points)
	if err != nil {
		return "[]"
	}
	return string(data)
}

func nearbyMapPointsJSON(airportsList []airports.AirportWithDistance) string {
	points := make([]airportMapPoint, 0, len(airportsList))
	for _, airport := range airportsList {
		code := airport.ICAO
		if code == "" {
			code = airport.IATA
		}
		points = append(points, airportMapPoint{Code: code, Name: airport.Name, Lat: airport.Lat, Lon: airport.Lon})
	}
	data, err := json.Marshal(points)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// handleStats serves the statistics page
func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	stats := s.airports.Stats()
	countries := s.airports.GetCountries()

	data := map[string]interface{}{
		"Title": "Statistics",
		"Stats": map[string]interface{}{
			"TotalAirports": stats["total_airports"],
			"Countries":     stats["countries"],
			"Cities":        stats["cities"],
			"WithIATA":      stats["with_iata"],
		},
		"Countries": countries,
	}

	s.renderTemplate(w, r, "stats", data)
}
