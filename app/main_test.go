package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// stubStartup replaces every startup step with a no-op (the shutdown signal
// arrives straight away) and restores the real steps when the test ends.
// Tests then override the steps they care about.
func stubStartup(t *testing.T) {
	t.Helper()
	original, originalPageFilesEnabled := startup, pageFilesEnabled
	t.Cleanup(func() { startup, pageFilesEnabled = original, originalPageFilesEnabled })

	startup = startupSteps{
		signalNotify:           func(c chan<- os.Signal, _ ...os.Signal) { c <- os.Interrupt },
		loadUKBoundary:         func() { /* hasUKGeofenceData says it loaded */ },
		hasUKGeofenceData:      func() bool { return true },
		initEnrichmentTimer:    func(context.Context) { /* no hourly rebuild timer in these tests */ },
		loadPageFilesFromDisk:  func() { /* start with empty stores, not files on disk */ },
		loadConfig:             func() Config { return Config{ClientID: "id", ClientSecret: "secret"} },
		startWebServer:         func(context.Context) (*http.Server, error) { return nil, nil },
		newOAuthClient:         func(string, string, string, string, bool) *OAuthClient { return &OAuthClient{} },
		startGovAPIStatsLogger: func(context.Context, *OAuthClient, time.Duration) { /* no periodic stats logging */ },
		runFeed:                func(*feed, context.Context, *OAuthClient, *time.Ticker) { /* no fetching */ },
		retryWorker:            func(context.Context, *OAuthClient, *time.Ticker) { /* no retries */ },
		sleep:                  func(time.Duration) { /* skip the shutdown grace period */ },
		logFatal:               func(...any) { t.Fatal("logFatal should not be called in the success path") },
	}
}

// runMainWithStubs runs main with every startup step stubbed and reports
// how many feed workers and retry workers it started.
func runMainWithStubs(t *testing.T, govAPIEnabled bool) (feedWorkers, retryWorkers int32) {
	t.Helper()
	stubStartup(t)

	var feeds, retries atomic.Int32
	var started sync.WaitGroup
	if govAPIEnabled {
		started.Add(len(allFeeds) + 1)
	}
	startup.loadConfig = func() Config {
		return Config{ClientID: "id", ClientSecret: "secret", GovAPIEnabled: govAPIEnabled}
	}
	startup.runFeed = func(*feed, context.Context, *OAuthClient, *time.Ticker) { feeds.Add(1); started.Done() }
	startup.retryWorker = func(context.Context, *OAuthClient, *time.Ticker) { retries.Add(1); started.Done() }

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
	stubStartup(t)
	var steps []string
	startup.loadPageFilesFromDisk = func() { steps = append(steps, "load pages") }
	startup.startWebServer = func(context.Context) (*http.Server, error) { steps = append(steps, "web server"); return nil, nil }
	startup.sleep = func(time.Duration) { steps = append(steps, "shutdown wait") }

	main()

	want := []string{"load pages", "web server", "shutdown wait"}
	if len(steps) != len(want) {
		t.Fatalf("expected steps %v, got %v", want, steps)
	}
	for i := range want {
		if steps[i] != want[i] {
			t.Fatalf("expected steps %v, got %v", want, steps)
		}
	}
}

func TestMainFailsFastWhenBoundaryDataUnavailable(t *testing.T) {
	stubStartup(t)
	startup.hasUKGeofenceData = func() bool { return false }
	startup.logFatal = func(...any) { panic("fatal") }

	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic from fatal path")
		}
	}()

	main()
}

func TestMainFailsFastWhenWebServerCannotListen(t *testing.T) {
	stubStartup(t)
	startup.startWebServer = func(context.Context) (*http.Server, error) {
		return nil, errors.New("address already in use")
	}
	startup.logFatal = func(...any) { panic("fatal") }

	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected main to exit when the web server cannot listen")
		}
	}()

	main()
}
