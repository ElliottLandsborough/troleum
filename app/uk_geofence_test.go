package main

import (
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func setUKGeofenceStateForTest(polygons [][]geoPoint, loaded bool) func() {
	ukPolygonMutex.Lock()
	prevPolygons := ukGeofencePolygons
	prevLoaded := ukPolygonLoaded
	ukGeofencePolygons = make([]ukPolygon, len(polygons))
	for i, points := range polygons {
		ukGeofencePolygons[i] = newUKPolygon(points)
	}
	ukPolygonLoaded = loaded
	ukPolygonMutex.Unlock()

	return func() {
		ukPolygonMutex.Lock()
		ukGeofencePolygons = prevPolygons
		ukPolygonLoaded = prevLoaded
		ukPolygonMutex.Unlock()
	}
}

func TestNormalizeUKStationCoordinates(t *testing.T) {
	tests := []struct {
		name          string
		lat           float64
		lng           float64
		wantLat       float64
		wantLng       float64
		shouldSucceed bool
	}{
		{
			name:          "valid uk coordinate unchanged",
			lat:           51.5074,
			lng:           -0.1278,
			wantLat:       51.5074,
			wantLng:       -0.1278,
			shouldSucceed: true,
		},
		{
			name:          "swapped coordinate fixed",
			lat:           -4.3215535,
			lng:           55.9174088,
			wantLat:       55.9174088,
			wantLng:       -4.3215535,
			shouldSucceed: true,
		},
		{
			name:          "longitude sign fixed",
			lat:           54.4629,
			lng:           6.5151,
			wantLat:       54.4629,
			wantLng:       -6.5151,
			shouldSucceed: true,
		},
		{
			name:          "powick longitude sign fixed",
			lat:           52.163258,
			lng:           2.245994,
			wantLat:       52.163258,
			wantLng:       -2.245994,
			shouldSucceed: true,
		},
		{
			name:          "valid east coast positive longitude remains unchanged",
			lat:           52.62165,
			lng:           1.2966,
			wantLat:       52.62165,
			wantLng:       1.2966,
			shouldSucceed: true,
		},
		{
			name:          "whitby sign corrected",
			lat:           54.487166,
			lng:           0.624071,
			wantLat:       54.487166,
			wantLng:       -0.624071,
			shouldSucceed: true,
		},
		{
			name:          "mansfield sign corrected",
			lat:           53.1421,
			lng:           1.2067,
			wantLat:       53.1421,
			wantLng:       -1.2067,
			shouldSucceed: true,
		},
		{
			name:          "bawdrip belgium-side sign corrected",
			lat:           51.1558,
			lng:           2.9341,
			wantLat:       51.1558,
			wantLng:       -2.9341,
			shouldSucceed: true,
		},
		{
			name:          "bawdrip swapped and sign corrected",
			lat:           2.9341,
			lng:           51.1558,
			wantLat:       51.1558,
			wantLng:       -2.9341,
			shouldSucceed: true,
		},
		{
			name:          "holton heath sign corrected",
			lat:           50.7234,
			lng:           2.079,
			wantLat:       50.7234,
			wantLng:       -2.079,
			shouldSucceed: true,
		},
		{
			name:          "fraserburgh remains valid",
			lat:           57.690535,
			lng:           -2.0332844,
			wantLat:       57.690535,
			wantLng:       -2.0332844,
			shouldSucceed: true,
		},
		{
			name:          "unrecoverable coordinate rejected",
			lat:           42.258815,
			lng:           -0.288478,
			shouldSucceed: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotLat, gotLng, ok := normalizeUKStationCoordinates(tt.lat, tt.lng)
			if ok != tt.shouldSucceed {
				t.Fatalf("normalizeUKStationCoordinates() success = %v, want %v", ok, tt.shouldSucceed)
			}

			if !tt.shouldSucceed {
				return
			}

			const epsilon = 1e-5
			if math.Abs(gotLat-tt.wantLat) > epsilon || math.Abs(gotLng-tt.wantLng) > epsilon {
				t.Fatalf("normalizeUKStationCoordinates() = (%v, %v), want (%v, %v)", gotLat, gotLng, tt.wantLat, tt.wantLng)
			}
		})
	}
}

func TestIsWithinUKGeofence(t *testing.T) {
	tests := []struct {
		name string
		lat  float64
		lng  float64
		want bool
	}{
		{
			name: "norwich in geofence",
			lat:  52.62165,
			lng:  1.2966,
			want: true,
		},
		{
			name: "powick bad sign outside geofence",
			lat:  52.163258,
			lng:  2.245994,
			want: false,
		},
		{
			name: "whitby positive longitude outside geofence",
			lat:  54.487166,
			lng:  0.624071,
			want: false,
		},
		{
			name: "whitby corrected longitude inside geofence",
			lat:  54.487166,
			lng:  -0.624071,
			want: true,
		},
		{
			name: "mansfield erroneous positive longitude outside geofence",
			lat:  53.1421,
			lng:  1.2067,
			want: false,
		},
		{
			name: "mansfield corrected negative longitude inside geofence",
			lat:  53.1421,
			lng:  -1.2067,
			want: true,
		},
		{
			name: "fraserburgh inside geofence",
			lat:  57.690535,
			lng:  -2.0332844,
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isWithinUKGeofence(float32(tt.lat), float32(tt.lng))
			if got != tt.want {
				t.Fatalf("isWithinUKGeofence() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSanitizeStationsForUKMapView(t *testing.T) {
	input := []Station{
		{
			NodeID: "good",
			Location: Location{
				Latitude:  FlexFloat(51.5),
				Longitude: FlexFloat(-0.1),
			},
		},
		{
			NodeID: "swap",
			Location: Location{
				Latitude:  FlexFloat(-4.3215535),
				Longitude: FlexFloat(55.9174088),
			},
		},
		{
			NodeID: "drop",
			Location: Location{
				Latitude:  FlexFloat(42.258815),
				Longitude: FlexFloat(-0.288478),
			},
		},
	}

	sanitized, fixed, dropped := sanitizeStationCoordinates(input)

	if len(sanitized) != 2 {
		t.Fatalf("sanitizeStationCoordinates() len = %d, want 2", len(sanitized))
	}

	if fixed != 1 {
		t.Fatalf("sanitizeStationCoordinates() fixed = %d, want 1", fixed)
	}

	if dropped != 1 {
		t.Fatalf("sanitizeStationCoordinates() dropped = %d, want 1", dropped)
	}

	if sanitized[1].NodeID != "swap" {
		t.Fatalf("sanitizeStationCoordinates() second station = %s, want swap", sanitized[1].NodeID)
	}

	if math.Abs(float64(sanitized[1].Location.Latitude)-55.9174088) > 1e-5 || math.Abs(float64(sanitized[1].Location.Longitude)-(-4.3215535)) > 1e-5 {
		t.Fatalf("sanitizeStationCoordinates() swap fix failed, got (%v, %v)", sanitized[1].Location.Latitude, sanitized[1].Location.Longitude)
	}
}

func TestHasUKGeofenceData(t *testing.T) {
	t.Run("returns false when loaded but empty", func(t *testing.T) {
		restore := setUKGeofenceStateForTest(nil, true)
		t.Cleanup(restore)

		if hasUKGeofenceData() {
			t.Fatal("expected no geofence data")
		}
	})

	t.Run("returns true when loaded with polygons", func(t *testing.T) {
		restore := setUKGeofenceStateForTest([][]geoPoint{{{lat: float32(51.5), lng: float32(-0.1)}}}, true)
		t.Cleanup(restore)

		if !hasUKGeofenceData() {
			t.Fatal("expected geofence data to be present")
		}
	})

	t.Run("lazy loads when not loaded and still returns false without boundary file", func(t *testing.T) {
		ukPolygonMutex.Lock()
		prevPolygons := ukGeofencePolygons
		prevLoaded := ukPolygonLoaded
		prevPaths := ukBoundaryFilePaths

		ukGeofencePolygons = nil
		ukPolygonLoaded = false
		ukBoundaryFilePaths = []string{"/definitely/missing/file.json"}
		ukPolygonMutex.Unlock()

		t.Cleanup(func() {
			ukPolygonMutex.Lock()
			ukGeofencePolygons = prevPolygons
			ukPolygonLoaded = prevLoaded
			ukBoundaryFilePaths = prevPaths
			ukPolygonMutex.Unlock()
		})

		prevLogWriter := log.Writer()
		log.SetOutput(io.Discard)
		t.Cleanup(func() {
			log.SetOutput(prevLogWriter)
		})

		if hasUKGeofenceData() {
			t.Fatal("expected no geofence data when boundary file cannot be loaded")
		}
	})
}

func TestLoadUKBoundaryScenarios(t *testing.T) {
	t.Run("invalid json marks loaded with no polygons", func(t *testing.T) {
		tempDir := withTempWorkingDir(t)
		boundaryPath := filepath.Join(tempDir, "broken_boundary.json")
		if err := os.WriteFile(boundaryPath, []byte("{invalid-json"), 0o600); err != nil {
			t.Fatalf("write boundary file: %v", err)
		}

		ukPolygonMutex.Lock()
		prevPolygons := ukGeofencePolygons
		prevLoaded := ukPolygonLoaded
		prevPaths := ukBoundaryFilePaths
		ukGeofencePolygons = nil
		ukPolygonLoaded = false
		ukBoundaryFilePaths = []string{boundaryPath}
		ukPolygonMutex.Unlock()

		t.Cleanup(func() {
			ukPolygonMutex.Lock()
			ukGeofencePolygons = prevPolygons
			ukPolygonLoaded = prevLoaded
			ukBoundaryFilePaths = prevPaths
			ukPolygonMutex.Unlock()
		})

		prevLogWriter := log.Writer()
		log.SetOutput(io.Discard)
		t.Cleanup(func() { log.SetOutput(prevLogWriter) })

		loadUKBoundary()

		ukPolygonMutex.RLock()
		loaded := ukPolygonLoaded
		count := len(ukGeofencePolygons)
		ukPolygonMutex.RUnlock()

		if !loaded {
			t.Fatal("expected boundary loader to mark state as loaded")
		}
		if count != 0 {
			t.Fatalf("expected no polygons loaded from invalid JSON, got %d", count)
		}
	})

	t.Run("ignores polygons with fewer than three points", func(t *testing.T) {
		tempDir := withTempWorkingDir(t)
		boundaryPath := filepath.Join(tempDir, "too_small_boundary.json")
		if err := os.WriteFile(boundaryPath, []byte(`[[[51.5,-0.1],[51.6,-0.2]]]`), 0o600); err != nil {
			t.Fatalf("write boundary file: %v", err)
		}

		ukPolygonMutex.Lock()
		prevPolygons := ukGeofencePolygons
		prevLoaded := ukPolygonLoaded
		prevPaths := ukBoundaryFilePaths
		ukGeofencePolygons = nil
		ukPolygonLoaded = false
		ukBoundaryFilePaths = []string{boundaryPath}
		ukPolygonMutex.Unlock()

		t.Cleanup(func() {
			ukPolygonMutex.Lock()
			ukGeofencePolygons = prevPolygons
			ukPolygonLoaded = prevLoaded
			ukBoundaryFilePaths = prevPaths
			ukPolygonMutex.Unlock()
		})

		prevLogWriter := log.Writer()
		log.SetOutput(io.Discard)
		t.Cleanup(func() { log.SetOutput(prevLogWriter) })

		loadUKBoundary()

		ukPolygonMutex.RLock()
		count := len(ukGeofencePolygons)
		ukPolygonMutex.RUnlock()

		if count != 0 {
			t.Fatalf("expected no usable polygons loaded, got %d", count)
		}
	})
}

func TestIsPointInPolygonTooSmallPolygon(t *testing.T) {
	if isPointInPolygon(51.5, -0.1, []geoPoint{{lat: 51.5, lng: -0.1}, {lat: 51.6, lng: -0.2}}) {
		t.Fatal("expected false for polygon with fewer than three points")
	}
}

func TestNormalizeUKStationCoordinatesRejectsOutOfWorldBounds(t *testing.T) {
	if _, _, ok := normalizeUKStationCoordinates(123.4, -0.1); ok {
		t.Fatal("expected invalid world-bound coordinate to be rejected")
	}
}

// Real stations from the Fuel Finder data. The simplified boundary puts some
// shoreline stations just outside the land polygons.
func TestNormalizeUKStationCoordinatesRealCases(t *testing.T) {
	tests := []struct {
		name             string
		lat, lng         float64
		wantOK           bool
		wantLat, wantLng float64
	}{
		{"Morrisons Fort William, 60 m off the boundary", 56.821156, -5.108528, true, 56.821156, -5.108528},
		{"Morgan Fuels Heysham, 350 m off the boundary", 54.0456, -2.9095, true, 54.0456, -2.9095},
		{"Cliftonhill, latitude sign flipped", -55.8607, -4.019, true, 55.8607, -4.019},
		{"Inland station unchanged", 52.92412, -1.46195, true, 52.92412, -1.46195},
		{"Mid Irish Sea", 53.5, -5.3, false, 0, 0},
		{"Mediterranean", 42.258815, -0.288478, false, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lat, lng, ok := normalizeUKStationCoordinates(tt.lat, tt.lng)
			if ok != tt.wantOK {
				t.Fatalf("expected ok=%v, got %v (%v, %v)", tt.wantOK, ok, lat, lng)
			}
			if ok && (math.Abs(lat-tt.wantLat) > 1e-4 || math.Abs(lng-tt.wantLng) > 1e-4) {
				t.Fatalf("expected (%v, %v), got (%v, %v)", tt.wantLat, tt.wantLng, lat, lng)
			}
		})
	}
}

func TestDistanceToSegment(t *testing.T) {
	tests := []struct {
		name           string
		ax, ay, bx, by float64
		want           float64
	}{
		{"perpendicular to the middle", -1, 2, 1, 2, 2},
		{"past the end", 3, 4, 5, 4, 5},
		{"zero-length segment", 3, 4, 3, 4, 5},
	}
	for _, tt := range tests {
		if got := distanceToSegment(tt.ax, tt.ay, tt.bx, tt.by); math.Abs(got-tt.want) > 1e-9 {
			t.Fatalf("%s: expected %v, got %v", tt.name, tt.want, got)
		}
	}
}

// Coordinates that need no repair come back exactly as given (not rounded
// through float32), so they are not counted as fixed.
func TestSanitizeStationCoordinatesKeepsPrecision(t *testing.T) {
	input := []Station{{NodeID: "inland", Location: Location{Latitude: 53.483959, Longitude: -2.244644}}}
	sanitized, fixed, dropped := sanitizeStationCoordinates(input)
	if fixed != 0 || dropped != 0 {
		t.Fatalf("expected nothing fixed or dropped, got fixed=%d dropped=%d", fixed, dropped)
	}
	if got := sanitized[0].Location; got.Latitude != 53.483959 || got.Longitude != -2.244644 {
		t.Fatalf("expected coordinates unchanged, got (%v, %v)", got.Latitude, got.Longitude)
	}
}

func TestNewUKPolygonBoundingBox(t *testing.T) {
	p := newUKPolygon([]geoPoint{{lat: 50, lng: -5}, {lat: 52, lng: -1}, {lat: 51, lng: -6}})
	if p.minLat != 50 || p.maxLat != 52 || p.minLng != -6 || p.maxLng != -1 {
		t.Fatalf("unexpected bounds: %+v", p)
	}
	if !p.boxContains(51, -3, 0, 0) || p.boxContains(53, -3, 0, 0) {
		t.Fatal("boxContains wrong without margin")
	}
	if !p.boxContains(52.5, -3, 1, 0) {
		t.Fatal("expected the margin to widen the box")
	}
}
