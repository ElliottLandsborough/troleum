package main

// The retry queue holds pages that failed with a retriable error (network
// error, 429, 5xx). retryWorker takes one every 30 seconds and refetches it,
// giving up after 3 attempts.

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

var globalRetryQueue = &RetryQueue{
	requests: make([]RetryRequest, 0),
}

var retryWorkerTickAfter = time.After // swappable in tests

// AddRequest queues a page unless the same page is already queued.
func (rq *RetryQueue) AddRequest(pageNum int, f *feed) {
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

// requeue puts a request taken from the queue back at the end.
func (rq *RetryQueue) requeue(req RetryRequest) {
	rq.mu.Lock()
	rq.requests = append(rq.requests, req)
	rq.mu.Unlock()
}

// GetNextRequest removes and returns the oldest request.
func (rq *RetryQueue) GetNextRequest() (RetryRequest, bool) {
	rq.mu.Lock()
	defer rq.mu.Unlock()

	if len(rq.requests) == 0 {
		return RetryRequest{}, false
	}

	req := rq.requests[0]
	rq.requests = rq.requests[1:]
	return req, true
}

func (rq *RetryQueue) HasRequests() bool {
	return rq.Len() > 0
}

func (rq *RetryQueue) Len() int {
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

		req, ok := globalRetryQueue.GetNextRequest()
		if !ok {
			continue
		}
		f := req.Feed

		// Retries also respect the feed's cycle cooldown.
		if waitTime := f.cooldownRemaining(); waitTime > 0 {
			log.Printf("[RETRY] Postponing %s page %d retry, waiting %v for %v limit", f.label, req.PageNum, waitTime, f.cycleCooldown)
			globalRetryQueue.requeue(req)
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
		if f.retryPage(client, req.PageNum) {
			log.Printf("[RETRY] Successfully processed %s page %d", f.label, req.PageNum)
			continue
		}

		req.AttemptCount++
		if req.AttemptCount > maxRetryAttempts {
			log.Printf("[RETRY] Giving up on %s page %d after %d attempts", f.label, req.PageNum, req.AttemptCount)
			continue
		}
		req.LastAttempt = time.Now()
		globalRetryQueue.requeue(req)
		log.Printf("[RETRY] Re-queued %s page %d for retry (attempt %d)", f.label, req.PageNum, req.AttemptCount)
	}
}
