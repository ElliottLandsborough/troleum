// The stores are the in-memory station, price and location data that the
// web API reads from.
package main

import (
	"log"
	"sync"
)

type LatLon struct {
	Lat float64
	Lon float64
}

// Roughly the number of UK stations. Keeping startup capacity close to the
// live data avoids oversized backing arrays.
const initialStationCapacity = 12000

var (
	stations      = make([]Station, 0, initialStationCapacity)
	stationsIndex = make(map[string]int, initialStationCapacity) // node ID -> index in stations
	stationsMutex sync.Mutex

	// Stations and price listings are roughly 1:1.
	priceStations      = make([]PriceStation, 0, initialStationCapacity)
	priceStationsIndex = make(map[string]int, initialStationCapacity) // node ID -> index in priceStations
	priceStationsMutex sync.Mutex

	// 1:1 with stations. Only read for /api/stats.
	stationLocations      = make(map[string]LatLon, initialStationCapacity)
	stationLocationsMutex sync.Mutex
)

// mergeStations upserts stations by NodeID so newer API data (name,
// address, fuel types, coordinates) replaces stale entries. Existing
// stations keep their position in the slice.
func mergeStations(newStations []Station) {
	stationsMutex.Lock()
	defer stationsMutex.Unlock()

	inserted := 0
	updated := 0

	for _, station := range newStations {
		if existingIdx, exists := stationsIndex[station.NodeID]; exists {
			stations[existingIdx] = station
			updated++
			continue
		}

		stationsIndex[station.NodeID] = len(stations)
		stations = append(stations, station)
		inserted++
	}

	if inserted > 0 || updated > 0 {
		log.Printf("[ENRICH] Upserted stations: inserted=%d updated=%d", inserted, updated)
	}
}

// mergePriceStations upserts price stations by NodeID so newer API data replaces stale entries.
func mergePriceStations(newPriceStations []PriceStation) {
	priceStationsMutex.Lock()
	defer priceStationsMutex.Unlock()

	inserted := 0
	updated := 0

	for _, station := range newPriceStations {
		if existingIdx, exists := priceStationsIndex[station.NodeID]; exists {
			priceStations[existingIdx] = station
			updated++
			continue
		}

		priceStationsIndex[station.NodeID] = len(priceStations)
		priceStations = append(priceStations, station)
		inserted++
	}

	if inserted > 0 || updated > 0 {
		log.Printf("[ENRICH] Upserted price stations: inserted=%d updated=%d", inserted, updated)
	}
}

// removeMissingNodeIDs removes stations, prices and locations whose node ID is
// not in nodeIDs.
func removeMissingNodeIDs(nodeIDs []string) {
	nodeIDSet := make(map[string]struct{}, len(nodeIDs))
	for _, nodeID := range nodeIDs {
		nodeIDSet[nodeID] = struct{}{}
	}

	log.Printf("[CLEANUP] Node ID count from cached pages: %d", len(nodeIDSet))

	// Call separate functions to avoid holding multiple locks simultaneously
	removeStationsNotInSet(nodeIDSet)
	removePriceStationsNotInSet(nodeIDSet)
	removeStationLocationsNotInSet(nodeIDSet)

	stationsMutex.Lock()
	stationCount := len(stations)
	stationsMutex.Unlock()
	log.Printf("[CLEANUP] Finished removing missing stations. Current station count: %d", stationCount)
}

func removeStationsNotInSet(nodeIDSet map[string]struct{}) {
	stationsMutex.Lock()
	defer stationsMutex.Unlock()

	if len(stations) == len(nodeIDSet) {
		log.Printf("[CLEANUP] Station count matches node ID count, no stations to remove.")
		return
	}

	newStations := make([]Station, 0, len(stations))
	newStationsIndex := make(map[string]int, len(stations))

	log.Printf("[CLEANUP] Current station count before removal: %d", len(stations))
	for _, station := range stations {
		if _, exists := nodeIDSet[station.NodeID]; exists {
			newStationsIndex[station.NodeID] = len(newStations)
			newStations = append(newStations, station)
		}
	}

	log.Printf("[CLEANUP] New station count after removal: %d", len(newStations))
	stations = newStations
	stationsIndex = newStationsIndex
}

func removePriceStationsNotInSet(nodeIDSet map[string]struct{}) {
	priceStationsMutex.Lock()
	defer priceStationsMutex.Unlock()

	if len(priceStations) == len(nodeIDSet) {
		log.Printf("[CLEANUP] Price station count matches node ID count, no price stations to remove.")
		return
	}

	newPriceStations := make([]PriceStation, 0, len(priceStations))
	newPriceStationsIndex := make(map[string]int, len(priceStations))

	log.Printf("[CLEANUP] Current price station count before removal: %d", len(priceStations))
	for _, priceStation := range priceStations {
		if _, exists := nodeIDSet[priceStation.NodeID]; exists {
			newPriceStationsIndex[priceStation.NodeID] = len(newPriceStations)
			newPriceStations = append(newPriceStations, priceStation)
		}
	}

	log.Printf("[CLEANUP] New price station count after removal: %d", len(newPriceStations))
	priceStations = newPriceStations
	priceStationsIndex = newPriceStationsIndex
}

func removeStationLocationsNotInSet(nodeIDSet map[string]struct{}) {
	stationLocationsMutex.Lock()
	defer stationLocationsMutex.Unlock()

	if len(stationLocations) == len(nodeIDSet) {
		log.Printf("[CLEANUP] Station locations count matches node ID count, no station locations to remove.")
		return
	}

	log.Printf("[CLEANUP] Current station locations count before removal: %d", len(stationLocations))
	newStationLocations := make(map[string]LatLon, len(stationLocations))
	for nodeID, location := range stationLocations {
		if _, exists := nodeIDSet[nodeID]; exists {
			newStationLocations[nodeID] = location
		}
	}

	log.Printf("[CLEANUP] New station locations count after removal: %d", len(newStationLocations))
	stationLocations = newStationLocations
}

// mergeStationLocations upserts each station's coordinates into
// stationLocations.
func mergeStationLocations(newStations []Station) {
	stationLocationsMutex.Lock()
	defer stationLocationsMutex.Unlock()
	for _, newStation := range newStations {
		stationLocations[newStation.NodeID] = LatLon{
			Lat: float64(newStation.Location.Latitude),
			Lon: float64(newStation.Location.Longitude),
		}
	}
}
