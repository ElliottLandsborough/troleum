// The stores are the in-memory station and price data that the
// web API reads from.
package main

import (
	"log"
	"sync"
)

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
	if len(nodeIDSet) == 0 {
		// No station pages cached (yet): removing everything would empty the
		// site, so leave the stores alone.
		log.Printf("[CLEANUP] No node IDs from cached pages, skipping cleanup")
		return
	}

	// Call separate functions to avoid holding multiple locks simultaneously
	removeStationsNotInSet(nodeIDSet)
	removePriceStationsNotInSet(nodeIDSet)

	stationsMutex.Lock()
	stationCount := len(stations)
	stationsMutex.Unlock()
	log.Printf("[CLEANUP] Finished removing missing stations. Current station count: %d", stationCount)
}

func removeStationsNotInSet(nodeIDSet map[string]struct{}) {
	stationsMutex.Lock()
	defer stationsMutex.Unlock()

	newStations := make([]Station, 0, len(stations))
	newStationsIndex := make(map[string]int, len(stations))
	for _, station := range stations {
		if _, exists := nodeIDSet[station.NodeID]; exists {
			newStationsIndex[station.NodeID] = len(newStations)
			newStations = append(newStations, station)
		}
	}

	// newStations is a subset of stations, so equal length means nothing
	// was removed.
	if len(newStations) == len(stations) {
		log.Printf("[CLEANUP] No stations to remove.")
		return
	}

	log.Printf("[CLEANUP] Removed %d station(s), %d remain", len(stations)-len(newStations), len(newStations))
	stations = newStations
	stationsIndex = newStationsIndex
}

func removePriceStationsNotInSet(nodeIDSet map[string]struct{}) {
	priceStationsMutex.Lock()
	defer priceStationsMutex.Unlock()

	newPriceStations := make([]PriceStation, 0, len(priceStations))
	newPriceStationsIndex := make(map[string]int, len(priceStations))
	for _, priceStation := range priceStations {
		if _, exists := nodeIDSet[priceStation.NodeID]; exists {
			newPriceStationsIndex[priceStation.NodeID] = len(newPriceStations)
			newPriceStations = append(newPriceStations, priceStation)
		}
	}

	if len(newPriceStations) == len(priceStations) {
		log.Printf("[CLEANUP] No price stations to remove.")
		return
	}

	log.Printf("[CLEANUP] Removed %d price station(s), %d remain", len(priceStations)-len(newPriceStations), len(newPriceStations))
	priceStations = newPriceStations
	priceStationsIndex = newPriceStationsIndex
}
