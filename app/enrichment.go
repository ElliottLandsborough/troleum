// Enrichment runs every hour: it drops stations that no longer appear in any
// cached station page, then re-merges every cached page into the stores.
package main

import (
	"context"
	"log"
	"sync"
	"time"
)

// enrichmentInterval is the time between automatic enrichments.
const enrichmentInterval = 60 * time.Minute

var (
	enrichmentTimer      *time.Timer
	enrichmentNextRunAt  time.Time
	enrichmentTimerMutex sync.Mutex
)

// Reset the enrichment timer with a new duration, ensuring thread safety
func resetEnrichmentTimerLocked(d time.Duration) {
	if enrichmentTimer == nil {
		enrichmentNextRunAt = time.Time{}
		return
	}
	if !enrichmentTimer.Stop() {
		select {
		case <-enrichmentTimer.C:
		default:
		}
	}
	enrichmentTimer.Reset(d)
	enrichmentNextRunAt = time.Now().Add(d)
}

func getEnrichmentTimerSnapshot() (bool, time.Time) {
	enrichmentTimerMutex.Lock()
	defer enrichmentTimerMutex.Unlock()

	if enrichmentTimer == nil {
		return false, time.Time{}
	}

	return true, enrichmentNextRunAt
}

// InitEnrichmentTimer initializes the enrichment timer that triggers loading data from cached responses
func initEnrichmentTimer(ctx context.Context) {
	enrichmentTimer = time.NewTimer(enrichmentInterval)
	enrichmentNextRunAt = time.Now().Add(enrichmentInterval)

	go func() {
		for {
			select {
			case <-enrichmentTimer.C:
				runEnrichment()
			case <-ctx.Done():
				enrichmentTimerMutex.Lock()
				if enrichmentTimer != nil {
					enrichmentTimer.Stop()
				}
				enrichmentNextRunAt = time.Time{}
				enrichmentTimerMutex.Unlock()
				log.Println("[ENRICH] Enrichment worker stopped")
				return
			}
		}
	}()
}

// Call this manually OR let the timer call it automatically
func runEnrichment() {
	enrichmentTimerMutex.Lock()
	defer enrichmentTimerMutex.Unlock()

	if enrichmentTimer == nil {
		log.Println("[ENRICH] WARNING: Timer not initialized yet, skipping")
		return
	}
	reloadFromCachedPages()
	// Next enrichment runs one enrichmentInterval after the last run finishes,
	// regardless of if you manually execute it or if the timer executes it.
	resetEnrichmentTimerLocked(enrichmentInterval)
}

func reloadFromCachedPage(pageNum int, requestType RequestType) {
	switch requestType {
	case RequestTypeStationsPage:
		var cache cachedStationPage
		var exists bool
		stationPageCacheMu.Lock()
		cache, exists = stationPageCache[pageNum]
		stationPageCacheMu.Unlock()

		if !exists {
			log.Printf("[ENRICH] No cached data found in memory for page %d of type %s", pageNum, requestType)
			return
		}

		log.Printf("[ENRICH] Loading data from cached response for page %d of type %s", pageNum, requestType)
		mergeNewStations(cache.Stations)
		mergeStationLocations(cache.Stations)
	case RequestTypePricesPage:
		var cache cachedPricePage
		var exists bool
		pricePageCacheMu.Lock()
		cache, exists = pricePageCache[pageNum]
		pricePageCacheMu.Unlock()

		if !exists {
			log.Printf("[ENRICH] No cached data found in memory for page %d of type %s", pageNum, requestType)
			return
		}

		log.Printf("[ENRICH] Loading data from cached response for page %d of type %s", pageNum, requestType)
		mergePriceStations(cache.PriceStations)
	default:
		log.Printf("[ENRICH] Invalid request type %s for loading cached page data", requestType)
		return
	}
}

// LoadDataFromCachedResponses processes the JSON data stored in the in-memory maps and merges it into the global stations and priceStations slices and indexes for enrichment
func reloadFromCachedPages() {
	removeMissingStations()

	log.Println("[ENRICH] Loading data from ALL in-memory cached responses for enrichment")

	// Collect price page numbers while locked to avoid race condition
	pricePageCacheMu.Lock()
	pricePageNums := make([]int, 0, len(pricePageCache))
	for pageNum := range pricePageCache {
		pricePageNums = append(pricePageNums, pageNum)
	}
	log.Printf("[ENRICH] Found %d cached price pages in memory", len(pricePageNums))
	pricePageCacheMu.Unlock()

	// Load price data from in-memory cache
	for _, pageNum := range pricePageNums {
		reloadFromCachedPage(pageNum, RequestTypePricesPage)
	}

	// Collect station page numbers while locked to avoid race condition
	stationPageCacheMu.Lock()
	stationPageNums := make([]int, 0, len(stationPageCache))
	for pageNum := range stationPageCache {
		stationPageNums = append(stationPageNums, pageNum)
	}
	log.Printf("[ENRICH] Found %d cached station pages in memory", len(stationPageNums))
	stationPageCacheMu.Unlock()

	// Load station data from in-memory cache
	for _, pageNum := range stationPageNums {
		reloadFromCachedPage(pageNum, RequestTypeStationsPage)
	}
}

func removeMissingStations() {
	nodeIDs := make([]string, 0)

	log.Printf("[CLEANUP] Collecting node IDs from cached station pages to identify which stations are still active")

	// Snapshot the station pages while locked to avoid race conditions.
	stationPageCacheMu.Lock()
	stationPagesCopy := make(map[int]cachedStationPage, len(stationPageCache))
	for pageNum, cache := range stationPageCache {
		stationPagesCopy[pageNum] = cache
	}
	stationPageCacheMu.Unlock()

	// Process snapshot outside the lock
	for _, cache := range stationPagesCopy {
		for _, station := range cache.Stations {
			nodeIDs = append(nodeIDs, station.NodeID)
		}
	}

	removeMissingNodeIDs(nodeIDs)
}
