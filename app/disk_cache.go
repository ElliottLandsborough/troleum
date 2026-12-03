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
func writePageFile(body string, pageNum int, feedName string) (string, error) {
	dir := "json"
	filename := fmt.Sprintf("%s_page_%d.json", feedName, pageNum)
	fullPath := filepath.Join(dir, filename)

	// Ensure directory exists
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}

	f, err := os.OpenFile(
		fullPath,
		os.O_WRONLY|os.O_CREATE|os.O_TRUNC,
		0600,
	)
	if err != nil {
		return "", err
	}
	defer f.Close()

	_, err = f.WriteString(body)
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
