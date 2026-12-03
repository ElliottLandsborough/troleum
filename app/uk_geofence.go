// UK land boundary check, used to drop or repair station coordinates that
// are not in the UK (e.g. swapped latitude and longitude).
package main

import (
	"encoding/json"
	"log"
	"math"
	"os"
	"sync"
)

const (
	ukMinLatitude  = 49.5
	ukMaxLatitude  = 61.5
	ukMinLongitude = -11.0
	ukMaxLongitude = 1.9
)

type geoPoint struct {
	lat float32
	lng float32
}

// ukPolygon is one UK land polygon with its bounding box, so checks can skip
// polygons nowhere near a point (most of the 878 are small islands).
type ukPolygon struct {
	points                         []geoPoint
	minLat, maxLat, minLng, maxLng float32
}

func newUKPolygon(points []geoPoint) ukPolygon {
	p := ukPolygon{points: points}
	if len(points) == 0 {
		return p
	}
	p.minLat, p.maxLat = points[0].lat, points[0].lat
	p.minLng, p.maxLng = points[0].lng, points[0].lng
	for _, pt := range points[1:] {
		p.minLat, p.maxLat = min(p.minLat, pt.lat), max(p.maxLat, pt.lat)
		p.minLng, p.maxLng = min(p.minLng, pt.lng), max(p.maxLng, pt.lng)
	}
	return p
}

// boxContains reports whether (lat, lng) is within margin of the polygon's
// bounding box.
func (p *ukPolygon) boxContains(lat, lng, latMargin, lngMargin float32) bool {
	return lat >= p.minLat-latMargin && lat <= p.maxLat+latMargin &&
		lng >= p.minLng-lngMargin && lng <= p.maxLng+lngMargin
}

// ukGeofencePolygons holds OSM-derived UK polygons used only for coordinate correction.
var ukGeofencePolygons = []ukPolygon{}
var ukPolygonMutex sync.RWMutex
var ukPolygonLoaded = false
var ukBoundaryFilePaths = []string{
	"uk_land_osm.json",
	"app/uk_land_osm.json",
}
var ukBoundaryOnce sync.Once

// loadUKBoundary loads the OSM-derived UK polygons used for coordinate correction.
func loadUKBoundary() {
	ukPolygonMutex.Lock()
	defer ukPolygonMutex.Unlock()

	if ukPolygonLoaded {
		return
	}

	var data []byte
	var err error
	loadedPath := ""
	for _, candidatePath := range ukBoundaryFilePaths {
		data, err = os.ReadFile(candidatePath)
		if err == nil {
			loadedPath = candidatePath
			break
		}
	}
	if loadedPath == "" {
		log.Printf("[GEO] WARNING: Could not load OSM UK boundary file from any known path: %v", err)
		ukPolygonLoaded = true
		return
	}

	// Each point is a [lat, lng] pair. Decoding into fixed-size float32 pairs
	// gives one array per polygon instead of one slice per point (about
	// 88,000 of them), which cut startup allocation from 10.5 MiB to a few.
	var polygons [][][2]float32
	if err := json.Unmarshal(data, &polygons); err != nil {
		log.Printf("[GEO] WARNING: Could not parse OSM UK boundary JSON: %v", err)
		ukPolygonLoaded = true
		return
	}

	loadedPolygons := make([]ukPolygon, 0, len(polygons))
	for _, polygon := range polygons {
		if len(polygon) < 3 {
			continue
		}
		converted := make([]geoPoint, len(polygon))
		for i, point := range polygon {
			converted[i] = geoPoint{lat: point[0], lng: point[1]}
		}
		loadedPolygons = append(loadedPolygons, newUKPolygon(converted))
	}

	if len(loadedPolygons) == 0 {
		log.Printf("[GEO] WARNING: OSM UK boundary JSON did not contain any usable polygons")
		ukPolygonLoaded = true
		return
	}

	ukGeofencePolygons = loadedPolygons
	log.Printf("[GEO] Loaded OSM UK boundary with %d polygons from %s", len(ukGeofencePolygons), loadedPath)
	ukPolygonLoaded = true
}

func isWithinWorldBounds(lat, lng float32) bool {
	return lat >= -90 && lat <= 90 && lng >= -180 && lng <= 180
}

func isWithinUKBounds(lat, lng float32) bool {
	return lat >= float32(ukMinLatitude) && lat <= float32(ukMaxLatitude) && lng >= float32(ukMinLongitude) && lng <= float32(ukMaxLongitude)
}

func isPointInPolygon(lat, lng float32, polygon []geoPoint) bool {
	if len(polygon) < 3 {
		return false
	}

	inside := false
	for i, j := 0, len(polygon)-1; i < len(polygon); j, i = i, i+1 {
		pi := polygon[i]
		pj := polygon[j]

		intersects := (pi.lat > lat) != (pj.lat > lat)
		if !intersects {
			continue
		}

		xAtLat := (pj.lng-pi.lng)*(lat-pi.lat)/(pj.lat-pi.lat) + pi.lng
		if lng < xAtLat {
			inside = !inside
		}
	}

	return inside
}

func isWithinUKGeofence(lat, lng float32) bool {
	ukBoundaryOnce.Do(loadUKBoundary)
	ukPolygonMutex.RLock()
	defer ukPolygonMutex.RUnlock()

	for i := range ukGeofencePolygons {
		polygon := &ukGeofencePolygons[i]
		if polygon.boxContains(lat, lng, 0, 0) && isPointInPolygon(lat, lng, polygon.points) {
			return true
		}
	}
	return false
}

func isValidUKCoordinate(lat, lng float32) bool {
	return isWithinUKBounds(lat, lng) && isWithinUKGeofence(lat, lng)
}

// ukCoastToleranceKm is how far outside the land boundary a station may be.
// The OSM boundary is simplified, so stations on the shore (harbours, lochs)
// can fall just outside it.
const ukCoastToleranceKm = 2.0

// isNearUKCoordinate reports whether a point in the UK bounding box is within
// ukCoastToleranceKm of the land boundary.
func isNearUKCoordinate(lat, lng float32) bool {
	if !isWithinUKBounds(lat, lng) {
		return false
	}
	ukBoundaryOnce.Do(loadUKBoundary)
	ukPolygonMutex.RLock()
	defer ukPolygonMutex.RUnlock()

	// Project onto a flat plane in km around the point; accurate enough over
	// a few km.
	const kmPerDegreeLat = 110.574
	kmPerDegreeLng := 111.320 * math.Cos(float64(lat)*math.Pi/180)
	project := func(p geoPoint) (float64, float64) {
		return float64(p.lng-lng) * kmPerDegreeLng, float64(p.lat-lat) * kmPerDegreeLat
	}
	toleranceDegLat := float32(ukCoastToleranceKm / kmPerDegreeLat)
	toleranceDegLng := float32(ukCoastToleranceKm / kmPerDegreeLng)

	for p := range ukGeofencePolygons {
		polygon := &ukGeofencePolygons[p]
		if !polygon.boxContains(lat, lng, toleranceDegLat, toleranceDegLng) {
			continue
		}
		points := polygon.points
		for i, j := 0, len(points)-1; i < len(points); j, i = i, i+1 {
			a, b := points[j], points[i]
			// Skip edges whose bounding box is clearly too far away.
			if min(a.lat, b.lat) > lat+toleranceDegLat || max(a.lat, b.lat) < lat-toleranceDegLat ||
				min(a.lng, b.lng) > lng+toleranceDegLng || max(a.lng, b.lng) < lng-toleranceDegLng {
				continue
			}
			ax, ay := project(a)
			bx, by := project(b)
			if distanceToSegment(ax, ay, bx, by) <= ukCoastToleranceKm {
				return true
			}
		}
	}
	return false
}

// distanceToSegment returns the distance from the origin to the segment
// from (ax, ay) to (bx, by).
func distanceToSegment(ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	t := 0.0
	if lengthSquared := dx*dx + dy*dy; lengthSquared > 0 {
		t = math.Max(0, math.Min(1, -(ax*dx+ay*dy)/lengthSquared))
	}
	return math.Hypot(ax+t*dx, ay+t*dy)
}

func hasUKGeofenceData() bool {
	ukBoundaryOnce.Do(loadUKBoundary)
	ukPolygonMutex.RLock()
	defer ukPolygonMutex.RUnlock()
	return len(ukGeofencePolygons) > 0
}

// normalizeUKStationCoordinates returns the station's coordinates if they are
// in the UK, or a repaired version of them, or ok=false if neither is. The
// boundary checks run in float32, but the coordinates returned keep their
// full precision, so unrepaired coordinates come back exactly as given.
func normalizeUKStationCoordinates(lat, lng float64) (float64, float64, bool) {
	if !isWithinWorldBounds(float32(lat), float32(lng)) {
		return 0, 0, false
	}

	// Try the original and common corruption variants.
	candidates := [][2]float64{
		{lat, lng},   // original
		{lng, lat},   // swapped
		{lat, -lng},  // longitude sign flipped
		{lng, -lat},  // swapped + longitude sign flipped in swapped form
		{-lat, lng},  // latitude sign flipped
		{-lat, -lng}, // both signs flipped
	}

	// Prefer a candidate on land; only then accept one just off the coast,
	// so an exact repair always wins over a near miss.
	for _, accept := range []func(lat, lng float32) bool{isValidUKCoordinate, isNearUKCoordinate} {
		for _, c := range candidates {
			if accept(float32(c[0]), float32(c[1])) {
				return c[0], c[1], true
			}
		}
	}

	return 0, 0, false
}

func sanitizeStationCoordinates(input []Station) ([]Station, int, int) {
	sanitized := make([]Station, 0, len(input))
	fixed := 0
	dropped := 0

	for _, station := range input {
		lat := float64(station.Location.Latitude)
		lng := float64(station.Location.Longitude)

		normalizedLat, normalizedLng, ok := normalizeUKStationCoordinates(lat, lng)
		if !ok {
			dropped++
			continue
		}

		if normalizedLat != lat || normalizedLng != lng {
			fixed++
		}

		station.Location.Latitude = FlexFloat(normalizedLat)
		station.Location.Longitude = FlexFloat(normalizedLng)
		sanitized = append(sanitized, station)
	}

	return sanitized, fixed, dropped
}
