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
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	stationsCycleCooldown = 3 * time.Hour
	pricesCycleCooldown   = 5 * time.Minute

	// A cycle ends early after this many skipped pages in a row.
	maxConsecutiveSkippedPages = 3

	// After this many failed pages in a row (network error, 429, 5xx, 401/403) the
	// feed pauses before each further page, doubling the pause every time.
	failuresBeforeBackoff = 3

	stationsFailureBackoff    = 5 * time.Minute
	stationsMaxFailureBackoff = time.Hour
	pricesFailureBackoff      = 2 * time.Minute
	pricesMaxFailureBackoff   = 15 * time.Minute
)

const (
	// The most pages a cycle will ever fetch. Also the cap until a 404 teaches
	// the feed how many pages there really are.
	defaultMaxPagesPerCycle = 200
	// How far past the last page (learned from a 404) a cycle may go.
	learnedMaxPagesBuffer = 3
)

// pageFetchResult is what fetching one page means for the cycle.
type pageFetchResult int

const (
	pageFetchContinue   pageFetchResult = iota // page had data and was stored: go to the next page
	pageFetchRetryLater                        // page failed and was queued for retry: go to the next page
	pageFetchFinalPage                         // API said there are no more pages: end the cycle
	pageFetchSkipPage                          // page unusable and not worth retrying: go to the next page
	pageFetchCanceled                          // shutdown requested while waiting to fetch
	pageFetchAuthFailed                        // API rejected our credentials (401/403): not queued for retry, counts as a failure
)

// isFailure reports whether a result counts towards the failure backoff.
func (r pageFetchResult) isFailure() bool {
	return r == pageFetchRetryLater || r == pageFetchAuthFailed
}

type feed struct {
	name          string // "stations" or "prices": used in cache file names
	label         string // "STATIONS" or "PRICES": used in log lines
	apiURL        string // page URL without the batch-number parameter
	pages         pageStore
	cycleCooldown time.Duration

	// Pause after repeated failures: failureBackoff, doubling up to maxFailureBackoff.
	failureBackoff    time.Duration
	maxFailureBackoff time.Duration

	// Swappable in tests.
	cycleWait   func(time.Duration) <-chan time.Time
	backoffWait func(time.Duration) <-chan time.Time
	fetchPage   func(ctx context.Context, client *OAuthClient, pageNum int, rateLimiter *time.Ticker) pageFetchResult
	retryPage   func(ctx context.Context, client *OAuthClient, pageNum int) bool

	mu                sync.RWMutex
	lastCycleComplete time.Time
	lastCycleDuration time.Duration // how long the last completed cycle took, from page 1
	maxPagesPerCycle  int
	retryAfter        time.Duration // Retry-After from the last 429/5xx, used once by run
	backoffUntil      time.Time     // end of the current failure backoff, if any
}

// pageStore is where a feed puts the pages it fetches (page_cache.go).
type pageStore struct {
	save       func(pageNum int, body string, nodeIDCount int) bool // decode, cache and merge into the store; false if it did not decode
	clearAbove func(lastValidPage int)                              // forget pages past the last one
}

func newFeed(name string, apiURL string, pages pageStore, cycleCooldown, failureBackoff, maxFailureBackoff time.Duration) *feed {
	f := &feed{
		name:              name,
		label:             strings.ToUpper(name),
		apiURL:            apiURL,
		pages:             pages,
		cycleCooldown:     cycleCooldown,
		failureBackoff:    failureBackoff,
		maxFailureBackoff: maxFailureBackoff,
		cycleWait:         time.After,
		backoffWait:       time.After,
		maxPagesPerCycle:  defaultMaxPagesPerCycle,
	}
	f.fetchPage = f.fetchPageFromAPI
	f.retryPage = f.retryPageFromAPI
	return f
}

const fuelFinderAPIBaseURL = "https://www.fuel-finder.service.gov.uk/api/v1"

var (
	stationsFeed = newFeed("stations", fuelFinderAPIBaseURL+"/pfs",
		pageStore{save: storeStationPage, clearAbove: clearStationPagesAbove},
		stationsCycleCooldown, stationsFailureBackoff, stationsMaxFailureBackoff)
	pricesFeed = newFeed("prices", fuelFinderAPIBaseURL+"/pfs/fuel-prices",
		pageStore{save: storePricePage, clearAbove: clearPricePagesAbove},
		pricesCycleCooldown, pricesFailureBackoff, pricesMaxFailureBackoff)
	allFeeds = []*feed{stationsFeed, pricesFeed}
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

// lastCycle returns when the last cycle completed and how long it took (both
// zero before the first cycle completes).
func (f *feed) lastCycle() (completedAt time.Time, duration time.Duration) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.lastCycleComplete, f.lastCycleDuration
}

// markCycleComplete records that the cycle that began at startedAt is done.
func (f *feed) markCycleComplete(startedAt time.Time) {
	now := time.Now()
	f.mu.Lock()
	f.lastCycleComplete = now
	f.lastCycleDuration = now.Sub(startedAt)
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

// backoffRemaining is how long the feed is still backing off after repeated
// failures (0 if it is not). The retry worker holds this feed's retries until
// then. Retries do run during the normal cycle cooldown, which is when the
// rate limiter is otherwise idle.
func (f *feed) backoffRemaining() time.Duration {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return max(time.Until(f.backoffUntil), 0)
}

// noteRetryAfter records a Retry-After delay from the API for run to honour.
func (f *feed) noteRetryAfter(d time.Duration) {
	f.mu.Lock()
	f.retryAfter = d
	f.mu.Unlock()
}

// takeRetryAfter returns and clears the recorded Retry-After delay.
func (f *feed) takeRetryAfter() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	d := f.retryAfter
	f.retryAfter = 0
	return d
}

// backoffDelay is how long to pause after consecutiveFailures failed pages
// in a row, given the API's Retry-After (0 if none). It returns 0 when no
// pause is needed. The result never exceeds maxFailureBackoff.
func (f *feed) backoffDelay(consecutiveFailures int, retryAfter time.Duration) time.Duration {
	delay := time.Duration(0)
	if consecutiveFailures >= failuresBeforeBackoff {
		delay = f.failureBackoff
		for i := failuresBeforeBackoff; i < consecutiveFailures && delay < f.maxFailureBackoff; i++ {
			delay *= 2
		}
	}
	delay = max(delay, retryAfter)
	return min(delay, f.maxFailureBackoff)
}

// ---------------------------------------------------------------------------
// Worker loop
// ---------------------------------------------------------------------------

// run fetches pages until ctx is canceled.
func (f *feed) run(ctx context.Context, client *OAuthClient, rateLimiter *time.Ticker) {
	currentPage := 1
	var cycleStartTime time.Time
	consecutiveSkippedPages := 0
	// Not reset when a cycle ends, so an outage keeps backing off across cycles.
	consecutiveFailures := 0

	restartCycle := func(format string, args ...any) {
		f.markCycleComplete(cycleStartTime)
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

		result := f.fetchPage(ctx, client, currentPage, rateLimiter)
		if result.isFailure() {
			consecutiveFailures++
		} else {
			consecutiveFailures = 0
		}

		switch result {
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

		case pageFetchAuthFailed:
			// Like a skipped page, a few in a row end the cycle; unlike one,
			// it also counts towards the failure backoff below, so bad
			// credentials slow the feed down instead of repeating every cycle.
			consecutiveSkippedPages++
			if consecutiveSkippedPages >= maxConsecutiveSkippedPages {
				restartCycle("Ending cycle after %d consecutive rejected page(s) (latest page %d, credentials rejected), duration %v, restarting from page 1", consecutiveSkippedPages, currentPage, time.Since(cycleStartTime))
			} else {
				goToNextPage()
			}
		}

		if result.isFailure() {
			if delay := f.backoffDelay(consecutiveFailures, f.takeRetryAfter()); delay > 0 {
				f.logf("%d failed page(s) in a row, backing off for %v before page %d", consecutiveFailures, delay, currentPage)
				f.mu.Lock()
				f.backoffUntil = time.Now().Add(delay)
				f.mu.Unlock()
				select {
				case <-ctx.Done():
					f.logf("Shutdown requested, stopping fetch worker")
					return
				case <-f.backoffWait(delay):
				}
			}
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
	// The request carries ctx so shutdown cancels it instead of waiting for
	// the client timeout.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.pageURL(pageNum), nil)
	if err != nil {
		f.logf("Error building request for page %d: %v", pageNum, err)
		return pageFetchSkipPage
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			f.logf("Shutdown requested, abandoning page %d fetch", pageNum)
			return pageFetchCanceled
		}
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

	// An unusable 200 is skipped rather than treated as the last page, so it
	// does not shrink the learned page cap.
	if !f.storePageBody(f.logf, pageNum, string(body)) {
		return pageFetchSkipPage
	}
	return pageFetchContinue
}

// storePageBody stores a page the API returned with a 200: in memory, and on
// disk if page files are enabled. It reports false, storing nothing, if the
// body has no records (no node_id at all, or it does not decode, e.g. an
// error message that mentions node_id), so such a body never replaces a good
// copy of the page. A failed disk write is only logged: the page is already
// in memory, and fetching it again would not fix the disk.
func (f *feed) storePageBody(logf func(format string, args ...any), pageNum int, body string) bool {
	nodeIDCount := strings.Count(body, "node_id")
	if nodeIDCount == 0 {
		logf("Page %d contains no node_id occurrences in a 200 response, not storing it", pageNum)
		return false
	}
	logf("Page %d contains %d node_id occurrences", pageNum, nodeIDCount)

	if !f.pages.save(pageNum, body, nodeIDCount) {
		logf("Page %d did not decode as a %s page, not storing it", pageNum, f.name)
		return false
	}

	if !pageFilesEnabled {
		return true
	}
	if filePath, err := writePageFile(body, pageNum, f.name); err != nil {
		logf("Error saving JSON file for page %d: %v", pageNum, err)
	} else {
		logf("Saved page %d to file: %s", pageNum, filepath.Base(filePath))
	}
	return true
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

	f.logf("API returned status %d for page %d: %s", resp.StatusCode, pageNum, bodyPreview(body))

	switch {
	case resp.StatusCode == http.StatusNotFound:
		f.logf("Page %d returned 404, treating as last page", pageNum)
		f.pages.clearAbove(pageNum - 1)
		f.learnMaxPagesFromTerminalPage(pageNum - 1)
		return pageFetchFinalPage

	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		f.logf("Credentials rejected (status %d) for page %d, not queuing a retry", resp.StatusCode, pageNum)
		return pageFetchAuthFailed

	case isRetriableStatusCode(resp.StatusCode):
		if d := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()); d > 0 {
			f.logf("API asked us to retry after %v", d)
			f.noteRetryAfter(d)
		}
		retryQueue.add(pageNum, f)
		return pageFetchRetryLater

	default:
		f.logf("Non-retriable status %d on page %d, skipping page and continuing cycle", resp.StatusCode, pageNum)
		return pageFetchSkipPage
	}
}

// retryPageFromAPI fetches one page for the retry worker (the caller has
// already waited for the rate limiter). It returns true when the page should
// leave the retry queue, false when it should be retried again. Canceling ctx
// cancels the request.
func (f *feed) retryPageFromAPI(ctx context.Context, client *OAuthClient, pageNum int) bool {
	logf := func(format string, args ...any) {
		log.Printf("[RETRY-"+f.label+"] "+format, args...)
	}

	logf("Fetching page %d", pageNum)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.pageURL(pageNum), nil)
	if err != nil {
		logf("Error building request for page %d: %v, dropping retry", pageNum, err)
		return true
	}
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

	// Stored or not, the retry is done: an unusable 200 will not get better
	// by asking again, and a stored page needs nothing more.
	f.storePageBody(logf, pageNum, string(body))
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

// parseRetryAfter reads a Retry-After header, given either as seconds or as
// an HTTP date. It returns 0 if the header is missing or invalid.
func parseRetryAfter(header string, now time.Time) time.Duration {
	header = strings.TrimSpace(header)
	if header == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(header); err == nil {
		if seconds <= 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(header); err == nil {
		if d := at.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

// maxLoggedBodyBytes is how much of an unexpected response body goes into a
// log line or error message.
const maxLoggedBodyBytes = 500

// bodyPreview returns a response body trimmed for logging, cut to
// maxLoggedBodyBytes.
func bodyPreview(body []byte) string {
	s := strings.TrimSpace(string(body))
	if len(s) <= maxLoggedBodyBytes {
		return s
	}
	return strings.ToValidUTF8(s[:maxLoggedBodyBytes], "") + fmt.Sprintf("... (%d bytes)", len(s))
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
