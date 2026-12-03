// GET /api/stats: cache freshness, store sizes, gov API usage and timers.
package main

import (
	"fmt"
	"net/http"
	goruntime "runtime"
	"sort"
	"sync"
	"time"
)

const (
	// Two missed stations cycles (stationsCycleCooldown).
	statsWarnOldestStationsMemoryCacheAge = 6 * time.Hour
	statsWarnOldestPricesMemoryCacheAge   = 15 * time.Minute
	// A price the station has not updated for this long may be out of date
	// (the frontend flags it too).
	stalePriceAge                     = 30 * 24 * time.Hour
	statsWarn403RatioPercent          = 20.0
	statsWarn4xxRatioPercent          = 40.0
	statsWarnNetworkErrorRatioPercent = 10.0
)

type statsResponse struct {
	Code int       `json:"code"`
	Data statsData `json:"data"`
}

type statsData struct {
	GeneratedAt string      `json:"generated_at"`
	Health      healthInfo  `json:"health"`
	Memory      memoryInfo  `json:"memory"`
	GovAPI      govAPIInfo  `json:"gov_api"`
	Timers      timersInfo  `json:"timers"`
	Runtime     runtimeInfo `json:"runtime"`
}

type healthInfo struct {
	Status  string   `json:"status"`
	Reasons []string `json:"reasons,omitempty"`
}

type memoryInfo struct {
	StationsCount                     int    `json:"stations_count"`
	ClosedStationsCount               int    `json:"closed_stations_count"`
	OpenStationsWithoutPricesCount    int    `json:"open_stations_without_prices_count"`
	PriceStationsCount                int    `json:"price_stations_count"`
	StationPriceEntriesCount          int    `json:"station_price_entries_count"`
	StalePriceEntriesCount            int    `json:"stale_price_entries_count"` // not updated by the station for 30 days
	StationLocationsCount             int    `json:"station_locations_count"`
	FuelTypesCachedCount              int    `json:"fuel_types_cached_count"`
	CachedStationPagesCount           int    `json:"cached_station_pages_count"`
	CachedPricePagesCount             int    `json:"cached_price_pages_count"`
	OldestCachedStationPageAgeSeconds int64  `json:"oldest_cached_station_page_age_seconds"`
	OldestCachedStationPageAgeHuman   string `json:"oldest_cached_station_page_age_human"`
	OldestCachedPricePageAgeSeconds   int64  `json:"oldest_cached_price_page_age_seconds"`
	OldestCachedPricePageAgeHuman     string `json:"oldest_cached_price_page_age_human"`
	OldestCachedPageAgeSeconds        int64  `json:"oldest_cached_page_age_seconds"`
	OldestCachedPageAgeHuman          string `json:"oldest_cached_page_age_human"`
}

type govAPIInfo struct {
	StatsAvailable       bool    `json:"stats_available"`
	StatsSince           string  `json:"stats_since,omitempty"`
	TotalRequests        int     `json:"total_requests"`
	Requests2xx          int     `json:"requests_2xx"`
	Requests4xx          int     `json:"requests_4xx"`
	Requests5xx          int     `json:"requests_5xx"`
	Requests401          int     `json:"requests_401"`
	Requests403          int     `json:"requests_403"`
	NetworkErrors        int     `json:"network_errors"`
	InFlightRequests     int     `json:"in_flight_requests"`
	PeakInFlightRequests int     `json:"peak_in_flight_requests"`
	AvgRequestsPerMinute float64 `json:"avg_requests_per_minute"`
	RateLimitPerMinute   float64 `json:"rate_limit_per_minute"`
	PercentOfRateLimit   float64 `json:"percent_of_rate_limit"`
}

type timersInfo struct {
	Enrichment            scheduledTimerInfo `json:"enrichment"`
	PricesCycleCooldown   cooldownInfo       `json:"prices_cycle_cooldown"`
	StationsCycleCooldown cooldownInfo       `json:"stations_cycle_cooldown"`
}

type scheduledTimerInfo struct {
	IsScheduled         bool   `json:"is_scheduled"`
	NextRunAt           string `json:"next_run_at,omitempty"`
	SecondsUntilNextRun int64  `json:"seconds_until_next_run"`
	HumanUntilNextRun   string `json:"human_until_next_run"`
}

type cooldownInfo struct {
	LastCompletedAt             string `json:"last_completed_at,omitempty"`
	LastCycleDurationSeconds    int64  `json:"last_cycle_duration_seconds"`
	LastCycleDurationHuman      string `json:"last_cycle_duration_human,omitempty"`
	CooldownDurationSeconds     int64  `json:"cooldown_duration_seconds"`
	InCooldown                  bool   `json:"in_cooldown"`
	NextEligibleRunAt           string `json:"next_eligible_run_at,omitempty"`
	SecondsUntilNextEligibleRun int64  `json:"seconds_until_next_eligible_run"`
	HumanUntilNextEligibleRun   string `json:"human_until_next_eligible_run"`
}

type runtimeInfo struct {
	RetryQueueLength            int    `json:"retry_queue_length"`
	PricesMaxPagesPerCycleCap   int    `json:"prices_max_pages_per_cycle_cap"`
	StationsMaxPagesPerCycleCap int    `json:"stations_max_pages_per_cycle_cap"`
	ProcessStartedAt            string `json:"process_started_at"`
	ProcessUptimeSeconds        int64  `json:"process_uptime_seconds"`
	ProcessUptimeHuman          string `json:"process_uptime_human"`
	RAMSysBytes                 uint64 `json:"ram_sys_bytes"`
	RAMSysHuman                 string `json:"ram_sys_human"`
	RAMHeapAllocBytes           uint64 `json:"ram_heap_alloc_bytes"`
	RAMHeapAllocHuman           string `json:"ram_heap_alloc_human"`
	RAMNextGCBytes              uint64 `json:"ram_next_gc_bytes"`
	RAMNextGCHuman              string `json:"ram_next_gc_human"`
	RAMGCCycles                 uint32 `json:"ram_gc_cycles"`
	RAMGCCyclesHuman            string `json:"ram_gc_cycles_human"`
}

var runtimeStatsProcessStartedAt = time.Now()

func statsAPIHandler(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	memory := collectMemoryStats(now)
	gov := collectGovAPIStats(now)
	timers := collectTimerStats(now)
	runtime := collectRuntimeStats(now)
	health := evaluateStatsHealth(memory, gov)

	response := statsResponse{
		Code: http.StatusOK,
		Data: statsData{
			GeneratedAt: now.UTC().Format(time.RFC3339),
			Health:      health,
			Memory:      memory,
			GovAPI:      gov,
			Timers:      timers,
			Runtime:     runtime,
		},
	}

	if err := writeJSON(w, response); err != nil {
		http.Error(w, "Failed to encode stats response", http.StatusInternalServerError)
		return
	}
}

func collectMemoryStats(now time.Time) memoryInfo {
	stationsMutex.Lock()
	stationsCount := len(stations)
	openNodeIDs := make([]string, 0, stationsCount)
	for i := range stations {
		if !stations[i].isClosed() {
			openNodeIDs = append(openNodeIDs, stations[i].NodeID)
		}
	}
	stationsMutex.Unlock()

	priceStationsMutex.Lock()
	priceStationsCount := len(priceStations)
	priceEntryCount := 0
	stalePriceCount := 0
	staleBefore := FeedTime(now.Add(-stalePriceAge).Unix())
	for _, station := range priceStations {
		priceEntryCount += len(station.FuelPrices)
		for _, price := range station.FuelPrices {
			if price.PriceLastUpdated != 0 && price.PriceLastUpdated < staleBefore {
				stalePriceCount++
			}
		}
	}
	// Open stations the map shows without a single price.
	openWithoutPrices := 0
	for _, nodeID := range openNodeIDs {
		if idx, ok := priceStationsIndex[nodeID]; !ok || len(priceStations[idx].FuelPrices) == 0 {
			openWithoutPrices++
		}
	}
	priceStationsMutex.Unlock()

	fuelTypesCacheMutex.Lock()
	fuelTypesCount := len(fuelTypesCache)
	fuelTypesCacheMutex.Unlock()

	cachedStationPagesCount, oldestStationCachedAt := pageCacheSizeAndOldest(&stationPageCacheMu, stationPageCache)
	cachedPricePagesCount, oldestPriceCachedAt := pageCacheSizeAndOldest(&pricePageCacheMu, pricePageCache)

	oldestStationCachedAge := ageSince(oldestStationCachedAt, now)
	oldestPriceCachedAge := ageSince(oldestPriceCachedAt, now)
	// The oldest page of either feed; an empty cache has no age (0).
	oldestCachedAge := max(oldestStationCachedAge, oldestPriceCachedAge)

	return memoryInfo{
		StationsCount:                     stationsCount,
		ClosedStationsCount:               stationsCount - len(openNodeIDs),
		OpenStationsWithoutPricesCount:    openWithoutPrices,
		PriceStationsCount:                priceStationsCount,
		StationPriceEntriesCount:          priceEntryCount,
		StalePriceEntriesCount:            stalePriceCount,
		StationLocationsCount:             stationsCount, // every station has a location; kept for /api/stats compatibility
		FuelTypesCachedCount:              fuelTypesCount,
		CachedStationPagesCount:           cachedStationPagesCount,
		CachedPricePagesCount:             cachedPricePagesCount,
		OldestCachedStationPageAgeSeconds: int64(oldestStationCachedAge.Seconds()),
		OldestCachedStationPageAgeHuman:   oldestStationCachedAge.Round(time.Second).String(),
		OldestCachedPricePageAgeSeconds:   int64(oldestPriceCachedAge.Seconds()),
		OldestCachedPricePageAgeHuman:     oldestPriceCachedAge.Round(time.Second).String(),
		OldestCachedPageAgeSeconds:        int64(oldestCachedAge.Seconds()),
		OldestCachedPageAgeHuman:          oldestCachedAge.Round(time.Second).String(),
	}
}

// pageCacheSizeAndOldest returns how many pages a page cache holds and when
// the oldest of them was cached (zero if the cache is empty).
func pageCacheSizeAndOldest[T interface{ createdAt() time.Time }](mu *sync.Mutex, cache map[int]T) (int, time.Time) {
	mu.Lock()
	defer mu.Unlock()

	var oldest time.Time
	for _, page := range cache {
		if createdAt := page.createdAt(); oldest.IsZero() || createdAt.Before(oldest) {
			oldest = createdAt
		}
	}
	return len(cache), oldest
}

// ageSince is how long ago t was, or 0 if t is zero or in the future.
func ageSince(t, now time.Time) time.Duration {
	if t.IsZero() {
		return 0
	}
	return max(now.Sub(t), 0)
}

func collectGovAPIStats(now time.Time) govAPIInfo {
	snapshot, ok := getGovAPIStatsSnapshot()
	if !ok {
		return govAPIInfo{StatsAvailable: false}
	}

	lifetime := now.Sub(snapshot.StartedAt)
	avgRPM := 0.0
	if lifetime > 0 {
		avgRPM = float64(snapshot.TotalRequests) / lifetime.Minutes()
	}

	percent := (avgRPM / govAPIRateLimitPerMinute) * 100.0
	if percent < 0 {
		percent = 0
	}

	return govAPIInfo{
		StatsAvailable:       true,
		StatsSince:           snapshot.StartedAt.UTC().Format(time.RFC3339),
		TotalRequests:        snapshot.TotalRequests,
		Requests2xx:          snapshot.Status2xx,
		Requests4xx:          snapshot.Status4xx,
		Requests5xx:          snapshot.Status5xx,
		Requests401:          snapshot.Status401,
		Requests403:          snapshot.Status403,
		NetworkErrors:        snapshot.NetworkErrors,
		InFlightRequests:     snapshot.InFlight,
		PeakInFlightRequests: snapshot.PeakInFlight,
		AvgRequestsPerMinute: avgRPM,
		RateLimitPerMinute:   govAPIRateLimitPerMinute,
		PercentOfRateLimit:   percent,
	}
}

func collectTimerStats(now time.Time) timersInfo {
	enrichmentScheduled, enrichmentNext := getEnrichmentTimerSnapshot()

	return timersInfo{
		Enrichment:            buildScheduledTimerInfo(enrichmentScheduled, enrichmentNext, now),
		PricesCycleCooldown:   buildFeedCooldownInfo(pricesFeed, now),
		StationsCycleCooldown: buildFeedCooldownInfo(stationsFeed, now),
	}
}

func buildScheduledTimerInfo(isScheduled bool, nextRunAt time.Time, now time.Time) scheduledTimerInfo {
	if !isScheduled || nextRunAt.IsZero() {
		return scheduledTimerInfo{IsScheduled: false}
	}

	remaining := nextRunAt.Sub(now)
	if remaining < 0 {
		remaining = 0
	}

	return scheduledTimerInfo{
		IsScheduled:         true,
		NextRunAt:           nextRunAt.UTC().Format(time.RFC3339),
		SecondsUntilNextRun: int64(remaining.Seconds()),
		HumanUntilNextRun:   remaining.Round(time.Second).String(),
	}
}

func buildFeedCooldownInfo(f *feed, now time.Time) cooldownInfo {
	completedAt, duration := f.lastCycle()
	info := buildCooldownInfo(completedAt, f.cycleCooldown, now)
	if !completedAt.IsZero() {
		info.LastCycleDurationSeconds = int64(duration.Seconds())
		info.LastCycleDurationHuman = duration.Round(time.Second).String()
	}
	return info
}

func buildCooldownInfo(lastCompletedAt time.Time, cooldown time.Duration, now time.Time) cooldownInfo {
	if lastCompletedAt.IsZero() {
		return cooldownInfo{CooldownDurationSeconds: int64(cooldown.Seconds())}
	}

	nextEligible := lastCompletedAt.Add(cooldown)
	remaining := nextEligible.Sub(now)
	inCooldown := remaining > 0
	if remaining < 0 {
		remaining = 0
	}

	return cooldownInfo{
		LastCompletedAt:             lastCompletedAt.UTC().Format(time.RFC3339),
		CooldownDurationSeconds:     int64(cooldown.Seconds()),
		InCooldown:                  inCooldown,
		NextEligibleRunAt:           nextEligible.UTC().Format(time.RFC3339),
		SecondsUntilNextEligibleRun: int64(remaining.Seconds()),
		HumanUntilNextEligibleRun:   remaining.Round(time.Second).String(),
	}
}

func collectRuntimeStats(now time.Time) runtimeInfo {
	uptime := now.Sub(runtimeStatsProcessStartedAt)
	if uptime < 0 {
		uptime = 0
	}

	var memStats goruntime.MemStats
	goruntime.ReadMemStats(&memStats)

	return runtimeInfo{
		RetryQueueLength:            retryQueue.size(),
		PricesMaxPagesPerCycleCap:   pricesFeed.maxPages(),
		StationsMaxPagesPerCycleCap: stationsFeed.maxPages(),
		ProcessStartedAt:            runtimeStatsProcessStartedAt.UTC().Format(time.RFC3339),
		ProcessUptimeSeconds:        int64(uptime.Seconds()),
		ProcessUptimeHuman:          uptime.Round(time.Second).String(),
		RAMSysBytes:                 memStats.Sys,
		RAMSysHuman:                 formatBytesHuman(memStats.Sys),
		RAMHeapAllocBytes:           memStats.HeapAlloc,
		RAMHeapAllocHuman:           formatBytesHuman(memStats.HeapAlloc),
		RAMNextGCBytes:              memStats.NextGC,
		RAMNextGCHuman:              formatBytesHuman(memStats.NextGC),
		RAMGCCycles:                 memStats.NumGC,
		RAMGCCyclesHuman:            formatCyclesHuman(memStats.NumGC),
	}
}

func formatBytesHuman(bytes uint64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}

	div := float64(unit)
	exp := 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}

	return fmt.Sprintf("%.1f %ciB", float64(bytes)/div, "KMGTPE"[exp])
}

func formatCyclesHuman(cycles uint32) string {
	return fmt.Sprintf("%d cycles", cycles)
}

func evaluateStatsHealth(memory memoryInfo, gov govAPIInfo) healthInfo {
	reasons := make([]string, 0, 5)

	if memory.CachedStationPagesCount+memory.CachedPricePagesCount == 0 {
		reasons = append(reasons, "no_cached_pages_in_memory")
	} else {
		if memory.CachedStationPagesCount > 0 && time.Duration(memory.OldestCachedStationPageAgeSeconds)*time.Second > statsWarnOldestStationsMemoryCacheAge {
			reasons = append(reasons, "oldest_cached_station_page_in_memory_is_stale")
		}
		if memory.CachedPricePagesCount > 0 && time.Duration(memory.OldestCachedPricePageAgeSeconds)*time.Second > statsWarnOldestPricesMemoryCacheAge {
			reasons = append(reasons, "oldest_cached_price_page_in_memory_is_stale")
		}
	}

	if !gov.StatsAvailable {
		reasons = append(reasons, "gov_api_stats_unavailable")
	} else if gov.TotalRequests > 0 {
		requestTotal := float64(gov.TotalRequests)
		forbiddenRatio := float64(gov.Requests403) / requestTotal * 100
		clientErrorRatio := float64(gov.Requests4xx) / requestTotal * 100
		networkErrorRatio := float64(gov.NetworkErrors) / requestTotal * 100

		if forbiddenRatio >= statsWarn403RatioPercent {
			reasons = append(reasons, "high_403_ratio")
		}
		if clientErrorRatio >= statsWarn4xxRatioPercent {
			reasons = append(reasons, "high_4xx_ratio")
		}
		if networkErrorRatio >= statsWarnNetworkErrorRatioPercent {
			reasons = append(reasons, "high_network_error_ratio")
		}
	}

	if len(reasons) == 0 {
		return healthInfo{Status: "ok"}
	}

	sort.Strings(reasons)
	return healthInfo{Status: "warn", Reasons: reasons}
}
