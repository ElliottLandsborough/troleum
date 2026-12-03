// The page cache keeps the decoded contents of every fetched page, keyed by
// page number. Pages are stored here and merged into the stores (store.go);
// enrichment (enrichment.go) later rebuilds the stores from this cache.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"
)

type cachedPageMeta struct {
	CreatedAt time.Time // when the page was fetched (or loaded from disk)
}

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

// storePageInMemory saves the raw JSON string of a page into the appropriate in-memory map for later enrichment
func storePageInMemory(pageNum int, jsonString string, requestType RequestType, nodeIDCount int) {
	if nodeIDCount == 0 {
		log.Printf("[CACHE] ERROR: No node_id occurrences in current page %d of type %s, skipping caching in memory", pageNum, requestType)
		return
	}

	cacheMeta := cachedPageMeta{CreatedAt: time.Now()}

	switch requestType {
	case RequestTypeStationsPage:
		stationList, err := decodePagePayload[Station]([]byte(jsonString), pageNum, RequestTypeStationsPage)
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
			cachedPageMeta: cacheMeta,
			Stations:       sanitizedStations,
		}
		if nodeIDCount < fullPageNodeIDCount {
			log.Printf("[CACHE] WARNING: Page %d of type %s has a low node_id count of %d", pageNum, requestType, nodeIDCount)
		}

		stationPageCacheMu.Unlock()

		mergeNewStations(sanitizedStations)
		mergeStationLocations(sanitizedStations)
	case RequestTypePricesPage:
		priceStationsList, err := decodePagePayload[PriceStation]([]byte(jsonString), pageNum, RequestTypePricesPage)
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
			cachedPageMeta: cacheMeta,
			PriceStations:  priceStationsList,
		}
		if nodeIDCount < fullPageNodeIDCount {
			log.Printf("[CACHE] WARNING: Page %d of type %s has a low node_id count of %d", pageNum, requestType, nodeIDCount)
		}
		pricePageCacheMu.Unlock()

		mergePriceStations(priceStationsList)
	}
}

// deletePagesAbove deletes every cached page numbered above
// pageNum. The caller must hold the map's mutex.
func deletePagesAbove[T any](responseCache map[int]T, requestType RequestType, pageNum int) {
	log.Printf("[CACHE] Clearing cached page data above page %d of type %s", pageNum, requestType)
	for key := range responseCache {
		if key > pageNum {
			delete(responseCache, key)
			log.Printf("[CACHE] Deleted cached page %d of type %s from memory as it's higher than current page %d of type %s", key, requestType, pageNum, requestType)
		}
	}
}

// clearCachedPagesAfterTerminalPage removes cached pages above the last valid
// page after the API confirms a terminal page (404 or empty payload).
func clearCachedPagesAfterTerminalPage(lastValidPage int, requestType RequestType) {
	if lastValidPage < 1 {
		return
	}

	switch requestType {
	case RequestTypeStationsPage:
		stationPageCacheMu.Lock()
		deletePagesAbove(stationPageCache, requestType, lastValidPage)
		stationPageCacheMu.Unlock()
	case RequestTypePricesPage:
		pricePageCacheMu.Lock()
		deletePagesAbove(pricePageCache, requestType, lastValidPage)
		pricePageCacheMu.Unlock()
	}
}

const badPayloadPreviewLength = 100 // characters of a bad payload to include in error messages

// decodePagePayload decodes a page body that is either a bare JSON array or
// wrapped as {"success": ..., "data": [...]}.
func decodePagePayload[T any](jsonData json.RawMessage, pageNum int, dataType RequestType) ([]T, error) {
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
			dataType, pageNum, err, dataLen, preview)
	}

	return result, nil
}
