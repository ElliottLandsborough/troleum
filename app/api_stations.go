// GET /api/stations: stations near a point or inside the map's bounding box,
// optionally filtered by fuel type, at most 100 per response.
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

// APIResponse is the common JSON envelope for API responses.
type APIResponse struct {
	Code int `json:"code"`
	//Message string      `json:"message"`
	Data interface{} `json:"data,omitempty"`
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

// isValidLatitude checks if a float64 is a valid latitude value
func isValidLatitude(lat float64) bool {
	if math.IsNaN(lat) || math.IsInf(lat, 0) {
		return false
	}
	return lat >= minLatitude && lat <= maxLatitude
}

// isValidLongitude checks if a float64 is a valid longitude value
func isValidLongitude(lng float64) bool {
	if math.IsNaN(lng) || math.IsInf(lng, 0) {
		return false
	}
	return lng >= minLongitude && lng <= maxLongitude
}

// isFiniteNumber checks if a float64 is finite (not NaN and not Infinity)
func isFiniteNumber(f float64) bool {
	return !math.IsNaN(f) && !math.IsInf(f, 0)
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

// http://0.0.0.0:8080/stations?fuel_type=E10&lat=53.483959&lng=-2.244644
func stationsAPIHandler(w http.ResponseWriter, r *http.Request) {
	// Validate query parameters size
	if err := validateQueryParameters(r); err != nil {
		log.Printf("[WEB] Query validation error: %v", err)
		http.Error(w, "Bad request: "+err.Error(), http.StatusBadRequest)
		return
	}

	fuelType := r.URL.Query().Get("fuel_type")
	if fuelType != "" && !fuelTypePattern.MatchString(fuelType) {
		http.Error(w, "Invalid fuel_type. Use 1-16 chars: A-Z, 0-9, and underscore only.", http.StatusBadRequest)
		return
	}

	lat := r.URL.Query().Get("lat")
	lng := r.URL.Query().Get("lng")
	bboxProvided := false
	var minLat, minLng, maxLat, maxLng float64

	log.Printf("[WEB] Received request for stations with fuel type '%s' and location (%s, %s)", fuelType, lat, lng)

	if fuelType != "" {
		log.Printf("[WEB] Filtering stations by fuel type: %s", fuelType)
	} else {
		log.Printf("[WEB] No fuel type filter applied, returning all stations")
	}

	// only allow 0-9, dot and minus in lat/lng (only one decimal point allowed)
	latLngPattern := regexp.MustCompile(`^-?\d+(\.\d+)?$`)
	if lat != "" && !latLngPattern.MatchString(lat) {
		http.Error(w, "Invalid lat parameter: must be a valid decimal number", http.StatusBadRequest)
		return
	}
	if lng != "" && !latLngPattern.MatchString(lng) {
		http.Error(w, "Invalid lng parameter: must be a valid decimal number", http.StatusBadRequest)
		return
	}

	// make a copy of the stations slice to avoid modifying the original in memorywhen sorting by distance
	stationsMutex.Lock()
	matches := make([]Station, len(stations))
	copy(matches, stations)
	stationsMutex.Unlock()

	fuelTypes := getCachedFuelTypes()
	// if fuelType matches any of the cached fuel types, log it
	if fuelType != "" {
		foundStationsWithFuelType := false
		for _, ft := range fuelTypes {
			if ft == fuelType {
				matches = filterStationsByFuelType(matches, fuelType)
				log.Printf("[WEB] Found %d stations with fuel type %s", len(matches), fuelType)
				foundStationsWithFuelType = true
				break
			}
		}
		if foundStationsWithFuelType {
			log.Printf("[WEB] Requested fuel type %s is available in cached fuel types", fuelType)
		} else {
			log.Printf("[WEB] Requested fuel type %s is NOT available in cached fuel types", fuelType)
		}
	}

	if lat != "" && lng != "" {
		log.Printf("[WEB] Received location parameters: lat=%s, lng=%s", lat, lng)
	} else {
		log.Printf("[WEB] No location parameters provided")
	}

	// If bounding box parameters provided, filter stations to those within the bounding box
	bbox := r.URL.Query().Get("bbox")
	if bbox != "" {
		bboxProvided = true
		log.Printf("[WEB] Received bounding box parameter: %s", bbox)
		parts := strings.Split(bbox, ",")
		if len(parts) != 4 {
			http.Error(w, "Invalid bbox parameter. Use format: minLat,minLng,maxLat,maxLng", http.StatusBadRequest)
			return
		}
		var err1, err2, err3, err4 error
		minLat, err1 = strconv.ParseFloat(parts[0], 64)
		minLng, err2 = strconv.ParseFloat(parts[1], 64)
		maxLat, err3 = strconv.ParseFloat(parts[2], 64)
		maxLng, err4 = strconv.ParseFloat(parts[3], 64)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			http.Error(w, "Invalid bbox parameter. Use format: minLat,minLng,maxLat,maxLng with valid float values", http.StatusBadRequest)
			return
		}
		// Validate bbox ranges and values
		if err := validateBboxRange(minLat, minLng, maxLat, maxLng); err != nil {
			http.Error(w, "Invalid bbox: "+err.Error(), http.StatusBadRequest)
			return
		}
		matches = filterStationsByBoundingBox(matches, minLat, minLng, maxLat, maxLng)
		log.Printf("[WEB] Filtered stations to %d within bounding box", len(matches))
	}

	// If lat/lng provided, sort stations by distance to that location, otherwise return in order received from API/database
	if lat != "" && lng != "" {
		log.Printf("[WEB] Sorting stations by distance to provided location (%s, %s)", lat, lng)
		// Convert lat/lng to float64
		latFloat, err1 := strconv.ParseFloat(lat, 64)
		lngFloat, err2 := strconv.ParseFloat(lng, 64)
		if err1 != nil || err2 != nil {
			http.Error(w, "Invalid lat or lng parameter", http.StatusBadRequest)
			return
		}
		// Validate coordinate ranges and check for NaN/Infinity
		if !isValidLatitude(latFloat) {
			http.Error(w, fmt.Sprintf("Invalid lat: must be between %.1f and %.1f", minLatitude, maxLatitude), http.StatusBadRequest)
			return
		}
		if !isValidLongitude(lngFloat) {
			http.Error(w, fmt.Sprintf("Invalid lng: must be between %.1f and %.1f", minLongitude, maxLongitude), http.StatusBadRequest)
			return
		}

		matches = sortStationsByDistance(matches, latFloat, lngFloat)

		log.Printf("[WEB] Sorted stations by distance to provided location (%s, %s)", lat, lng)

		for i := range matches {
			s := &matches[i]
			// distance from me to station in km, using haversine formula
			distance := haversine(latFloat, lngFloat, float64(s.Location.Latitude), float64(s.Location.Longitude))
			// convert distance to miles, rounded to 2 decimal places. Pad with zeros if necessary to always show 2 decimal places
			s.Distance = math.Round(distance*0.621371*100) / 100
		}
		log.Printf("[WEB] Calculated distance for each station from location (%s, %s)", lat, lng)

	} else {
		log.Printf("[WEB] No location provided, returning stations in original order")
	}

	// If there are more than 100 stations to be returned, limit the response to 100 stations.
	if len(matches) > 100 {
		if bboxProvided {
			log.Printf("[WEB] More than 100 stations in bbox (%d), selecting 100 stations with spatial spread and cheaper-price preference", len(matches))
			matches = selectStationsForBoundingBox(matches, 100, minLat, minLng, maxLat, maxLng)
		} else {
			log.Printf("[WEB] More than 100 stations to be returned (%d), selecting the first 100 stations", len(matches))
			matches = selectFirstStations(matches, 100)
		}
	}

	// Generate an API response with code 200 and the stations data.
	response := APIResponse{
		Code: 200,
		//Message: "success",
		Data: toBrowserStations(matches),
	}

	if err := writeJSON(w, response); err != nil {
		http.Error(w, "Failed to encode stations data", http.StatusInternalServerError)
		return
	}
}
