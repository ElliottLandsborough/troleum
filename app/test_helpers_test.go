package main

import (
	"os"
	"testing"
	"time"
)

// TestMain loads the UK boundary before any test runs. It is loaded once per
// process from a path relative to the working directory, and several tests
// chdir into a temp dir; whichever test first touched the geofence would
// otherwise decide whether it loads.
func TestMain(m *testing.M) {
	loadUKBoundary()
	os.Exit(m.Run())
}

const testStationPageJSON = `[
	{
		"node_id": "station-1",
		"trading_name": "Alpha Fuel",
		"brand_name": "Alpha",
		"fuel_types": ["E10", "DIESEL"],
		"location": {
			"address_line_1": "1 Test Road",
			"city": "Testville",
			"postcode": "TE1 1ST",
			"latitude": 53.483959,
			"longitude": -2.244644
		}
	},
	{
		"node_id": "station-2",
		"trading_name": "Beta Fuel",
		"brand_name": "Beta",
		"fuel_types": ["E10"],
		"location": {
			"address_line_1": "2 Test Road",
			"city": "Testville",
			"postcode": "TE1 2ND",
			"latitude": 53.5,
			"longitude": -2.2
		}
	}
]`

const testPricePageJSON = `[
	{
		"node_id": "station-1",
		"trading_name": "Alpha Fuel",
		"fuel_prices": [
			{
				"fuel_type": "E10",
				"price": 152.9,
				"price_last_updated": "2026-04-10T10:00:00Z"
			},
			{
				"fuel_type": "DIESEL",
				"price": 1.609,
				"price_last_updated": "2026-04-10T10:00:00Z"
			}
		]
	},
	{
		"node_id": "station-2",
		"trading_name": "Beta Fuel",
		"fuel_prices": [
			{
				"fuel_type": "E10",
				"price": 149.9,
				"price_last_updated": "2026-04-10T10:00:00Z"
			}
		]
	}
]`

const testStationPageJSONStationTwoOnly = `[
	{
		"node_id": "station-2",
		"trading_name": "Beta Fuel",
		"brand_name": "Beta",
		"fuel_types": ["E10"],
		"location": {
			"address_line_1": "2 Test Road",
			"city": "Testville",
			"postcode": "TE1 2ND",
			"latitude": 53.5,
			"longitude": -2.2
		}
	}
]`

func resetGlobalMemoryStateForTest() {
	stationsMutex.Lock()
	stations = make([]Station, 0, 100000)
	stationsIndex = make(map[string]int, 100000)
	stationsMutex.Unlock()

	priceStationsMutex.Lock()
	priceStations = make([]PriceStation, 0, 100000)
	priceStationsIndex = make(map[string]int, 100000)
	priceStationsMutex.Unlock()

	stationLocationsMutex.Lock()
	stationLocations = make(map[string]LatLon, 100000)
	stationLocationsMutex.Unlock()

	stationPageCacheMu.Lock()
	stationPageCache = make(map[int]cachedStationPage, 1000)
	stationPageCacheMu.Unlock()

	pricePageCacheMu.Lock()
	pricePageCache = make(map[int]cachedPricePage, 1000)
	pricePageCacheMu.Unlock()

	fuelTypesCacheMutex.Lock()
	fuelTypesCache = nil
	fuelTypesCacheMutex.Unlock()

	enrichmentTimerMutex.Lock()
	enrichmentTimer = nil
	enrichmentNextRunAt = time.Time{}
	enrichmentTimerMutex.Unlock()

	setActiveOAuthClient(nil)

	pricesFeed.maxPagesPerCycle = defaultMaxPagesPerCycle
	stationsFeed.maxPagesPerCycle = defaultMaxPagesPerCycle
}

func withTempWorkingDir(t *testing.T) string {
	t.Helper()
	originalWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	tempDir := t.TempDir()
	if err := os.Chdir(tempDir); err != nil {
		t.Fatalf("chdir temp dir: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(originalWD)
	})
	return tempDir
}
