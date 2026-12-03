// Converts stations into the JSON shape the frontend expects, cleaning up
// names, addresses, phone numbers and prices on the way.
package main

import (
	"fmt"
	"math"
	"regexp"
	"strings"
)

var (
	browserPhonePattern  = regexp.MustCompile(`^[0-9+() /.-]{3,32}$`)
	browserTelURIPattern = regexp.MustCompile(`^\+?[0-9]{3,20}$`)
)

type BrowserFuelPrice struct {
	FuelType  string  `json:"fuel_type"`
	Price     float64 `json:"price"`
	UpdatedAt string  `json:"updated_at,omitempty"` // RFC 3339, UTC
}

type BrowserStation struct {
	ID       string             `json:"id"`
	Name     string             `json:"name"`
	Lat      FlexFloat          `json:"lat"`
	Lng      FlexFloat          `json:"lng"`
	Type     string             `json:"type"`
	Prices   []BrowserFuelPrice `json:"prices,omitempty"`
	Address  string             `json:"address"`
	Phone    string             `json:"phone,omitempty"`
	PhoneURI string             `json:"phone_uri,omitempty"`
	Distance float64            `json:"distance"`

	Motorway     bool                 `json:"motorway,omitempty"`
	Supermarket  bool                 `json:"supermarket,omitempty"`
	Amenities    []string             `json:"amenities,omitempty"`
	OpeningHours *BrowserOpeningHours `json:"opening_hours,omitempty"`
}

func toBrowserStations(stations []Station) []BrowserStation {
	formatted := make([]BrowserStation, len(stations))
	for i, s := range stations {
		phone, phoneURI := sanitizePhoneForBrowser(s.PublicPhoneNumber)
		formatted[i] = BrowserStation{
			ID:       s.NodeID,
			Name:     sanitizeBrowserText(formatStationName(s), "Unnamed Station", 120),
			Lat:      s.Location.Latitude,
			Lng:      s.Location.Longitude,
			Type:     "landmark",
			Prices:   sanitizeFuelPricesForBrowser(pricesForStation(s)),
			Address:  sanitizeBrowserText(formatStationAddress(s), "No address available", 200),
			Phone:    phone,
			PhoneURI: phoneURI,
			Distance: sanitizeDistanceForBrowser(s.Distance),

			Motorway:     s.IsMotorwayServiceStation,
			Supermarket:  s.IsSupermarketServiceStation,
			Amenities:    s.Amenities.codes(),
			OpeningHours: s.OpeningTimes.toBrowser(),
		}
	}
	return formatted
}

func sanitizeBrowserText(value, fallback string, maxRunes int) string {
	normalized := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, value)

	normalized = strings.Join(strings.Fields(normalized), " ")
	normalized = strings.ReplaceAll(normalized, " ,", ",")
	if normalized == "" {
		normalized = fallback
	}

	if maxRunes > 0 {
		runes := []rune(normalized)
		if len(runes) > maxRunes {
			normalized = strings.TrimSpace(string(runes[:maxRunes]))
		}
	}

	if normalized == "" {
		return fallback
	}

	return normalized
}

func sanitizeFuelPricesForBrowser(prices []FuelPrice) []BrowserFuelPrice {
	sanitized := make([]BrowserFuelPrice, 0, len(prices))
	for _, price := range prices {
		fuelType := strings.TrimSpace(price.FuelType)
		if !fuelTypePattern.MatchString(fuelType) {
			continue
		}
		if math.IsNaN(price.Price) || math.IsInf(price.Price, 0) || price.Price < 0 || price.Price > 1000 {
			continue
		}

		sanitized = append(sanitized, BrowserFuelPrice{
			FuelType:  fuelType,
			Price:     price.Price,
			UpdatedAt: price.PriceLastUpdated.browserString(),
		})
	}
	return sanitized
}

func sanitizePhoneForBrowser(phone string) (string, string) {
	display := sanitizeBrowserText(phone, "", 32)
	if display == "" || !browserPhonePattern.MatchString(display) {
		return "", ""
	}

	uriDigits := strings.Map(func(r rune) rune {
		if (r >= '0' && r <= '9') || r == '+' {
			return r
		}
		return -1
	}, display)

	if !browserTelURIPattern.MatchString(uriDigits) {
		return "", ""
	}

	return display, "tel:" + uriDigits
}

func sanitizeDistanceForBrowser(distance float64) float64 {
	if math.IsNaN(distance) || math.IsInf(distance, 0) || distance < 0 {
		return 0
	}
	return distance
}

func formatStationName(s Station) string {
	if s.TradingName == "" && s.BrandName == "" {
		return "Unnamed Station"
	}

	if s.IsSameTradingAndBrandName {
		return s.BrandName
	}

	if s.TradingName == "" {
		return s.BrandName
	}

	if s.BrandName == "" {
		return s.TradingName
	}

	return fmt.Sprintf("%s - %s", s.BrandName, s.TradingName)
}

func pricesForStation(s Station) []FuelPrice {
	priceStationsMutex.Lock()
	defer priceStationsMutex.Unlock()

	priceStation, exists := priceStationsIndex[s.NodeID]
	if !exists {
		return nil
	}

	// Return a copy so callers cannot observe or mutate the shared backing array.
	return append([]FuelPrice(nil), priceStations[priceStation].FuelPrices...)
}

func formatStationAddress(s Station) string {
	parts := []string{}
	for _, p := range []string{s.Location.AddressLine1, s.Location.AddressLine2, s.Location.City, s.Location.County, s.Location.Postcode} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ", ")
}
