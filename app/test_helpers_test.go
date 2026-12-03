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

// resetGlobalMemoryStateForTest puts every piece of package-level state a
// test can change back to how the app starts: empty stores, caches and
// retry queue, feeds with no cycle, backoff or learned page cap, and page
// files enabled.
func resetGlobalMemoryStateForTest() {
	stationsMutex.Lock()
	stations = nil
	stationsIndex = make(map[string]int)
	stationsMutex.Unlock()

	priceStationsMutex.Lock()
	priceStations = nil
	priceStationsIndex = make(map[string]int)
	priceStationsMutex.Unlock()

	stationPageCacheMu.Lock()
	stationPageCache = make(map[int]cachedStationPage)
	stationPageCacheMu.Unlock()

	pricePageCacheMu.Lock()
	pricePageCache = make(map[int]cachedPricePage)
	pricePageCacheMu.Unlock()

	retryQueue.mu.Lock()
	retryQueue.requests = nil
	retryQueue.mu.Unlock()

	fuelTypesCacheMutex.Lock()
	fuelTypesCache = nil
	fuelTypesCacheMutex.Unlock()

	enrichmentTimerMutex.Lock()
	enrichmentTimer = nil
	enrichmentNextRunAt = time.Time{}
	enrichmentTimerMutex.Unlock()

	setActiveOAuthClient(nil)

	for _, f := range allFeeds {
		f.mu.Lock()
		f.maxPagesPerCycle = defaultMaxPagesPerCycle
		f.lastCycleComplete = time.Time{}
		f.lastCycleDuration = 0
		f.backoffUntil = time.Time{}
		f.retryAfter = 0
		f.mu.Unlock()
	}

	pageFilesEnabled = true
}

// withTempWorkingDir runs the rest of the test in a new empty directory.
func withTempWorkingDir(t *testing.T) string {
	t.Helper()
	tempDir := t.TempDir()
	t.Chdir(tempDir)
	return tempDir
}

// waitFor polls cond until it is true, failing the test if that takes longer
// than a few seconds. Use it to wait for a goroutine's effect, instead of a
// fixed sleep that is either too short on a slow CI runner or wastes time.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}
