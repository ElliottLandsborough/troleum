package main

import (
	"math"
	"testing"
)

func TestFilterStationsByBoundingBox(t *testing.T) {
	stationsInput := []Station{{NodeID: "inside", Location: Location{Latitude: 51.5, Longitude: -0.1}}, {NodeID: "boundary", Location: Location{Latitude: 52.0, Longitude: 0.5}}, {NodeID: "outside-lat", Location: Location{Latitude: 53.0, Longitude: 0.0}}, {NodeID: "outside-lng", Location: Location{Latitude: 51.7, Longitude: 1.5}}}
	filtered := filterStationsByBoundingBox(stationsInput, 51.0, -0.5, 52.0, 0.5)
	if len(filtered) != 2 {
		t.Fatalf("expected 2 stations in bbox, got %d", len(filtered))
	}
	if filtered[0].NodeID != "inside" || filtered[1].NodeID != "boundary" {
		t.Fatalf("unexpected filtered order/content: %#v", filtered)
	}
}

func TestSelectFirstStations(t *testing.T) {
	stationsInput := []Station{{NodeID: "1"}, {NodeID: "2"}, {NodeID: "3"}}
	selected := selectFirstStations(stationsInput, 2)
	if len(selected) != 2 {
		t.Fatalf("expected 2 stations, got %d", len(selected))
	}
	if selected[0].NodeID != "1" || selected[1].NodeID != "2" {
		t.Fatalf("unexpected selected stations: %#v", selected)
	}
	all := selectFirstStations(stationsInput, 10)
	if len(all) != 3 {
		t.Fatalf("expected original slice when n exceeds len, got %d", len(all))
	}
}

func TestLowestPriceByNodeID(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	priceStationsMutex.Lock()
	priceStations = []PriceStation{{NodeID: "station-1", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 155.0}, {FuelType: "DIESEL", Price: 149.9}}}, {NodeID: "station-2", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 0}, {FuelType: "DIESEL", Price: 160.0}}}, {NodeID: "station-3", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 0}}}}
	priceStationsIndex = map[string]int{"station-1": 0, "station-2": 1, "station-3": 2}
	priceStationsMutex.Unlock()
	lowest := lowestPriceByNodeID()
	if len(lowest) != 2 {
		t.Fatalf("expected 2 stations with valid prices, got %d", len(lowest))
	}
	if lowest["station-1"] != 149.9 {
		t.Fatalf("expected station-1 lowest price 149.9, got %v", lowest["station-1"])
	}
	if lowest["station-2"] != 160.0 {
		t.Fatalf("expected station-2 lowest price 160.0, got %v", lowest["station-2"])
	}
	if _, exists := lowest["station-3"]; exists {
		t.Fatal("expected station-3 to be excluded because it has no positive prices")
	}
}

func TestSelectStationsForBoundingBoxPrefersCheaperSameBucket(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	stationsInput := []Station{{NodeID: "a", Location: Location{Latitude: 1.0, Longitude: 1.0}}, {NodeID: "b", Location: Location{Latitude: 1.0, Longitude: 1.0}}, {NodeID: "c", Location: Location{Latitude: 1.0, Longitude: 1.0}}}
	priceStationsMutex.Lock()
	priceStations = []PriceStation{{NodeID: "a", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 155.0}}}, {NodeID: "b", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 145.0}}}, {NodeID: "c", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 135.0}}}}
	priceStationsIndex = map[string]int{"a": 0, "b": 1, "c": 2}
	priceStationsMutex.Unlock()
	selected := selectStationsForBoundingBox(stationsInput, 2, 0, 0, 10, 10)
	if len(selected) != 2 {
		t.Fatalf("expected 2 selected stations, got %d", len(selected))
	}
	if selected[0].NodeID != "c" || selected[1].NodeID != "b" {
		t.Fatalf("expected cheapest stations c,b in order, got %s,%s", selected[0].NodeID, selected[1].NodeID)
	}
}

func TestSelectStationsForBoundingBoxDegenerateBbox(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	stationsInput := []Station{
		{NodeID: "low", Location: Location{Latitude: -10, Longitude: -10}},
		{NodeID: "mid", Location: Location{Latitude: 0, Longitude: 0}},
		{NodeID: "high", Location: Location{Latitude: 10, Longitude: 10}},
	}

	priceStationsMutex.Lock()
	priceStations = []PriceStation{
		{NodeID: "low", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 150.0}}},
		{NodeID: "mid", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 140.0}}},
		{NodeID: "high", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 130.0}}},
	}
	priceStationsIndex = map[string]int{"low": 0, "mid": 1, "high": 2}
	priceStationsMutex.Unlock()

	selected := selectStationsForBoundingBox(stationsInput, 2, 1.0, 1.0, 1.0, 1.0)
	if len(selected) != 2 {
		t.Fatalf("expected 2 selected stations, got %d", len(selected))
	}

	ids := map[string]bool{}
	for _, s := range selected {
		ids[s.NodeID] = true
	}
	if !ids["high"] || !ids["mid"] {
		t.Fatalf("expected cheaper stations high and mid to be preferred, got %#v", selected)
	}
}

func TestFilterStationsByFuelType(t *testing.T) {
	stationsInput := []Station{
		{NodeID: "1", FuelTypes: []string{"E10", "DIESEL"}},
		{NodeID: "2", FuelTypes: []string{"DIESEL"}},
		{NodeID: "3", FuelTypes: []string{"E5"}},
	}

	filtered := filterStationsByFuelType(stationsInput, "DIESEL")
	if len(filtered) != 2 {
		t.Fatalf("expected 2 stations with DIESEL, got %d", len(filtered))
	}
	if filterStationsByFuelType(stationsInput, "") == nil || len(filterStationsByFuelType(stationsInput, "")) != 3 {
		t.Fatal("expected empty fuel type to return original stations")
	}
}

func TestHaversine(t *testing.T) {
	if got := haversine(51.5074, -0.1278, 51.5074, -0.1278); got != 0 {
		t.Fatalf("expected zero distance, got %v", got)
	}

	got := haversine(51.5074, -0.1278, 53.4808, -2.2426)
	if math.Abs(got-262.0) > 10 {
		t.Fatalf("expected rough London-Manchester distance around 262km, got %v", got)
	}
}

func TestSortStationsByDistance(t *testing.T) {
	stationsInput := []Station{
		{NodeID: "far", Location: Location{Latitude: 55.9533, Longitude: -3.1883}},
		{NodeID: "near", Location: Location{Latitude: 51.5090, Longitude: -0.12}},
		{NodeID: "mid", Location: Location{Latitude: 52.4862, Longitude: -1.8904}},
	}

	sorted := sortStationsByDistance(stationsInput, 51.5074, -0.1278)
	if len(sorted) != 3 {
		t.Fatalf("expected 3 sorted stations, got %d", len(sorted))
	}
	if sorted[0].NodeID != "near" || sorted[1].NodeID != "mid" || sorted[2].NodeID != "far" {
		t.Fatalf("unexpected station order: %s, %s, %s", sorted[0].NodeID, sorted[1].NodeID, sorted[2].NodeID)
	}
}
