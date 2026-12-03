package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStatsAPIHandlerSuccess(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	withTempWorkingDir(t)

	req := httptest.NewRequest(http.MethodGet, "/stats", nil)
	w := httptest.NewRecorder()

	statsAPIHandler(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, w.Code)
	}

	var resp statsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.Code != http.StatusOK {
		t.Fatalf("expected code %d in payload, got %d", http.StatusOK, resp.Code)
	}
	if resp.Data.GeneratedAt == "" {
		t.Fatal("expected generated_at to be populated")
	}
}

func TestStatsAPIHandlerWriteFailure(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	withTempWorkingDir(t)

	req := httptest.NewRequest(http.MethodGet, "/stats", nil)
	fw := &failingResponseWriter{}

	statsAPIHandler(fw, req)

	if fw.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("expected error response content type, got %q", fw.Header().Get("Content-Type"))
	}
}

func TestCollectMemoryStats(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	now := time.Now().UTC().Truncate(time.Second)

	stationsMutex.Lock()
	stations = []Station{{NodeID: "s1"}, {NodeID: "s2"}, {NodeID: "s3"}}
	stationsMutex.Unlock()

	priceStationsMutex.Lock()
	priceStations = []PriceStation{
		{NodeID: "s1", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 145.9}, {FuelType: "B7", Price: 154.9}}},
		{NodeID: "s2", FuelPrices: []FuelPrice{{FuelType: "E5", Price: 159.9}}},
	}
	priceStationsIndex = map[string]int{"s1": 0, "s2": 1}
	priceStationsMutex.Unlock()

	fuelTypesCacheMutex.Lock()
	fuelTypesCache = []string{"E10", "E5", "B7"}
	fuelTypesCacheMutex.Unlock()

	stationPageCacheMu.Lock()
	stationPageCache[1] = cachedStationPage{cachedPageMeta: cachedPageMeta{CreatedAt: now.Add(-30 * time.Minute)}}
	stationPageCacheMu.Unlock()

	pricePageCacheMu.Lock()
	pricePageCache[1] = cachedPricePage{cachedPageMeta: cachedPageMeta{CreatedAt: now.Add(-10 * time.Minute)}}
	pricePageCacheMu.Unlock()

	stats := collectMemoryStats(now)
	if stats.StationsCount != 3 {
		t.Fatalf("expected 3 stations, got %d", stats.StationsCount)
	}
	if stats.PriceStationsCount != 2 {
		t.Fatalf("expected 2 price stations, got %d", stats.PriceStationsCount)
	}
	if stats.StationPriceEntriesCount != 3 {
		t.Fatalf("expected 3 station price entries, got %d", stats.StationPriceEntriesCount)
	}
	if stats.ClosedStationsCount != 0 {
		t.Fatalf("expected no closed stations, got %d", stats.ClosedStationsCount)
	}
	if stats.OpenStationsWithoutPricesCount != 1 {
		t.Fatalf("expected 1 open station without prices (s3), got %d", stats.OpenStationsWithoutPricesCount)
	}
	if stats.StationLocationsCount != 3 {
		t.Fatalf("expected station locations count to match the 3 stations, got %d", stats.StationLocationsCount)
	}
	if stats.FuelTypesCachedCount != 3 {
		t.Fatalf("expected 3 cached fuel types, got %d", stats.FuelTypesCachedCount)
	}
	if stats.CachedStationPagesCount != 1 {
		t.Fatalf("expected 1 cached station page, got %d", stats.CachedStationPagesCount)
	}
	if stats.CachedPricePagesCount != 1 {
		t.Fatalf("expected 1 cached price page, got %d", stats.CachedPricePagesCount)
	}
	if stats.OldestCachedPageAgeSeconds < 1799 || stats.OldestCachedPageAgeSeconds > 1801 {
		t.Fatalf("expected oldest cached page age around 1800s, got %d", stats.OldestCachedPageAgeSeconds)
	}
}

func TestCollectMemoryStatsClosedAndUnpricedStations(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	mergeStations([]Station{
		{NodeID: "priced"},
		{NodeID: "no-price-record"},
		{NodeID: "empty-prices"},
		{NodeID: "closed-unpriced", TemporaryClosure: true},
		{NodeID: "closed-priced", PermanentClosure: true},
	})
	now := time.Now()
	mergePriceStations([]PriceStation{
		{NodeID: "priced", FuelPrices: []FuelPrice{
			{FuelType: "E10", Price: 145.9, PriceLastUpdated: FeedTime(now.Add(-31 * 24 * time.Hour).Unix())},
			{FuelType: "E5", Price: 155.9, PriceLastUpdated: FeedTime(now.Add(-29 * 24 * time.Hour).Unix())},
			{FuelType: "B7_STANDARD", Price: 165.9}, // no update time: not counted as stale
		}},
		{NodeID: "empty-prices"},
		{NodeID: "closed-priced", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 145.9}}},
	})

	stats := collectMemoryStats(now)
	if stats.StalePriceEntriesCount != 1 {
		t.Errorf("expected 1 stale price, got %d", stats.StalePriceEntriesCount)
	}
	if stats.ClosedStationsCount != 2 {
		t.Errorf("expected 2 closed stations, got %d", stats.ClosedStationsCount)
	}
	// Closed stations are not shown, so they don't count as missing prices.
	if stats.OpenStationsWithoutPricesCount != 2 {
		t.Errorf("expected 2 open stations without prices, got %d", stats.OpenStationsWithoutPricesCount)
	}
}

func TestCollectGovAPIStatsUnavailable(t *testing.T) {
	setActiveOAuthClient(nil)

	stats := collectGovAPIStats(time.Now())
	if stats.StatsAvailable {
		t.Fatal("expected stats to be unavailable without active OAuth client")
	}
}

func TestCollectGovAPIStatsAvailable(t *testing.T) {
	setActiveOAuthClient(nil)
	t.Cleanup(func() { setActiveOAuthClient(nil) })

	now := time.Now().UTC().Truncate(time.Second)
	client := newOAuthClient("https://example.test/token", "id", "secret", "scope", true)
	client.statsMu.Lock()
	client.statsStartedAt = now.Add(-10 * time.Minute)
	client.statsTotalRequests = 30
	client.stats2xxCount = 20
	client.stats4xxCount = 8
	client.stats5xxCount = 2
	client.stats401Count = 1
	client.stats403Count = 3
	client.statsNetworkErrors = 4
	client.statsInFlight = 1
	client.statsPeakInFlight = 1
	client.statsMu.Unlock()
	setActiveOAuthClient(client)

	stats := collectGovAPIStats(now)
	if !stats.StatsAvailable {
		t.Fatal("expected stats to be available")
	}
	if stats.TotalRequests != 30 {
		t.Fatalf("expected total requests 30, got %d", stats.TotalRequests)
	}
	if stats.Requests403 != 3 {
		t.Fatalf("expected 3 forbidden responses, got %d", stats.Requests403)
	}
	if stats.AvgRequestsPerMinute < 2.99 || stats.AvgRequestsPerMinute > 3.01 {
		t.Fatalf("expected avg requests/min around 3.0, got %.4f", stats.AvgRequestsPerMinute)
	}
	if stats.RateLimitPerMinute != 100 {
		t.Fatalf("expected rate limit 100/min, got %.1f", stats.RateLimitPerMinute)
	}
	if stats.PercentOfRateLimit < 2.99 || stats.PercentOfRateLimit > 3.01 {
		t.Fatalf("expected ~3%% of the 100 rpm limit, got %.4f", stats.PercentOfRateLimit)
	}
}

func TestCollectTimerStatsAndRuntimeStats(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	now := time.Now().UTC().Truncate(time.Second)
	originalStartedAt := runtimeStatsProcessStartedAt
	runtimeStatsProcessStartedAt = now.Add(-2 * time.Hour)
	t.Cleanup(func() { runtimeStatsProcessStartedAt = originalStartedAt })

	enrichmentTimerMutex.Lock()
	enrichmentTimer = time.NewTimer(time.Hour)
	enrichmentNextRunAt = now.Add(30 * time.Minute)
	enrichmentTimerMutex.Unlock()

	pricesFeed.lastCycleComplete = now.Add(-(pricesCycleCooldown - time.Minute))
	pricesFeed.lastCycleDuration = 95 * time.Second
	stationsFeed.lastCycleComplete = now.Add(-70 * time.Minute)

	pricesFeed.maxPagesPerCycle = 17
	stationsFeed.maxPagesPerCycle = 22

	retryQueue.mu.Lock()
	retryQueue.requests = []pageRetry{{pageNum: 9, feed: stationsFeed}}
	retryQueue.mu.Unlock()

	timerStats := collectTimerStats(now)
	if !timerStats.Enrichment.IsScheduled {
		t.Fatal("expected enrichment timer to be scheduled")
	}
	if timerStats.Enrichment.SecondsUntilNextRun < 1799 || timerStats.Enrichment.SecondsUntilNextRun > 1801 {
		t.Fatalf("expected enrichment run in ~1800s, got %d", timerStats.Enrichment.SecondsUntilNextRun)
	}
	if !timerStats.PricesCycleCooldown.InCooldown {
		t.Fatal("expected prices cycle to still be in cooldown")
	}
	if !timerStats.StationsCycleCooldown.InCooldown {
		t.Fatal("expected stations cycle to still be in cooldown")
	}
	if got := timerStats.PricesCycleCooldown; got.LastCycleDurationSeconds != 95 || got.LastCycleDurationHuman != "1m35s" {
		t.Fatalf("expected prices last cycle 95s (1m35s), got %d (%q)", got.LastCycleDurationSeconds, got.LastCycleDurationHuman)
	}

	runtimeStats := collectRuntimeStats(now)
	if runtimeStats.RetryQueueLength != 1 {
		t.Fatalf("expected retry queue length 1, got %d", runtimeStats.RetryQueueLength)
	}
	if runtimeStats.PricesMaxPagesPerCycleCap != 17 {
		t.Fatalf("expected prices cap 17, got %d", runtimeStats.PricesMaxPagesPerCycleCap)
	}
	if runtimeStats.StationsMaxPagesPerCycleCap != 22 {
		t.Fatalf("expected stations cap 22, got %d", runtimeStats.StationsMaxPagesPerCycleCap)
	}
	if runtimeStats.ProcessStartedAt == "" {
		t.Fatal("expected process start time to be populated")
	}
	if runtimeStats.ProcessUptimeSeconds < 7199 || runtimeStats.ProcessUptimeSeconds > 7201 {
		t.Fatalf("expected process uptime around 7200s, got %d", runtimeStats.ProcessUptimeSeconds)
	}
	if runtimeStats.ProcessUptimeHuman == "" {
		t.Fatal("expected process uptime human string to be populated")
	}
	if runtimeStats.RAMSysBytes == 0 {
		t.Fatal("expected ram sys bytes to be populated")
	}
	if runtimeStats.RAMHeapAllocBytes == 0 {
		t.Fatal("expected ram heap alloc bytes to be populated")
	}
	if runtimeStats.RAMNextGCBytes == 0 {
		t.Fatal("expected ram next gc bytes to be populated")
	}
	humanReadableFields := []string{
		runtimeStats.RAMSysHuman,
		runtimeStats.RAMHeapAllocHuman,
		runtimeStats.RAMNextGCHuman,
	}
	for i, value := range humanReadableFields {
		if value == "" {
			t.Fatalf("expected human-readable RAM field %d to be populated", i)
		}
		if !strings.HasSuffix(value, "B") && !strings.HasSuffix(value, "iB") {
			t.Fatalf("expected human-readable RAM field %q to use byte units", value)
		}
	}
	if !strings.Contains(runtimeStats.RAMGCCyclesHuman, "cycles") {
		t.Fatalf("expected gc cycles human string to include 'cycles', got %q", runtimeStats.RAMGCCyclesHuman)
	}
}

func TestEvaluateStatsHealthOK(t *testing.T) {
	memory := memoryInfo{
		CachedStationPagesCount:           5,
		CachedPricePagesCount:             5,
		OldestCachedStationPageAgeSeconds: int64((45 * time.Minute).Seconds()),
		OldestCachedPricePageAgeSeconds:   int64((10 * time.Minute).Seconds()),
		OldestCachedPageAgeSeconds:        int64((45 * time.Minute).Seconds()),
	}
	gov := govAPIInfo{
		StatsAvailable: true,
		TotalRequests:  100,
		Requests4xx:    5,
		Requests403:    1,
		NetworkErrors:  2,
	}

	health := evaluateStatsHealth(memory, gov)
	if health.Status != "ok" {
		t.Fatalf("expected health status ok, got %q", health.Status)
	}
	if len(health.Reasons) != 0 {
		t.Fatalf("expected no health reasons, got %v", health.Reasons)
	}
}

func TestEvaluateStatsHealthWarns(t *testing.T) {
	memory := memoryInfo{
		CachedStationPagesCount:    0,
		CachedPricePagesCount:      0,
		OldestCachedPageAgeSeconds: int64((3 * time.Hour).Seconds()),
	}
	gov := govAPIInfo{
		StatsAvailable: true,
		TotalRequests:  10,
		Requests4xx:    6,
		Requests403:    3,
		NetworkErrors:  2,
	}

	health := evaluateStatsHealth(memory, gov)
	if health.Status != "warn" {
		t.Fatalf("expected health status warn, got %q", health.Status)
	}

	reasons := map[string]bool{}
	for _, reason := range health.Reasons {
		reasons[reason] = true
	}

	wantReasons := []string{
		"no_cached_pages_in_memory",
		"high_403_ratio",
		"high_4xx_ratio",
		"high_network_error_ratio",
	}

	for _, want := range wantReasons {
		if !reasons[want] {
			t.Fatalf("expected health reason %q in %v", want, health.Reasons)
		}
	}
}

func TestBuildScheduledTimerInfoAndCooldownInfoEdgeCases(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	notScheduled := buildScheduledTimerInfo(false, now.Add(time.Minute), now)
	if notScheduled.IsScheduled {
		t.Fatal("expected unscheduled timer info")
	}

	pastDue := buildScheduledTimerInfo(true, now.Add(-time.Minute), now)
	if pastDue.SecondsUntilNextRun != 0 {
		t.Fatalf("expected 0 seconds for past-due timer, got %d", pastDue.SecondsUntilNextRun)
	}

	zeroCooldown := buildCooldownInfo(time.Time{}, pricesCycleCooldown, now)
	if zeroCooldown.CooldownDurationSeconds != int64(pricesCycleCooldown.Seconds()) {
		t.Fatalf("unexpected cooldown duration seconds: %d", zeroCooldown.CooldownDurationSeconds)
	}
	if zeroCooldown.InCooldown {
		t.Fatal("expected zero-time cooldown info to not be in cooldown")
	}

	pastCompleted := buildCooldownInfo(now.Add(-2*time.Hour), pricesCycleCooldown, now)
	if pastCompleted.InCooldown {
		t.Fatal("expected cooldown to be elapsed")
	}
	if pastCompleted.SecondsUntilNextEligibleRun != 0 {
		t.Fatalf("expected 0 seconds remaining after elapsed cooldown, got %d", pastCompleted.SecondsUntilNextEligibleRun)
	}
}

func TestEvaluateStatsHealthWarnsOnStaleDataAndUnavailableGovStats(t *testing.T) {
	memory := memoryInfo{
		CachedStationPagesCount:           1,
		CachedPricePagesCount:             1,
		OldestCachedStationPageAgeSeconds: int64((13 * time.Hour).Seconds()),
		OldestCachedPricePageAgeSeconds:   int64((20 * time.Minute).Seconds()),
		OldestCachedPageAgeSeconds:        int64((13 * time.Hour).Seconds()),
	}
	gov := govAPIInfo{StatsAvailable: false}

	health := evaluateStatsHealth(memory, gov)
	if health.Status != "warn" {
		t.Fatalf("expected health status warn, got %q", health.Status)
	}

	reasons := map[string]bool{}
	for _, reason := range health.Reasons {
		reasons[reason] = true
	}

	wantReasons := []string{
		"oldest_cached_station_page_in_memory_is_stale",
		"oldest_cached_price_page_in_memory_is_stale",
		"gov_api_stats_unavailable",
	}

	for _, want := range wantReasons {
		if !reasons[want] {
			t.Fatalf("expected health reason %q in %v", want, health.Reasons)
		}
	}
}
