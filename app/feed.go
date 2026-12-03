// A feed is one of the two paged Fuel Finder datasets (stations or prices).
// Each feed has its own worker goroutine (feed.run) that walks the pages
// batch-number=1,2,3... until the API says there are no more, then waits for
// the feed's cooldown and starts again. Failed pages go to the shared retry
// queue (retry_queue.go).
//
// The two feeds share one rate limiter ticker with the retry worker, so all
// upstream page requests together are limited to one per tick.
package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// RequestType identifies which dataset a page belongs to.
type RequestType string

const (
	RequestTypeStationsPage RequestType = "stations_page"
	RequestTypePricesPage   RequestType = "prices_page"
)

const (
	stationsCycleCooldown = 6 * time.Hour
	pricesCycleCooldown   = 5 * time.Minute

	// A cycle ends early after this many skipped pages in a row.
	maxConsecutiveSkippedPages = 3
)

type pageFetchResult int

const (
	// The most pages a cycle will ever fetch. Also the cap until a 404 teaches
	// the feed how many pages there really are.
	defaultMaxPagesPerCycle = 200
	learnedMaxPagesBuffer   = 3
)

const (
	pageFetchContinue   pageFetchResult = iota // page had data and was stored: go to the next page
	pageFetchRetryLater                        // page failed and was queued for retry: go to the next page
	pageFetchFinalPage                         // API said there are no more pages: end the cycle
	pageFetchSkipPage                          // page unusable and not worth retrying: go to the next page
	pageFetchCanceled                          // shutdown requested while waiting to fetch
)

type feed struct {
	name          string // "stations" or "prices": used in cache file names
	label         string // "STATIONS" or "PRICES": used in log lines
	requestType   RequestType
	apiURL        string // page URL without the batch-number parameter
	cycleCooldown time.Duration

	// Swappable in tests.
	cycleWait func(time.Duration) <-chan time.Time
	fetchPage func(ctx context.Context, client *OAuthClient, pageNum int, rateLimiter *time.Ticker) pageFetchResult
	retryPage func(client *OAuthClient, pageNum int) bool

	mu                sync.RWMutex
	lastCycleComplete time.Time
	maxPagesPerCycle  int
}

func newFeed(name string, requestType RequestType, apiURL string, cycleCooldown time.Duration) *feed {
	f := &feed{
		name:             name,
		label:            strings.ToUpper(name),
		requestType:      requestType,
		apiURL:           apiURL,
		cycleCooldown:    cycleCooldown,
		cycleWait:        time.After,
		maxPagesPerCycle: defaultMaxPagesPerCycle,
	}
	f.fetchPage = f.fetchPageFromAPI
	f.retryPage = f.retryPageFromAPI
	return f
}

const fuelFinderAPIBaseURL = "https://www.fuel-finder.service.gov.uk/api/v1"

var (
	stationsFeed = newFeed("stations", RequestTypeStationsPage, fuelFinderAPIBaseURL+"/pfs", stationsCycleCooldown)
	pricesFeed   = newFeed("prices", RequestTypePricesPage, fuelFinderAPIBaseURL+"/pfs/fuel-prices", pricesCycleCooldown)
	allFeeds     = []*feed{stationsFeed, pricesFeed}
)

func (f *feed) logf(format string, args ...any) {
	log.Printf("["+f.label+"] "+format, args...)
}

func (f *feed) pageURL(pageNum int) string {
	return fmt.Sprintf("%s?batch-number=%d", f.apiURL, pageNum)
}

// ---------------------------------------------------------------------------
// Cycle state
// ---------------------------------------------------------------------------

func (f *feed) lastCompleted() time.Time {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.lastCycleComplete
}

func (f *feed) markCycleComplete() {
	f.mu.Lock()
	f.lastCycleComplete = time.Now()
	f.mu.Unlock()
}

// cooldownRemaining is how long until the next cycle may start (0 if now).
func (f *feed) cooldownRemaining() time.Duration {
	lastComplete := f.lastCompleted()
	if lastComplete.IsZero() {
		return 0
	}
	return f.cycleCooldown - time.Since(lastComplete)
}

func (f *feed) maxPages() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.maxPagesPerCycle
}

// learnMaxPagesFromTerminalPage caps future cycles a few pages past the last
// page that existed.
func (f *feed) learnMaxPagesFromTerminalPage(terminalPage int) {
	if terminalPage < 1 {
		return
	}

	learnedCap := terminalPage + learnedMaxPagesBuffer
	f.mu.Lock()
	f.maxPagesPerCycle = learnedCap
	f.mu.Unlock()

	f.logf("Learned dynamic safety cap from terminal page %d: max pages now %d", terminalPage, learnedCap)
}

// raiseMaxPagesIfReached grows the cap when the last page it allows still
// had data, which means the dataset has grown past what the last 404 taught
// us. The cap never goes above defaultMaxPagesPerCycle.
func (f *feed) raiseMaxPagesIfReached(pageWithData int) {
	f.mu.Lock()
	oldCap := f.maxPagesPerCycle
	newCap := min(pageWithData+learnedMaxPagesBuffer, defaultMaxPagesPerCycle)
	if pageWithData < oldCap || newCap <= oldCap {
		f.mu.Unlock()
		return
	}
	f.maxPagesPerCycle = newCap
	f.mu.Unlock()

	f.logf("Page %d at the safety cap still had data, raising max pages from %d to %d", pageWithData, oldCap, newCap)
}

// ---------------------------------------------------------------------------
// Worker loop
// ---------------------------------------------------------------------------

// run fetches pages until ctx is canceled.
func (f *feed) run(ctx context.Context, client *OAuthClient, rateLimiter *time.Ticker) {
	currentPage := 1
	var cycleStartTime time.Time
	consecutiveSkippedPages := 0

	restartCycle := func(format string, args ...any) {
		f.markCycleComplete()
		f.logf(format, args...)
		currentPage = 1
		consecutiveSkippedPages = 0
	}

	goToNextPage := func() {
		currentPage++
		if maxPages := f.maxPages(); currentPage > maxPages {
			restartCycle("Ending cycle at safety page cap (%d), duration %v, restarting from page 1", maxPages, time.Since(cycleStartTime))
		}
	}

	for {
		select {
		case <-ctx.Done():
			f.logf("Shutdown requested, stopping fetch worker")
			return
		default:
		}

		if currentPage == 1 {
			startCycle, canceled := f.waitForCycleWindow(ctx)
			if canceled {
				f.logf("Shutdown requested, stopping fetch worker")
				return
			}
			if !startCycle {
				continue
			}

			cycleStartTime = time.Now()
			f.logf("Starting new cycle from page 1")
		}

		switch f.fetchPage(ctx, client, currentPage, rateLimiter) {
		case pageFetchCanceled:
			f.logf("Shutdown requested, stopping fetch worker")
			return

		case pageFetchFinalPage:
			restartCycle("Reached final page, cycle completed in %v, restarting from page 1", time.Since(cycleStartTime))

		case pageFetchSkipPage:
			consecutiveSkippedPages++
			if consecutiveSkippedPages >= maxConsecutiveSkippedPages {
				restartCycle("Ending cycle after %d consecutive skipped page(s) (latest page %d), duration %v, restarting from page 1", consecutiveSkippedPages, currentPage, time.Since(cycleStartTime))
				continue
			}
			goToNextPage()

		case pageFetchContinue:
			consecutiveSkippedPages = 0
			f.raiseMaxPagesIfReached(currentPage)
			goToNextPage()

		case pageFetchRetryLater:
			consecutiveSkippedPages = 0
			goToNextPage()
		}
	}
}

// waitForCycleWindow returns startCycle=true if the cooldown has passed.
// Otherwise it sleeps out the cooldown and returns startCycle=false so the
// caller re-checks.
func (f *feed) waitForCycleWindow(ctx context.Context) (startCycle bool, canceled bool) {
	waitTime := f.cooldownRemaining()
	if waitTime <= 0 {
		return true, false
	}

	f.logf("Skipping cycle, waiting %v for %v limit", waitTime, f.cycleCooldown)
	select {
	case <-ctx.Done():
		return false, true
	case <-f.cycleWait(waitTime):
		return false, false
	}
}

// ---------------------------------------------------------------------------
// Fetching one page
// ---------------------------------------------------------------------------

// fetchPageFromAPI waits for the rate limiter, fetches one page, and stores it
// in memory and on disk.
func (f *feed) fetchPageFromAPI(ctx context.Context, client *OAuthClient, pageNum int, rateLimiter *time.Ticker) pageFetchResult {
	f.logf("Waiting for rate limiter before fetching page %d", pageNum)
	select {
	case <-ctx.Done():
		f.logf("Shutdown requested, aborting page %d fetch", pageNum)
		return pageFetchCanceled
	case <-rateLimiter.C:
	}

	f.logf("Fetching page %d", pageNum)
	req, _ := http.NewRequest("GET", f.pageURL(pageNum), nil)
	resp, err := client.Do(req)
	if err != nil {
		f.logf("Error making request for page %d: %v", pageNum, err)
		retryQueue.add(pageNum, f)
		return pageFetchRetryLater
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return f.handleErrorStatus(resp, pageNum)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		f.logf("Error reading response body for page %d: %v", pageNum, err)
		retryQueue.add(pageNum, f)
		return pageFetchRetryLater
	}
	bodyString := string(body)

	// A 200 without any node_id is treated as a transient anomaly rather than
	// the last page, so it does not shrink the learned page cap.
	nodeIDCount := strings.Count(bodyString, "node_id")
	if nodeIDCount == 0 {
		f.logf("Page %d contains no node_id occurrences in a 200 response, skipping page without terminal-page learning", pageNum)
		return pageFetchSkipPage
	}
	f.logf("Page %d contains %d node_id occurrences", pageNum, nodeIDCount)

	storePageInMemory(pageNum, bodyString, f.requestType, nodeIDCount)

	// Save the page to JSON so startup can reload cached responses into memory.
	if filePath, err := writePageFile(bodyString, pageNum, f.name); err != nil {
		f.logf("Error saving JSON file for page %d: %v", pageNum, err)
	} else {
		f.logf("Saved page %d to file: %s", pageNum, filepath.Base(filePath))
	}

	return pageFetchContinue
}

func (f *feed) handleErrorStatus(resp *http.Response, pageNum int) pageFetchResult {
	var body []byte
	if resp.StatusCode == http.StatusInternalServerError {
		body, _ = io.ReadAll(resp.Body)
	} else {
		body, _ = io.ReadAll(io.LimitReader(resp.Body, 2048))
	}

	if isMaintenancePage(body) {
		f.logf("API appears to be under maintenance (status %d, page %d)", resp.StatusCode, pageNum)
		return pageFetchSkipPage
	}

	f.logf("API returned status %d for page %d: %s", resp.StatusCode, pageNum, strings.TrimSpace(string(body)))

	switch {
	case resp.StatusCode == http.StatusNotFound:
		f.logf("Page %d returned 404, treating as last page", pageNum)
		clearCachedPagesAfterTerminalPage(pageNum-1, f.requestType)
		f.learnMaxPagesFromTerminalPage(pageNum - 1)
		return pageFetchFinalPage

	case isRetriableStatusCode(resp.StatusCode):
		retryQueue.add(pageNum, f)
		return pageFetchRetryLater

	default:
		f.logf("Non-retriable status %d on page %d, skipping page and continuing cycle", resp.StatusCode, pageNum)
		return pageFetchSkipPage
	}
}

// retryPageFromAPI fetches one page for the retry worker (the caller has
// already waited for the rate limiter). It returns true when the page should
// leave the retry queue, false when it should be retried again.
func (f *feed) retryPageFromAPI(client *OAuthClient, pageNum int) bool {
	logf := func(format string, args ...any) {
		log.Printf("[RETRY-"+f.label+"] "+format, args...)
	}

	logf("Fetching page %d", pageNum)
	req, _ := http.NewRequest("GET", f.pageURL(pageNum), nil)
	resp, err := client.Do(req)
	if err != nil {
		logf("Error making request for page %d: %v", pageNum, err)
		return false
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		logf("API returned status %d for page %d", resp.StatusCode, pageNum)
		switch {
		case resp.StatusCode == http.StatusNotFound:
			logf("Page %d returned 404, dropping retry as terminal", pageNum)
			return true
		case isRetriableStatusCode(resp.StatusCode):
			return false
		default:
			logf("Non-retriable status %d for page %d, dropping retry", resp.StatusCode, pageNum)
			return true
		}
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		logf("Error reading response body for page %d: %v", pageNum, err)
		return false
	}
	bodyString := string(body)

	// Like the main fetch path, a page without any node_id is not stored, so
	// it cannot overwrite a good cached copy on disk.
	nodeIDCount := strings.Count(bodyString, "node_id")
	if nodeIDCount == 0 {
		logf("Page %d contains no node_id occurrences, dropping retry without saving", pageNum)
		return true
	}
	logf("Page %d contains %d node_id occurrences", pageNum, nodeIDCount)
	storePageInMemory(pageNum, bodyString, f.requestType, nodeIDCount)

	filePath, err := writePageFile(bodyString, pageNum, f.name)
	if err != nil {
		logf("Error saving JSON file for page %d: %v", pageNum, err)
		return false
	}
	logf("Saved page %d to file: %s", pageNum, filepath.Base(filePath))
	return true
}

// ---------------------------------------------------------------------------
// Response classification
// ---------------------------------------------------------------------------

func isRetriableStatusCode(statusCode int) bool {
	if statusCode == http.StatusTooManyRequests {
		return true
	}

	return statusCode >= 500 && statusCode <= 599
}

// isMaintenancePage reports whether body looks like the GOV.UK HTML
// maintenance page rather than a JSON API response.
func isMaintenancePage(body []byte) bool {
	bodyString := strings.TrimSpace(string(body))
	if bodyString == "" {
		return false
	}

	lowerBody := strings.ToLower(bodyString)

	// Gov API responses should be JSON in normal operation.
	if strings.HasPrefix(lowerBody, "{") || strings.HasPrefix(lowerBody, "[") {
		return false
	}

	htmlSignals := 0
	if strings.Contains(lowerBody, "<!doctype html") {
		htmlSignals++
	}
	if strings.Contains(lowerBody, "<html") {
		htmlSignals++
	}
	if strings.Contains(lowerBody, "<head") || strings.Contains(lowerBody, "<body") {
		htmlSignals++
	}
	if strings.Contains(lowerBody, "govuk-template") || strings.Contains(lowerBody, "gov.uk") {
		htmlSignals++
	}

	// Match stems so we still detect common typos like "maintainance".
	hasMaintenanceIntent := strings.Contains(lowerBody, "mainten") || strings.Contains(lowerBody, "maintain")

	return htmlSignals >= 2 && hasMaintenanceIntent
}
