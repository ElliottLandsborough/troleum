// Troleum serves UK fuel prices from the gov Fuel Finder API.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const govAPIStatsLogInterval = 5 * time.Minute

// govAPIPageRequestInterval spaces out page requests: one tick is shared by
// both feeds and the retry worker, so at most 20 pages a minute. That is well
// under the API's 100/min (govAPIRateLimitPerMinute) even when a tick also
// needs a token request and a 401 retry.
const govAPIPageRequestInterval = 3 * time.Second

var (
	mainWithCancel                      = context.WithCancel
	mainMakeSignalChan                  = func() chan os.Signal { return make(chan os.Signal, 1) }
	mainSignalNotify                    = signal.Notify
	mainLoadUKBoundary                  = loadUKBoundary
	mainHasUKGeofenceData               = hasUKGeofenceData
	mainInitEnrichmentTimer             = initEnrichmentTimer
	mainLoadPageFilesFromDisk           = loadPageFilesFromDisk
	mainLoadConfig                      = loadConfig
	mainStartWebServer                  = startWebServer
	mainNewOAuthClient                  = newOAuthClient
	mainStartGovAPIStatsLogger          = startGovAPIStatsLogger
	mainNewTicker                       = time.NewTicker
	mainRunFeed                         = (*feed).run
	mainContinuousUpdateCachedFuelTypes = continuousUpdateCachedFuelTypes
	mainRetryWorker                     = retryWorker
	mainSleep                           = time.Sleep
	mainLogFatal                        = log.Fatal
)

// main is the entry point of the application
func main() {
	// Create context that can be cancelled for graceful shutdown
	ctx, cancel := mainWithCancel(context.Background())
	defer cancel()

	// Set up signal handling for graceful shutdown
	stop := mainMakeSignalChan()
	mainSignalNotify(stop, os.Interrupt, syscall.SIGTERM)

	// Boundary data is required for coordinate normalization; fail fast if unavailable.
	mainLoadUKBoundary()
	if !mainHasUKGeofenceData() {
		mainLogFatal("UK OSM boundary data failed to load; refusing to start")
	}

	// Initialize enrichment timer BEFORE starting fetchers
	mainInitEnrichmentTimer(ctx)

	// enrich memory from json files on startup
	mainLoadPageFilesFromDisk()

	cfg := mainLoadConfig()

	// Start web server for saved pages
	mainStartWebServer(ctx)

	// Create OAuth client
	client := mainNewOAuthClient(
		fuelFinderAPIBaseURL+"/oauth/generate_access_token",
		cfg.ClientID,
		cfg.ClientSecret,
		"fuelfinder.read",
		cfg.GovAPIEnabled,
	)
	setActiveOAuthClient(client)

	// Start continuous fuel types cache updates in a goroutine
	go mainContinuousUpdateCachedFuelTypes(ctx)

	if cfg.GovAPIEnabled {
		mainStartGovAPIStatsLogger(ctx, client, govAPIStatsLogInterval)

		rateLimiter := mainNewTicker(govAPIPageRequestInterval)
		defer rateLimiter.Stop()

		// One worker per feed (stations, prices), plus the retry worker, all
		// sharing the rate limiter
		for _, f := range allFeeds {
			go mainRunFeed(f, ctx, client, rateLimiter)
		}
		go mainRetryWorker(ctx, client, rateLimiter)

		log.Println("[MAIN] Started continuous data fetching...")
	} else {
		log.Println("[MAIN] GOVAPI_ENABLED is off: serving cached data only, not starting fetch or retry workers")
	}

	log.Println("[MAIN] Press Ctrl+C or send SIGTERM to gracefully shut down")

	// Wait for shutdown signal
	<-stop
	log.Println("[MAIN] Received shutdown signal, initiating graceful shutdown...")

	// Cancel context to signal all goroutines to stop
	cancel()

	// Give goroutines time to clean up (web server has its own 30s timeout)
	log.Println("[MAIN] Waiting for background workers to finish...")
	mainSleep(2 * time.Second)

	log.Println("[MAIN] Shutdown complete")
}
