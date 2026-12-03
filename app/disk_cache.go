// The disk cache saves every fetched page as json/<feed>_page_<n>.json so a
// restart can reload data without calling the API.
package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// writePageFile writes a raw API page to json/<feedName>_page_<n>.json.
//
// It writes to a temporary file in the same directory and renames it into
// place, so a crash or failed write never leaves a truncated page file: the
// previous copy stays until the new one is complete.
func writePageFile(body string, pageNum int, feedName string) (string, error) {
	dir := "json"
	filename := fmt.Sprintf("%s_page_%d.json", feedName, pageNum)
	fullPath := filepath.Join(dir, filename)

	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}

	// The leading dot keeps temp files from matching the page-file names
	// loaded at startup.
	tmp, err := os.CreateTemp(dir, "."+filename+".tmp-*")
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
// into memory on startup.
func loadPageFilesFromDisk() {
	entries, err := os.ReadDir("json")
	if err != nil {
		log.Printf("[STARTUP] Error reading json directory: %v", err)
		return
	}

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
	prefix := f.name + "_page_"
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".json") {
		return false
	}

	pageNum, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".json"))
	if err != nil {
		log.Printf("[STARTUP] Error parsing page number from filename %s: %v", name, err)
		return true
	}

	filePath := filepath.Join("json", name)
	log.Printf("[STARTUP] Loading %s page %d from file: %s", f.name, pageNum, filePath)
	content, err := os.ReadFile(filePath)
	if err != nil {
		log.Printf("[STARTUP] Error reading %s from file %s: %v", f.name, filePath, err)
		return true
	}

	contentString := string(content)
	storePageInMemory(pageNum, contentString, f.requestType, strings.Count(contentString, "node_id"))
	return true
}
