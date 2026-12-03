package main

// Scenario tests: run the REAL feed.run loop (real fetchPageFromAPI, real
// OAuthClient.Do, real retry queue) against a fake Fuel Finder API, and count how many upstream requests one cycle makes before
// the loop goes into its cooldown wait.
//
// If the loop could spin forever on a bad upstream response, these
// tests would hang (and hit the per-test deadline) or report huge request
// counts. The rate limiter is a 1ms ticker here so a full cycle takes
// milliseconds; in production each request costs one 3s tick.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeGovAPI struct {
	apiRequests   atomic.Int64
	tokenRequests atomic.Int64
	// respond is called for every non-token request with the batch number.
	respond func(page int) (*http.Response, error)
	// tokenBody overrides the token endpoint response body.
	tokenBody string
}

func httpResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
	}
}

func (f *fakeGovAPI) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.Contains(req.URL.Path, "oauth") || req.URL.Host == "example.test" {
		f.tokenRequests.Add(1)
		body := f.tokenBody
		if body == "" {
			body = `{"success":true,"data":{"access_token":"t","expires_in":3600}}`
		}
		return httpResp(200, body), nil
	}
	f.apiRequests.Add(1)
	var page int
	_, _ = fmt.Sscanf(req.URL.Query().Get("batch-number"), "%d", &page)
	return f.respond(page)
}

func fullPricesPage(page int) string {
	var b strings.Builder
	b.WriteString("[")
	for i := 0; i < 500; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"node_id":"p%d-%d","fuel_prices":[{"fuel_type":"E10","price":150.9}]}`, page, i)
	}
	b.WriteString("]")
	return b.String()
}

type loopRunResult struct {
	apiRequests   int64
	tokenRequests int64
	retryQueueLen int
	timedOut      bool
	backoffs      []time.Duration // pauses run asked for after failures, in order
}

func (r loopRunResult) totalBackoff() time.Duration {
	var total time.Duration
	for _, d := range r.backoffs {
		total += d
	}
	return total
}

// runOnePricesCycle runs pricesFeed.run until it finishes one cycle and
// asks to wait for the cooldown, then stops it.
func runOnePricesCycle(t *testing.T, api *fakeGovAPI, withCachedToken bool) loopRunResult {
	t.Helper()
	withTempWorkingDir(t)
	resetGlobalMemoryStateForTest()

	stubFeed(t, pricesFeed)
	pricesFeed.lastCycleComplete = time.Time{}
	retryQueue.mu.Lock()
	origQueue := retryQueue.requests
	retryQueue.requests = nil
	retryQueue.mu.Unlock()
	t.Cleanup(func() {
		retryQueue.mu.Lock()
		retryQueue.requests = origQueue
		retryQueue.mu.Unlock()
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var once sync.Once
	pricesFeed.cycleWait = func(time.Duration) <-chan time.Time {
		once.Do(cancel) // first cooldown == end of first cycle
		return make(chan time.Time)
	}
	pricesFeed.fetchPage = pricesFeed.fetchPageFromAPI

	// Record failure backoffs instead of sleeping through them.
	var backoffsMu sync.Mutex
	var backoffs []time.Duration
	pricesFeed.backoffWait = func(d time.Duration) <-chan time.Time {
		backoffsMu.Lock()
		backoffs = append(backoffs, d)
		backoffsMu.Unlock()
		return firedChan()
	}

	client := newOAuthClient("https://example.test/token", "id", "secret", "scope", true)
	client.httpClient = &http.Client{Transport: api}
	if withCachedToken {
		client.token = &tokenData{AccessToken: "cached"}
		client.expiresAt = time.Now().Add(2 * time.Hour)
	}

	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()

	done := make(chan struct{})
	go func() {
		pricesFeed.run(ctx, client, ticker)
		close(done)
	}()

	res := loopRunResult{}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		res.timedOut = true
		cancel()
		<-done
	}
	res.apiRequests = api.apiRequests.Load()
	res.tokenRequests = api.tokenRequests.Load()
	res.retryQueueLen = retryQueue.size()
	backoffsMu.Lock()
	res.backoffs = append([]time.Duration(nil), backoffs...)
	backoffsMu.Unlock()
	return res
}

func TestLoopScenarios_PricesCycleIsAlwaysBounded(t *testing.T) {
	scenarios := []struct {
		name    string
		respond func(page int) (*http.Response, error)
		// maxRequests is the upper bound we expect for ONE cycle.
		maxRequests int64
	}{
		{"healthy: 16 pages then 404", func(p int) (*http.Response, error) {
			if p > 16 {
				return httpResp(404, `{"message":"not found"}`), nil
			}
			return httpResp(200, fullPricesPage(p)), nil
		}, 17},
		{"blank 200 body on every page", func(int) (*http.Response, error) { return httpResp(200, ""), nil }, 3},
		{"200 with empty JSON array", func(int) (*http.Response, error) { return httpResp(200, "[]"), nil }, 3},
		{"200 with {success:true,data:[]}", func(int) (*http.Response, error) {
			return httpResp(200, `{"success":true,"data":[]}`), nil
		}, 3},
		{"200 with HTML maintenance page", func(int) (*http.Response, error) {
			return httpResp(200, "<!doctype html><html><body>GOV.UK service under maintenance</body></html>"), nil
		}, 3},
		{"200 that contains node_id but is not valid JSON", func(int) (*http.Response, error) {
			return httpResp(200, `garbage "node_id" garbage`), nil
		}, 3}, // undecodable pages are skipped, and 3 skips end the cycle
		{"API ignores batch-number (same full page forever)", func(int) (*http.Response, error) {
			return httpResp(200, fullPricesPage(1)), nil
		}, int64(defaultMaxPagesPerCycle)},
		{"500 empty body on every page", func(int) (*http.Response, error) { return httpResp(500, ""), nil }, int64(defaultMaxPagesPerCycle)},
		{"429 on every page", func(int) (*http.Response, error) { return httpResp(429, ""), nil }, int64(defaultMaxPagesPerCycle)},
		{"403 on every page", func(int) (*http.Response, error) { return httpResp(403, ""), nil }, 3}, // 3 rejected pages end the cycle; 403 is not retried with a new token
		{"401 on every page", func(int) (*http.Response, error) { return httpResp(401, ""), nil }, 6}, // 3 pages x (request + 1 retry with a new token)
		{"network error on every request (ISP down)", func(int) (*http.Response, error) {
			return nil, errors.New("dial tcp: connect: network is unreachable")
		}, int64(defaultMaxPagesPerCycle)},
		{"404 on page 1", func(int) (*http.Response, error) { return httpResp(404, ""), nil }, 1},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			api := &fakeGovAPI{respond: sc.respond}
			res := runOnePricesCycle(t, api, true)
			t.Logf("api_requests=%d token_requests=%d retry_queue=%d backoffs=%d total_backoff=%v", res.apiRequests, res.tokenRequests, res.retryQueueLen, len(res.backoffs), res.totalBackoff())
			if res.timedOut {
				t.Fatalf("loop did not reach cooldown within 10s: possible unbounded loop (api_requests=%d)", res.apiRequests)
			}
			if res.apiRequests > sc.maxRequests {
				t.Fatalf("one cycle made %d API requests, expected <= %d", res.apiRequests, sc.maxRequests)
			}
		})
	}
}

// During an outage (every page fails with a retriable error) the feed must
// back off: no pause for the first failures, then doubling pauses capped at
// the feed's maximum, so it makes only a handful of requests per hour.
func TestLoopScenarios_OutageBacksOff(t *testing.T) {
	outages := []struct {
		name    string
		respond func(int) (*http.Response, error)
	}{
		{"500 on every page", func(int) (*http.Response, error) { return httpResp(500, ""), nil }},
		{"429 on every page", func(int) (*http.Response, error) { return httpResp(429, ""), nil }},
		{"network down", func(int) (*http.Response, error) { return nil, errors.New("network is unreachable") }},
	}

	for _, o := range outages {
		t.Run(o.name, func(t *testing.T) {
			res := runOnePricesCycle(t, &fakeGovAPI{respond: o.respond}, true)
			if res.timedOut {
				t.Fatal("loop did not finish")
			}

			// Every failure from the 3rd onwards is followed by a pause.
			wantBackoffs := int(res.apiRequests) - (failuresBeforeBackoff - 1)
			if len(res.backoffs) != wantBackoffs {
				t.Fatalf("expected %d backoffs for %d failed requests, got %d", wantBackoffs, res.apiRequests, len(res.backoffs))
			}
			want := []time.Duration{2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute}
			for i, d := range want {
				if res.backoffs[i] != d {
					t.Fatalf("backoff %d = %v, want %v (all: %v...)", i, res.backoffs[i], d, res.backoffs[:len(want)])
				}
			}

			perHour := float64(res.apiRequests) / res.totalBackoff().Hours()
			t.Logf("%d requests over %v of backoff = %.1f requests/hour", res.apiRequests, res.totalBackoff().Round(time.Minute), perHour)
			if perHour > 5 {
				t.Fatalf("expected at most ~4 requests/hour during an outage, got %.1f", perHour)
			}
		})
	}
}

// A Retry-After header is honoured even before the failure threshold, and
// capped at the feed's maximum backoff.
func TestLoopScenarios_RetryAfterIsHonoured(t *testing.T) {
	for _, tc := range []struct {
		header string
		want   time.Duration
	}{
		{"600", 10 * time.Minute},
		{"86400", pricesMaxFailureBackoff},
	} {
		t.Run(tc.header, func(t *testing.T) {
			api := &fakeGovAPI{respond: func(p int) (*http.Response, error) {
				if p == 1 {
					r := httpResp(429, "")
					r.Header.Set("Retry-After", tc.header)
					return r, nil
				}
				if p > 3 {
					return httpResp(404, ""), nil
				}
				return httpResp(200, fullPricesPage(p)), nil
			}}
			res := runOnePricesCycle(t, api, true)
			if len(res.backoffs) != 1 || res.backoffs[0] != tc.want {
				t.Fatalf("expected one backoff of %v after the 429, got %v", tc.want, res.backoffs)
			}
		})
	}
}

// A token response without expires_in is assumed to last
// defaultTokenLifetime, so the token is reused instead of being fetched again
// before every API call.
func TestLoopScenarios_TokenWithoutExpiryIsReused(t *testing.T) {
	api := &fakeGovAPI{
		tokenBody: `{"success":true,"data":{"access_token":"t"}}`, // no expires_in
		respond: func(p int) (*http.Response, error) {
			if p > 16 {
				return httpResp(404, ""), nil
			}
			return httpResp(200, fullPricesPage(p)), nil
		},
	}
	res := runOnePricesCycle(t, api, false)
	t.Logf("api_requests=%d token_requests=%d", res.apiRequests, res.tokenRequests)
	if res.timedOut {
		t.Fatal("loop did not finish")
	}
	if res.tokenRequests != 1 {
		t.Fatalf("expected the token to be fetched once and reused (default lifetime %v), got %d token requests for %d API requests", defaultTokenLifetime, res.tokenRequests, res.apiRequests)
	}
}

// When the dataset grows past the cap learned from the last 404, the cap
// must grow with it so the new pages are still fetched.
func TestLoopScenarios_LearnedCapGrowsWithDataset(t *testing.T) {
	pages := 16
	respond := func(p int) (*http.Response, error) {
		if p > pages {
			return httpResp(404, ""), nil
		}
		return httpResp(200, fullPricesPage(p)), nil
	}

	runOnePricesCycle(t, &fakeGovAPI{respond: respond}, true)
	learned := pricesFeed.maxPages()
	if learned != 16+learnedMaxPagesBuffer {
		t.Fatalf("expected cap %d learned from the 404 on page 17, got %d", 16+learnedMaxPagesBuffer, learned)
	}

	// The dataset grows to 25 pages; run another cycle starting from the
	// learned cap (runOnePricesCycle resets global state, so re-apply it).
	pages = 25
	res := runOnePricesCycleWithCap(t, &fakeGovAPI{respond: respond}, learned)
	t.Logf("cap before=%d, second cycle api_requests=%d, cap after=%d", learned, res.apiRequests, pricesFeed.maxPages())

	pricePageCacheMu.Lock()
	_, has25 := pricePageCache[25]
	pricePageCacheMu.Unlock()
	if !has25 {
		t.Fatalf("page 25 was never fetched; the cycle stopped at the old cap %d", learned)
	}
	if res.apiRequests != 26 {
		t.Fatalf("expected 25 pages + 1 terminal 404 = 26 requests, got %d", res.apiRequests)
	}
	if got := pricesFeed.maxPages(); got != 25+learnedMaxPagesBuffer {
		t.Fatalf("expected cap relearned as %d from the new 404, got %d", 25+learnedMaxPagesBuffer, got)
	}
}

func runOnePricesCycleWithCap(t *testing.T, api *fakeGovAPI, capValue int) loopRunResult {
	t.Helper()
	// runOnePricesCycle resets global state, so set the cap from inside the
	// fake on the first request.
	var once sync.Once
	inner := api.respond
	api.respond = func(p int) (*http.Response, error) {
		once.Do(func() {
			pricesFeed.mu.Lock()
			pricesFeed.maxPagesPerCycle = capValue
			pricesFeed.mu.Unlock()
		})
		return inner(p)
	}
	return runOnePricesCycle(t, api, true)
}
