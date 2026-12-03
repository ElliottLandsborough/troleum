package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func testOAuthClientWithRoundTripper(rt http.RoundTripper) *OAuthClient {
	client := newOAuthClient("https://example.test/token", "id", "secret", "scope", true)
	client.httpClient = &http.Client{Transport: rt}
	client.token = &tokenData{AccessToken: "cached-token"}
	client.expiresAt = time.Now().Add(2 * time.Hour)
	return client
}

func TestRetryQueueRequeueSkipsDuplicate(t *testing.T) {
	rq := &pageRetryQueue{}
	rq.add(4, pricesFeed)
	req, _ := rq.next()
	rq.add(4, pricesFeed) // the feed queued the page again meanwhile
	rq.requeue(req)
	if rq.size() != 1 {
		t.Fatalf("expected one queued request, got %d", rq.size())
	}
}

func TestRetryQueueAddNextHasRequests(t *testing.T) {
	rq := &pageRetryQueue{requests: make([]pageRetry, 0)}
	if rq.hasRequests() {
		t.Fatal("expected empty queue")
	}

	rq.add(1, stationsFeed)
	rq.add(1, stationsFeed)
	rq.add(2, pricesFeed)

	if len(rq.requests) != 2 {
		t.Fatalf("expected duplicate request to be ignored, got %d requests", len(rq.requests))
	}
	if !rq.hasRequests() {
		t.Fatal("expected queue to have requests")
	}

	first, ok := rq.next()
	if !ok || first.pageNum != 1 || first.feed != stationsFeed {
		t.Fatalf("unexpected first request: %#v, ok=%v", first, ok)
	}
	second, ok := rq.next()
	if !ok || second.pageNum != 2 || second.feed != pricesFeed {
		t.Fatalf("unexpected second request: %#v, ok=%v", second, ok)
	}
	if _, ok := rq.next(); ok {
		t.Fatal("expected queue to be empty after draining")
	}
}

func TestRetryWorkerReturnsOnCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	rateLimiter := time.NewTicker(time.Hour)
	defer rateLimiter.Stop()

	retryWorker(ctx, nil, rateLimiter)
}

func TestRetryFetchStationsPageStatusHandling(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		want       bool
	}{
		{name: "not found treated terminal", statusCode: http.StatusNotFound, want: true},
		{name: "server error retriable", statusCode: http.StatusInternalServerError, want: false},
		{name: "bad request non-retriable", statusCode: http.StatusBadRequest, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: tt.statusCode,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     make(http.Header),
				}, nil
			}))

			if got := stationsFeed.retryPageFromAPI(context.Background(), client, 1); got != tt.want {
				t.Fatalf("stationsFeed.retryPageFromAPI() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRetryFetchPricesPageStatusHandling(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		want       bool
	}{
		{name: "not found treated terminal", statusCode: http.StatusNotFound, want: true},
		{name: "server error retriable", statusCode: http.StatusInternalServerError, want: false},
		{name: "bad request non-retriable", statusCode: http.StatusBadRequest, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: tt.statusCode,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     make(http.Header),
				}, nil
			}))

			if got := pricesFeed.retryPageFromAPI(context.Background(), client, 1); got != tt.want {
				t.Fatalf("pricesFeed.retryPageFromAPI() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRetryFetchPagesSuccessStoresCachedPages(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	withTempWorkingDir(t)

	bodyByPath := map[string]string{
		"/api/v1/pfs":             testStationPageJSON,
		"/api/v1/pfs/fuel-prices": testPricePageJSON,
	}

	client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body := bodyByPath[req.URL.Path]
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(body)),
			Header:     make(http.Header),
		}, nil
	}))

	if !stationsFeed.retryPageFromAPI(context.Background(), client, 1) {
		t.Fatal("expected retryFetchStationsPage success")
	}
	if !pricesFeed.retryPageFromAPI(context.Background(), client, 1) {
		t.Fatal("expected retryFetchPricesPage success")
	}

	stationPageCacheMu.Lock()
	_, hasStations := stationPageCache[1]
	stationPageCacheMu.Unlock()
	if !hasStations {
		t.Fatal("expected stations page to be cached")
	}

	pricePageCacheMu.Lock()
	_, hasPrices := pricePageCache[1]
	pricePageCacheMu.Unlock()
	if !hasPrices {
		t.Fatal("expected prices page to be cached")
	}
}

// A retry postponed because its feed is backing off is not counted as a
// retry.
func TestRetryWorkerPostponeKeepsRetryCount(t *testing.T) {
	stubFeed(t, stationsFeed)
	originalQueue := retryQueue
	originalTickAfter := retryWorkerTickAfter

	t.Cleanup(func() {
		retryQueue = originalQueue
		retryWorkerTickAfter = originalTickAfter
	})

	retryQueue = &pageRetryQueue{requests: []pageRetry{{pageNum: 9, feed: stationsFeed}}}
	stationsFeed.backoffUntil = time.Now().Add(time.Hour)

	ctx, cancel := context.WithCancel(context.Background())
	callCount := 0
	retryWorkerTickAfter = func(time.Duration) <-chan time.Time {
		callCount++
		if callCount > 1 {
			cancel()
		}
		ch := make(chan time.Time, 1)
		ch <- time.Now()
		return ch
	}

	rateLimiter := time.NewTicker(time.Hour)
	defer rateLimiter.Stop()

	retryWorker(ctx, nil, rateLimiter)

	if len(retryQueue.requests) != 1 {
		t.Fatalf("expected request to be re-queued, got %d", len(retryQueue.requests))
	}
	if retryQueue.requests[0].retries != 0 {
		t.Fatalf("expected retry count to remain 0, got %d", retryQueue.requests[0].retries)
	}
}

func TestRetryWorkerProcessOutcomeBranches(t *testing.T) {
	tests := []struct {
		name              string
		retriesDone       int
		feed              *feed
		processorResult   bool
		wantQueueLen      int
		wantRetriesQueued int
	}{
		{name: "success drains queue", retriesDone: 0, feed: stationsFeed, processorResult: true, wantQueueLen: 0},
		{name: "failure requeues with increment", retriesDone: 0, feed: stationsFeed, processorResult: false, wantQueueLen: 1, wantRetriesQueued: 1},
		{name: "second failure requeues", retriesDone: 1, feed: pricesFeed, processorResult: false, wantQueueLen: 1, wantRetriesQueued: 2},
		{name: "failure on the last retry gives up", retriesDone: maxRetriesPerPage - 1, feed: pricesFeed, processorResult: false, wantQueueLen: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			originalQueue := retryQueue
			originalTickAfter := retryWorkerTickAfter
			originalStationsProcessor := stationsFeed.retryPage
			originalPricesProcessor := pricesFeed.retryPage
			originalLastStations := stationsFeed.lastCycleComplete
			originalLastPrices := pricesFeed.lastCycleComplete

			t.Cleanup(func() {
				retryQueue = originalQueue
				retryWorkerTickAfter = originalTickAfter
				stationsFeed.retryPage = originalStationsProcessor
				pricesFeed.retryPage = originalPricesProcessor
				stationsFeed.lastCycleComplete = originalLastStations
				pricesFeed.lastCycleComplete = originalLastPrices
			})

			retryQueue = &pageRetryQueue{requests: []pageRetry{{pageNum: 11, feed: tt.feed, retries: tt.retriesDone}}}
			stationsFeed.lastCycleComplete = time.Time{}
			pricesFeed.lastCycleComplete = time.Time{}

			ctx, cancel := context.WithCancel(context.Background())
			tickFired := false
			retryWorkerTickAfter = func(time.Duration) <-chan time.Time {
				ch := make(chan time.Time, 1)
				if !tickFired {
					tickFired = true
					ch <- time.Now()
				}
				return ch
			}

			stationsFeed.retryPage = func(context.Context, *OAuthClient, int) bool {
				cancel()
				return tt.processorResult
			}
			pricesFeed.retryPage = func(context.Context, *OAuthClient, int) bool {
				cancel()
				return tt.processorResult
			}

			rateLimiter := time.NewTicker(1 * time.Millisecond)
			defer rateLimiter.Stop()
			retryWorker(ctx, nil, rateLimiter)

			if len(retryQueue.requests) != tt.wantQueueLen {
				t.Fatalf("expected queue len %d, got %d", tt.wantQueueLen, len(retryQueue.requests))
			}
			if tt.wantQueueLen == 1 && retryQueue.requests[0].retries != tt.wantRetriesQueued {
				t.Fatalf("expected queued retry count %d, got %d", tt.wantRetriesQueued, retryQueue.requests[0].retries)
			}
		})
	}
}

func TestRetryWorkerNoRequestsLoopThenCancel(t *testing.T) {
	originalQueue := retryQueue
	originalTickAfter := retryWorkerTickAfter
	t.Cleanup(func() {
		retryQueue = originalQueue
		retryWorkerTickAfter = originalTickAfter
	})

	retryQueue = &pageRetryQueue{requests: nil}
	ctx, cancel := context.WithCancel(context.Background())
	callCount := 0
	retryWorkerTickAfter = func(time.Duration) <-chan time.Time {
		callCount++
		if callCount > 1 {
			cancel()
		}
		ch := make(chan time.Time, 1)
		ch <- time.Now()
		return ch
	}

	rateLimiter := time.NewTicker(time.Hour)
	defer rateLimiter.Stop()

	retryWorker(ctx, nil, rateLimiter)
}

// Retries run while the feed is in its normal cycle cooldown, which is when
// the rate limiter is otherwise idle.
func TestRetryWorkerRunsDuringCycleCooldown(t *testing.T) {
	stubFeed(t, pricesFeed)
	originalQueue := retryQueue
	originalTickAfter := retryWorkerTickAfter
	t.Cleanup(func() {
		retryQueue = originalQueue
		retryWorkerTickAfter = originalTickAfter
	})

	retryQueue = &pageRetryQueue{requests: []pageRetry{{pageNum: 5, feed: pricesFeed}}}
	pricesFeed.lastCycleComplete = time.Now()
	if pricesFeed.cooldownRemaining() <= 0 {
		t.Fatal("test setup: expected prices feed to be in cooldown")
	}
	processed := false
	pricesFeed.retryPage = func(context.Context, *OAuthClient, int) bool {
		processed = true
		return true
	}

	ctx, cancel := context.WithCancel(context.Background())
	callCount := 0
	retryWorkerTickAfter = func(time.Duration) <-chan time.Time {
		callCount++
		if callCount > 1 {
			cancel()
		}
		ch := make(chan time.Time, 1)
		ch <- time.Now()
		return ch
	}

	rateLimiter := time.NewTicker(time.Millisecond)
	defer rateLimiter.Stop()

	retryWorker(ctx, nil, rateLimiter)

	if !processed {
		t.Fatal("expected the retry to be processed during the cycle cooldown")
	}
	if len(retryQueue.requests) != 0 {
		t.Fatalf("expected the queue to be empty, got %d", len(retryQueue.requests))
	}
}

func TestRetryWorkerContextDoneWhileWaitingRateLimiter(t *testing.T) {
	originalQueue := retryQueue
	originalTickAfter := retryWorkerTickAfter
	originalStationsProcessor := stationsFeed.retryPage
	originalLastStations := stationsFeed.lastCycleComplete
	t.Cleanup(func() {
		retryQueue = originalQueue
		retryWorkerTickAfter = originalTickAfter
		stationsFeed.retryPage = originalStationsProcessor
		stationsFeed.lastCycleComplete = originalLastStations
	})

	retryQueue = &pageRetryQueue{requests: []pageRetry{{pageNum: 12, feed: stationsFeed}}}
	stationsFeed.lastCycleComplete = time.Time{}

	ctx, cancel := context.WithCancel(context.Background())
	tickFired := false
	retryWorkerTickAfter = func(time.Duration) <-chan time.Time {
		ch := make(chan time.Time, 1)
		if !tickFired {
			tickFired = true
			ch <- time.Now()
		}
		return ch
	}

	processorCalled := false
	stationsFeed.retryPage = func(context.Context, *OAuthClient, int) bool {
		processorCalled = true
		return true
	}

	rateLimiter := time.NewTicker(time.Hour)
	defer rateLimiter.Stop()

	go func() {
		cancel()
	}()

	retryWorker(ctx, nil, rateLimiter)

	if processorCalled {
		t.Fatal("expected processor not to be called when context cancels before rate limiter tick")
	}
}

func TestRetryFetchStationsPageBodyReadError(t *testing.T) {
	client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       failingReadCloser{},
			Header:     make(http.Header),
		}, nil
	}))

	if got := stationsFeed.retryPageFromAPI(context.Background(), client, 10); got {
		t.Fatal("expected false when stations response body read fails")
	}
}

func TestRetryFetchPricesPageBodyReadError(t *testing.T) {
	client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       failingReadCloser{},
			Header:     make(http.Header),
		}, nil
	}))

	if got := pricesFeed.retryPageFromAPI(context.Background(), client, 10); got {
		t.Fatal("expected false when prices response body read fails")
	}
}

// A retried page with no node_id must leave the queue without replacing the
// good cached copy, in memory or on disk.
func TestRetryFetchPagesZeroNodeIDKeepsExistingCopy(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	withTempWorkingDir(t)

	goodPages := map[*feed]string{stationsFeed: testStationPageJSON, pricesFeed: testPricePageJSON}
	for f, good := range goodPages {
		if _, err := writePageFile(good, 20, f.name); err != nil {
			t.Fatalf("seed %s page file: %v", f.name, err)
		}
	}

	client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
			Header:     make(http.Header),
		}, nil
	}))

	for f, good := range goodPages {
		if !f.retryPageFromAPI(context.Background(), client, 20) {
			t.Fatalf("expected %s zero-node retry to be dropped from the queue (true)", f.name)
		}
		onDisk, err := os.ReadFile(filepath.Join("json", f.name+"_page_20.json"))
		if err != nil {
			t.Fatalf("read %s page file: %v", f.name, err)
		}
		if string(onDisk) != good {
			t.Fatalf("expected %s page file to keep its good copy, got %q", f.name, onDisk)
		}
	}

	stationPageCacheMu.Lock()
	_, hasStations := stationPageCache[20]
	stationPageCacheMu.Unlock()
	if hasStations {
		t.Fatal("expected zero-node stations page not to be cached")
	}

	pricePageCacheMu.Lock()
	_, hasPrices := pricePageCache[20]
	pricePageCacheMu.Unlock()
	if hasPrices {
		t.Fatal("expected zero-node prices page not to be cached")
	}
}

// A failed disk write must not keep a page in the retry queue: the page is
// already in memory, and fetching it again would not fix the disk.
func TestRetryPageWriteErrorStillLeavesQueue(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	withTempWorkingDir(t)
	if err := os.WriteFile("json", []byte("not-a-directory"), 0o600); err != nil {
		t.Fatalf("write blocking json file failed: %v", err)
	}

	bodyWithNode := `[{"node_id":"station-1"}]`
	client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(bodyWithNode)),
			Header:     make(http.Header),
		}, nil
	}))

	if !stationsFeed.retryPageFromAPI(context.Background(), client, 30) {
		t.Fatal("expected the stations retry to finish despite the write error")
	}
	if !pricesFeed.retryPageFromAPI(context.Background(), client, 30) {
		t.Fatal("expected the prices retry to finish despite the write error")
	}

	stationPageCacheMu.Lock()
	_, stationStored := stationPageCache[30]
	stationPageCacheMu.Unlock()
	if !stationStored {
		t.Fatal("expected the page to be stored in memory despite the write error")
	}
}

// Retries must not hit the API while their feed is backing off after
// failures (e.g. during an outage).
func TestRetryWorkerRequeuesWhileFeedBacksOff(t *testing.T) {
	stubFeed(t, pricesFeed)
	originalQueue := retryQueue
	originalTickAfter := retryWorkerTickAfter
	t.Cleanup(func() {
		retryQueue = originalQueue
		retryWorkerTickAfter = originalTickAfter
	})

	retryQueue = &pageRetryQueue{requests: []pageRetry{{pageNum: 5, feed: pricesFeed}}}
	pricesFeed.lastCycleComplete = time.Time{}
	pricesFeed.backoffUntil = time.Now().Add(10 * time.Minute)
	processed := false
	pricesFeed.retryPage = func(context.Context, *OAuthClient, int) bool {
		processed = true
		return true
	}

	ctx, cancel := context.WithCancel(context.Background())
	ticks := 0
	retryWorkerTickAfter = func(time.Duration) <-chan time.Time {
		ticks++
		if ticks > 1 {
			cancel()
		}
		return firedChan()
	}

	rateLimiter := time.NewTicker(time.Hour)
	defer rateLimiter.Stop()
	retryWorker(ctx, nil, rateLimiter)

	if processed {
		t.Fatal("expected retry not to be processed while the feed is backing off")
	}
	if len(retryQueue.requests) != 1 {
		t.Fatalf("expected request to be re-queued, got %d", len(retryQueue.requests))
	}
}

// A retry that is told to come back later (429 or 503 with Retry-After, in
// either form, or a malformed one) stays in the queue; the worker's own
// 30-second spacing and the feed's backoff decide when it runs again.
func TestRetryPageFromAPIKeepsPageQueuedOnRetryAfter(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	for _, tt := range []struct {
		status     int
		retryAfter string
	}{
		{http.StatusTooManyRequests, "120"},
		{http.StatusTooManyRequests, time.Now().Add(time.Minute).UTC().Format(http.TimeFormat)},
		{http.StatusServiceUnavailable, "30"},
		{http.StatusTooManyRequests, "soon"},
	} {
		client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			header := make(http.Header)
			header.Set("Retry-After", tt.retryAfter)
			return &http.Response{StatusCode: tt.status, Body: io.NopCloser(strings.NewReader("")), Header: header}, nil
		}))

		if pricesFeed.retryPageFromAPI(context.Background(), client, 3) {
			t.Errorf("status %d, Retry-After %q: expected the page to stay queued", tt.status, tt.retryAfter)
		}
	}

	pricePageCacheMu.Lock()
	defer pricePageCacheMu.Unlock()
	if len(pricePageCache) != 0 {
		t.Fatalf("expected nothing stored from a rate-limited retry, got %d page(s)", len(pricePageCache))
	}
}
