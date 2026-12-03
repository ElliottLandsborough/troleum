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

	storePageInMemory(1, testStationPageJSON, RequestTypeStationsPage, stationNodeCount)
	storePageInMemory(1, testPricePageJSON, RequestTypePricesPage, priceNodeCount)

	var wg sync.WaitGroup

	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(pageNum int) {
			defer wg.Done()
			for iteration := 0; iteration < 50; iteration++ {
				storePageInMemory(pageNum, testStationPageJSON, RequestTypeStationsPage, stationNodeCount)
				storePageInMemory(pageNum, testPricePageJSON, RequestTypePricesPage, priceNodeCount)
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

	storePageInMemory(1, testStationPageJSON, RequestTypeStationsPage, strings.Count(testStationPageJSON, "node_id"))

	updatedPage := strings.NewReplacer(
		`"trading_name": "Alpha Fuel"`, `"trading_name": "Alpha Fuel Renamed"`,
		`"fuel_types": ["E10", "DIESEL"]`, `"fuel_types": ["E10", "DIESEL", "E5"]`,
		`"latitude": 53.483959`, `"latitude": 53.49`,
	).Replace(testStationPageJSON)
	storePageInMemory(1, updatedPage, RequestTypeStationsPage, strings.Count(updatedPage, "node_id"))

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

	stationLocationsMutex.Lock()
	loc := stationLocations["station-1"]
	stationLocationsMutex.Unlock()
	if math.Abs(loc.Lat-53.49) > 1e-4 {
		t.Fatalf("expected station location to be updated to 53.49, got %v", loc.Lat)
	}
}
