// The retry queue holds pages that failed with a retriable error (network
// error, 429, 5xx). retryWorker takes one every 30 seconds and refetches it,
// giving up after maxRetriesPerPage retries.
package main

import (
	"context"
	"log"
	"sync"
	"time"
)

// maxRetriesPerPage is how many times the retry worker refetches a failed
// page before giving up on it until the feed's next cycle.
const maxRetriesPerPage = 3

// pageRetry is a failed page waiting in the retry queue.
type pageRetry struct {
	pageNum int
	feed    *feed
	retries int // retries already made (the original failed fetch not counted)
}

// pageRetryQueue holds failed pages in the order they failed.
type pageRetryQueue struct {
	requests []pageRetry
	mu       sync.Mutex
}

var retryQueue = &pageRetryQueue{}

var retryWorkerTickAfter = time.After // swappable in tests

// add queues a page unless the same page is already queued.
func (rq *pageRetryQueue) add(pageNum int, f *feed) {
	rq.mu.Lock()
	defer rq.mu.Unlock()

	if rq.containsLocked(pageNum, f) {
		log.Printf("[RETRY] Duplicate retry ignored for %s page %d", f.label, pageNum)
		return
	}
	rq.requests = append(rq.requests, pageRetry{pageNum: pageNum, feed: f})
	log.Printf("[RETRY] Added %s page %d to retry queue", f.label, pageNum)
}

// requeue puts a request taken from the queue back at the end, unless the
// feed queued the same page again while the request was out.
func (rq *pageRetryQueue) requeue(req pageRetry) {
	rq.mu.Lock()
	defer rq.mu.Unlock()

	if !rq.containsLocked(req.pageNum, req.feed) {
		rq.requests = append(rq.requests, req)
	}
}

// containsLocked reports whether f's page pageNum is queued. rq.mu must be
// held.
func (rq *pageRetryQueue) containsLocked(pageNum int, f *feed) bool {
	for _, existing := range rq.requests {
		if existing.pageNum == pageNum && existing.feed == f {
			return true
		}
	}
	return false
}

// next removes and returns the oldest request.
func (rq *pageRetryQueue) next() (pageRetry, bool) {
	rq.mu.Lock()
	defer rq.mu.Unlock()

	if len(rq.requests) == 0 {
		return pageRetry{}, false
	}

	req := rq.requests[0]
	rq.requests = rq.requests[1:]
	return req, true
}

func (rq *pageRetryQueue) hasRequests() bool {
	return rq.size() > 0
}

func (rq *pageRetryQueue) size() int {
	rq.mu.Lock()
	defer rq.mu.Unlock()
	return len(rq.requests)
}

func retryWorker(ctx context.Context, client *OAuthClient, rateLimiter *time.Ticker) {
	for {
		select {
		case <-ctx.Done():
			log.Println("[RETRY] Shutdown requested, stopping retry worker")
			return
		case <-retryWorkerTickAfter(30 * time.Second):
		}

		req, ok := retryQueue.next()
		if !ok {
			continue
		}
		f := req.feed

		// Retries wait while the feed is backing off after failures, so they
		// don't add load during an outage.
		if waitTime := f.backoffRemaining(); waitTime > 0 {
			log.Printf("[RETRY] Postponing %s page %d retry, feed backing off for another %v", f.label, req.pageNum, waitTime.Round(time.Second))
			retryQueue.requeue(req)
			continue
		}

		log.Printf("[RETRY] Waiting for rate limiter before retrying %s page %d", f.label, req.pageNum)
		select {
		case <-ctx.Done():
			log.Println("[RETRY] Shutdown requested, stopping retry worker")
			return
		case <-rateLimiter.C:
		}

		req.retries++
		log.Printf("[RETRY] Retrying %s page %d (retry %d of %d)", f.label, req.pageNum, req.retries, maxRetriesPerPage)
		if f.retryPage(ctx, client, req.pageNum) {
			log.Printf("[RETRY] Finished with %s page %d", f.label, req.pageNum)
			continue
		}

		if req.retries >= maxRetriesPerPage {
			log.Printf("[RETRY] Giving up on %s page %d after %d retries", f.label, req.pageNum, req.retries)
			continue
		}
		retryQueue.requeue(req)
		log.Printf("[RETRY] Re-queued %s page %d (%d of %d retries made)", f.label, req.pageNum, req.retries, maxRetriesPerPage)
	}
}
