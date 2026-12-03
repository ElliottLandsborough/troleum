// Optional station details from the feeds: amenities, opening times and
// when each price was last updated. Each is decoded into a compact form, as
// there is one per station (or per price) held in memory, and a value the
// feed gets wrong reads as unknown rather than dropping the whole station.
package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// Amenities
// ---------------------------------------------------------------------------

// Amenities is the set of amenities a station has, one bit per amenity in
// amenityCodes. Codes the app does not know are ignored.
type Amenities uint8

// amenityCodes are the feed's amenity codes, in the order the API returns
// them to the browser.
var amenityCodes = [...]string{
	"adblue_pumps",
	"adblue_packaged",
	"lpg_pumps",
	"car_wash",
	"customer_toilets",
	"water_filling",
}

func (a *Amenities) UnmarshalJSON(data []byte) error {
	*a = 0
	var codes []string
	if json.Unmarshal(data, &codes) != nil {
		return nil // not a list of strings: no amenities
	}
	for _, code := range codes {
		for bit, known := range amenityCodes {
			if code == known {
				*a |= 1 << bit
			}
		}
	}
	return nil
}

// codes returns the station's amenity codes, or nil if it has none.
func (a Amenities) codes() []string {
	if a == 0 {
		return nil
	}
	var codes []string
	for bit, code := range amenityCodes {
		if a&(1<<bit) != 0 {
			codes = append(codes, code)
		}
	}
	return codes
}

// ---------------------------------------------------------------------------
// Opening times
// ---------------------------------------------------------------------------

type hoursKind uint8

const (
	hoursUnknown hoursKind = iota // missing or not believable
	hoursClosed
	hoursOpen // open from open to close
	hoursAllDay
)

const minutesPerDay = 24 * 60

// The shortest believable opening on a day; anything shorter is a
// placeholder in the feed.
const minOpenMinutes = 30

// dayHours is one day's opening hours. open and close are minutes after
// midnight; close is minutesPerDay for "until midnight", and less than open
// when the station closes after midnight.
type dayHours struct {
	kind        hoursKind
	open, close uint16
}

// OpeningTimes is a station's usual hours, Monday first, and its bank
// holiday hours when the feed gives hours that differ from the usual ones.
type OpeningTimes struct {
	days        [7]dayHours
	bankHoliday dayHours
}

type rawDayHours struct {
	Open      string `json:"open"`
	Close     string `json:"close"`
	Is24Hours bool   `json:"is_24_hours"`
}

func (o *OpeningTimes) UnmarshalJSON(data []byte) error {
	*o = OpeningTimes{}
	var raw struct {
		UsualDays struct {
			Monday, Tuesday, Wednesday, Thursday, Friday, Saturday, Sunday *rawDayHours
		} `json:"usual_days"`
		BankHoliday *struct {
			Type      string `json:"type"`
			OpenTime  string `json:"open_time"`
			CloseTime string `json:"close_time"`
			Is24Hours bool   `json:"is_24_hours"`
		} `json:"bank_holiday"`
	}
	if json.Unmarshal(data, &raw) != nil {
		return nil // unreadable: hours unknown
	}

	u := raw.UsualDays
	closedDays := 0
	for i, day := range []*rawDayHours{u.Monday, u.Tuesday, u.Wednesday, u.Thursday, u.Friday, u.Saturday, u.Sunday} {
		if day != nil {
			o.days[i] = parseDayHours(day.Open, day.Close, day.Is24Hours)
		}
		if o.days[i].kind == hoursClosed {
			closedDays++
		}
	}
	// Closed every day is how the feed writes "no hours given" (stations
	// that are trading have it), so the hours are unknown.
	if closedDays == len(o.days) {
		*o = OpeningTimes{}
		return nil
	}
	// "standard" means the usual hours apply on bank holidays.
	if bh := raw.BankHoliday; bh != nil && bh.Type == "bank holiday" {
		o.bankHoliday = parseDayHours(bh.OpenTime, bh.CloseTime, bh.Is24Hours)
	}
	return nil
}

// parseDayHours reads one day from the feed, which writes times as
// "HH:MM:SS". The feed's conventions:
//   - 00:00 to 00:00 (not 24 hours) is closed all day;
//   - 00:00 to 23:59 is open all day, and a close of 23:59 or 00:00 is midnight;
//   - a close before the open time is after midnight.
//
// Any other open time equal to the close time (e.g. 22:00 to 22:00), or
// opening for less than minOpenMinutes (e.g. 09:00 to 09:01), is unknown.
func parseDayHours(open, close string, is24Hours bool) dayHours {
	if is24Hours {
		return dayHours{kind: hoursAllDay}
	}
	openMin, okOpen := parseClockMinutes(open)
	closeMin, okClose := parseClockMinutes(close)
	if !okOpen || !okClose {
		return dayHours{}
	}
	if openMin == closeMin {
		if openMin == 0 {
			return dayHours{kind: hoursClosed}
		}
		return dayHours{}
	}
	if closeMin == 0 || closeMin == minutesPerDay-1 {
		closeMin = minutesPerDay
	}
	if openMin == 0 && closeMin == minutesPerDay {
		return dayHours{kind: hoursAllDay}
	}
	openFor := closeMin - openMin
	if openFor < 0 {
		openFor += minutesPerDay // closes after midnight
	}
	if openFor < minOpenMinutes {
		return dayHours{}
	}
	return dayHours{kind: hoursOpen, open: uint16(openMin), close: uint16(closeMin)}
}

// parseClockMinutes reads "HH:MM" or "HH:MM:SS" as minutes after midnight,
// ignoring seconds.
func parseClockMinutes(clock string) (int, bool) {
	hh, rest, ok := strings.Cut(clock, ":")
	if !ok || len(hh) != 2 || len(rest) < 2 {
		return 0, false
	}
	h, errH := strconv.Atoi(hh)
	m, errM := strconv.Atoi(rest[:2])
	if errH != nil || errM != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// browserString is the day as the browser gets it: "24h", "closed",
// "HH:MM-HH:MM" (with 24:00 for midnight) or "" if unknown.
func (d dayHours) browserString() string {
	switch d.kind {
	case hoursAllDay:
		return "24h"
	case hoursClosed:
		return "closed"
	case hoursOpen:
		return fmt.Sprintf("%02d:%02d-%02d:%02d", d.open/60, d.open%60, d.close/60, d.close%60)
	}
	return ""
}

// BrowserOpeningHours is a station's hours as the browser gets them.
type BrowserOpeningHours struct {
	Days        [7]string `json:"days"`                   // Monday first; see dayHours.browserString
	BankHoliday string    `json:"bank_holiday,omitempty"` // only when it differs from the usual hours
}

// toBrowser returns the hours for the browser, or nil if none are known.
func (o OpeningTimes) toBrowser() *BrowserOpeningHours {
	if o == (OpeningTimes{}) {
		return nil
	}
	hours := &BrowserOpeningHours{BankHoliday: o.bankHoliday.browserString()}
	for i, day := range o.days {
		hours.Days[i] = day.browserString()
	}
	return hours
}

// ---------------------------------------------------------------------------
// Timestamps
// ---------------------------------------------------------------------------

// FeedTime is a timestamp from a feed as unix seconds, 0 if missing or
// unreadable.
type FeedTime int64

func (t *FeedTime) UnmarshalJSON(data []byte) error {
	*t = 0
	var s string
	if json.Unmarshal(data, &s) != nil || s == "" {
		return nil
	}
	if parsed, err := time.Parse(time.RFC3339Nano, s); err == nil {
		*t = FeedTime(parsed.Unix())
	}
	return nil
}

// browserString is the time as RFC 3339 in UTC, or "" if unknown.
func (t FeedTime) browserString() string {
	if t == 0 {
		return ""
	}
	return time.Unix(int64(t), 0).UTC().Format(time.RFC3339)
}
