package main

import (
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// seedStationsForBenchmark fills the stores with n stations spread over
// mainland Britain, about the size of the live data, with prices for most.
func seedStationsForBenchmark(n int) {
	resetGlobalMemoryStateForTest()
	rng := rand.New(rand.NewPCG(1, 2))
	fuelSets := [][]string{{"E10", "B7_STANDARD"}, {"E10", "E5", "B7_STANDARD"}, {"E10", "E5", "B7_STANDARD", "B7_PREMIUM"}, {"B7_STANDARD"}}

	newStations := make([]Station, 0, n)
	newPrices := make([]PriceStation, 0, n)
	for i := range n {
		id := fmt.Sprintf("node-%05d", i)
		fuels := fuelSets[rng.IntN(len(fuelSets))]
		newStations = append(newStations, Station{
			NodeID:      id,
			TradingName: "Station " + id,
			BrandName:   "Brand",
			FuelTypes:   fuels,
			Location: Location{
				AddressLine1: "1 High Street",
				City:         "Town",
				Postcode:     "AB1 2CD",
				Latitude:     FlexFloat(50.2 + rng.Float64()*7.5),
				Longitude:    FlexFloat(-5.5 + rng.Float64()*7.2),
			},
		})
		if rng.IntN(10) > 0 {
			prices := make([]FuelPrice, 0, len(fuels))
			for _, fuel := range fuels {
				prices = append(prices, FuelPrice{FuelType: fuel, Price: 130 + float64(rng.IntN(400))/10})
			}
			newPrices = append(newPrices, PriceStation{NodeID: id, FuelPrices: prices})
		}
	}
	mergeStations(newStations)
	mergePriceStations(newPrices)
}

// stationsBenchmarkQueries are the requests the frontend makes, plus the
// API's other shapes.
var stationsBenchmarkQueries = []struct{ name, query string }{
	{"bbox_and_location_city", "bbox=51.3,-0.5,51.7,0.3&lat=51.5074&lng=-0.1278"},
	{"bbox_and_location_country", "bbox=50,-6,58,2&lat=53.48&lng=-2.24"},
	{"bbox_location_fuel", "bbox=51.3,-0.5,51.7,0.3&lat=51.5074&lng=-0.1278&fuel_type=E10"},
	{"bbox_only_country", "bbox=50,-6,58,2"},
	{"location_only", "lat=51.5074&lng=-0.1278"},
	{"location_fuel", "fuel_type=B7_PREMIUM&lat=53.48&lng=-2.24"},
	{"no_params", ""},
	{"bbox_small", "bbox=53.4,-2.3,53.5,-2.2&lat=53.45&lng=-2.25"},
	{"bbox_empty", "bbox=0,0,0.1,0.1"},
}

func BenchmarkStationsAPIHandler(b *testing.B) {
	seedStationsForBenchmark(8200)
	log.SetOutput(io.Discard)
	b.Cleanup(func() {
		log.SetOutput(os.Stderr)
		resetGlobalMemoryStateForTest()
	})
	for _, q := range stationsBenchmarkQueries {
		b.Run(q.name, func(b *testing.B) {
			req := httptest.NewRequest(http.MethodGet, "/api/stations?"+q.query, nil)
			b.ReportAllocs()
			for b.Loop() {
				stationsAPIHandler(httptest.NewRecorder(), req)
			}
		})
	}
}
