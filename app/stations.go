package main

import (
	"math"
	"sort"
)

type Station struct {
	NodeID string `json:"node_id"`
	// MftOrganisationName         string       `json:"mft_organisation_name"`
	PublicPhoneNumber         string `json:"public_phone_number"`
	TradingName               string `json:"trading_name"`
	IsSameTradingAndBrandName bool   `json:"is_same_trading_and_brand_name"`
	BrandName                 string `json:"brand_name"`
	// TemporaryClosure            bool         `json:"temporary_closure"`
	// PermanentClosure            *bool        `json:"permanent_closure"`
	// PermanentClosureDate        *string      `json:"permanent_closure_date"`
	// IsMotorwayServiceStation    bool         `json:"is_motorway_service_station"`
	// IsSupermarketServiceStation bool         `json:"is_supermarket_service_station"`
	Location Location `json:"location"`
	// Amenities                   []string     `json:"amenities"`
	// OpeningTimes                OpeningTimes `json:"opening_times"`
	FuelTypes []string `json:"fuel_types"`
	Distance  float64  `json:"distance,omitempty"` // Distance in miles from a given location, calculated on the fly
}

type Location struct {
	AddressLine1 string `json:"address_line_1"`
	AddressLine2 string `json:"address_line_2"`
	City         string `json:"city"`
	// Country      string    `json:"country"`
	County    string    `json:"county"`
	Postcode  string    `json:"postcode"`
	Latitude  FlexFloat `json:"latitude"`
	Longitude FlexFloat `json:"longitude"`
}

// haversine returns the distance in kilometres between two lat/lon points.
func haversine(lat1, lon1, lat2, lon2 float64) float64 {
	const R = 6371.0 // Earth's radius in km

	dLat := (lat2 - lat1) * math.Pi / 180
	dLon := (lon2 - lon1) * math.Pi / 180

	lat1R := lat1 * math.Pi / 180
	lat2R := lat2 * math.Pi / 180

	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1R)*math.Cos(lat2R)*
			math.Sin(dLon/2)*math.Sin(dLon/2)

	return R * 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}

func StationsByDistance(stations []Station, lat, lon float64) []Station {
	type candidate struct {
		station  Station
		distance float64
	}

	candidates := make([]candidate, len(stations))
	for i, s := range stations {
		candidates[i] = candidate{
			station:  s,
			distance: haversine(lat, lon, float64(s.Location.Latitude), float64(s.Location.Longitude)),
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].distance < candidates[j].distance
	})

	sortedStations := make([]Station, len(candidates))
	for i, c := range candidates {
		sortedStations[i] = c.station
	}

	return sortedStations
}
