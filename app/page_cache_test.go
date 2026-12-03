package main

import (
	"encoding/json"
	"testing"
)

func TestDecodePagePayload(t *testing.T) {
	direct := json.RawMessage(`[{"node_id":"station-1"}]`)
	stationsDirect, err := decodePagePayload[Station](direct, 1, "stations")
	if err != nil {
		t.Fatalf("direct array parse failed: %v", err)
	}
	if len(stationsDirect) != 1 || stationsDirect[0].NodeID != "station-1" {
		t.Fatalf("unexpected direct parse result: %#v", stationsDirect)
	}

	wrapped := json.RawMessage(`{"success":true,"data":[{"node_id":"station-2"}]}`)
	stationsWrapped, err := decodePagePayload[Station](wrapped, 2, "stations")
	if err != nil {
		t.Fatalf("wrapped parse failed: %v", err)
	}
	if len(stationsWrapped) != 1 || stationsWrapped[0].NodeID != "station-2" {
		t.Fatalf("unexpected wrapped parse result: %#v", stationsWrapped)
	}

	if _, err := decodePagePayload[Station](json.RawMessage(``), 3, "stations"); err == nil {
		t.Fatal("expected error for empty JSON payload")
	}
	if _, err := decodePagePayload[Station](json.RawMessage(`{"broken":`), 4, "stations"); err == nil {
		t.Fatal("expected error for malformed JSON payload")
	}
}

// One malformed record must not cost the rest of the page.
func TestDecodePagePayloadSkipsOnlyBadRecords(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		wantIDs []string
	}{
		{
			name:    "blank latitude string",
			body:    `[{"node_id":"a","location":{"latitude":"51.5","longitude":"-0.1"}},{"node_id":"b","location":{"latitude":"","longitude":""}}]`,
			wantIDs: []string{"a"},
		},
		{
			name:    "padded latitude string",
			body:    `{"success":true,"data":[{"node_id":"a","location":{"latitude":" 51.5 ","longitude":"-0.1"}},{"node_id":"b"}]}`,
			wantIDs: []string{"b"},
		},
		{
			name:    "null and node_id-less records",
			body:    `[null,{"trading_name":"No ID"},{"node_id":""},{"node_id":"c"}]`,
			wantIDs: []string{"c"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := decodePagePayload[Station](json.RawMessage(tt.body), 1, "stations")
			if err != nil {
				t.Fatalf("decodePagePayload: %v", err)
			}
			if len(got) != len(tt.wantIDs) {
				t.Fatalf("expected %d station(s), got %#v", len(tt.wantIDs), got)
			}
			for i, id := range tt.wantIDs {
				if got[i].NodeID != id {
					t.Fatalf("station %d: expected node_id %q, got %q", i, id, got[i].NodeID)
				}
			}
		})
	}

	prices, err := decodePagePayload[PriceStation](json.RawMessage(
		`[{"node_id":"a","fuel_prices":[{"fuel_type":"E10","price":"155.9"}]},{"node_id":"b","fuel_prices":[{"fuel_type":"E10","price":149.9}]}]`), 1, "prices")
	if err != nil {
		t.Fatalf("decodePagePayload prices: %v", err)
	}
	if len(prices) != 1 || prices[0].NodeID != "b" {
		t.Fatalf("expected only the price station with a numeric price, got %#v", prices)
	}
}

// A page with no usable records is an error, so storing it cannot replace a
// good cached copy of the page.
func TestDecodePagePayloadRejectsPagesWithoutRecords(t *testing.T) {
	for _, body := range []string{
		`{"success":false,"data":null,"message":"node_id not found"}`,
		`{"success":true,"data":[],"message":"node_id"}`,
		`{"success":false,"message":"node_id"}`,
		`[]`,
		`[{"node_id":"a","location":{"latitude":""}}]`,
		`   `,
	} {
		if got, err := decodePagePayload[Station](json.RawMessage(body), 1, "stations"); err == nil {
			t.Errorf("%s: expected an error, got %#v", body, got)
		}
	}
}

func TestStorePageWithoutRecordsKeepsCachedPage(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	if !storePricePage(1, testPricePageJSON, 3) {
		t.Fatal("expected the good page to be stored")
	}
	if storePricePage(1, `{"success":false,"data":null,"message":"node_id not found"}`, 1) {
		t.Fatal("expected a page without records to be rejected")
	}

	pricePageCacheMu.Lock()
	got := len(pricePageCache[1].PriceStations)
	pricePageCacheMu.Unlock()
	if got != 2 {
		t.Fatalf("expected the cached page to keep its 2 price stations, got %d", got)
	}
}

func TestStoreStationPageKeepsGoodRecordsOnPageWithBadOne(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	body := `[{"node_id":"good","location":{"latitude":53.48,"longitude":-2.24}},{"node_id":"bad","location":{"latitude":"","longitude":""}}]`
	if !storeStationPage(1, body, 2) {
		t.Fatal("expected the page to be stored")
	}

	stationsMutex.Lock()
	defer stationsMutex.Unlock()
	if len(stations) != 1 || stations[0].NodeID != "good" {
		t.Fatalf("expected only the good station in the store, got %#v", stations)
	}
}
