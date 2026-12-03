// GET /api/stations: stations near a point or inside the map's bounding box,
// optionally filtered by fuel type and without motorway services, at most 100
// per response. Closed stations are never included.
package main

import (
	"fmt"
	"log"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

var fuelTypePattern = regexp.MustCompile(`^[A-Z0-9_]{1,16}$`)

// Parameter size limits to prevent abuse
const (
	maxQueryStringLength    = 1000 // Max total query string length (chars)
	maxParameterValueLength = 100  // Max length for individual parameter values (chars)
)

// Coordinate bounds (Earth bounds)
const (
	minLatitude  = -90.0
	maxLatitude  = 90.0
	minLongitude = -180.0
	maxLongitude = 180.0
)

// stationsResponse is the /api/stations response body.
type stationsResponse struct {
	Code int              `json:"code"`
	Data []BrowserStation `json:"data"` // never nil, so an empty result is "data":[]
}

// validateQueryParameters checks that query parameters don't exceed reasonable size limits
func validateQueryParameters(r *http.Request) error {
	// Check total query string length
	rawQuery := r.URL.RawQuery
	if len(rawQuery) > maxQueryStringLength {
		return fmt.Errorf("query string too long: %d chars (max %d)", len(rawQuery), maxQueryStringLength)
	}

	// Check individual parameter values
	for key, values := range r.URL.Query() {
		for _, value := range values {
			if len(value) > maxParameterValueLength {
				return fmt.Errorf("parameter %q value too long: %d chars (max %d)", key, len(value), maxParameterValueLength)
			}
		}
	}

	return nil
}

// isFiniteNumber reports whether f is neither NaN nor infinite.
func isFiniteNumber(f float64) bool {
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

// isValidLatitude reports whether lat is a finite latitude in [-90, 90].
func isValidLatitude(lat float64) bool {
	return isFiniteNumber(lat) && lat >= minLatitude && lat <= maxLatitude
}

// isValidLongitude reports whether lng is a finite longitude in [-180, 180].
func isValidLongitude(lng float64) bool {
	return isFiniteNumber(lng) && lng >= minLongitude && lng <= maxLongitude
}

// validateBboxRange checks that a bounding box has valid ranges
func validateBboxRange(minLat, minLng, maxLat, maxLng float64) error {
	// Check for NaN/Infinity
	if !isFiniteNumber(minLat) || !isFiniteNumber(maxLat) ||
		!isFiniteNumber(minLng) || !isFiniteNumber(maxLng) {
		return fmt.Errorf("bbox contains NaN or Infinity values")
	}

	// Check that min <= max (equal values allowed for single-point bbox)
	if minLat > maxLat {
		return fmt.Errorf("bbox minLat (%f) must be less than or equal to maxLat (%f)", minLat, maxLat)
	}
	if minLng > maxLng {
		return fmt.Errorf("bbox minLng (%f) must be less than or equal to maxLng (%f)", minLng, maxLng)
	}

	// Check that coordinates are within Earth bounds
	if minLat < minLatitude || maxLat > maxLatitude {
		return fmt.Errorf("bbox latitudes must be between %.1f and %.1f", minLatitude, maxLatitude)
	}
	if minLng < minLongitude || maxLng > maxLongitude {
		return fmt.Errorf("bbox longitudes must be between %.1f and %.1f", minLongitude, maxLongitude)
	}

	return nil
}

// stationsQuery is a parsed and validated /api/stations request.
type stationsQuery struct {
	fuelType        string // "" means no filter
	excludeMotorway bool   // leave out motorway service stations

	hasLocation bool // lat and lng were both given: sort by distance from them
	lat, lng    float64

	hasBBox                        bool
	minLat, minLng, maxLat, maxLng float64
}

// only allow 0-9, dot and minus in lat/lng (only one decimal point allowed)
var latLngPattern = regexp.MustCompile(`^-?\d+(\.\d+)?$`)

const maxStationsPerResponse = 100

// stationsAPIHandler serves /api/stations, e.g.
// /api/stations?fuel_type=E10&lat=53.483959&lng=-2.244644
func stationsAPIHandler(w http.ResponseWriter, r *http.Request) {
	q, badRequest := parseStationsQuery(r)
	if badRequest != "" {
		http.Error(w, badRequest, http.StatusBadRequest)
		return
	}

	response := stationsResponse{
		Code: 200,
		Data: toBrowserStations(selectStations(q)),
	}
	if err := writeJSON(w, response); err != nil {
		http.Error(w, "Failed to encode stations data", http.StatusInternalServerError)
		return
	}
}

// parseStationsQuery reads and validates the query parameters. On failure it
// returns the message for a 400 response.
func parseStationsQuery(r *http.Request) (q stationsQuery, badRequest string) {
	if err := validateQueryParameters(r); err != nil {
		log.Printf("[WEB] Query validation error: %v", err)
		return q, "Bad request: " + err.Error()
	}
	params := r.URL.Query()

	q.fuelType = params.Get("fuel_type")
	if q.fuelType != "" && !fuelTypePattern.MatchString(q.fuelType) {
		return q, "Invalid fuel_type. Use 1-16 chars: A-Z, 0-9, and underscore only."
	}

	switch params.Get("exclude_motorway") {
	case "", "0", "false":
	case "1", "true":
		q.excludeMotorway = true
	default:
		return q, "Invalid exclude_motorway. Use true or false."
	}

	lat := params.Get("lat")
	lng := params.Get("lng")
	if lat != "" && !latLngPattern.MatchString(lat) {
		return q, "Invalid lat parameter: must be a valid decimal number"
	}
	if lng != "" && !latLngPattern.MatchString(lng) {
		return q, "Invalid lng parameter: must be a valid decimal number"
	}

	if bbox := params.Get("bbox"); bbox != "" {
		parts := strings.Split(bbox, ",")
		if len(parts) != 4 {
			return q, "Invalid bbox parameter. Use format: minLat,minLng,maxLat,maxLng"
		}
		var err1, err2, err3, err4 error
		q.minLat, err1 = strconv.ParseFloat(parts[0], 64)
		q.minLng, err2 = strconv.ParseFloat(parts[1], 64)
		q.maxLat, err3 = strconv.ParseFloat(parts[2], 64)
		q.maxLng, err4 = strconv.ParseFloat(parts[3], 64)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			return q, "Invalid bbox parameter. Use format: minLat,minLng,maxLat,maxLng with valid float values"
		}
		if err := validateBboxRange(q.minLat, q.minLng, q.maxLat, q.maxLng); err != nil {
			return q, "Invalid bbox: " + err.Error()
		}
		q.hasBBox = true
	}

	if lat != "" && lng != "" {
		var err1, err2 error
		q.lat, err1 = strconv.ParseFloat(lat, 64)
		q.lng, err2 = strconv.ParseFloat(lng, 64)
		if err1 != nil || err2 != nil {
			return q, "Invalid lat or lng parameter"
		}
		if !isValidLatitude(q.lat) {
			return q, fmt.Sprintf("Invalid lat: must be between %.1f and %.1f", minLatitude, maxLatitude)
		}
		if !isValidLongitude(q.lng) {
			return q, fmt.Sprintf("Invalid lng: must be between %.1f and %.1f", minLongitude, maxLongitude)
		}
		q.hasLocation = true
	}

	// Logged only once validated, so a request cannot put arbitrary text
	// (e.g. newlines forging log lines) into the log.
	log.Printf("[WEB] Received request for stations with fuel type %q, location %q,%q, bbox %t, exclude motorway %t", q.fuelType, lat, lng, q.hasBBox, q.excludeMotorway)
	return q, ""
}

// selectStations returns the stations for a query: filtered by fuel type and
// bounding box, sorted by distance (with Distance set in miles) when a
// location is given, and cut down to maxStationsPerResponse.
func selectStations(q stationsQuery) []Station {
	// Copy only the matching stations out of the store, so sorting and
	// setting Distance don't touch it. They are counted first so the copy is
	// allocated once at its final size. With no location or bbox the first
	// matches are the answer, so stop once there are enough.
	stationsMutex.Lock()
	matchCount := 0
	for i := range stations {
		if q.matches(&stations[i]) {
			matchCount++
		}
	}
	if !q.hasLocation && !q.hasBBox {
		matchCount = min(matchCount, maxStationsPerResponse)
	}
	matches := make([]Station, 0, matchCount)
	for i := range stations {
		if len(matches) == matchCount {
			break
		}
		if q.matches(&stations[i]) {
			matches = append(matches, stations[i])
		}
	}
	stationsMutex.Unlock()
	log.Printf("[WEB] %d station(s) match fuel type %q and bbox %t", len(matches), q.fuelType, q.hasBBox)

	// Too many stations in a bbox: pick a spread of them. The pick does not
	// depend on their order, so they are not sorted by distance first; only
	// the stations picked get a Distance.
	if q.hasBBox && len(matches) > maxStationsPerResponse {
		log.Printf("[WEB] More than %d stations in bbox (%d), selecting with spatial spread and cheaper-price preference", maxStationsPerResponse, len(matches))
		matches = selectStationsForBoundingBox(matches, maxStationsPerResponse, q.minLat, q.minLng, q.maxLat, q.maxLng)
		if q.hasLocation {
			setDistancesFrom(matches, q.lat, q.lng)
		}
		return matches
	}

	if q.hasLocation {
		return sortByDistanceFrom(matches, q.lat, q.lng, maxStationsPerResponse)
	}
	return matches[:min(len(matches), maxStationsPerResponse)]
}
