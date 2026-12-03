package main

import (
	"encoding/json"
	"testing"
)

func TestFlexFloatUnmarshalJSON(t *testing.T) {
	var number FlexFloat
	if err := number.UnmarshalJSON([]byte(`12.34`)); err != nil {
		t.Fatalf("numeric unmarshal failed: %v", err)
	}
	if float64(number) != 12.34 {
		t.Fatalf("expected 12.34, got %v", number)
	}

	var strNum FlexFloat
	if err := strNum.UnmarshalJSON([]byte(`"56.78"`)); err != nil {
		t.Fatalf("string unmarshal failed: %v", err)
	}
	if float64(strNum) != 56.78 {
		t.Fatalf("expected 56.78, got %v", strNum)
	}

	var invalid FlexFloat
	if err := invalid.UnmarshalJSON([]byte(`"not-a-number"`)); err == nil {
		t.Fatal("expected error for invalid string float")
	}

	var wrongType FlexFloat
	if err := wrongType.UnmarshalJSON([]byte(`{"value":1}`)); err == nil {
		t.Fatal("expected error when value is neither number nor string")
	}
}

// A null coordinate decodes as 0 rather than failing the record, and 0,0 is
// not in the UK, so the station is dropped by the geofence while the rest of
// the page is kept.
func TestFlexFloatNullCoordinateDropsOnlyThatStation(t *testing.T) {
	// FlexFloat sets itself to 0 for null (it does not keep an old value).
	var null FlexFloat = 12.3
	if err := null.UnmarshalJSON([]byte(`null`)); err != nil {
		t.Fatalf("null unmarshal failed: %v", err)
	}
	if null != 0 {
		t.Fatalf("expected null to unmarshal as 0, got %v", null)
	}

	var station Station
	if err := json.Unmarshal([]byte(`{"node_id":"x","location":{"latitude":null,"longitude":null}}`), &station); err != nil {
		t.Fatalf("decoding a station with null coordinates failed: %v", err)
	}
	if station.Location.Latitude != 0 || station.Location.Longitude != 0 {
		t.Fatalf("expected null coordinates to decode as 0, got %v,%v", station.Location.Latitude, station.Location.Longitude)
	}

	resetGlobalMemoryStateForTest()
	t.Cleanup(resetGlobalMemoryStateForTest)
	body := `[{"node_id":"null-coords","location":{"latitude":null,"longitude":null}},{"node_id":"manchester","location":{"latitude":53.48,"longitude":-2.24}}]`
	if !storeStationPage(1, body, 2) {
		t.Fatal("expected the page to be stored")
	}

	stationsMutex.Lock()
	defer stationsMutex.Unlock()
	if len(stations) != 1 || stations[0].NodeID != "manchester" {
		t.Fatalf("expected only the station with real coordinates, got %#v", stations)
	}
}

func TestStationClosureFieldsDecode(t *testing.T) {
	for _, tt := range []struct {
		json       string
		temporary  bool
		permanent  bool
		wantClosed bool
	}{
		{`{"temporary_closure":false,"permanent_closure":null}`, false, false, false},
		{`{"temporary_closure":false,"permanent_closure":false}`, false, false, false},
		{`{}`, false, false, false},
		{`{"temporary_closure":true,"permanent_closure":null}`, true, false, true},
		{`{"temporary_closure":false,"permanent_closure":true}`, false, true, true},
		// A closure date alone does not close a station: the feed has dates
		// such as 2008-01-01 on stations that are trading.
		{`{"temporary_closure":false,"permanent_closure":null,"permanent_closure_date":"2008-01-01T00:00:00.000Z"}`, false, false, false},
	} {
		var s Station
		if err := json.Unmarshal([]byte(tt.json), &s); err != nil {
			t.Fatalf("%s: %v", tt.json, err)
		}
		if s.TemporaryClosure != tt.temporary || s.PermanentClosure != tt.permanent || s.isClosed() != tt.wantClosed {
			t.Errorf("%s: got temporary=%v permanent=%v closed=%v", tt.json, s.TemporaryClosure, s.PermanentClosure, s.isClosed())
		}
	}
}
