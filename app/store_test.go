package main

import (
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
