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

// resetEnrichmentTimerLocked restarts the enrichment timer to fire after d.
// enrichmentTimerMutex must be held.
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

// initEnrichmentTimer starts the timer that runs runEnrichment every
// enrichmentInterval, until ctx is canceled.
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

// runEnrichment rebuilds the stores from the page cache and restarts the
// timer, so the next run is a full enrichmentInterval after this one.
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

// reloadFromCachedPages rebuilds the stores from the in-memory page cache:
// it drops stations no longer on any cached page, then re-merges every page.
func reloadFromCachedPages() {
	removeMissingStations()

	log.Println("[ENRICH] Loading data from ALL in-memory cached responses for enrichment")

	pricePages := snapshotPages(&pricePageCacheMu, pricePageCache)
	log.Printf("[ENRICH] Found %d cached price pages in memory", len(pricePages))
	for _, page := range pricePages {
		mergePriceStations(page.PriceStations)
	}

	stationPages := snapshotPages(&stationPageCacheMu, stationPageCache)
	log.Printf("[ENRICH] Found %d cached station pages in memory", len(stationPages))
	for _, page := range stationPages {
		mergeStations(page.Stations)
	}
}

func removeMissingStations() {
	log.Printf("[CLEANUP] Collecting node IDs from cached station pages to identify which stations are still active")

	nodeIDs := make([]string, 0)
	for _, page := range snapshotPages(&stationPageCacheMu, stationPageCache) {
		for _, station := range page.Stations {
			nodeIDs = append(nodeIDs, station.NodeID)
		}
	}

	removeMissingNodeIDs(nodeIDs)
}
