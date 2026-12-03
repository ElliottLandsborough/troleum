// The page cache keeps the decoded contents of every fetched page, keyed by
// page number. Pages are stored here and merged into the stores (store.go);
// enrichment (enrichment.go) later rebuilds the stores from this cache.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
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
// stations into the store. It reports false if the page was empty or did not
// decode, in which case nothing was stored.
func storeStationPage(pageNum int, jsonString string, nodeIDCount int) bool {
	if !pageWorthCaching(pageNum, "stations", nodeIDCount) {
		return false
	}

	stationList, err := decodePagePayload[Station]([]byte(jsonString), pageNum, "stations")
	if err != nil {
		log.Printf("[ENRICH] Error processing cached station data for page %d: %v", pageNum, err)
		return false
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
	return true
}

// storePricePage decodes a prices page, caches it, and merges its prices
// into the store. It reports false if the page was empty or did not decode,
// in which case nothing was stored.
func storePricePage(pageNum int, jsonString string, nodeIDCount int) bool {
	if !pageWorthCaching(pageNum, "prices", nodeIDCount) {
		return false
	}

	priceStationsList, err := decodePagePayload[PriceStation]([]byte(jsonString), pageNum, "prices")
	if err != nil {
		log.Printf("[ENRICH] Error processing cached price data for page %d: %v", pageNum, err)
		return false
	}

	// Some upstream prices arrive in pounds (1.55) or tenths of a penny
	// (1549) instead of pence (155.0), and a few are not believable at all.
	if converted, dropped := normalizePriceStationsFuelPrices(priceStationsList); converted > 0 || dropped > 0 {
		log.Printf("[ENRICH] Page %d: converted %d and dropped %d price value(s) before merge", pageNum, converted, dropped)
	}

	pricePageCacheMu.Lock()
	pricePageCache[pageNum] = cachedPricePage{
		cachedPageMeta: cachedPageMeta{CreatedAt: time.Now()},
		PriceStations:  priceStationsList,
	}
	pricePageCacheMu.Unlock()

	mergePriceStations(priceStationsList)
	return true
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

// pageRecord is a record type a page decodes into (Station, PriceStation).
type pageRecord interface {
	Station | PriceStation
	nodeID() string
}

func (s Station) nodeID() string      { return s.NodeID }
func (p PriceStation) nodeID() string { return p.NodeID }

// decodePagePayload decodes a page body that is either a bare JSON array or
// wrapped as {"success": ..., "data": [...]}.
//
// Records are decoded one at a time, so one malformed record (say a blank
// latitude, or a price sent as a string) drops only that record, not the
// whole page. Records without a node_id are dropped too. A page with no
// usable records at all is an error, so it can never replace a good copy.
func decodePagePayload[T pageRecord](jsonData json.RawMessage, pageNum int, feedName string) ([]T, error) {
	rawRecords, err := splitPageRecords(jsonData)
	if err != nil {
		preview := string(jsonData)
		dataLen := len(preview)
		if dataLen > badPayloadPreviewLength {
			preview = strings.ToValidUTF8(preview[:badPayloadPreviewLength], "") + "..."
		}
		return nil, fmt.Errorf("error unmarshalling %s data for page %d: %v (data length: %d, preview: %s)",
			feedName, pageNum, err, dataLen, preview)
	}

	records := make([]T, 0, len(rawRecords))
	skipped := 0
	var firstSkipReason error
	for i, raw := range rawRecords {
		var record T
		err := json.Unmarshal(raw, &record)
		if err == nil && record.nodeID() == "" {
			err = errors.New("no node_id")
		}
		if err != nil {
			if firstSkipReason == nil {
				firstSkipReason = fmt.Errorf("record %d: %w", i, err)
			}
			skipped++
			continue
		}
		records = append(records, record)
	}

	if skipped > 0 {
		log.Printf("[ENRICH] Skipped %d of %d %s record(s) on page %d that did not decode (first: %v)",
			skipped, len(rawRecords), feedName, pageNum, firstSkipReason)
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("no usable %s records on page %d (%d record(s), %d skipped)", feedName, pageNum, len(rawRecords), skipped)
	}
	return records, nil
}

// splitPageRecords returns the raw JSON of each record in a page body.
func splitPageRecords(jsonData []byte) ([]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(jsonData)
	if len(trimmed) == 0 {
		return nil, errors.New("empty body")
	}

	var records []json.RawMessage
	if trimmed[0] == '{' {
		var wrapped struct {
			Data []json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(trimmed, &wrapped); err != nil {
			return nil, err
		}
		records = wrapped.Data
	} else if err := json.Unmarshal(trimmed, &records); err != nil {
		return nil, err
	}
	return records, nil
}
