package main

import (
	"math"
	"slices"
	"testing"
	"time"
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

func TestPriceRanks(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	now := time.Now()
	recent := FeedTime(now.Add(-24 * time.Hour).Unix())
	old := FeedTime(now.Add(-40 * 24 * time.Hour).Unix())
	mergePriceStations([]PriceStation{
		{NodeID: "mixed", FuelPrices: []FuelPrice{
			{FuelType: "E10", Price: 130.0, PriceLastUpdated: old},
			{FuelType: "E10_2", Price: 155.0, PriceLastUpdated: recent},
			{FuelType: "DIESEL", Price: 149.9, PriceLastUpdated: recent},
		}},
		{NodeID: "zero", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 0}, {FuelType: "DIESEL", Price: 160.0}}},
		{NodeID: "only-zero", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 0}}},
		{NodeID: "all-stale", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 120.0, PriceLastUpdated: old}}},
		{NodeID: "no-date", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 140.0}}},
	})
	stationsInput := []Station{{NodeID: "mixed"}, {NodeID: "zero"}, {NodeID: "only-zero"}, {NodeID: "all-stale"}, {NodeID: "no-date"}, {NodeID: "no-prices"}}

	for _, tt := range []struct {
		fuelType string
		want     []priceRank
	}{
		// Any fuel: the stale 130.0 loses to the up-to-date 149.9.
		{"", []priceRank{{0, 149.9}, {0, 160.0}, {2, 0}, {1, 120.0}, {0, 140.0}, {2, 0}}},
		{"E10", []priceRank{{1, 130.0}, {2, 0}, {2, 0}, {1, 120.0}, {0, 140.0}, {2, 0}}},
		{"DIESEL", []priceRank{{0, 149.9}, {0, 160.0}, {2, 0}, {2, 0}, {2, 0}, {2, 0}}},
	} {
		if got := priceRanks(stationsInput, tt.fuelType, now); !slices.Equal(got, tt.want) {
			t.Errorf("fuel %q: expected %v, got %v", tt.fuelType, tt.want, got)
		}
	}
}

func TestFuelPriceIsStale(t *testing.T) {
	now := time.Now()
	cutoff := staleCutoff(now)
	for _, tt := range []struct {
		updated FeedTime
		want    bool
	}{
		{0, false},
		{FeedTime(now.Unix()), false},
		{cutoff + 1, false},
		{cutoff, true},
		{cutoff - 1, true},
	} {
		if got := (FuelPrice{PriceLastUpdated: tt.updated}).isStale(cutoff); got != tt.want {
			t.Errorf("updated %d (cutoff %d): isStale = %v, want %v", tt.updated, cutoff, got, tt.want)
		}
	}
}

// In a crowded cell, the station with the cheapest price for the selected
// fuel is picked, and an old low price does not beat an up-to-date one.
func TestSelectStationsForBoundingBoxRanksBySelectedFuelAndFreshness(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	now := time.Now()
	recent := FeedTime(now.Add(-time.Hour).Unix())
	old := FeedTime(now.Add(-40 * 24 * time.Hour).Unix())
	here := Location{Latitude: 1.0, Longitude: 1.0}
	stationsInput := []Station{{NodeID: "cheap-petrol", Location: here}, {NodeID: "cheap-diesel", Location: here}, {NodeID: "stale-diesel", Location: here}}
	mergePriceStations([]PriceStation{
		{NodeID: "cheap-petrol", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 130.0, PriceLastUpdated: recent}, {FuelType: "DIESEL", Price: 160.0, PriceLastUpdated: recent}}},
		{NodeID: "cheap-diesel", FuelPrices: []FuelPrice{{FuelType: "E10", Price: 140.0, PriceLastUpdated: recent}, {FuelType: "DIESEL", Price: 145.0, PriceLastUpdated: recent}}},
		{NodeID: "stale-diesel", FuelPrices: []FuelPrice{{FuelType: "DIESEL", Price: 120.0, PriceLastUpdated: old}}},
	})

	for fuelType, want := range map[string]string{"": "cheap-petrol", "E10": "cheap-petrol", "DIESEL": "cheap-diesel"} {
		q := stationsQuery{fuelType: fuelType, hasBBox: true, maxLat: 10, maxLng: 10}
		if got := selectStationsForBoundingBox(stationsInput, 1, q); got[0].NodeID != want {
			t.Errorf("fuel %q: expected %s, got %s", fuelType, want, got[0].NodeID)
		}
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
	selected := selectStationsForBoundingBox(stationsInput, 2, stationsQuery{hasBBox: true, maxLat: 10, maxLng: 10})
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

	selected := selectStationsForBoundingBox(stationsInput, 2, stationsQuery{hasBBox: true, minLat: 1, minLng: 1, maxLat: 1, maxLng: 1})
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
