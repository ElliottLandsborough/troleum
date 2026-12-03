package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFuelTypesAPIHandler(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	fuelTypesCacheMutex.Lock()
	fuelTypesCache = []string{"E10", "DIESEL"}
	fuelTypesCacheMutex.Unlock()
	req := httptest.NewRequest(http.MethodGet, "/api/fuel-types", nil)
	w := httptest.NewRecorder()
	fuelTypesAPIHandler(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("expected json content type, got %q", ct)
	}
	if !strings.Contains(w.Body.String(), "E10") || !strings.Contains(w.Body.String(), "DIESEL") {
		t.Fatalf("expected fuel types in body, got %s", w.Body.String())
	}
}

func TestFuelTypesAPIHandlerWriteFailure(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	fuelTypesCacheMutex.Lock()
	fuelTypesCache = []string{"E10", "DIESEL"}
	fuelTypesCacheMutex.Unlock()

	req := httptest.NewRequest(http.MethodGet, "/api/fuel-types", nil)
	fw := &failingResponseWriter{}

	fuelTypesAPIHandler(fw, req)

	if fw.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("expected error response content type, got %q", fw.Header().Get("Content-Type"))
	}
}
