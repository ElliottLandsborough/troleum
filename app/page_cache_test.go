package main

import (
	"encoding/json"
	"testing"
)

func TestDecodePagePayload(t *testing.T) {
	direct := json.RawMessage(`[{"node_id":"station-1"}]`)
	stationsDirect, err := decodePagePayload[Station](direct, 1, RequestTypeStationsPage)
	if err != nil {
		t.Fatalf("direct array parse failed: %v", err)
	}
	if len(stationsDirect) != 1 || stationsDirect[0].NodeID != "station-1" {
		t.Fatalf("unexpected direct parse result: %#v", stationsDirect)
	}

	wrapped := json.RawMessage(`{"success":true,"data":[{"node_id":"station-2"}]}`)
	stationsWrapped, err := decodePagePayload[Station](wrapped, 2, RequestTypeStationsPage)
	if err != nil {
		t.Fatalf("wrapped parse failed: %v", err)
	}
	if len(stationsWrapped) != 1 || stationsWrapped[0].NodeID != "station-2" {
		t.Fatalf("unexpected wrapped parse result: %#v", stationsWrapped)
	}

	if _, err := decodePagePayload[Station](json.RawMessage(``), 3, RequestTypeStationsPage); err == nil {
		t.Fatal("expected error for empty JSON payload")
	}
	if _, err := decodePagePayload[Station](json.RawMessage(`{"broken":`), 4, RequestTypeStationsPage); err == nil {
		t.Fatal("expected error for malformed JSON payload")
	}
}
