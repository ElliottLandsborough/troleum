// Station records from the stations feed.
package main

import (
	"encoding/json"
	"fmt"
	"strconv"
)

type Station struct {
	NodeID string `json:"node_id"`
	// MftOrganisationName         string       `json:"mft_organisation_name"`
	PublicPhoneNumber         string `json:"public_phone_number"`
	TradingName               string `json:"trading_name"`
	IsSameTradingAndBrandName bool   `json:"is_same_trading_and_brand_name"`
	BrandName                 string `json:"brand_name"`
	TemporaryClosure          bool   `json:"temporary_closure"`
	// PermanentClosure is null in the feed for most stations; null reads as false.
	PermanentClosure bool `json:"permanent_closure"`
	// PermanentClosureDate is not read: trading stations carry dates such as 2008-01-01.
	IsMotorwayServiceStation    bool         `json:"is_motorway_service_station"`
	IsSupermarketServiceStation bool         `json:"is_supermarket_service_station"`
	Location                    Location     `json:"location"`
	Amenities                   Amenities    `json:"amenities"`
	OpeningTimes                OpeningTimes `json:"opening_times"`
	FuelTypes                   []string     `json:"fuel_types"`
	Distance                    float64      `json:"distance,omitempty"` // Distance in miles from a given location, calculated on the fly
}

// isClosed reports whether the feed marks the station as closed, for now or
// for good. Closed stations are kept in the store but never served.
func (s *Station) isClosed() bool {
	return s.TemporaryClosure || s.PermanentClosure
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

// FlexFloat is a custom type that can unmarshal from both string and float64
type FlexFloat float64

// UnmarshalJSON implements custom JSON unmarshaling for FlexFloat
func (f *FlexFloat) UnmarshalJSON(data []byte) error {
	// Try to unmarshal as a number first
	var num float64
	if err := json.Unmarshal(data, &num); err == nil {
		*f = FlexFloat(num)
		return nil
	}

	// If that fails, try to unmarshal as a string and convert
	var str string
	if err := json.Unmarshal(data, &str); err != nil {
		return err
	}

	// Convert string to float64
	num, err := strconv.ParseFloat(str, 64)
	if err != nil {
		return fmt.Errorf("cannot convert %q to float64: %w", str, err)
	}

	*f = FlexFloat(num)
	return nil
}
