package main

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestAmenitiesDecode(t *testing.T) {
	for _, tt := range []struct {
		json string
		want []string
	}{
		{`["water_filling","car_wash","adblue_pumps"]`, []string{"adblue_pumps", "car_wash", "water_filling"}},
		{`["car_wash","car_wash"]`, []string{"car_wash"}},
		{`["jet_wash_for_horses"]`, nil},
		{`[]`, nil},
		{`null`, nil},
		{`"car_wash"`, nil},
		{`[1,2]`, nil},
	} {
		var a Amenities
		if err := json.Unmarshal([]byte(tt.json), &a); err != nil {
			t.Fatalf("%s: %v", tt.json, err)
		}
		if got := a.codes(); !slices.Equal(got, tt.want) {
			t.Errorf("%s: codes = %v, want %v", tt.json, got, tt.want)
		}
	}
}

func TestAmenitiesFitTheBitmask(t *testing.T) {
	if len(amenityCodes) > 8 {
		t.Fatalf("%d amenity codes do not fit in a uint8", len(amenityCodes))
	}
}

func TestParseDayHours(t *testing.T) {
	for _, tt := range []struct {
		open, close string
		is24        bool
		want        string
	}{
		{"06:00:00", "23:00:00", false, "06:00-23:00"},
		{"06:00:00", "00:00:00", false, "06:00-24:00"}, // closes at midnight
		{"06:00:00", "23:59:00", false, "06:00-24:00"},
		{"06:00:00", "02:00:00", false, "06:00-02:00"}, // closes after midnight
		{"23:00:00", "00:00:00", false, "23:00-24:00"},
		{"07:30", "20:30", false, "07:30-20:30"},
		{"00:00:00", "23:59:00", true, "24h"},
		{"06:00:00", "22:00:00", true, "24h"},
		{"00:00:00", "23:59:00", false, "24h"},
		{"00:00:00", "00:00:00", false, "closed"},
		{"22:00:00", "22:00:00", false, ""},
		{"23:59:00", "23:59:00", false, ""},
		{"09:00:00", "09:01:00", false, ""}, // a placeholder, not one minute of trading
		{"23:50:00", "00:10:00", false, ""},
		{"23:30:00", "00:00:00", false, "23:30-24:00"},
		{"", "", false, ""},
		{"6am", "10pm", false, ""},
		{"25:00:00", "23:00:00", false, ""},
		{"06:60:00", "23:00:00", false, ""},
		{"6:00:00", "23:00:00", false, ""},
	} {
		if got := parseDayHours(tt.open, tt.close, tt.is24).browserString(); got != tt.want {
			t.Errorf("%q-%q 24h=%v: got %q, want %q", tt.open, tt.close, tt.is24, got, tt.want)
		}
	}
}

func decodeOpeningTimes(t *testing.T, data string) *BrowserOpeningHours {
	t.Helper()
	var o OpeningTimes
	if err := json.Unmarshal([]byte(data), &o); err != nil {
		t.Fatalf("%s: %v", data, err)
	}
	return o.toBrowser()
}

func TestOpeningTimesDecode(t *testing.T) {
	got := decodeOpeningTimes(t, `{
		"usual_days": {
			"monday":    {"open": "06:00:00", "close": "22:00:00", "is_24_hours": false},
			"tuesday":   {"open": "06:00:00", "close": "22:00:00", "is_24_hours": false},
			"wednesday": {"open": "06:00:00", "close": "22:00:00", "is_24_hours": false},
			"thursday":  {"open": "06:00:00", "close": "22:00:00", "is_24_hours": false},
			"friday":    {"open": "06:00:00", "close": "00:00:00", "is_24_hours": false},
			"saturday":  {"open": "00:00:00", "close": "23:59:00", "is_24_hours": true},
			"sunday":    {"open": "00:00:00", "close": "00:00:00", "is_24_hours": false}
		},
		"bank_holiday": {"type": "bank holiday", "open_time": "09:00:00", "close_time": "17:00:00", "is_24_hours": false}
	}`)
	want := &BrowserOpeningHours{
		Days:        [7]string{"06:00-22:00", "06:00-22:00", "06:00-22:00", "06:00-22:00", "06:00-24:00", "24h", "closed"},
		BankHoliday: "09:00-17:00",
	}
	if got == nil || *got != *want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestOpeningTimesStandardBankHolidayIsOmitted(t *testing.T) {
	got := decodeOpeningTimes(t, `{
		"usual_days": {"monday": {"open": "06:00:00", "close": "22:00:00", "is_24_hours": false}},
		"bank_holiday": {"type": "standard", "open_time": "06:00:00", "close_time": "22:00:00", "is_24_hours": false}
	}`)
	if got == nil || got.BankHoliday != "" {
		t.Fatalf("expected usual hours and no bank holiday hours, got %+v", got)
	}
	if got.Days[0] != "06:00-22:00" || got.Days[1] != "" {
		t.Fatalf("expected Monday's hours and the missing days unknown, got %q", got.Days)
	}
}

func TestOpeningTimesUnknown(t *testing.T) {
	allClosed := `{"usual_days": {` +
		`"monday": {"open": "00:00:00", "close": "00:00:00"}, "tuesday": {"open": "00:00:00", "close": "00:00:00"},` +
		`"wednesday": {"open": "00:00:00", "close": "00:00:00"}, "thursday": {"open": "00:00:00", "close": "00:00:00"},` +
		`"friday": {"open": "00:00:00", "close": "00:00:00"}, "saturday": {"open": "00:00:00", "close": "00:00:00"},` +
		`"sunday": {"open": "00:00:00", "close": "00:00:00"}},` +
		`"bank_holiday": {"type": "bank holiday", "open_time": "00:00:00", "close_time": "00:00:00"}}`
	for _, data := range []string{`null`, `{}`, `"06:00-22:00"`, `{"usual_days": []}`, allClosed} {
		if got := decodeOpeningTimes(t, data); got != nil {
			t.Errorf("%s: expected no hours, got %+v", data, got)
		}
	}
}

func TestFeedTimeDecode(t *testing.T) {
	for _, tt := range []struct {
		json string
		want string
	}{
		{`"2026-04-10T14:03:31.681Z"`, "2026-04-10T14:03:31Z"},
		{`"2026-04-10T15:03:31+01:00"`, "2026-04-10T14:03:31Z"},
		{`""`, ""},
		{`null`, ""},
		{`"yesterday"`, ""},
		{`1712757811`, ""},
	} {
		var ft FeedTime
		if err := json.Unmarshal([]byte(tt.json), &ft); err != nil {
			t.Fatalf("%s: %v", tt.json, err)
		}
		if got := ft.browserString(); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.json, got, tt.want)
		}
	}
}

// A malformed optional detail must not cost the station its place on the map.
func TestStationWithMalformedDetailsStillDecodes(t *testing.T) {
	page := []byte(`[{"node_id":"n1","amenities":"car_wash","opening_times":[1,2],"location":{"latitude":51.5,"longitude":-0.1}}]`)
	got, err := decodePagePayload[Station](page, 1, "stations")
	if err != nil || len(got) != 1 {
		t.Fatalf("expected the station to decode, got %v, %v", got, err)
	}
	if got[0].Amenities != 0 || got[0].OpeningTimes != (OpeningTimes{}) {
		t.Fatalf("expected no amenities or hours, got %+v", got[0])
	}

	prices := []byte(`[{"node_id":"n1","fuel_prices":[{"fuel_type":"E10","price":150.9,"price_last_updated":{"oops":true}}]}]`)
	gotPrices, err := decodePagePayload[PriceStation](prices, 1, "prices")
	if err != nil || len(gotPrices) != 1 || len(gotPrices[0].FuelPrices) != 1 {
		t.Fatalf("expected the price to decode, got %v, %v", gotPrices, err)
	}
}

func TestToBrowserStationsIncludesDetails(t *testing.T) {
	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)

	var station Station
	if err := json.Unmarshal([]byte(`{
		"node_id": "n1",
		"is_motorway_service_station": true,
		"is_supermarket_service_station": true,
		"amenities": ["car_wash"],
		"opening_times": {"usual_days": {"monday": {"open": "06:00:00", "close": "22:00:00"}}}
	}`), &station); err != nil {
		t.Fatal(err)
	}
	mergePriceStations([]PriceStation{{NodeID: "n1", FuelPrices: []FuelPrice{
		{FuelType: "E10", Price: 150.9, PriceLastUpdated: 1775829811},
		{FuelType: "E5", Price: 160.9},
	}}})

	got := toBrowserStations([]Station{station})[0]
	if !got.Motorway || !got.Supermarket {
		t.Errorf("expected motorway and supermarket, got %+v", got)
	}
	if !slices.Equal(got.Amenities, []string{"car_wash"}) {
		t.Errorf("expected car_wash, got %v", got.Amenities)
	}
	if got.OpeningHours == nil || got.OpeningHours.Days[0] != "06:00-22:00" {
		t.Errorf("expected Monday's hours, got %+v", got.OpeningHours)
	}
	if got.Prices[0].UpdatedAt != "2026-04-10T14:03:31Z" || got.Prices[1].UpdatedAt != "" {
		t.Errorf("expected only E10 to have an update time, got %+v", got.Prices)
	}

	// Without details, none of the new fields appear in the JSON.
	plain, err := json.Marshal(toBrowserStations([]Station{{NodeID: "n2"}})[0])
	if err != nil {
		t.Fatal(err)
	}
	keys := jsonKeys(t, plain)
	for _, field := range []string{"motorway", "supermarket", "amenities", "opening_hours"} {
		if slices.Contains(keys, field) {
			t.Errorf("expected no %q in %s", field, plain)
		}
	}
}

func jsonKeys(t *testing.T, data []byte) []string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
