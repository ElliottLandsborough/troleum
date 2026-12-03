package main

import (
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestConcurrentCacheUpdatesAndHandlers(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	stationNodeCount := strings.Count(testStationPageJSON, "node_id")
	priceNodeCount := strings.Count(testPricePageJSON, "node_id")

	storeStationPage(1, testStationPageJSON, stationNodeCount)
	storePricePage(1, testPricePageJSON, priceNodeCount)

	var wg sync.WaitGroup

	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(pageNum int) {
			defer wg.Done()
			for iteration := 0; iteration < 50; iteration++ {
				storeStationPage(pageNum, testStationPageJSON, stationNodeCount)
				storePricePage(pageNum, testPricePageJSON, priceNodeCount)
				updateFuelTypesCache()
			}
		}(i + 1)
	}

	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iteration := 0; iteration < 50; iteration++ {
				stationRequest := httptest.NewRequest(http.MethodGet, "/api/stations?fuel_type=E10&lat=53.483959&lng=-2.244644", nil)
				stationRecorder := httptest.NewRecorder()
				stationsAPIHandler(stationRecorder, stationRequest)
				if stationRecorder.Code != http.StatusOK {
					t.Errorf("stations handler returned status %d", stationRecorder.Code)
					return
				}

				fuelTypesRequest := httptest.NewRequest(http.MethodGet, "/api/fuel-types", nil)
				fuelTypesRecorder := httptest.NewRecorder()
				fuelTypesAPIHandler(fuelTypesRecorder, fuelTypesRequest)
				if fuelTypesRecorder.Code != http.StatusOK {
					t.Errorf("fuel types handler returned status %d", fuelTypesRecorder.Code)
					return
				}
			}
		}()
	}

	wg.Wait()

	stationsMutex.Lock()
	stationCount := len(stations)
	stationsMutex.Unlock()
	if stationCount == 0 {
		t.Fatal("expected stations to remain populated after concurrent cache updates")
	}

	priceStationsMutex.Lock()
	priceStationCount := len(priceStations)
	priceStationsMutex.Unlock()
	if priceStationCount == 0 {
		t.Fatal("expected price stations to remain populated after concurrent cache updates")
	}

	fuelTypes := getCachedFuelTypes()
	if len(fuelTypes) == 0 {
		t.Fatal("expected fuel types cache to remain populated after concurrent cache updates")
	}
}

// A refetched page must replace the stored details of stations already in
// memory, not just add new ones.
func TestStorePageUpdatesExistingStations(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	storeStationPage(1, testStationPageJSON, strings.Count(testStationPageJSON, "node_id"))

	updatedPage := strings.NewReplacer(
		`"trading_name": "Alpha Fuel"`, `"trading_name": "Alpha Fuel Renamed"`,
		`"fuel_types": ["E10", "DIESEL"]`, `"fuel_types": ["E10", "DIESEL", "E5"]`,
		`"latitude": 53.483959`, `"latitude": 53.49`,
	).Replace(testStationPageJSON)
	storeStationPage(1, updatedPage, strings.Count(updatedPage, "node_id"))

	stationsMutex.Lock()
	count := len(stations)
	idx, ok := stationsIndex["station-1"]
	var got Station
	if ok {
		got = stations[idx]
	}
	stationsMutex.Unlock()

	if count != 2 {
		t.Fatalf("expected 2 stations after refetch, got %d", count)
	}
	if !ok || idx != 0 {
		t.Fatalf("expected station-1 to keep index 0, got %d (found=%v)", idx, ok)
	}
	if got.TradingName != "Alpha Fuel Renamed" {
		t.Fatalf("expected updated trading name, got %q", got.TradingName)
	}
	if len(got.FuelTypes) != 3 {
		t.Fatalf("expected updated fuel types, got %v", got.FuelTypes)
	}
	// Coordinates pass through float32 in the UK geofence check.
	if math.Abs(float64(got.Location.Latitude)-53.49) > 1e-4 {
		t.Fatalf("expected updated latitude 53.49, got %v", got.Location.Latitude)
	}
}

// Cleanup must compare node IDs, not counts: one station dropped and another
// added leaves the count unchanged.
func TestRemoveMissingNodeIDsWithSameCountDifferentSet(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	mergeStations([]Station{{NodeID: "a"}, {NodeID: "b"}})
	mergePriceStations([]PriceStation{{NodeID: "a"}, {NodeID: "b"}})

	removeMissingNodeIDs([]string{"b", "c"})

	stationsMutex.Lock()
	_, hasA := stationsIndex["a"]
	stationCount := len(stations)
	stationsMutex.Unlock()
	priceStationsMutex.Lock()
	_, priceHasA := priceStationsIndex["a"]
	priceCount := len(priceStations)
	priceStationsMutex.Unlock()

	if hasA || stationCount != 1 {
		t.Fatalf("expected station a to be removed, leaving 1 station, got %d (a present=%v)", stationCount, hasA)
	}
	if priceHasA || priceCount != 1 {
		t.Fatalf("expected prices for a to be removed, leaving 1, got %d (a present=%v)", priceCount, priceHasA)
	}
}

func TestRemoveMissingNodeIDsIgnoresEmptySet(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	mergeStations([]Station{{NodeID: "a"}})
	removeMissingNodeIDs(nil)

	stationsMutex.Lock()
	defer stationsMutex.Unlock()
	if len(stations) != 1 {
		t.Fatalf("expected stations to be kept when no node IDs are cached, got %d", len(stations))
	}
}
