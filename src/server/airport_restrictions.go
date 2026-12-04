package server

import (
	"context"
	"net"
	"net/http"
	"strings"

	"github.com/apimgr/airports/src/airports"
)

type contentRestrictionKey struct{}

func (s *Server) contentRestrictionMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.configMu.RLock()
		if s.config == nil {
			s.configMu.RUnlock()
			next.ServeHTTP(w, r)
			return
		}
		hasRestrictions := len(s.config.Server.GeoIP.ContentRestrictions) > 0
		s.configMu.RUnlock()
		if !hasRestrictions {
			next.ServeHTTP(w, r)
			return
		}

		selector := ""
		if country, ok := r.Context().Value(geoIPCountryKey{}).(string); ok {
			selector = strings.ToUpper(country)
		} else if s.isTorRequest(r) {
			selector = "TOR"
		} else if s.geoip != nil {
			ip := net.ParseIP(getClientIP(r))
			if ip != nil && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && s.geoip.IsGeoIPAvailable() {
				if location, err := s.geoip.Lookup(ip); err == nil && location != nil {
					selector = strings.ToUpper(location.Country)
					if selector == "" {
						selector = "UNKNOWN"
					}
				}
			}
		}
		if selector != "" {
			s.configMu.RLock()
			denied := s.config.Server.GeoIP.ContentRestrictions[selector]
			deniedIDs := make(map[string]struct{}, len(denied))
			for _, id := range denied {
				deniedIDs[id] = struct{}{}
			}
			s.configMu.RUnlock()
			r = r.WithContext(context.WithValue(r.Context(), contentRestrictionKey{}, deniedIDs))
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) airportDenied(r *http.Request, airport *airports.Airport) bool {
	if airport == nil {
		return false
	}
	deniedIDs, _ := r.Context().Value(contentRestrictionKey{}).(map[string]struct{})
	_, denied := deniedIDs["airport:"+airport.ID]
	return denied
}

func (s *Server) filterAirports(r *http.Request, items []*airports.Airport) []*airports.Airport {
	filtered := make([]*airports.Airport, 0, len(items))
	for _, airport := range items {
		if !s.airportDenied(r, airport) {
			filtered = append(filtered, airport)
		}
	}
	return filtered
}

func (s *Server) filterNearbyAirports(r *http.Request, items []airports.AirportWithDistance) []airports.AirportWithDistance {
	filtered := make([]airports.AirportWithDistance, 0, len(items))
	for _, airport := range items {
		if !s.airportDenied(r, &airport.Airport) {
			filtered = append(filtered, airport)
		}
	}
	return filtered
}
