// The disk cache saves every fetched page as json/<feed>_page_<n>.json so a
// restart can reload data without calling the API.
package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// pageFilesDir holds the page files, relative to the working directory.
const pageFilesDir = "json"

// pageFilesEnabled turns the on-disk page cache on or off (PAGE_FILES_ENABLED).
// When off, pages are kept in memory only: nothing is written, deleted or
// loaded at startup.
var pageFilesEnabled = true

func pageFileName(feedName string, pageNum int) string {
	return fmt.Sprintf("%s_page_%d.json", feedName, pageNum)
}

// parsePageFileName returns the page number of one of feedName's page files.
// ok is false if name is not one of its page files; err is set if it is but
// the page number does not parse.
func parsePageFileName(name, feedName string) (pageNum int, ok bool, err error) {
	prefix := feedName + "_page_"
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".json") {
		return 0, false, nil
	}
	pageNum, err = strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".json"))
	return pageNum, true, err
}

// deletePageFilesAbove removes feedName's page files numbered above
// lastValidPage, so pages the API no longer has are not reloaded at startup.
func deletePageFilesAbove(feedName string, lastValidPage int) {
	if !pageFilesEnabled || lastValidPage < 1 {
		return
	}
	entries, err := os.ReadDir(pageFilesDir)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("[CACHE] Error reading %s directory: %v", pageFilesDir, err)
		}
		return
	}
	for _, entry := range entries {
		pageNum, ok, err := parsePageFileName(entry.Name(), feedName)
		if !ok || err != nil || pageNum <= lastValidPage {
			continue
		}
		path := filepath.Join(pageFilesDir, entry.Name())
		if err := os.Remove(path); err != nil {
			log.Printf("[CACHE] Error deleting %s: %v", path, err)
			continue
		}
		log.Printf("[CACHE] Deleted %s page file %s, above the last page %d", feedName, entry.Name(), lastValidPage)
	}
}

// createPageTempFile creates the temp file a page is written to before being
// renamed into place. Swappable in tests to simulate a failed write.
var createPageTempFile = os.CreateTemp

// writePageFile writes a raw API page to json/<feedName>_page_<n>.json.
//
// It writes to a temporary file in the same directory and renames it into
// place, so a crash or failed write never leaves a truncated page file: the
// previous copy stays until the new one is complete.
func writePageFile(body string, pageNum int, feedName string) (string, error) {
	dir := pageFilesDir
	filename := pageFileName(feedName, pageNum)
	fullPath := filepath.Join(dir, filename)

	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}

	// The leading dot keeps temp files from matching the page-file names
	// loaded at startup.
	tmp, err := createPageTempFile(dir, "."+filename+".tmp-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	removeTmp := func() { _ = os.Remove(tmpPath) }

	if _, err := tmp.WriteString(body); err != nil {
		tmp.Close()
		removeTmp()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		removeTmp()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		removeTmp()
		return "", err
	}
	if err := os.Rename(tmpPath, fullPath); err != nil {
		removeTmp()
		return "", err
	}

	return fullPath, nil
}

// loadPageFilesFromDisk loads the cached page files (e.g. json/prices_page_3.json)
// into memory on startup, oldest file first, so if a station is on more than
// one page the most recently written copy wins (also at later enrichments).
func loadPageFilesFromDisk() {
	if !pageFilesEnabled {
		log.Printf("[STARTUP] PAGE_FILES_ENABLED is off: not loading page files, starting with an empty cache")
		return
	}
	entries, err := os.ReadDir(pageFilesDir)
	if err != nil {
		log.Printf("[STARTUP] Error reading %s directory: %v", pageFilesDir, err)
		return
	}
	modTimes := make(map[string]time.Time, len(entries))
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil {
			modTimes[entry.Name()] = info.ModTime()
		}
	}
	slices.SortStableFunc(entries, func(a, b os.DirEntry) int {
		return modTimes[a.Name()].Compare(modTimes[b.Name()])
	})

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		for _, f := range allFeeds {
			if loadPageFile(f, entry.Name()) {
				break
			}
		}
	}
}

// loadPageFile loads name into memory if it is one of f's page files,
// and reports whether it was (even if loading it failed).
func loadPageFile(f *feed, name string) bool {
	pageNum, ok, err := parsePageFileName(name, f.name)
	if !ok {
		return false
	}
	if err != nil {
		log.Printf("[STARTUP] Error parsing page number from filename %s: %v", name, err)
		return true
	}

	filePath := filepath.Join(pageFilesDir, name)
	log.Printf("[STARTUP] Loading %s page %d from file: %s", f.name, pageNum, filePath)
	content, err := os.ReadFile(filePath)
	if err != nil {
		log.Printf("[STARTUP] Error reading %s from file %s: %v", f.name, filePath, err)
		return true
	}

	contentString := string(content)
	f.pages.save(pageNum, contentString, strings.Count(contentString, "node_id"))
	return true
}
