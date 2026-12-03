// The retry queue holds pages that failed with a retriable error (network
// error, 429, 5xx). retryWorker takes one every 30 seconds and refetches it,
// giving up after 3 attempts.
package main

import (
	"context"
	"log"
	"sync"
	"time"
)

const maxRetryAttempts = 3

type RetryRequest struct {
	PageNum      int
	Feed         *feed
	LastAttempt  time.Time
	AttemptCount int
}

type RetryQueue struct {
	requests []RetryRequest
	mu       sync.Mutex
}

var retryQueue = &RetryQueue{
	requests: make([]RetryRequest, 0),
}

var retryWorkerTickAfter = time.After // swappable in tests

// add queues a page unless the same page is already queued.
func (rq *RetryQueue) add(pageNum int, f *feed) {
	rq.mu.Lock()
	defer rq.mu.Unlock()

	for _, existing := range rq.requests {
		if existing.PageNum == pageNum && existing.Feed == f {
			log.Printf("[RETRY] Duplicate retry ignored for %s page %d", f.label, pageNum)
			return
		}
	}

	rq.requests = append(rq.requests, RetryRequest{
		PageNum:      pageNum,
		Feed:         f,
		LastAttempt:  time.Now(),
		AttemptCount: 1,
	})
	log.Printf("[RETRY] Added %s page %d to retry queue", f.label, pageNum)
}

// requeue puts a request taken from the queue back at the end, unless the
// feed queued the same page again while the request was out.
func (rq *RetryQueue) requeue(req RetryRequest) {
	rq.mu.Lock()
	defer rq.mu.Unlock()

	for _, existing := range rq.requests {
		if existing.PageNum == req.PageNum && existing.Feed == req.Feed {
			return
		}
	}
	rq.requests = append(rq.requests, req)
}

// next removes and returns the oldest request.
func (rq *RetryQueue) next() (RetryRequest, bool) {
	rq.mu.Lock()
	defer rq.mu.Unlock()

	if len(rq.requests) == 0 {
		return RetryRequest{}, false
	}

	req := rq.requests[0]
	rq.requests = rq.requests[1:]
	return req, true
}

func (rq *RetryQueue) hasRequests() bool {
	return rq.size() > 0
}

func (rq *RetryQueue) size() int {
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
		f := req.Feed

		// Retries wait while the feed is backing off after failures, so they
		// don't add load during an outage.
		if waitTime := f.backoffRemaining(); waitTime > 0 {
			log.Printf("[RETRY] Postponing %s page %d retry, feed backing off for another %v", f.label, req.PageNum, waitTime.Round(time.Second))
			retryQueue.requeue(req)
			continue
		}

		log.Printf("[RETRY] Waiting for rate limiter before processing retry for %s page %d", f.label, req.PageNum)
		select {
		case <-ctx.Done():
			log.Println("[RETRY] Shutdown requested, stopping retry worker")
			return
		case <-rateLimiter.C:
		}

		log.Printf("[RETRY] Processing %s page %d (attempt %d)", f.label, req.PageNum, req.AttemptCount)
		if f.retryPage(ctx, client, req.PageNum) {
			log.Printf("[RETRY] Successfully processed %s page %d", f.label, req.PageNum)
			continue
		}

		req.AttemptCount++
		if req.AttemptCount > maxRetryAttempts {
			log.Printf("[RETRY] Giving up on %s page %d after %d attempts", f.label, req.PageNum, req.AttemptCount)
			continue
		}
		req.LastAttempt = time.Now()
		retryQueue.requeue(req)
		log.Printf("[RETRY] Re-queued %s page %d for retry (attempt %d)", f.label, req.PageNum, req.AttemptCount)
	}
}
