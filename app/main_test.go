package main

import (
	"context"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// runMainWithStubs runs main with every startup step stubbed and reports
// how many feed workers and retry workers it started.
func runMainWithStubs(t *testing.T, govAPIEnabled bool) (feedWorkers, retryWorkers int32) {
	t.Helper()
	var feeds, retries atomic.Int32
	var started sync.WaitGroup

	origLoadConfig, origRunFeed, origRetryWorker, origNewTicker, origStatsLogger := mainLoadConfig, mainRunFeed, mainRetryWorker, mainNewTicker, mainStartGovAPIStatsLogger
	origSignalNotify, origLoadUKBoundary, origHasUKGeofenceData, origInitEnrichmentTimer := mainSignalNotify, mainLoadUKBoundary, mainHasUKGeofenceData, mainInitEnrichmentTimer
	origLoadPageFiles, origStartWebServer, origNewOAuthClient, origFuelTypes, origSleep := mainLoadPageFilesFromDisk, mainStartWebServer, mainNewOAuthClient, mainContinuousUpdateCachedFuelTypes, mainSleep
	t.Cleanup(func() {
		mainLoadConfig, mainRunFeed, mainRetryWorker, mainNewTicker, mainStartGovAPIStatsLogger = origLoadConfig, origRunFeed, origRetryWorker, origNewTicker, origStatsLogger
		mainSignalNotify, mainLoadUKBoundary, mainHasUKGeofenceData, mainInitEnrichmentTimer = origSignalNotify, origLoadUKBoundary, origHasUKGeofenceData, origInitEnrichmentTimer
		mainLoadPageFilesFromDisk, mainStartWebServer, mainNewOAuthClient, mainContinuousUpdateCachedFuelTypes, mainSleep = origLoadPageFiles, origStartWebServer, origNewOAuthClient, origFuelTypes, origSleep
	})

	mainSignalNotify = func(c chan<- os.Signal, _ ...os.Signal) { c <- os.Interrupt }
	mainLoadUKBoundary = func() {}
	mainHasUKGeofenceData = func() bool { return true }
	mainInitEnrichmentTimer = func(context.Context) {}
	mainLoadPageFilesFromDisk = func() {}
	mainLoadConfig = func() Config { return Config{ClientID: "id", ClientSecret: "secret", GovAPIEnabled: govAPIEnabled} }
	mainStartWebServer = func(context.Context) *http.Server { return nil }
	mainNewOAuthClient = func(string, string, string, string, bool) *OAuthClient { return &OAuthClient{} }
	mainStartGovAPIStatsLogger = func(context.Context, *OAuthClient, time.Duration) {}
	mainNewTicker = func(time.Duration) *time.Ticker { return time.NewTicker(time.Hour) }
	mainContinuousUpdateCachedFuelTypes = func(context.Context) {}
	mainSleep = func(time.Duration) {}
	if govAPIEnabled {
		started.Add(len(allFeeds) + 1)
	}
	mainRunFeed = func(*feed, context.Context, *OAuthClient, *time.Ticker) { feeds.Add(1); started.Done() }
	mainRetryWorker = func(context.Context, *OAuthClient, *time.Ticker) { retries.Add(1); started.Done() }

	main()
	started.Wait()
	return feeds.Load(), retries.Load()
}

func TestMainStartsWorkersOnlyWhenGovAPIEnabled(t *testing.T) {
	feeds, retries := runMainWithStubs(t, true)
	if feeds != int32(len(allFeeds)) || retries != 1 {
		t.Fatalf("GOVAPI_ENABLED=1: expected %d feed workers and 1 retry worker, got %d and %d", len(allFeeds), feeds, retries)
	}

	feeds, retries = runMainWithStubs(t, false)
	if feeds != 0 || retries != 0 {
		t.Fatalf("GOVAPI_ENABLED=0: expected no workers, got %d feed workers and %d retry workers", feeds, retries)
	}
}

func TestMainStartupAndGracefulShutdown(t *testing.T) {
	origWithCancel := mainWithCancel
	origMakeSignalChan := mainMakeSignalChan
	origSignalNotify := mainSignalNotify
	origLoadUKBoundary := mainLoadUKBoundary
	origHasUKGeofenceData := mainHasUKGeofenceData
	origInitEnrichmentTimer := mainInitEnrichmentTimer
	origLoadDataFromJSONFiles := mainLoadPageFilesFromDisk
	origLoadConfig := mainLoadConfig
	origStartWebServer := mainStartWebServer
	origNewOAuthClient := mainNewOAuthClient
	origStartGovAPIStatsLogger := mainStartGovAPIStatsLogger
	origNewTicker := mainNewTicker
	origRunFeed := mainRunFeed
	origContinuousUpdateCachedFuelTypes := mainContinuousUpdateCachedFuelTypes
	origRetryWorker := mainRetryWorker
	origSleep := mainSleep
	origLogFatal := mainLogFatal
	t.Cleanup(func() {
		mainWithCancel = origWithCancel
		mainMakeSignalChan = origMakeSignalChan
		mainSignalNotify = origSignalNotify
		mainLoadUKBoundary = origLoadUKBoundary
		mainHasUKGeofenceData = origHasUKGeofenceData
		mainInitEnrichmentTimer = origInitEnrichmentTimer
		mainLoadPageFilesFromDisk = origLoadDataFromJSONFiles
		mainLoadConfig = origLoadConfig
		mainStartWebServer = origStartWebServer
		mainNewOAuthClient = origNewOAuthClient
		mainStartGovAPIStatsLogger = origStartGovAPIStatsLogger
		mainNewTicker = origNewTicker
		mainRunFeed = origRunFeed
		mainContinuousUpdateCachedFuelTypes = origContinuousUpdateCachedFuelTypes
		mainRetryWorker = origRetryWorker
		mainSleep = origSleep
		mainLogFatal = origLogFatal
	})

	mainWithCancel = context.WithCancel
	mainMakeSignalChan = func() chan os.Signal { return make(chan os.Signal, 1) }
	mainSignalNotify = func(c chan<- os.Signal, _ ...os.Signal) {
		c <- os.Interrupt
	}
	mainLoadUKBoundary = func() {}
	mainHasUKGeofenceData = func() bool { return true }
	mainInitEnrichmentTimer = func(context.Context) {}
	mainLoadPageFilesFromDisk = func() {}
	mainLoadConfig = func() Config {
		return Config{ClientID: "id", ClientSecret: "secret"}
	}
	mainStartWebServer = func(context.Context) *http.Server { return nil }
	mainNewOAuthClient = func(tokenURL, clientID, clientSecret, scope string, govAPIEnabled bool) *OAuthClient {
		return &OAuthClient{}
	}
	mainStartGovAPIStatsLogger = func(context.Context, *OAuthClient, time.Duration) {}
	mainNewTicker = func(time.Duration) *time.Ticker { return time.NewTicker(1 * time.Millisecond) }
	mainRunFeed = func(*feed, context.Context, *OAuthClient, *time.Ticker) {}
	mainContinuousUpdateCachedFuelTypes = func(context.Context) {}
	mainRetryWorker = func(context.Context, *OAuthClient, *time.Ticker) {}
	mainSleep = func(time.Duration) {}
	mainLogFatal = func(...interface{}) {
		t.Fatal("mainLogFatal should not be called in success path")
	}

	main()
}

func TestMainFailsFastWhenBoundaryDataUnavailable(t *testing.T) {
	origLoadUKBoundary := mainLoadUKBoundary
	origHasUKGeofenceData := mainHasUKGeofenceData
	origLogFatal := mainLogFatal
	t.Cleanup(func() {
		mainLoadUKBoundary = origLoadUKBoundary
		mainHasUKGeofenceData = origHasUKGeofenceData
		mainLogFatal = origLogFatal
	})

	mainLoadUKBoundary = func() {}
	mainHasUKGeofenceData = func() bool { return false }
	mainLogFatal = func(...interface{}) { panic("fatal") }

	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic from fatal path")
		}
	}()

	main()
}
