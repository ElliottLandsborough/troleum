package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWritePageFile(t *testing.T) {
	tempDir := withTempWorkingDir(t)
	path, err := writePageFile(`[{"ok":true}]`, 3, "stations")
	if err != nil {
		t.Fatalf("writePageFile failed: %v", err)
	}
	wantPath := filepath.Join("json", "stations_page_3.json")
	if path != wantPath {
		t.Fatalf("expected path %q, got %q", wantPath, path)
	}
	content, err := os.ReadFile(filepath.Join(tempDir, wantPath))
	if err != nil {
		t.Fatalf("reading saved file failed: %v", err)
	}
	if string(content) != `[{"ok":true}]` {
		t.Fatalf("unexpected saved content: %s", string(content))
	}
}

func TestWritePageFileReplacesExistingFileAndLeavesNoTempFiles(t *testing.T) {
	withTempWorkingDir(t)
	if _, err := writePageFile("old", 3, "prices"); err != nil {
		t.Fatalf("first write failed: %v", err)
	}
	if _, err := writePageFile("new", 3, "prices"); err != nil {
		t.Fatalf("second write failed: %v", err)
	}

	content, err := os.ReadFile(filepath.Join("json", "prices_page_3.json"))
	if err != nil || string(content) != "new" {
		t.Fatalf("expected replaced content %q, got %q (err %v)", "new", content, err)
	}
	info, err := os.Stat(filepath.Join("json", "prices_page_3.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected page file mode 0600, got %v (err %v)", info.Mode().Perm(), err)
	}

	entries, err := os.ReadDir("json")
	if err != nil {
		t.Fatalf("read json dir: %v", err)
	}
	if len(entries) != 1 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("expected only the page file, found %v", names)
	}
}

// A failed write must return an error and leave the previous copy intact.
func TestWritePageFileFailureKeepsPreviousCopy(t *testing.T) {
	withTempWorkingDir(t)
	if _, err := writePageFile("good", 4, "stations"); err != nil {
		t.Fatalf("seed write failed: %v", err)
	}

	// Hand writePageFile a read-only handle to its temp file, so the write
	// fails. (Directory permissions can't be used: CI runs tests as root,
	// which ignores them.)
	original := createPageTempFile
	t.Cleanup(func() { createPageTempFile = original })
	createPageTempFile = func(dir, pattern string) (*os.File, error) {
		f, err := original(dir, pattern)
		if err != nil {
			return nil, err
		}
		name := f.Name()
		f.Close()
		return os.Open(name)
	}

	if _, err := writePageFile("bad", 4, "stations"); err == nil {
		t.Fatal("expected writePageFile to return an error when the write fails")
	}
	if leftovers, _ := filepath.Glob(filepath.Join("json", ".stations_page_4.json.tmp-*")); len(leftovers) != 0 {
		t.Fatalf("expected the temp file to be removed, found %v", leftovers)
	}

	content, err := os.ReadFile(filepath.Join("json", "stations_page_4.json"))
	if err != nil || string(content) != "good" {
		t.Fatalf("expected previous copy %q to survive, got %q (err %v)", "good", content, err)
	}
}

// Temp files from an interrupted write must not be loaded as pages at startup.
func TestLoadPageFilesFromDiskIgnoresTempFiles(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	withTempWorkingDir(t)
	if err := os.MkdirAll("json", 0o755); err != nil {
		t.Fatalf("mkdir json: %v", err)
	}
	if err := os.WriteFile(filepath.Join("json", ".stations_page_1.json.tmp-123"), []byte(testStationPageJSON), 0o600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}

	loadPageFilesFromDisk()

	stationPageCacheMu.Lock()
	defer stationPageCacheMu.Unlock()
	if len(stationPageCache) != 0 {
		t.Fatalf("expected temp file to be ignored, but %d page(s) were loaded", len(stationPageCache))
	}
}

func TestWritePageFileDirectoryCreationFailure(t *testing.T) {
	withTempWorkingDir(t)

	if err := os.WriteFile("json", []byte("not-a-directory"), 0o600); err != nil {
		t.Fatalf("failed to create blocking file: %v", err)
	}

	if _, err := writePageFile(`[{"ok":true}]`, 1, "prices"); err == nil {
		t.Fatal("expected writePageFile to fail when json path is a file")
	}
}

func TestLoadPageFilesFromDisk(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	tempDir := withTempWorkingDir(t)
	jsonDir := filepath.Join(tempDir, "json")
	if err := os.MkdirAll(jsonDir, 0o755); err != nil {
		t.Fatalf("mkdir json dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(jsonDir, "stations_page_1.json"), []byte(testStationPageJSON), 0o600); err != nil {
		t.Fatalf("write stations page: %v", err)
	}
	if err := os.WriteFile(filepath.Join(jsonDir, "prices_page_1.json"), []byte(testPricePageJSON), 0o600); err != nil {
		t.Fatalf("write prices page: %v", err)
	}
	if err := os.WriteFile(filepath.Join(jsonDir, "stations_page_bad.json"), []byte(testStationPageJSON), 0o600); err != nil {
		t.Fatalf("write bad stations page: %v", err)
	}
	if err := os.WriteFile(filepath.Join(jsonDir, "prices_page_bad.json"), []byte(testPricePageJSON), 0o600); err != nil {
		t.Fatalf("write bad prices page: %v", err)
	}
	if err := os.Mkdir(filepath.Join(jsonDir, "nested"), 0o755); err != nil {
		t.Fatalf("write nested dir: %v", err)
	}

	loadPageFilesFromDisk()

	stationPageCacheMu.Lock()
	savedStationsPageCount := len(stationPageCache)
	stationPageCacheMu.Unlock()
	if savedStationsPageCount != 1 {
		t.Fatalf("expected 1 cached stations page loaded, got %d", savedStationsPageCount)
	}

	pricePageCacheMu.Lock()
	savedPricesPageCount := len(pricePageCache)
	pricePageCacheMu.Unlock()
	if savedPricesPageCount != 1 {
		t.Fatalf("expected 1 cached prices page loaded, got %d", savedPricesPageCount)
	}

	priceStationsMutex.Lock()
	priceCount := len(priceStations)
	priceStationsMutex.Unlock()
	if priceCount != 2 {
		t.Fatalf("expected 2 price stations loaded, got %d", priceCount)
	}
}

func TestLoadPageFilesFromDiskUnreadableFiles(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	tempDir := withTempWorkingDir(t)
	jsonDir := filepath.Join(tempDir, "json")
	if err := os.MkdirAll(jsonDir, 0o755); err != nil {
		t.Fatalf("mkdir json dir: %v", err)
	}

	// Broken symlinks are stable cross-permission setups: ReadFile always fails.
	stationPath := filepath.Join(jsonDir, "stations_page_2.json")
	if err := os.Symlink(filepath.Join(jsonDir, "missing_stations_target.json"), stationPath); err != nil {
		t.Fatalf("create broken stations symlink: %v", err)
	}

	pricePath := filepath.Join(jsonDir, "prices_page_2.json")
	if err := os.Symlink(filepath.Join(jsonDir, "missing_prices_target.json"), pricePath); err != nil {
		t.Fatalf("create broken prices symlink: %v", err)
	}

	loadPageFilesFromDisk()

	stationPageCacheMu.Lock()
	stationPages := len(stationPageCache)
	stationPageCacheMu.Unlock()
	if stationPages != 0 {
		t.Fatalf("expected no cached station pages from unreadable files, got %d", stationPages)
	}

	pricePageCacheMu.Lock()
	pricePages := len(pricePageCache)
	pricePageCacheMu.Unlock()
	if pricePages != 0 {
		t.Fatalf("expected no cached price pages from unreadable files, got %d", pricePages)
	}
}

func TestLoadPageFilesFromDiskMissingDirectory(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	withTempWorkingDir(t)

	loadPageFilesFromDisk()

	stationPageCacheMu.Lock()
	stationPages := len(stationPageCache)
	stationPageCacheMu.Unlock()
	if stationPages != 0 {
		t.Fatalf("expected no cached station pages, got %d", stationPages)
	}

	pricePageCacheMu.Lock()
	pricePages := len(pricePageCache)
	pricePageCacheMu.Unlock()
	if pricePages != 0 {
		t.Fatalf("expected no cached price pages, got %d", pricePages)
	}
}

// When the API's last page moves down, page files above it must be deleted
// too, or a restart reloads them.
func TestClearPagesAboveDeletesPageFiles(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	withTempWorkingDir(t)

	for page := 1; page <= 4; page++ {
		if _, err := writePageFile(`[{"node_id":"x"}]`, page, "prices"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := writePageFile(`[{"node_id":"x"}]`, 4, "stations"); err != nil {
		t.Fatal(err)
	}

	clearPricePagesAbove(2)

	for page, want := range map[int]bool{1: true, 2: true, 3: false, 4: false} {
		_, err := os.Stat(filepath.Join(pageFilesDir, pageFileName("prices", page)))
		if exists := err == nil; exists != want {
			t.Fatalf("prices page %d: expected exists=%v, got %v", page, want, exists)
		}
	}
	if _, err := os.Stat(filepath.Join(pageFilesDir, pageFileName("stations", 4))); err != nil {
		t.Fatalf("expected the stations page file to be untouched: %v", err)
	}

	// A 404 on page 1 (lastValidPage 0) must not delete everything.
	clearPricePagesAbove(0)
	if _, err := os.Stat(filepath.Join(pageFilesDir, pageFileName("prices", 1))); err != nil {
		t.Fatalf("expected prices page 1 to be kept: %v", err)
	}
}

// Page files load oldest first, so the newest copy of a station wins.
func TestLoadPageFilesFromDiskLoadsOldestFirst(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	withTempWorkingDir(t)

	page := func(price float64) string {
		return fmt.Sprintf(`[{"node_id":"s1","fuel_prices":[{"fuel_type":"E10","price":%v}]}]`, price)
	}
	// prices_page_2 sorts after prices_page_10 by name, but is older.
	if _, err := writePageFile(page(150), 10, "prices"); err != nil {
		t.Fatal(err)
	}
	if _, err := writePageFile(page(140), 2, "prices"); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(pageFilesDir, pageFileName("prices", 2)), old, old); err != nil {
		t.Fatal(err)
	}

	loadPageFilesFromDisk()

	priceStationsMutex.Lock()
	defer priceStationsMutex.Unlock()
	if got := priceStations[priceStationsIndex["s1"]].FuelPrices[0].Price; got != 150 {
		t.Fatalf("expected the newer file's price 150, got %v", got)
	}
}

// With PAGE_FILES_ENABLED off, nothing is loaded, written or deleted.
func TestPageFilesDisabled(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	withTempWorkingDir(t)
	if _, err := writePageFile(testPricePageJSON, 1, "prices"); err != nil {
		t.Fatal(err)
	}
	if _, err := writePageFile(testPricePageJSON, 5, "prices"); err != nil {
		t.Fatal(err)
	}

	pageFilesEnabled = false
	t.Cleanup(func() { pageFilesEnabled = true })

	loadPageFilesFromDisk()
	pricePageCacheMu.Lock()
	loaded := len(pricePageCache)
	pricePageCacheMu.Unlock()
	if loaded != 0 {
		t.Fatalf("expected no pages loaded from disk, got %d", loaded)
	}

	clearPricePagesAbove(2)
	if _, err := os.Stat(filepath.Join(pageFilesDir, pageFileName("prices", 5))); err != nil {
		t.Fatalf("expected page files to be left alone, got %v", err)
	}

	client := testOAuthClientWithRoundTripper(roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(testPricePageJSON))}, nil
	}))
	rateLimiter := time.NewTicker(time.Millisecond)
	defer rateLimiter.Stop()
	if got := pricesFeed.fetchPageFromAPI(context.Background(), client, 3, rateLimiter); got != pageFetchContinue {
		t.Fatalf("expected the page to be used from memory, got %v", got)
	}
	if !pricesFeed.retryPageFromAPI(context.Background(), client, 4) {
		t.Fatal("expected the retry to succeed without saving")
	}
	for _, page := range []int{3, 4} {
		if _, err := os.Stat(filepath.Join(pageFilesDir, pageFileName("prices", page))); !os.IsNotExist(err) {
			t.Fatalf("expected no file for page %d, got %v", page, err)
		}
	}
}
