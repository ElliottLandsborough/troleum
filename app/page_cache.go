// The page cache keeps the decoded contents of every fetched page, keyed by
// page number. Pages are stored here and merged into the stores (store.go);
// enrichment (enrichment.go) later rebuilds the stores from this cache.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"sync"
	"time"
)

type cachedPageMeta struct {
	CreatedAt time.Time // when the page was fetched (or loaded from disk)
}

func (m cachedPageMeta) createdAt() time.Time { return m.CreatedAt }

type cachedStationPage struct {
	cachedPageMeta
	Stations []Station
}

type cachedPricePage struct {
	cachedPageMeta
	PriceStations []PriceStation
}

const (
	initialPageCacheCap = 64

	// Pages with fewer node_ids than this are logged as low.
	fullPageNodeIDCount = 500
)

// The decoded contents of every fetched page, keyed by page number.
var (
	stationPageCache   = make(map[int]cachedStationPage, initialPageCacheCap)
	stationPageCacheMu sync.Mutex

	pricePageCache   = make(map[int]cachedPricePage, initialPageCacheCap)
	pricePageCacheMu sync.Mutex
)

// pageWorthCaching reports whether a page has any records, and logs pages
// that look short.
func pageWorthCaching(pageNum int, feedName string, nodeIDCount int) bool {
	if nodeIDCount == 0 {
		log.Printf("[CACHE] ERROR: No node_id occurrences in %s page %d, skipping caching in memory", feedName, pageNum)
		return false
	}
	if nodeIDCount < fullPageNodeIDCount {
		log.Printf("[CACHE] WARNING: %s page %d has a low node_id count of %d", feedName, pageNum, nodeIDCount)
	}
	return true
}

// storeStationPage decodes a stations page, caches it, and merges its
// stations into the store.
func storeStationPage(pageNum int, jsonString string, nodeIDCount int) {
	if !pageWorthCaching(pageNum, "stations", nodeIDCount) {
		return
	}

	stationList, err := decodePagePayload[Station]([]byte(jsonString), pageNum, "stations")
	if err != nil {
		log.Printf("[ENRICH] Error processing cached station data for page %d: %v", pageNum, err)
		return
	}

	sanitizedStations, fixedCoordsCount, droppedCoordsCount := sanitizeStationCoordinates(stationList)
	if fixedCoordsCount > 0 || droppedCoordsCount > 0 {
		log.Printf("[ENRICH] Page %d station coordinate normalization: fixed=%d dropped=%d", pageNum, fixedCoordsCount, droppedCoordsCount)
	}

	stationPageCacheMu.Lock()
	stationPageCache[pageNum] = cachedStationPage{
		cachedPageMeta: cachedPageMeta{CreatedAt: time.Now()},
		Stations:       sanitizedStations,
	}
	stationPageCacheMu.Unlock()

	mergeStations(sanitizedStations)
}

// storePricePage decodes a prices page, caches it, and merges its prices
// into the store.
func storePricePage(pageNum int, jsonString string, nodeIDCount int) {
	if !pageWorthCaching(pageNum, "prices", nodeIDCount) {
		return
	}

	priceStationsList, err := decodePagePayload[PriceStation]([]byte(jsonString), pageNum, "prices")
	if err != nil {
		log.Printf("[ENRICH] Error processing cached price data for page %d: %v", pageNum, err)
		return
	}

	// Some upstream records occasionally arrive in pounds (e.g. 1.55)
	// while most are in pence (e.g. 155.0). Normalize before merging.
	normalizedCount := normalizePriceStationsFuelPrices(priceStationsList)
	if normalizedCount > 0 {
		log.Printf("[ENRICH] Page %d: normalized %d price value(s) before merge", pageNum, normalizedCount)
	}

	pricePageCacheMu.Lock()
	pricePageCache[pageNum] = cachedPricePage{
		cachedPageMeta: cachedPageMeta{CreatedAt: time.Now()},
		PriceStations:  priceStationsList,
	}
	pricePageCacheMu.Unlock()

	mergePriceStations(priceStationsList)
}

// deletePagesAbove deletes every cached page numbered above pageNum after
// the API confirms pageNum is the last page.
func deletePagesAbove[T any](mu *sync.Mutex, cache map[int]T, feedName string, pageNum int) {
	if pageNum < 1 {
		return
	}

	mu.Lock()
	defer mu.Unlock()

	log.Printf("[CACHE] Clearing cached %s pages above page %d", feedName, pageNum)
	for key := range cache {
		if key > pageNum {
			delete(cache, key)
			log.Printf("[CACHE] Deleted cached %s page %d from memory as it's above the last page %d", feedName, key, pageNum)
		}
	}
}

func clearStationPagesAbove(lastValidPage int) {
	deletePagesAbove(&stationPageCacheMu, stationPageCache, "stations", lastValidPage)
	deletePageFilesAbove("stations", lastValidPage)
}

func clearPricePagesAbove(lastValidPage int) {
	deletePagesAbove(&pricePageCacheMu, pricePageCache, "prices", lastValidPage)
	deletePageFilesAbove("prices", lastValidPage)
}

// snapshotPages copies a page cache's pages while holding its lock, oldest
// first (then by page number). Merging them in this order means that if a
// station appears on more than one page, the most recently fetched copy wins.
func snapshotPages[T interface{ createdAt() time.Time }](mu *sync.Mutex, cache map[int]T) []T {
	mu.Lock()
	pageNums := make([]int, 0, len(cache))
	for pageNum := range cache {
		pageNums = append(pageNums, pageNum)
	}
	slices.SortFunc(pageNums, func(a, b int) int {
		if c := cache[a].createdAt().Compare(cache[b].createdAt()); c != 0 {
			return c
		}
		return a - b
	})
	pages := make([]T, 0, len(pageNums))
	for _, pageNum := range pageNums {
		pages = append(pages, cache[pageNum])
	}
	mu.Unlock()
	return pages
}

const badPayloadPreviewLength = 100 // characters of a bad payload to include in error messages

// decodePagePayload decodes a page body that is either a bare JSON array or
// wrapped as {"success": ..., "data": [...]}.
func decodePagePayload[T any](jsonData json.RawMessage, pageNum int, feedName string) ([]T, error) {
	if len(jsonData) == 0 {
		return nil, fmt.Errorf("no data found for page %d", pageNum)
	}

	var result []T

	// First try to unmarshal as wrapped response (with "success" and "data" fields)
	var wrappedResponse map[string]any
	err := json.Unmarshal(jsonData, &wrappedResponse)
	if err == nil {
		if dataArray, ok := wrappedResponse["data"]; ok {
			// Re-marshal the data array and unmarshal into our result
			dataJSON, err := json.Marshal(dataArray)
			if err == nil {
				err = json.Unmarshal(dataJSON, &result)
				if err == nil {
					return result, nil
				}
			}
		}
	}

	// If wrapped response fails, try to unmarshal as direct array
	err = json.Unmarshal(jsonData, &result)
	if err != nil {
		preview := string(jsonData)
		dataLen := len(preview)
		if dataLen > badPayloadPreviewLength {
			preview = preview[:badPayloadPreviewLength] + "..."
		}
		return nil, fmt.Errorf("error unmarshalling %s data for page %d: %v (data length: %d, preview: %s)",
			feedName, pageNum, err, dataLen, preview)
	}

	return result, nil
}
