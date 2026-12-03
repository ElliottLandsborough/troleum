// Price records from the prices feed, unit normalisation, and the cache of
// known fuel types.
package main

import (
	"context"
	"log"
	"math"
	"sync"
	"time"
)

// FuelPrice returned as nested struct within PriceStation, which is returned by the prices endpoint
type FuelPrice struct {
	FuelType string  `json:"fuel_type"`
	Price    float64 `json:"price"`
	// PriceLastUpdated time.Time `json:"price_last_updated"`
}

// PriceStation struct returned by the prices endpoint, containing station details and a list of fuel prices
type PriceStation struct {
	NodeID string `json:"node_id"`
	// MftOrganisationName string      `json:"mft_organisation_name"`
	// PublicPhoneNumber   string      `json:"public_phone_number"`
	// TradingName         string      `json:"trading_name"`
	FuelPrices []FuelPrice `json:"fuel_prices"`
}

// normalizeFuelPriceValue converts values that appear to be in pounds (e.g. 1.55)
// into pence (e.g. 155.0). Most API values are already in pence and are left unchanged.
func normalizeFuelPriceValue(rawPrice float64) (float64, bool) {
	if rawPrice > 0 && rawPrice < 10 {
		// Keep one decimal place in pence where needed (e.g. 1.608 -> 160.8).
		normalized := math.Round((rawPrice*100)*10) / 10
		return normalized, true
	}

	return rawPrice, false
}

// normalizePriceStationsFuelPrices normalizes fuel price units across a batch of
// price stations. It logs each conversion and a batch summary for traceability.
func normalizePriceStationsFuelPrices(priceStationsList []PriceStation) int {
	convertedCount := 0

	for stationIdx := range priceStationsList {
		for priceIdx := range priceStationsList[stationIdx].FuelPrices {
			price := &priceStationsList[stationIdx].FuelPrices[priceIdx]
			normalized, converted := normalizeFuelPriceValue(price.Price)
			if !converted {
				continue
			}

			log.Printf(
				"[PRICES] Normalized price from pounds to pence: node_id=%s fuel_type=%s raw=%.3f normalized=%.1f",
				priceStationsList[stationIdx].NodeID,
				price.FuelType,
				price.Price,
				normalized,
			)

			price.Price = normalized
			convertedCount++
		}
	}

	if convertedCount > 0 {
		log.Printf("[PRICES] Completed normalization: converted %d fuel price value(s) from pounds to pence", convertedCount)
	}

	return convertedCount
}

// fuelTypesCache lists every fuel type seen in the price data. It is
// refreshed every 5 minutes by continuousUpdateCachedFuelTypes.
var (
	fuelTypesCache      []string
	fuelTypesCacheMutex sync.Mutex
)

// Update the fuel types cache with the latest unique fuel types from all stations in memory
func updateFuelTypesCache() {
	priceStationsMutex.Lock()
	priceStationsSnapshot := make([]PriceStation, len(priceStations))
	copy(priceStationsSnapshot, priceStations)
	priceStationsMutex.Unlock()

	fuelTypeSet := make(map[string]struct{})
	for _, station := range priceStationsSnapshot {
		for _, price := range station.FuelPrices {
			fuelTypeSet[price.FuelType] = struct{}{}
		}
	}

	fuelTypes := make([]string, 0, len(fuelTypeSet))
	for fuelType := range fuelTypeSet {
		fuelTypes = append(fuelTypes, fuelType)
	}
	fuelTypeCount := len(fuelTypes)

	fuelTypesCacheMutex.Lock()
	fuelTypesCache = fuelTypes
	fuelTypesCacheMutex.Unlock()
	log.Printf("[CACHE] Updated fuel types cache with %d unique fuel types", fuelTypeCount)
}

// Get the current list of unique fuel types from the cache
func getCachedFuelTypes() []string {
	fuelTypesCacheMutex.Lock()
	defer fuelTypesCacheMutex.Unlock()

	return append([]string(nil), fuelTypesCache...) // Return a copy to prevent external modification
}

func continuousUpdateCachedFuelTypes(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	for {
		log.Println("[CACHE] Updating fuel types cache")
		updateFuelTypesCache()
		select {
		case <-ctx.Done():
			log.Println("[CACHE] Shutdown requested, stopping fuel types cache updater")
			return
		case <-ticker.C:
		}
	}
}
