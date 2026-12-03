package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestResetEnrichmentTimerLocked(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	resetEnrichmentTimerLocked(10 * time.Millisecond)

	enrichmentTimerMutex.Lock()
	enrichmentTimer = time.NewTimer(time.Hour)
	enrichmentTimerMutex.Unlock()

	resetEnrichmentTimerLocked(10 * time.Millisecond)

	enrichmentTimerMutex.Lock()
	timer := enrichmentTimer
	enrichmentTimerMutex.Unlock()

	if timer == nil {
		t.Fatal("expected enrichment timer to be initialized")
	}

	select {
	case <-timer.C:
	case <-time.After(250 * time.Millisecond):
		t.Fatal("expected reset timer to fire quickly")
	}
}

func TestRunEnrichmentHandlesNilTimer(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	runEnrichment()

	enrichmentTimerMutex.Lock()
	defer enrichmentTimerMutex.Unlock()
	if enrichmentTimer != nil {
		t.Fatal("expected enrichment timer to remain nil")
	}
}

func TestRunEnrichmentKeepsTimer(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	enrichmentTimerMutex.Lock()
	enrichmentTimer = time.NewTimer(time.Hour)
	enrichmentTimerMutex.Unlock()

	runEnrichment()

	enrichmentTimerMutex.Lock()
	defer enrichmentTimerMutex.Unlock()
	if enrichmentTimer == nil {
		t.Fatal("expected enrichment timer to remain initialized")
	}
}

func TestInitEnrichmentTimerCreatesTimerAndStopsOnCancel(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	ctx, cancel := context.WithCancel(context.Background())
	initEnrichmentTimer(ctx)

	enrichmentTimerMutex.Lock()
	hasTimer := enrichmentTimer != nil
	enrichmentTimerMutex.Unlock()
	if !hasTimer {
		t.Fatal("expected enrichment timer to be initialized")
	}

	cancel()

	// On cancel the worker stops the timer and clears the next run time.
	waitFor(t, "the enrichment worker to stop", func() bool {
		_, nextRunAt := getEnrichmentTimerSnapshot()
		return nextRunAt.IsZero()
	})
}

func TestRemoveMissingStationsUsesStationCache(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	storeStationPage(1, testStationPageJSON, strings.Count(testStationPageJSON, "node_id"))
	storePricePage(1, testPricePageJSON, strings.Count(testPricePageJSON, "node_id"))

	storeStationPage(1, testStationPageJSONStationTwoOnly, strings.Count(testStationPageJSONStationTwoOnly, "node_id"))
	removeMissingStations()

	stationsMutex.Lock()
	defer stationsMutex.Unlock()

	if len(stations) != 1 {
		t.Fatalf("expected 1 active station after cleanup, got %d", len(stations))
	}
	if stations[0].NodeID != "station-2" {
		t.Fatalf("expected remaining station to be station-2, got %s", stations[0].NodeID)
	}
	if _, exists := stationsIndex["station-1"]; exists {
		t.Fatalf("expected station-1 to be removed from stationsIndex")
	}
}

func TestReloadFromCachedPages(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	stationsMutex.Lock()
	stations = []Station{{NodeID: "stale"}}
	stationsIndex = map[string]int{"stale": 0}
	stationsMutex.Unlock()

	storeStationPage(1, testStationPageJSON, strings.Count(testStationPageJSON, "node_id"))
	storePricePage(1, testPricePageJSON, strings.Count(testPricePageJSON, "node_id"))

	reloadFromCachedPages()

	stationsMutex.Lock()
	_, staleExists := stationsIndex["stale"]
	stationCount := len(stations)
	stationsMutex.Unlock()
	if staleExists {
		t.Fatal("expected stale station to be removed during full cached load")
	}
	if stationCount != 2 {
		t.Fatalf("expected 2 stations after reload, got %d", stationCount)
	}

	priceStationsMutex.Lock()
	priceCount := len(priceStations)
	priceStationsMutex.Unlock()
	if priceCount != 2 {
		t.Fatalf("expected 2 price stations after reload, got %d", priceCount)
	}
}

// When a station is on two cached pages, enrichment must apply the most
// recently fetched copy last, whatever the page numbers.
func TestReloadFromCachedPagesAppliesNewestPageLast(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	now := time.Now()
	stationPageCacheMu.Lock()
	stationPageCache[1] = cachedStationPage{cachedPageMeta{now.Add(-time.Hour)}, []Station{{NodeID: "s1"}}}
	stationPageCacheMu.Unlock()

	pricePageCacheMu.Lock()
	for page := 1; page <= 20; page++ {
		// Page 7 is the newest copy; every other page is an older one.
		price, created := 140.0, now.Add(-time.Duration(page)*time.Hour)
		if page == 7 {
			price, created = 150.0, now
		}
		pricePageCache[page] = cachedPricePage{cachedPageMeta{created}, []PriceStation{
			{NodeID: "s1", FuelPrices: []FuelPrice{{FuelType: "E10", Price: price}}},
		}}
	}
	pricePageCacheMu.Unlock()

	for range 5 { // map order is random: repeat to catch an unsorted merge
		reloadFromCachedPages()
		priceStationsMutex.Lock()
		got := priceStations[priceStationsIndex["s1"]].FuelPrices[0].Price
		priceStationsMutex.Unlock()
		if got != 150.0 {
			t.Fatalf("expected the newest page's price 150.0, got %v", got)
		}
	}
}
