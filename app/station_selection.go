// Filtering, sorting and picking which stations a /api/stations response
// contains.
package main

import (
	"cmp"
	"math"
	"slices"
)

// matches reports whether s is open and passes q's fuel type, motorway and
// bounding box filters.
func (q stationsQuery) matches(s *Station) bool {
	if s.isClosed() {
		return false
	}
	if q.excludeMotorway && s.IsMotorwayServiceStation {
		return false
	}
	if q.fuelType != "" && !slices.Contains(s.FuelTypes, q.fuelType) {
		return false
	}
	if q.hasBBox && !isInBoundingBox(s, q.minLat, q.minLng, q.maxLat, q.maxLng) {
		return false
	}
	return true
}

// isInBoundingBox reports whether s is inside the box, edges included.
func isInBoundingBox(s *Station, minLat, minLng, maxLat, maxLng float64) bool {
	lat := float64(s.Location.Latitude)
	lng := float64(s.Location.Longitude)
	return lat >= minLat && lat <= maxLat && lng >= minLng && lng <= maxLng
}

// lowestPrices returns the lowest positive price of each station, in the
// same order (math.MaxFloat64 for a station with no price).
func lowestPrices(stations []Station) []float64 {
	lowest := make([]float64, len(stations))

	priceStationsMutex.Lock()
	defer priceStationsMutex.Unlock()

	for i := range stations {
		lowest[i] = math.MaxFloat64
		priceIdx, ok := priceStationsIndex[stations[i].NodeID]
		if !ok {
			continue
		}
		for _, fuelPrice := range priceStations[priceIdx].FuelPrices {
			if fuelPrice.Price > 0 && fuelPrice.Price < lowest[i] {
				lowest[i] = fuelPrice.Price
			}
		}
	}
	return lowest
}

// selectStationsForBoundingBox picks n of the stations spread across the
// box: it splits the box into a 10x10 grid and takes one station from each
// cell in turn, cheapest first (by the station's lowest price of any fuel,
// then node ID).
func selectStationsForBoundingBox(stations []Station, n int, minLat, minLng, maxLat, maxLng float64) []Station {
	if len(stations) <= n {
		return stations
	}

	const gridRows = 10
	const gridCols = 10

	latRange := maxLat - minLat
	if latRange <= 0 {
		latRange = 1
	}

	lngRange := maxLng - minLng
	if lngRange <= 0 {
		lngRange = 1
	}

	lowest := lowestPrices(stations)

	// Each cell holds indexes into stations, so stations are not copied
	// until they are picked.
	var cells [gridRows * gridCols][]int
	for i := range stations {
		lat := float64(stations[i].Location.Latitude)
		lng := float64(stations[i].Location.Longitude)

		row := min(max(int(((lat-minLat)/latRange)*gridRows), 0), gridRows-1)
		col := min(max(int(((lng-minLng)/lngRange)*gridCols), 0), gridCols-1)

		cell := row*gridCols + col
		cells[cell] = append(cells[cell], i)
	}

	for _, cell := range cells {
		slices.SortFunc(cell, func(a, b int) int {
			if c := cmp.Compare(lowest[a], lowest[b]); c != 0 {
				return c
			}
			return cmp.Compare(stations[a].NodeID, stations[b].NodeID)
		})
	}

	// Every station is in a cell and there are more than n of them, so the
	// rounds always fill selected.
	selected := make([]Station, 0, n)
	for round := 0; len(selected) < n; round++ {
		for _, cell := range cells {
			if round >= len(cell) {
				continue
			}
			selected = append(selected, stations[cell[round]])
			if len(selected) == n {
				break
			}
		}
	}
	return selected
}

// haversine returns the distance in kilometres between two lat/lon points.
func haversine(lat1, lon1, lat2, lon2 float64) float64 {
	const R = 6371.0 // Earth's radius in km

	dLat := (lat2 - lat1) * math.Pi / 180
	dLon := (lon2 - lon1) * math.Pi / 180

	lat1R := lat1 * math.Pi / 180
	lat2R := lat2 * math.Pi / 180

	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1R)*math.Cos(lat2R)*
			math.Sin(dLon/2)*math.Sin(dLon/2)

	return R * 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}

const milesPerKm = 0.621371

// distanceMiles converts a distance in km to miles, rounded to 2 decimal
// places, as shown to users.
func distanceMiles(km float64) float64 {
	return math.Round(km*milesPerKm*100) / 100
}

// setDistancesFrom sets each station's Distance from (lat, lon), keeping
// their order.
func setDistancesFrom(stations []Station, lat, lon float64) {
	for i := range stations {
		s := &stations[i]
		s.Distance = distanceMiles(haversine(lat, lon, float64(s.Location.Latitude), float64(s.Location.Longitude)))
	}
}

// sortByDistanceFrom returns the nearest limit stations from (lat, lon),
// nearest first, with Distance set to the distance in miles (2 decimal
// places). Each distance is computed once; stations the same distance away
// keep their order. Only the stations returned are copied.
func sortByDistanceFrom(stations []Station, lat, lon float64, limit int) []Station {
	type ranked struct {
		index int
		km    float64
	}

	order := make([]ranked, len(stations))
	for i := range stations {
		s := &stations[i]
		order[i] = ranked{i, haversine(lat, lon, float64(s.Location.Latitude), float64(s.Location.Longitude))}
	}
	slices.SortStableFunc(order, func(a, b ranked) int { return cmp.Compare(a.km, b.km) })

	sorted := make([]Station, min(limit, len(order)))
	for i, r := range order[:len(sorted)] {
		sorted[i] = stations[r.index]
		sorted[i].Distance = distanceMiles(r.km)
	}
	return sorted
}
