package main

import (
	"context"
	"slices"
	"testing"
)

func TestNormalizeFuelPriceValue(t *testing.T) {
	tests := []struct {
		name      string
		raw       float64
		want      float64
		converted bool
	}{
		{name: "already in pence", raw: 152.9, want: 152.9, converted: false},
		{name: "pounds to pence", raw: 1.609, want: 160.9, converted: true},
		{name: "tenths of a penny to pence", raw: 1549, want: 154.9, converted: true},
		{name: "premium price in pence unchanged", raw: 269.9, want: 269.9, converted: false},
		{name: "zero unchanged", raw: 0, want: 0, converted: false},
		{name: "negative unchanged", raw: -1, want: -1, converted: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, converted := normalizeFuelPriceValue(tt.raw)
			if got != tt.want || converted != tt.converted {
				t.Fatalf("normalizeFuelPriceValue(%v) = (%v, %v), want (%v, %v)", tt.raw, got, converted, tt.want, tt.converted)
			}
		})
	}
}

func TestNormalizePriceStationsFuelPrices(t *testing.T) {
	// Values seen in the real Fuel Finder data.
	input := []PriceStation{{
		NodeID: "station-1",
		FuelPrices: []FuelPrice{
			{FuelType: "E10", Price: 1.609},        // pounds
			{FuelType: "B7_STANDARD", Price: 1879}, // tenths of a penny
			{FuelType: "DIESEL", Price: 152.9},     // pence
			{FuelType: "E5", Price: 19},            // not believable
			{FuelType: "B7_PREMIUM", Price: 0},     // not believable
			{FuelType: "HVO", Price: 750},          // not believable
		},
	}}

	converted, dropped := normalizePriceStationsFuelPrices(input)
	if converted != 2 || dropped != 3 {
		t.Fatalf("expected 2 conversions and 3 dropped, got %d and %d", converted, dropped)
	}
	want := []FuelPrice{{FuelType: "E10", Price: 160.9}, {FuelType: "B7_STANDARD", Price: 187.9}, {FuelType: "DIESEL", Price: 152.9}}
	got := input[0].FuelPrices
	if len(got) != len(want) {
		t.Fatalf("expected prices %v, got %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("expected prices %v, got %v", want, got)
		}
	}
}

func TestUpdateFuelTypesCacheAndGetCachedFuelTypes(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	priceStationsMutex.Lock()
	priceStations = []PriceStation{
		{NodeID: "1", FuelPrices: []FuelPrice{{FuelType: "E10"}, {FuelType: "DIESEL"}}},
		{NodeID: "2", FuelPrices: []FuelPrice{{FuelType: "E10"}, {FuelType: "PREMIUM"}}},
	}
	priceStationsMutex.Unlock()

	updateFuelTypesCache()
	fuelTypes := getCachedFuelTypes()
	if len(fuelTypes) != 3 {
		t.Fatalf("expected 3 unique fuel types, got %d (%v)", len(fuelTypes), fuelTypes)
	}

	fuelTypes[0] = "MUTATED"
	fresh := getCachedFuelTypes()
	for _, value := range fresh {
		if value == "MUTATED" {
			t.Fatal("expected getCachedFuelTypes to return a copy")
		}
	}
}

func TestContinuousUpdateCachedFuelTypesStopsWhenContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	continuousUpdateCachedFuelTypes(ctx)
}

func TestUpdateFuelTypesCacheIsSorted(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	priceStationsMutex.Lock()
	priceStations = []PriceStation{
		{NodeID: "1", FuelPrices: []FuelPrice{{FuelType: "HVO"}, {FuelType: "E5"}, {FuelType: "B7_STANDARD"}}},
		{NodeID: "2", FuelPrices: []FuelPrice{{FuelType: "E10"}, {FuelType: "B10"}, {FuelType: "B7_PREMIUM"}}},
	}
	priceStationsMutex.Unlock()

	// Map iteration order is random, so check several times.
	want := []string{"B10", "B7_PREMIUM", "B7_STANDARD", "E10", "E5", "HVO"}
	for range 20 {
		updateFuelTypesCache()
		if got := getCachedFuelTypes(); !slices.Equal(got, want) {
			t.Fatalf("expected %v, got %v", want, got)
		}
	}
}
