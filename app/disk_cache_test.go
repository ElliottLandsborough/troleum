package main

import (
	"os"
	"path/filepath"
	"testing"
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
