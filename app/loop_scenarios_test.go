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
}

// runOnePricesCycle runs pricesFeed.run until it finishes one cycle and
// asks to wait for the cooldown, then stops it.
func runOnePricesCycle(t *testing.T, api *fakeGovAPI, withCachedToken bool) loopRunResult {
	t.Helper()
	withTempWorkingDir(t)
	resetGlobalMemoryStateForTest()

	stubFeed(t, pricesFeed)
	pricesFeed.lastCycleComplete = time.Time{}
	globalRetryQueue.mu.Lock()
	origQueue := globalRetryQueue.requests
	globalRetryQueue.requests = nil
	globalRetryQueue.mu.Unlock()
	t.Cleanup(func() {
		globalRetryQueue.mu.Lock()
		globalRetryQueue.requests = origQueue
		globalRetryQueue.mu.Unlock()
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var once sync.Once
	pricesFeed.cycleWait = func(time.Duration) <-chan time.Time {
		once.Do(cancel) // first cooldown == end of first cycle
		return make(chan time.Time)
	}
	pricesFeed.fetchPage = pricesFeed.fetchPageFromAPI

	client := NewOAuthClient("https://example.test/token", "id", "secret", "scope", true)
	client.httpClient = &http.Client{Transport: api}
	if withCachedToken {
		client.token = &TokenData{AccessToken: "cached"}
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
	res.retryQueueLen = globalRetryQueue.Len()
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
		}, int64(defaultMaxPagesPerCycle)},
		{"API ignores batch-number (same full page forever)", func(int) (*http.Response, error) {
			return httpResp(200, fullPricesPage(1)), nil
		}, int64(defaultMaxPagesPerCycle)},
		{"500 empty body on every page", func(int) (*http.Response, error) { return httpResp(500, ""), nil }, int64(defaultMaxPagesPerCycle)},
		{"429 on every page", func(int) (*http.Response, error) { return httpResp(429, ""), nil }, int64(defaultMaxPagesPerCycle)},
		{"403 on every page", func(int) (*http.Response, error) { return httpResp(403, ""), nil }, 6}, // 3 pages x (request + 1 auth retry)
		{"network error on every request (ISP down)", func(int) (*http.Response, error) {
			return nil, errors.New("dial tcp: connect: network is unreachable")
		}, int64(defaultMaxPagesPerCycle)},
		{"404 on page 1", func(int) (*http.Response, error) { return httpResp(404, ""), nil }, 1},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			api := &fakeGovAPI{respond: sc.respond}
			res := runOnePricesCycle(t, api, true)
			t.Logf("api_requests=%d token_requests=%d retry_queue=%d", res.apiRequests, res.tokenRequests, res.retryQueueLen)
			if res.timedOut {
				t.Fatalf("loop did not reach cooldown within 10s: possible unbounded loop (api_requests=%d)", res.apiRequests)
			}
			if res.apiRequests > sc.maxRequests {
				t.Fatalf("one cycle made %d API requests, expected <= %d", res.apiRequests, sc.maxRequests)
			}
		})
	}
}

// A token response whose expires_in is missing/0/short means the cached token
// is never reused: every API call first hits the token endpoint (those calls
// are NOT rate-limited by the ticker).
func TestLoopScenarios_TokenWithoutExpiryRefetchesEveryRequest(t *testing.T) {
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
	if res.tokenRequests < res.apiRequests {
		t.Logf("token reused (good)")
	} else {
		t.Logf("NOTE: token endpoint hit %d times for %d API requests (token never cached)", res.tokenRequests, res.apiRequests)
	}
}

// If the real number of pages grows beyond the learned cap, pages above it are
// never fetched again because the cap only changes when a 404 is seen.
func TestLoopScenarios_LearnedCapNeverGrows(t *testing.T) {
	pages := 16
	api := &fakeGovAPI{respond: func(p int) (*http.Response, error) {
		if p > pages {
			return httpResp(404, ""), nil
		}
		return httpResp(200, fullPricesPage(p)), nil
	}}
	runOnePricesCycle(t, api, true)
	capAfterFirst := pricesFeed.maxPages()

	// Dataset grows to 25 pages. Run another cycle without resetting the cap.
	pages = 25
	learned := pricesFeed.maxPages()

	api2 := &fakeGovAPI{respond: api.respond}
	// runOnePricesCycle resets global memory (and cap) so re-apply it.
	withTempWorkingDir(t)
	res := func() loopRunResult {
		origReset := learned
		r := runOnePricesCycleWithCap(t, api2, origReset)
		return r
	}()
	t.Logf("cap after first cycle=%d, second cycle api_requests=%d (real pages=%d)", capAfterFirst, res.apiRequests, pages)
	savedPricesPagesMutex.Lock()
	_, has25 := savedPricesPages[25]
	savedPricesPagesMutex.Unlock()
	if !has25 {
		t.Errorf("BUG: page 25 was never fetched; cycle stopped at learned cap %d and the cap can only change on a 404", learned)
	}
}

func runOnePricesCycleWithCap(t *testing.T, api *fakeGovAPI, capValue int) loopRunResult {
	t.Helper()
	// Wrap: reset happens inside runOnePricesCycle, so set the cap from inside
	// the fake on the first request.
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
