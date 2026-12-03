// Price records from the prices feed, unit normalisation, and when a price is
// out of date.
package main

import (
	"log"
	"math"
	"time"
)

// FuelPrice returned as nested struct within PriceStation, which is returned by the prices endpoint
type FuelPrice struct {
	FuelType         string   `json:"fuel_type"`
	Price            float64  `json:"price"`
	PriceLastUpdated FeedTime `json:"price_last_updated"`
}

// stalePriceAge is how long a station can leave a price without updating it
// before the price may be out of date: such prices rank after up-to-date
// ones and are counted in /api/stats. main.js uses the same (STALE_PRICE_DAYS).
const stalePriceAge = 30 * 24 * time.Hour

// staleCutoff is the update time at or before which a price is stale at now.
func staleCutoff(now time.Time) FeedTime {
	return FeedTime(now.Add(-stalePriceAge).Unix())
}

// isStale reports whether the price was last updated at or before cutoff
// (see staleCutoff). A price with no update time is not stale.
func (p FuelPrice) isStale(cutoff FeedTime) bool {
	return p.PriceLastUpdated != 0 && p.PriceLastUpdated <= cutoff
}

// PriceStation struct returned by the prices endpoint, containing station details and a list of fuel prices
type PriceStation struct {
	NodeID string `json:"node_id"`
	// MftOrganisationName string      `json:"mft_organisation_name"`
	// PublicPhoneNumber   string      `json:"public_phone_number"`
	// TradingName         string      `json:"trading_name"`
	FuelPrices []FuelPrice `json:"fuel_prices"`
}

// A believable pump price in pence per litre. Prices outside this range
// after unit conversion are dropped rather than shown (or ranked as the
// cheapest station).
const (
	minPlausiblePencePerLitre = 50.0
	maxPlausiblePencePerLitre = 500.0
)

// normalizeFuelPriceValue converts prices given in other units into pence:
// pounds (1.55 -> 155.0) and tenths of a penny (1549 -> 154.9). Most API
// values are already in pence and are left unchanged.
func normalizeFuelPriceValue(rawPrice float64) (float64, bool) {
	switch {
	case rawPrice > 0 && rawPrice < 10:
		// Keep one decimal place in pence where needed (e.g. 1.608 -> 160.8).
		return math.Round(rawPrice*100*10) / 10, true
	case rawPrice >= 1000 && rawPrice < 3000:
		return math.Round(rawPrice) / 10, true
	}
	return rawPrice, false
}

func isPlausibleFuelPrice(pence float64) bool {
	return pence >= minPlausiblePencePerLitre && pence <= maxPlausiblePencePerLitre
}

// normalizePriceStationsFuelPrices converts each price to pence (see
// normalizeFuelPriceValue) and drops prices that are still not believable.
// It logs each change and returns how many prices were converted and dropped.
func normalizePriceStationsFuelPrices(priceStationsList []PriceStation) (converted, dropped int) {
	for stationIdx := range priceStationsList {
		station := &priceStationsList[stationIdx]
		kept := station.FuelPrices[:0]
		for _, price := range station.FuelPrices {
			normalized, wasConverted := normalizeFuelPriceValue(price.Price)
			if !isPlausibleFuelPrice(normalized) {
				log.Printf("[PRICES] Dropped implausible price: node_id=%s fuel_type=%s raw=%v", station.NodeID, price.FuelType, price.Price)
				dropped++
				continue
			}
			if wasConverted {
				log.Printf("[PRICES] Converted price to pence: node_id=%s fuel_type=%s raw=%v normalized=%.1f", station.NodeID, price.FuelType, price.Price, normalized)
				price.Price = normalized
				converted++
			}
			kept = append(kept, price)
		}
		station.FuelPrices = kept
	}
	return converted, dropped
}
