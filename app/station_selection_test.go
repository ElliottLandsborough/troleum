package main

import (
	"math"
	"slices"
	"testing"
)

func TestStationsQueryMatchesBoundingBox(t *testing.T) {
	q := stationsQuery{hasBBox: true, minLat: 51.0, minLng: -0.5, maxLat: 52.0, maxLng: 0.5}
	for _, tt := range []struct {
		station Station
		want    bool
	}{
		{Station{NodeID: "inside", Location: Location{Latitude: 51.5, Longitude: -0.1}}, true},
		{Station{NodeID: "on the edge", Location: Location{Latitude: 52.0, Longitude: 0.5}}, true},
		{Station{NodeID: "outside-lat", Location: Location{Latitude: 53.0, Longitude: 0.0}}, false},
		{Station{NodeID: "outside-lng", Location: Location{Latitude: 51.7, Longitude: 1.5}}, false},
	} {
		if got := q.matches(&tt.station); got != tt.want {
			t.Errorf("%s: matches = %v, want %v", tt.station.NodeID, got, tt.want)
		}
	}
	if !(stationsQuery{}).matches(&Station{}) {
		t.Error("a query without filters should match every station")
	}
}

func TestStationsQueryNeverMatchesClosedStations(t *testing.T) {
	inBox := Location{Latitude: 51.5, Longitude: -0.1}
	q := stationsQuery{fuelType: "E10", hasBBox: true, minLat: 51.0, minLng: -0.5, maxLat: 52.0, maxLng: 0.5}
	for _, tt := range []struct {
		name    string
		station Station
		want    bool
	}{
		{"open", Station{Location: inBox, FuelTypes: []string{"E10"}}, true},
		{"temporarily closed", Station{TemporaryClosure: true, Location: inBox, FuelTypes: []string{"E10"}}, false},
		{"permanently closed", Station{PermanentClosure: true, Location: inBox, FuelTypes: []string{"E10"}}, false},
	} {
		if got := q.matches(&tt.station); got != tt.want {
			t.Errorf("%s: matches = %v, want %v", tt.name, got, tt.want)
		}
		if got := (stationsQuery{}).matches(&tt.station); got != tt.want {
			t.Errorf("%s with no filters: matches = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestStationsQueryExcludeMotorway(t *testing.T) {
	motorway := Station{IsMotorwayServiceStation: true}
	if !(stationsQuery{}).matches(&motorway) {
		t.Error("expected motorway services to match by default")
	}
	q := stationsQuery{excludeMotorway: true}
	if q.matches(&motorway) {
		t.Error("expected motorway services to be excluded")
	}
	if !q.matches(&Station{}) {
		t.Error("expected other stations to still match")
	}
}

func TestStationsQueryMatchesFuelType(t *testing.T) {
	q := stationsQuery{fuelType: "DIESEL"}
	if !q.matches(&Station{FuelTypes: []string{"E10", "DIESEL"}}) {
		t.Error("expected a station selling DIESEL to match")
	}
	if q.matches(&Station{FuelTypes: []string{"E5"}}) {
		t.Error("expected a station without DIESEL not to match")
	}
	if q.matches(&Station{}) {
		t.Error("expected a station without fuel types not to match")
	}
}

func TestLowestPrices(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	priceStationsMutex.Lock()
	priceStations = []PriceStation{{NodeID: "station-1", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 155.0}, {FuelType: "DIESEL", Price: 149.9}}}, {NodeID: "station-2", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 0}, {FuelType: "DIESEL", Price: 160.0}}}, {NodeID: "station-3", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 0}}}}
	priceStationsIndex = map[string]int{"station-1": 0, "station-2": 1, "station-3": 2}
	priceStationsMutex.Unlock()

	got := lowestPrices([]Station{{NodeID: "station-2"}, {NodeID: "station-1"}, {NodeID: "station-3"}, {NodeID: "no-prices"}})
	want := []float64{160.0, 149.9, math.MaxFloat64, math.MaxFloat64}
	if !slices.Equal(got, want) {
		t.Fatalf("expected %v (zero prices ignored, MaxFloat64 when none), got %v", want, got)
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

func TestHaversine(t *testing.T) {
	if got := haversine(51.5074, -0.1278, 51.5074, -0.1278); got != 0 {
		t.Fatalf("expected zero distance, got %v", got)
	}

	got := haversine(51.5074, -0.1278, 53.4808, -2.2426)
	if math.Abs(got-262.0) > 10 {
		t.Fatalf("expected rough London-Manchester distance around 262km, got %v", got)
	}
}

func TestSortByDistanceFrom(t *testing.T) {
	stationsInput := []Station{
		{NodeID: "far", Location: Location{Latitude: 55.9533, Longitude: -3.1883}},
		{NodeID: "near", Location: Location{Latitude: 51.5090, Longitude: -0.12}},
		{NodeID: "tie-a", Location: Location{Latitude: 52.4862, Longitude: -1.8904}},
		{NodeID: "tie-b", Location: Location{Latitude: 52.4862, Longitude: -1.8904}},
	}

	sorted := sortByDistanceFrom(stationsInput, 51.5074, -0.1278, len(stationsInput))

	var order []string
	for _, s := range sorted {
		order = append(order, s.NodeID)
	}
	if want := []string{"near", "tie-a", "tie-b", "far"}; !slices.Equal(order, want) {
		t.Fatalf("expected order %v (ties in input order), got %v", want, order)
	}
	wantMiles := math.Round(haversine(51.5074, -0.1278, 55.9533, -3.1883)*milesPerKm*100) / 100
	if sorted[3].Distance != wantMiles {
		t.Fatalf("expected far station Distance %v miles, got %v", wantMiles, sorted[3].Distance)
	}
	if stationsInput[0].Distance != 0 {
		t.Fatal("expected the input stations to be left unchanged")
	}

	nearest := sortByDistanceFrom(stationsInput, 51.5074, -0.1278, 2)
	if len(nearest) != 2 || nearest[0].NodeID != "near" || nearest[1].NodeID != "tie-a" {
		t.Fatalf("expected the nearest 2 stations near, tie-a, got %v", nearest)
	}
}
