package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stubFeed restores f's hooks and cycle state when the test ends.
func stubFeed(t *testing.T, f *feed) {
	t.Helper()
	origWait, origBackoff, origFetch, origRetry := f.cycleWait, f.backoffWait, f.fetchPage, f.retryPage
	f.mu.Lock()
	origLast, origDuration, origMax, origRetryAfter, origBackoffUntil := f.lastCycleComplete, f.lastCycleDuration, f.maxPagesPerCycle, f.retryAfter, f.backoffUntil
	f.mu.Unlock()
	t.Cleanup(func() {
		f.cycleWait, f.backoffWait, f.fetchPage, f.retryPage = origWait, origBackoff, origFetch, origRetry
		f.mu.Lock()
		f.lastCycleComplete, f.lastCycleDuration, f.maxPagesPerCycle, f.retryAfter, f.backoffUntil = origLast, origDuration, origMax, origRetryAfter, origBackoffUntil
		f.mu.Unlock()
	})
}

// forEachFeed runs test once for the stations feed and once for the prices feed.
func forEachFeed(t *testing.T, test func(t *testing.T, f *feed)) {
	for _, f := range allFeeds {
		t.Run(f.name, func(t *testing.T) {
			stubFeed(t, f)
			test(t, f)
		})
	}
}

func firedChan() <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- time.Now()
	return ch
}

// runFeedWithPages runs f.run with fetchPage stubbed by results (one call per
// fetch) and returns the pages that were requested. The loop is stopped
// either by results calling cancel or by the first cooldown wait.
func runFeedWithPages(t *testing.T, f *feed, result func(page int, cancel func()) pageFetchResult) (pages []int, cooldownWaited bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	f.lastCycleComplete = time.Time{}
	f.cycleWait = func(time.Duration) <-chan time.Time {
		cooldownWaited = true
		cancel()
		return firedChan()
	}
	f.fetchPage = func(_ context.Context, _ *OAuthClient, page int, _ *time.Ticker) pageFetchResult {
		pages = append(pages, page)
		return result(page, cancel)
	}

	rateLimiter := time.NewTicker(time.Hour)
	defer rateLimiter.Stop()
	f.run(ctx, nil, rateLimiter)
	return pages, cooldownWaited
}

func TestFeedRunStopsWhenContextCanceled(t *testing.T) {
	forEachFeed(t, func(t *testing.T, f *feed) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		rateLimiter := time.NewTicker(time.Hour)
		defer rateLimiter.Stop()
		f.run(ctx, nil, rateLimiter)
	})
}

func TestFeedRunWaitsOutCooldownBeforeFetching(t *testing.T) {
	forEachFeed(t, func(t *testing.T, f *feed) {
		ctx, cancel := context.WithCancel(context.Background())
		calledFetch := false
		f.lastCycleComplete = time.Now()
		f.cycleWait = func(time.Duration) <-chan time.Time {
			cancel()
			return firedChan()
		}
		f.fetchPage = func(context.Context, *OAuthClient, int, *time.Ticker) pageFetchResult {
			calledFetch = true
			return pageFetchFinalPage
		}

		rateLimiter := time.NewTicker(time.Hour)
		defer rateLimiter.Stop()
		f.run(ctx, nil, rateLimiter)

		if calledFetch {
			t.Fatal("expected fetch not to run during cooldown")
		}
	})
}

func TestFeedRunCancelDuringCooldownWait(t *testing.T) {
	forEachFeed(t, func(t *testing.T, f *feed) {
		ctx, cancel := context.WithCancel(context.Background())
		calledFetch := false
		f.lastCycleComplete = time.Now()
		f.cycleWait = func(time.Duration) <-chan time.Time { return make(chan time.Time) }
		f.fetchPage = func(context.Context, *OAuthClient, int, *time.Ticker) pageFetchResult {
			calledFetch = true
			return pageFetchFinalPage
		}

		rateLimiter := time.NewTicker(time.Hour)
		defer rateLimiter.Stop()
		go cancel()
		f.run(ctx, nil, rateLimiter)

		if calledFetch {
			t.Fatal("expected no fetch when context canceled during cooldown wait")
		}
	})
}

func TestFeedRunPageProgression(t *testing.T) {
	forEachFeed(t, func(t *testing.T, f *feed) {
		pages, _ := runFeedWithPages(t, f, func(page int, cancel func()) pageFetchResult {
			if page == 1 {
				return pageFetchContinue
			}
			cancel()
			return pageFetchFinalPage
		})
		if len(pages) != 2 || pages[0] != 1 || pages[1] != 2 {
			t.Fatalf("expected pages [1 2], got %v", pages)
		}
	})
}

func TestFeedRunFinalPageCompletesCycle(t *testing.T) {
	forEachFeed(t, func(t *testing.T, f *feed) {
		pages, waited := runFeedWithPages(t, f, func(int, func()) pageFetchResult { return pageFetchFinalPage })
		if len(pages) != 1 || !waited {
			t.Fatalf("expected one fetch then a cooldown wait, got pages=%v waited=%v", pages, waited)
		}
		if f.lastCompleted().IsZero() {
			t.Fatal("expected cycle to be marked complete")
		}
	})
}

func TestMarkCycleCompleteRecordsDuration(t *testing.T) {
	forEachFeed(t, func(t *testing.T, f *feed) {
		if completedAt, duration := f.lastCycle(); !completedAt.IsZero() || duration != 0 {
			t.Fatalf("expected no last cycle yet, got %v after %v", completedAt, duration)
		}
		f.markCycleComplete(time.Now().Add(-90 * time.Second))
		completedAt, duration := f.lastCycle()
		if completedAt.IsZero() {
			t.Fatal("expected a completion time")
		}
		if duration < 90*time.Second || duration > 95*time.Second {
			t.Fatalf("expected a cycle of about 90s, got %v", duration)
		}
	})
}

func TestFeedRunStopsWhenFetchIsCanceled(t *testing.T) {
	forEachFeed(t, func(t *testing.T, f *feed) {
		pages, waited := runFeedWithPages(t, f, func(int, func()) pageFetchResult { return pageFetchCanceled })
		if len(pages) != 1 || waited {
			t.Fatalf("expected the loop to return after one canceled fetch, got pages=%v waited=%v", pages, waited)
		}
	})
}

func TestFeedRunEndsCycleAfterConsecutiveSkippedPages(t *testing.T) {
	forEachFeed(t, func(t *testing.T, f *feed) {
		pages, waited := runFeedWithPages(t, f, func(int, func()) pageFetchResult { return pageFetchSkipPage })
		if len(pages) != 3 || pages[0] != 1 || pages[1] != 2 || pages[2] != 3 {
			t.Fatalf("expected skipped pages [1 2 3] before reset, got %v", pages)
		}
		if !waited {
			t.Fatal("expected cycle wait to be invoked after reset")
		}
	})
}

func TestFeedRunEndsCycleAtSafetyCap(t *testing.T) {
	for _, result := range []pageFetchResult{pageFetchRetryLater, pageFetchSkipPage} {
		forEachFeed(t, func(t *testing.T, f *feed) {
			f.maxPagesPerCycle = 2
			pages, waited := runFeedWithPages(t, f, func(int, func()) pageFetchResult { return result })
			if len(pages) != 2 || pages[0] != 1 || pages[1] != 2 {
				t.Fatalf("result %v: expected pages [1 2] before safety-cap reset, got %v", result, pages)
			}
			if !waited {
				t.Fatalf("result %v: expected cycle wait after safety-cap reset", result)
			}
		})
	}
}

func TestFeedRunRaisesCapWhenLastAllowedPageHasData(t *testing.T) {
	forEachFeed(t, func(t *testing.T, f *feed) {
		f.maxPagesPerCycle = 2
		// Pages 1-4 have data, page 5 is the 404.
		pages, waited := runFeedWithPages(t, f, func(page int, _ func()) pageFetchResult {
			if page == 5 {
				return pageFetchFinalPage
			}
			return pageFetchContinue
		})
		if len(pages) != 5 || pages[4] != 5 {
			t.Fatalf("expected pages [1 2 3 4 5] past the old cap of 2, got %v", pages)
		}
		if !waited {
			t.Fatal("expected cycle wait after the final page")
		}
	})
}

func TestRaiseMaxPagesIfReached(t *testing.T) {
	forEachFeed(t, func(t *testing.T, f *feed) {
		f.maxPagesPerCycle = 19

		f.raiseMaxPagesIfReached(18)
		if got := f.maxPages(); got != 19 {
			t.Fatalf("page below the cap should not raise it, got %d", got)
		}

		f.raiseMaxPagesIfReached(19)
		if got := f.maxPages(); got != 19+learnedMaxPagesBuffer {
			t.Fatalf("expected cap %d after data on the last allowed page, got %d", 19+learnedMaxPagesBuffer, got)
		}

		f.maxPagesPerCycle = defaultMaxPagesPerCycle - 1
		f.raiseMaxPagesIfReached(defaultMaxPagesPerCycle - 1)
		if got := f.maxPages(); got != defaultMaxPagesPerCycle {
			t.Fatalf("expected cap clamped to %d, got %d", defaultMaxPagesPerCycle, got)
		}

		f.raiseMaxPagesIfReached(defaultMaxPagesPerCycle)
		if got := f.maxPages(); got != defaultMaxPagesPerCycle {
			t.Fatalf("cap must never exceed %d, got %d", defaultMaxPagesPerCycle, got)
		}
	})
}

func TestBackoffDelay(t *testing.T) {
	f := newFeed("test", "http://example.test", pricesFeed.pages, time.Minute, 2*time.Minute, 15*time.Minute)
	tests := []struct {
		failures   int
		retryAfter time.Duration
		want       time.Duration
	}{
		{1, 0, 0},
		{2, 0, 0},
		{3, 0, 2 * time.Minute},
		{4, 0, 4 * time.Minute},
		{5, 0, 8 * time.Minute},
		{6, 0, 15 * time.Minute},
		{50, 0, 15 * time.Minute},
		{1, 30 * time.Second, 30 * time.Second}, // Retry-After applies before the threshold
		{3, 10 * time.Minute, 10 * time.Minute}, // the longer of the two wins
		{1, 24 * time.Hour, 15 * time.Minute},   // capped at the maximum
	}
	for _, tt := range tests {
		if got := f.backoffDelay(tt.failures, tt.retryAfter); got != tt.want {
			t.Errorf("backoffDelay(%d, %v) = %v, want %v", tt.failures, tt.retryAfter, got, tt.want)
		}
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		header string
		want   time.Duration
	}{
		{"", 0},
		{"120", 2 * time.Minute},
		{"0", 0},
		{"-5", 0},
		{"soon", 0},
		{now.Add(90 * time.Second).Format(http.TimeFormat), 90 * time.Second},
		{now.Add(-time.Minute).Format(http.TimeFormat), 0},
	}
	for _, tt := range tests {
		if got := parseRetryAfter(tt.header, now); got != tt.want {
			t.Errorf("parseRetryAfter(%q) = %v, want %v", tt.header, got, tt.want)
		}
	}
}

func TestFeedRunBacksOffAfterRepeatedFailures(t *testing.T) {
	forEachFeed(t, func(t *testing.T, f *feed) {
		var backoffs []time.Duration
		f.backoffWait = func(d time.Duration) <-chan time.Time {
			backoffs = append(backoffs, d)
			return firedChan()
		}
		// Pages 1-4 fail, page 5 succeeds, page 6 fails, page 7 is the 404.
		pages, _ := runFeedWithPages(t, f, func(page int, _ func()) pageFetchResult {
			switch page {
			case 5:
				return pageFetchContinue
			case 7:
				return pageFetchFinalPage
			default:
				return pageFetchRetryLater
			}
		})
		if len(pages) != 7 {
			t.Fatalf("expected pages 1-7, got %v", pages)
		}
		want := []time.Duration{f.failureBackoff, 2 * f.failureBackoff}
		if len(backoffs) != len(want) || backoffs[0] != want[0] || backoffs[1] != want[1] {
			t.Fatalf("expected backoffs %v after failures 3 and 4 (and none after the success resets the count), got %v", want, backoffs)
		}
		if f.backoffRemaining() <= 0 {
			t.Fatal("expected retries to be paused while the feed is backing off")
		}
	})
}

func TestFeedRunCancelDuringBackoff(t *testing.T) {
	forEachFeed(t, func(t *testing.T, f *feed) {
		ctx, cancel := context.WithCancel(context.Background())
		f.lastCycleComplete = time.Time{}
		f.backoffWait = func(time.Duration) <-chan time.Time {
			cancel()
			return make(chan time.Time)
		}
		calls := 0
		f.fetchPage = func(context.Context, *OAuthClient, int, *time.Ticker) pageFetchResult {
			calls++
			return pageFetchRetryLater
		}
		rateLimiter := time.NewTicker(time.Hour)
		defer rateLimiter.Stop()
		f.run(ctx, nil, rateLimiter)
		if calls != failuresBeforeBackoff {
			t.Fatalf("expected the loop to stop during the first backoff after %d fetches, got %d", failuresBeforeBackoff, calls)
		}
	})
}

func TestIsRetriableStatusCode(t *testing.T) {
	tests := []struct {
		status int
		want   bool
	}{
		{http.StatusOK, false},
		{http.StatusBadRequest, false},
		{http.StatusUnauthorized, false},
		{http.StatusTooManyRequests, true},
		{http.StatusInternalServerError, true},
		{http.StatusBadGateway, true},
		{http.StatusServiceUnavailable, true},
		{http.StatusGatewayTimeout, true},
	}

	for _, tt := range tests {
		if got := isRetriableStatusCode(tt.status); got != tt.want {
			t.Fatalf("isRetriableStatusCode(%d) = %v, want %v", tt.status, got, tt.want)
		}
	}
}

func TestIsMaintenancePage(t *testing.T) {
	tests := []struct {
		name string
		body string
		want bool
	}{
		{
			name: "govuk maintenance html with typo",
			body: "<!DOCTYPE html><html lang=\"en\" class=\"govuk-template\"><head><title>Maintainance - GOV.UK</title></head><body></body></html>",
			want: true,
		},
		{
			name: "known maintenance sentence",
			body: "<!DOCTYPE html><html><body>The service is currently undergoing maintenance</body></html>",
			want: true,
		},
		{
			name: "json mentioning maintenance is not html maintenance page",
			body: `{"error":"maintenance window"}`,
			want: false,
		},
		{
			name: "html without maintenance intent",
			body: "<!DOCTYPE html><html><head><title>Something else</title></head><body>hello</body></html>",
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isMaintenancePage([]byte(tt.body)); got != tt.want {
				t.Fatalf("isMaintenancePage() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDynamicMaxPagesLearning(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	if got := pricesFeed.maxPages(); got != defaultMaxPagesPerCycle {
		t.Fatalf("expected default prices max pages %d, got %d", defaultMaxPagesPerCycle, got)
	}
	if got := stationsFeed.maxPages(); got != defaultMaxPagesPerCycle {
		t.Fatalf("expected default stations max pages %d, got %d", defaultMaxPagesPerCycle, got)
	}

	pricesFeed.learnMaxPagesFromTerminalPage(10)
	if got := pricesFeed.maxPages(); got != 13 {
		t.Fatalf("expected learned prices max pages 13, got %d", got)
	}

	stationsFeed.learnMaxPagesFromTerminalPage(12)
	if got := stationsFeed.maxPages(); got != 15 {
		t.Fatalf("expected learned stations max pages 15, got %d", got)
	}

	pricesFeed.learnMaxPagesFromTerminalPage(0)
	if got := pricesFeed.maxPages(); got != 13 {
		t.Fatalf("expected prices max pages unchanged at 13 for invalid terminal page, got %d", got)
	}
}

func TestFetchPagesReturnCanceledWhenContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	rateLimiter := time.NewTicker(time.Hour)
	defer rateLimiter.Stop()

	client := newOAuthClient("https://example.test/token", "id", "secret", "scope", true)

	if got := stationsFeed.fetchPageFromAPI(ctx, client, 1, rateLimiter); got != pageFetchCanceled {
		t.Fatalf("expected canceled stations fetch to return pageFetchCanceled, got %v", got)
	}
	if got := pricesFeed.fetchPageFromAPI(ctx, client, 1, rateLimiter); got != pageFetchCanceled {
		t.Fatalf("expected canceled prices fetch to return pageFetchCanceled, got %v", got)
	}
}

func TestFetchPagesRequestErrorQueuesRetry(t *testing.T) {
	originalQueue := retryQueue
	retryQueue = &pageRetryQueue{requests: make([]pageRetry, 0)}
	t.Cleanup(func() { retryQueue = originalQueue })

	rateLimiter := time.NewTicker(1 * time.Millisecond)
	defer rateLimiter.Stop()

	t.Run("stations request error queues retry", func(t *testing.T) {
		retryQueue.requests = nil
		client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return nil, errors.New("boom")
		}))

		if got := stationsFeed.fetchPageFromAPI(context.Background(), client, 9, rateLimiter); got != pageFetchRetryLater {
			t.Fatalf("expected retry-later when stations request fails, got %v", got)
		}
		if len(retryQueue.requests) != 1 {
			t.Fatalf("expected one queued retry, got %d", len(retryQueue.requests))
		}
		if queued := retryQueue.requests[0]; queued.pageNum != 9 || queued.feed != stationsFeed {
			t.Fatalf("unexpected queued request: %+v", queued)
		}
	})

	t.Run("prices request error queues retry", func(t *testing.T) {
		retryQueue.requests = nil
		client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return nil, errors.New("boom")
		}))

		if got := pricesFeed.fetchPageFromAPI(context.Background(), client, 10, rateLimiter); got != pageFetchRetryLater {
			t.Fatalf("expected retry-later when prices request fails, got %v", got)
		}
		if len(retryQueue.requests) != 1 {
			t.Fatalf("expected one queued retry, got %d", len(retryQueue.requests))
		}
		if queued := retryQueue.requests[0]; queued.pageNum != 10 || queued.feed != pricesFeed {
			t.Fatalf("unexpected queued request: %+v", queued)
		}
	})
}

func TestFetchStationsPageStatusAndQueueBehavior(t *testing.T) {
	originalQueue := retryQueue
	retryQueue = &pageRetryQueue{requests: make([]pageRetry, 0)}
	t.Cleanup(func() { retryQueue = originalQueue })

	rateLimiter := time.NewTicker(1 * time.Millisecond)
	defer rateLimiter.Stop()

	tests := []struct {
		name       string
		statusCode int
		body       string
		want       pageFetchResult
		wantQueued bool
	}{
		{name: "not found is last page", statusCode: http.StatusNotFound, body: "", want: pageFetchFinalPage, wantQueued: false},
		{name: "server error queued retry", statusCode: http.StatusInternalServerError, body: "", want: pageFetchRetryLater, wantQueued: true},
		{name: "bad request skips page", statusCode: http.StatusBadRequest, body: "", want: pageFetchSkipPage, wantQueued: false},
		{name: "maintenance html skips page regardless of status", statusCode: http.StatusServiceUnavailable, body: "<!DOCTYPE html><html class=\"govuk-template\"><head><title>Maintainance</title></head></html>", want: pageFetchSkipPage, wantQueued: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			retryQueue.requests = nil
			client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: tt.statusCode,
					Body:       io.NopCloser(strings.NewReader(tt.body)),
					Header:     make(http.Header),
				}, nil
			}))

			got := stationsFeed.fetchPageFromAPI(context.Background(), client, 3, rateLimiter)
			if got != tt.want {
				t.Fatalf("stationsFeed.fetchPageFromAPI() = %v, want %v", got, tt.want)
			}
			if (len(retryQueue.requests) > 0) != tt.wantQueued {
				t.Fatalf("queue state mismatch: queued=%v wantQueued=%v", len(retryQueue.requests) > 0, tt.wantQueued)
			}
		})
	}
}

func TestFetchStationsPageBodyAndNodeIDBehavior(t *testing.T) {
	originalQueue := retryQueue
	retryQueue = &pageRetryQueue{requests: make([]pageRetry, 0)}
	t.Cleanup(func() { retryQueue = originalQueue })

	withTempWorkingDir(t)
	rateLimiter := time.NewTicker(1 * time.Millisecond)
	defer rateLimiter.Stop()

	t.Run("body read error queues retry", func(t *testing.T) {
		retryQueue.requests = nil
		client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: failingReadCloser{}, Header: make(http.Header)}, nil
		}))

		if got := stationsFeed.fetchPageFromAPI(context.Background(), client, 1, rateLimiter); got != pageFetchRetryLater {
			t.Fatalf("expected retry-later when body read fails, got %v", got)
		}
		if len(retryQueue.requests) != 1 {
			t.Fatalf("expected one queued retry, got %d", len(retryQueue.requests))
		}
	})

	t.Run("zero node ids are skipped as transient", func(t *testing.T) {
		client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}")), Header: make(http.Header)}, nil
		}))

		if got := stationsFeed.fetchPageFromAPI(context.Background(), client, 2, rateLimiter); got != pageFetchSkipPage {
			t.Fatalf("expected skipped page when page contains no node_id in 200 response, got %v", got)
		}
	})

	t.Run("high node id count not last page", func(t *testing.T) {
		highCountBody := pageWithNodeIDs(fullPageNodeIDCount)
		client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(highCountBody)), Header: make(http.Header)}, nil
		}))

		if got := stationsFeed.fetchPageFromAPI(context.Background(), client, 4, rateLimiter); got != pageFetchContinue {
			t.Fatalf("expected continue when node_id count meets threshold, got %v", got)
		}
	})
}

func TestFetchPricesPageStatusAndBodyBehavior(t *testing.T) {
	originalQueue := retryQueue
	retryQueue = &pageRetryQueue{requests: make([]pageRetry, 0)}
	t.Cleanup(func() { retryQueue = originalQueue })

	withTempWorkingDir(t)
	rateLimiter := time.NewTicker(1 * time.Millisecond)
	defer rateLimiter.Stop()

	t.Run("status handling mirrors stations", func(t *testing.T) {
		cases := []struct {
			statusCode int
			body       string
			want       pageFetchResult
			wantQueued bool
		}{
			{http.StatusNotFound, "", pageFetchFinalPage, false},
			{http.StatusTooManyRequests, "", pageFetchRetryLater, true},
			{http.StatusBadRequest, "", pageFetchSkipPage, false},
			{http.StatusServiceUnavailable, "<!DOCTYPE html><html class=\"govuk-template\"><head><title>Maintainance</title></head></html>", pageFetchSkipPage, false},
		}

		for _, tc := range cases {
			retryQueue.requests = nil
			client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.statusCode, Body: io.NopCloser(strings.NewReader(tc.body)), Header: make(http.Header)}, nil
			}))

			got := pricesFeed.fetchPageFromAPI(context.Background(), client, 6, rateLimiter)
			if got != tc.want {
				t.Fatalf("pricesFeed.fetchPageFromAPI() = %v, want %v", got, tc.want)
			}
			if (len(retryQueue.requests) > 0) != tc.wantQueued {
				t.Fatalf("queue state mismatch for status %d", tc.statusCode)
			}
		}
	})

	t.Run("body read error queues retry", func(t *testing.T) {
		retryQueue.requests = nil
		client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: failingReadCloser{}, Header: make(http.Header)}, nil
		}))

		if got := pricesFeed.fetchPageFromAPI(context.Background(), client, 7, rateLimiter); got != pageFetchRetryLater {
			t.Fatalf("expected retry-later when body read fails, got %v", got)
		}
		if len(retryQueue.requests) != 1 {
			t.Fatalf("expected one queued retry, got %d", len(retryQueue.requests))
		}
	})

	t.Run("high node id count not last page", func(t *testing.T) {
		highCountBody := pageWithNodeIDs(fullPageNodeIDCount)
		client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(highCountBody)), Header: make(http.Header)}, nil
		}))

		if got := pricesFeed.fetchPageFromAPI(context.Background(), client, 8, rateLimiter); got != pageFetchContinue {
			t.Fatalf("expected continue when node_id count meets threshold, got %v", got)
		}
	})
}

func TestFetchPageLastPageDetection(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	withTempWorkingDir(t)

	rateLimiter := time.NewTicker(1 * time.Millisecond)
	defer rateLimiter.Stop()

	t.Run("zero node ids are skipped as transient", func(t *testing.T) {
		pricesFeed.maxPagesPerCycle = defaultMaxPagesPerCycle

		client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}")), Header: make(http.Header)}, nil
		}))

		if got := pricesFeed.fetchPageFromAPI(context.Background(), client, 5, rateLimiter); got != pageFetchSkipPage {
			t.Fatalf("expected skipped page when page contains no node_id in 200 response, got %v", got)
		}

		if learned := pricesFeed.maxPages(); learned != defaultMaxPagesPerCycle {
			t.Fatalf("expected learned prices cap to remain default %d after zero-node-id 200 response, got %d", defaultMaxPagesPerCycle, learned)
		}
	})

	t.Run("low node id count is not treated as last page", func(t *testing.T) {
		pricesFeed.maxPagesPerCycle = defaultMaxPagesPerCycle

		body := pageWithNodeIDs(fullPageNodeIDCount - 1)
		client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		}))

		if got := pricesFeed.fetchPageFromAPI(context.Background(), client, 7, rateLimiter); got != pageFetchContinue {
			t.Fatalf("expected continue when node_id count is below threshold, got %v", got)
		}

		if learned := pricesFeed.maxPages(); learned != defaultMaxPagesPerCycle {
			t.Fatalf("expected learned prices cap to remain default %d, got %d", defaultMaxPagesPerCycle, learned)
		}
	})
}

func TestFetchStationsPageDoesNotWrite500DumpFile(t *testing.T) {
	originalQueue := retryQueue
	retryQueue = &pageRetryQueue{requests: make([]pageRetry, 0)}
	t.Cleanup(func() { retryQueue = originalQueue })

	withTempWorkingDir(t)
	rateLimiter := time.NewTicker(1 * time.Millisecond)
	defer rateLimiter.Stop()

	client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusInternalServerError,
			Body:       io.NopCloser(strings.NewReader("stations server error body")),
			Header:     make(http.Header),
		}, nil
	}))

	got := stationsFeed.fetchPageFromAPI(context.Background(), client, 11, rateLimiter)
	if got != pageFetchRetryLater {
		t.Fatalf("expected retry-later for 500 response, got %v", got)
	}

	errorDir := filepath.Join("json", "errors")
	if _, err := os.Stat(errorDir); err == nil {
		t.Fatalf("expected no error dump directory to be created, but %s exists", errorDir)
	} else if !os.IsNotExist(err) {
		t.Fatalf("expected not-exist for error dump directory, got: %v", err)
	}
}

func TestFetchPricesPageDoesNotWrite500DumpFile(t *testing.T) {
	originalQueue := retryQueue
	retryQueue = &pageRetryQueue{requests: make([]pageRetry, 0)}
	t.Cleanup(func() { retryQueue = originalQueue })

	withTempWorkingDir(t)
	rateLimiter := time.NewTicker(1 * time.Millisecond)
	defer rateLimiter.Stop()

	client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusInternalServerError,
			Body:       io.NopCloser(strings.NewReader("prices server error body")),
			Header:     make(http.Header),
		}, nil
	}))

	got := pricesFeed.fetchPageFromAPI(context.Background(), client, 12, rateLimiter)
	if got != pageFetchRetryLater {
		t.Fatalf("expected retry-later for 500 response, got %v", got)
	}

	errorDir := filepath.Join("json", "errors")
	if _, err := os.Stat(errorDir); err == nil {
		t.Fatalf("expected no error dump directory to be created, but %s exists", errorDir)
	} else if !os.IsNotExist(err) {
		t.Fatalf("expected not-exist for error dump directory, got: %v", err)
	}
}

// Rejected credentials end the cycle like skipped pages, but also count
// towards the failure backoff and are not queued for retry.
func TestFeedRunBacksOffOnRejectedCredentials(t *testing.T) {
	forEachFeed(t, func(t *testing.T, f *feed) {
		var backoffs []time.Duration
		f.backoffWait = func(d time.Duration) <-chan time.Time {
			backoffs = append(backoffs, d)
			return firedChan()
		}
		pages, cooldownWaited := runFeedWithPages(t, f, func(int, func()) pageFetchResult {
			return pageFetchAuthFailed
		})
		if len(pages) != maxConsecutiveSkippedPages {
			t.Fatalf("expected the cycle to end after %d rejected pages, got pages %v", maxConsecutiveSkippedPages, pages)
		}
		if !cooldownWaited {
			t.Fatal("expected the feed to wait out its cooldown after the cycle ended")
		}
		if len(backoffs) != 1 || backoffs[0] != f.failureBackoff {
			t.Fatalf("expected one backoff of %v after the third rejection, got %v", f.failureBackoff, backoffs)
		}
	})
}

func TestHandleErrorStatusRejectedCredentials(t *testing.T) {
	originalQueue := retryQueue
	t.Cleanup(func() { retryQueue = originalQueue })
	retryQueue = &pageRetryQueue{}

	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		resp := &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("denied"))}
		if got := pricesFeed.handleErrorStatus(resp, 2); got != pageFetchAuthFailed {
			t.Fatalf("status %d: expected pageFetchAuthFailed, got %v", status, got)
		}
	}
	if retryQueue.size() != 0 {
		t.Fatalf("expected no retries queued for rejected credentials, got %d", retryQueue.size())
	}
}

// A large 500 body is still checked in full for a maintenance page, but only
// a short preview is logged.
func TestHandleErrorStatusLogsShortPreviewOfLargeBody(t *testing.T) {
	originalQueue := retryQueue
	t.Cleanup(func() { retryQueue = originalQueue })
	retryQueue = &pageRetryQueue{}

	var logs syncBuffer
	originalOut := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(originalOut) })

	body := `{"error":"` + strings.Repeat("x", 100000) + `"}`
	resp := &http.Response{StatusCode: http.StatusInternalServerError, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
	if got := pricesFeed.handleErrorStatus(resp, 3); got != pageFetchRetryLater {
		t.Fatalf("expected pageFetchRetryLater, got %v", got)
	}
	if n := len(logs.String()); n > 2000 {
		t.Fatalf("expected a short log line, got %d bytes of logs", n)
	}

	maintenance := "<!doctype html><html><head>" + strings.Repeat(" ", 5000) + "</head><body>GOV.UK service under maintenance</body></html>"
	resp = &http.Response{StatusCode: http.StatusInternalServerError, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(maintenance))}
	if got := pricesFeed.handleErrorStatus(resp, 3); got != pageFetchSkipPage {
		t.Fatalf("expected a maintenance page past the first 2 KB to be detected, got %v", got)
	}
}

// pageWithNodeIDs returns a valid page body with n records.
func pageWithNodeIDs(n int) string {
	records := make([]string, n)
	for i := range records {
		records[i] = fmt.Sprintf(`{"node_id":"n%d"}`, i)
	}
	return "[" + strings.Join(records, ",") + "]"
}

// A 200 body that mentions node_id but is not a valid page (e.g. an error
// message) must not replace the good copy on disk or count as data.
func TestFetchPageSkipsUndecodablePage(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	withTempWorkingDir(t)
	originalQueue := retryQueue
	retryQueue = &pageRetryQueue{}
	t.Cleanup(func() { retryQueue = originalQueue })

	if _, err := writePageFile(testPricePageJSON, 1, "prices"); err != nil {
		t.Fatal(err)
	}
	badBody := `{"success":false,"message":"invalid node_id filter"}`
	client := testOAuthClientWithRoundTripper(roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(badBody))}, nil
	}))
	rateLimiter := time.NewTicker(time.Millisecond)
	defer rateLimiter.Stop()

	if got := pricesFeed.fetchPageFromAPI(context.Background(), client, 1, rateLimiter); got != pageFetchSkipPage {
		t.Fatalf("expected pageFetchSkipPage, got %v", got)
	}
	if got := pricesFeed.retryPageFromAPI(context.Background(), client, 1); !got {
		t.Fatal("expected the retry to be dropped")
	}
	content, err := os.ReadFile(filepath.Join(pageFilesDir, pageFileName("prices", 1)))
	if err != nil || string(content) != testPricePageJSON {
		t.Fatalf("expected the good page file to be kept, got %q (err %v)", content, err)
	}
}

// blockingRoundTripper holds every request until its context is canceled,
// like a gov API that has stopped answering.
func blockingRoundTripper(started chan<- struct{}) roundTripFunc {
	return func(req *http.Request) (*http.Response, error) {
		started <- struct{}{}
		<-req.Context().Done()
		return nil, req.Context().Err()
	}
}

// Shutdown must cancel a page request that is waiting on the API, instead of
// waiting for the 120s client timeout, and must not queue it for retry.
func TestFetchPageFromAPICancelsInFlightRequestOnShutdown(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	retryQueue.mu.Lock()
	retryQueue.requests = nil
	retryQueue.mu.Unlock()

	started := make(chan struct{}, 1)
	client := testOAuthClientWithRoundTripper(blockingRoundTripper(started))
	rateLimiter := time.NewTicker(time.Millisecond)
	defer rateLimiter.Stop()

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan pageFetchResult, 1)
	go func() { result <- pricesFeed.fetchPageFromAPI(ctx, client, 1, rateLimiter) }()

	<-started
	cancel()

	select {
	case got := <-result:
		if got != pageFetchCanceled {
			t.Fatalf("expected pageFetchCanceled, got %v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fetch did not return after shutdown")
	}
	if retryQueue.size() != 0 {
		t.Fatalf("expected no retry queued for a canceled fetch, got %d", retryQueue.size())
	}
}

func TestRetryPageFromAPICancelsInFlightRequestOnShutdown(t *testing.T) {
	started := make(chan struct{}, 1)
	client := testOAuthClientWithRoundTripper(blockingRoundTripper(started))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		pricesFeed.retryPageFromAPI(ctx, client, 1)
		close(done)
	}()

	<-started
	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("retry did not return after shutdown")
	}
}

// A 404 on page 1 (e.g. a transient API glitch) ends the cycle, but there is
// no "last valid page" to learn from: the cached pages and the page cap must
// stay as they are, or one bad response would empty the site.
func TestFetchPage404OnFirstPageKeepsCachedPagesAndCap(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	withTempWorkingDir(t)

	for pageNum := 1; pageNum <= 2; pageNum++ {
		if !storePricePage(pageNum, testPricePageJSON, 3) {
			t.Fatalf("seeding page %d failed", pageNum)
		}
		if _, err := writePageFile(testPricePageJSON, pageNum, "prices"); err != nil {
			t.Fatalf("seeding page file %d: %v", pageNum, err)
		}
	}
	pricesFeed.learnMaxPagesFromTerminalPage(17)

	client := testOAuthClientWithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	}))
	rateLimiter := time.NewTicker(time.Millisecond)
	defer rateLimiter.Stop()

	if got := pricesFeed.fetchPageFromAPI(context.Background(), client, 1, rateLimiter); got != pageFetchFinalPage {
		t.Fatalf("expected pageFetchFinalPage, got %v", got)
	}

	pricePageCacheMu.Lock()
	cachedPages := len(pricePageCache)
	pricePageCacheMu.Unlock()
	if cachedPages != 2 {
		t.Fatalf("expected both cached pages to be kept, got %d", cachedPages)
	}
	for pageNum := 1; pageNum <= 2; pageNum++ {
		if _, err := os.Stat(filepath.Join(pageFilesDir, pageFileName("prices", pageNum))); err != nil {
			t.Fatalf("expected page file %d to be kept: %v", pageNum, err)
		}
	}
	if got, want := pricesFeed.maxPages(), 17+learnedMaxPagesBuffer; got != want {
		t.Fatalf("expected the learned page cap to stay %d, got %d", want, got)
	}
}
