// Troleum serves UK fuel prices from the gov Fuel Finder API.
package main

import (
	"context"
	"log"
	"net/http"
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

// startupSteps lists the steps main runs, so tests can replace them.
type startupSteps struct {
	signalNotify                    func(c chan<- os.Signal, sig ...os.Signal)
	loadUKBoundary                  func()
	hasUKGeofenceData               func() bool
	initEnrichmentTimer             func(ctx context.Context)
	loadPageFilesFromDisk           func()
	loadConfig                      func() Config
	startWebServer                  func(ctx context.Context) (*http.Server, error)
	newOAuthClient                  func(tokenURL, clientID, clientSecret, scope string, govAPIEnabled bool) *OAuthClient
	startGovAPIStatsLogger          func(ctx context.Context, client *OAuthClient, interval time.Duration)
	runFeed                         func(f *feed, ctx context.Context, client *OAuthClient, rateLimiter *time.Ticker)
	continuousUpdateCachedFuelTypes func(ctx context.Context)
	retryWorker                     func(ctx context.Context, client *OAuthClient, rateLimiter *time.Ticker)
	sleep                           func(d time.Duration)
	logFatal                        func(v ...any)
}

var startup = startupSteps{
	signalNotify:                    signal.Notify,
	loadUKBoundary:                  loadUKBoundary,
	hasUKGeofenceData:               hasUKGeofenceData,
	initEnrichmentTimer:             initEnrichmentTimer,
	loadPageFilesFromDisk:           loadPageFilesFromDisk,
	loadConfig:                      loadConfig,
	startWebServer:                  startWebServer,
	newOAuthClient:                  newOAuthClient,
	startGovAPIStatsLogger:          startGovAPIStatsLogger,
	runFeed:                         (*feed).run,
	continuousUpdateCachedFuelTypes: continuousUpdateCachedFuelTypes,
	retryWorker:                     retryWorker,
	sleep:                           time.Sleep,
	logFatal:                        log.Fatal,
}

// main is the entry point of the application
func main() {
	// Create context that can be cancelled for graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Set up signal handling for graceful shutdown
	stop := make(chan os.Signal, 1)
	startup.signalNotify(stop, os.Interrupt, syscall.SIGTERM)

	// Boundary data is required for coordinate normalization; fail fast if unavailable.
	startup.loadUKBoundary()
	if !startup.hasUKGeofenceData() {
		startup.logFatal("UK OSM boundary data failed to load; refusing to start")
	}

	// Initialize enrichment timer BEFORE starting fetchers
	startup.initEnrichmentTimer(ctx)

	cfg := startup.loadConfig()
	pageFilesEnabled = cfg.PageFilesEnabled

	// enrich memory from json files on startup
	startup.loadPageFilesFromDisk()

	// Start web server for saved pages. Without it the process is useless,
	// so exit (and let the supervisor restart us) rather than run on.
	if _, err := startup.startWebServer(ctx); err != nil {
		startup.logFatal(err)
	}

	// Create OAuth client
	client := startup.newOAuthClient(
		fuelFinderAPIBaseURL+"/oauth/generate_access_token",
		cfg.ClientID,
		cfg.ClientSecret,
		"fuelfinder.read",
		cfg.GovAPIEnabled,
	)
	setActiveOAuthClient(client)

	// Start continuous fuel types cache updates in a goroutine
	go startup.continuousUpdateCachedFuelTypes(ctx)

	if cfg.GovAPIEnabled {
		startup.startGovAPIStatsLogger(ctx, client, govAPIStatsLogInterval)

		rateLimiter := time.NewTicker(govAPIPageRequestInterval)
		defer rateLimiter.Stop()

		// One worker per feed (stations, prices), plus the retry worker, all
		// sharing the rate limiter
		for _, f := range allFeeds {
			go startup.runFeed(f, ctx, client, rateLimiter)
		}
		go startup.retryWorker(ctx, client, rateLimiter)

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
	startup.sleep(2 * time.Second)

	log.Println("[MAIN] Shutdown complete")
}
