// Filtering, sorting and picking which stations a /api/stations response
// contains.
package main

import (
	"math"
	"sort"
)

func filterStationsByBoundingBox(stations []Station, minLat, minLng, maxLat, maxLng float64) []Station {
	filtered := make([]Station, 0, len(stations))
	for _, s := range stations {
		lat := float64(s.Location.Latitude)
		lng := float64(s.Location.Longitude)
		if lat >= minLat && lat <= maxLat && lng >= minLng && lng <= maxLng {
			filtered = append(filtered, s)
		}
	}
	return filtered
}

func selectFirstStations(stations []Station, n int) []Station {
	if len(stations) <= n {
		return stations
	}

	return stations[:n]
}

func lowestPriceByNodeID() map[string]float64 {
	lowestByNode := make(map[string]float64, len(priceStations))

	priceStationsMutex.Lock()
	defer priceStationsMutex.Unlock()

	for _, station := range priceStations {
		lowest := math.MaxFloat64
		for _, fuelPrice := range station.FuelPrices {
			if fuelPrice.Price > 0 && fuelPrice.Price < lowest {
				lowest = fuelPrice.Price
			}
		}

		if lowest < math.MaxFloat64 {
			lowestByNode[station.NodeID] = lowest
		}
	}

	return lowestByNode
}

type stationCandidate struct {
	station Station
	price   float64
}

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

	lowestByNode := lowestPriceByNodeID()
	buckets := make(map[int][]stationCandidate, gridRows*gridCols)

	for _, station := range stations {
		lat := float64(station.Location.Latitude)
		lng := float64(station.Location.Longitude)

		row := int(((lat - minLat) / latRange) * gridRows)
		col := int(((lng - minLng) / lngRange) * gridCols)

		if row < 0 {
			row = 0
		}
		if row >= gridRows {
			row = gridRows - 1
		}

		if col < 0 {
			col = 0
		}
		if col >= gridCols {
			col = gridCols - 1
		}

		price := math.MaxFloat64
		if p, ok := lowestByNode[station.NodeID]; ok {
			price = p
		}

		bucketID := row*gridCols + col
		buckets[bucketID] = append(buckets[bucketID], stationCandidate{station: station, price: price})
	}

	bucketIDs := make([]int, 0, len(buckets))
	for bucketID, candidates := range buckets {
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].price == candidates[j].price {
				return candidates[i].station.NodeID < candidates[j].station.NodeID
			}
			return candidates[i].price < candidates[j].price
		})
		buckets[bucketID] = candidates
		bucketIDs = append(bucketIDs, bucketID)
	}

	sort.Ints(bucketIDs)

	selected := make([]Station, 0, n)
	nextIdxByBucket := make(map[int]int, len(bucketIDs))

	for len(selected) < n {
		pickedInRound := false
		for _, bucketID := range bucketIDs {
			nextIdx := nextIdxByBucket[bucketID]
			candidates := buckets[bucketID]
			if nextIdx >= len(candidates) {
				continue
			}

			selected = append(selected, candidates[nextIdx].station)
			nextIdxByBucket[bucketID] = nextIdx + 1
			pickedInRound = true

			if len(selected) >= n {
				break
			}
		}

		if !pickedInRound {
			break
		}
	}

	if len(selected) < n {
		fallback := selectFirstStations(stations, n)
		return fallback
	}

	return selected
}

// return a list of stations that have the specified fuel type available, by checking the fuel types of each station in memory
func filterStationsByFuelType(stations []Station, fuelType string) []Station {
	if fuelType == "" {
		return stations
	}

	filtered := make([]Station, 0, 100) // Adjust 100 to a better estimate if available
	for _, station := range stations {
		// a station has a slice of strings called FuelTypes.
		// if any of the strings in that slice match the fuelType parameter,
		// include that station in the filtered results
		for _, ft := range station.FuelTypes {
			if ft == fuelType {
				filtered = append(filtered, station)
				break
			}
		}
	}

	return filtered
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

func sortStationsByDistance(stations []Station, lat, lon float64) []Station {
	type candidate struct {
		station  Station
		distance float64
	}

	candidates := make([]candidate, len(stations))
	for i, s := range stations {
		candidates[i] = candidate{
			station:  s,
			distance: haversine(lat, lon, float64(s.Location.Latitude), float64(s.Location.Longitude)),
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].distance < candidates[j].distance
	})

	sortedStations := make([]Station, len(candidates))
	for i, c := range candidates {
		sortedStations[i] = c.station
	}

	return sortedStations
}
