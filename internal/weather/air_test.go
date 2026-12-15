package weather

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func fptr(v float64) *float64 { return &v }

func TestEuropeanAQI(t *testing.T) {
	cases := []struct {
		name              string
		pm25, pm10, ozone *float64
		want              float64
	}{
		{"clean pm2.5", fptr(3.5), fptr(3.9), fptr(20), 14},
		{"fair pm2.5", fptr(13.7), fptr(15.4), fptr(40), 37},
		{"moderate pm2.5 (Banja Luka)", fptr(39.0), fptr(60.8), fptr(40), 54},
		{"poor pm2.5", fptr(55.2), fptr(70.0), fptr(30), 63},
		{"ozone spike wins", fptr(4.0), fptr(8.0), fptr(140), 70},
	}
	for _, tc := range cases {
		if got := EuropeanAQI(tc.pm25, tc.pm10, tc.ozone); got != tc.want {
			t.Errorf("%s: got %.0f, want %.0f", tc.name, got, tc.want)
		}
	}
}

func TestAirFallbackToCAMSGlobal(t *testing.T) {
	origAir, origSC := AirURL, SensorCommunityURL
	t.Cleanup(func() { AirURL, SensorCommunityURL = origAir, origSC })

	var sawGlobal bool
	om := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		domain := r.URL.Query().Get("domains")
		if domain == "cams_global" {
			sawGlobal = true
			_ = json.NewEncoder(w).Encode(map[string]any{
				"current": map[string]any{"time": "2026-12-15T06:00", "european_aqi": 37, "pm2_5": 13.7, "pm10": 15.4, "ozone": 40.0},
				"hourly": map[string]any{
					"time":         []string{"2026-12-15T06:00", "2026-12-16T06:00"},
					"european_aqi": []float64{37, 25},
					"pm2_5":        []float64{13.7, 7.5},
					"pm10":         []float64{15.4, 9.0},
					"ozone":        []float64{40.0, 48.0},
				},
			})
			return
		}
		// Simulate CAMS Europe all-zero outage with valid pollen.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"current": map[string]any{"time": "2026-12-15T06:00", "european_aqi": 0, "pm2_5": 0, "pm10": 0, "ozone": 0},
			"hourly": map[string]any{
				"time":         []string{"2026-12-15T06:00", "2026-12-16T06:00"},
				"european_aqi": []float64{0, 0},
				"pm2_5":        []float64{0, 0},
				"pm10":         []float64{0, 0},
				"ozone":        []float64{0, 0},
				"birch_pollen": []float64{12, 0},
			},
		})
	}))
	defer om.Close()

	AirURL = om.URL
	SensorCommunityURL = ""

	a, err := New("test").Air(context.Background(), 44.78, 17.21)
	if err != nil {
		t.Fatal(err)
	}
	if !sawGlobal {
		t.Fatal("expected fallback request to domains=cams_global")
	}
	if a.Now.AQI == nil || *a.Now.AQI != 37 {
		t.Fatalf("Now.AQI = %v, want 37", a.Now.AQI)
	}
	if a.Source != "model" || a.Stations != 0 {
		t.Fatalf("source/stations = %q/%d, want model/0", a.Source, a.Stations)
	}
	aqi, pollen := a.DayMax("2026-12-15")
	if aqi == nil || *aqi != 37 {
		t.Fatalf("DayMax AQI = %v, want 37", aqi)
	}
	if pollen["birch"] != 12 {
		t.Fatalf("expected birch pollen 12 to be preserved, got %v", pollen)
	}
}

func TestAirZeroOutageWithoutFallbackIsNilNotGood(t *testing.T) {
	origAir, origSC := AirURL, SensorCommunityURL
	t.Cleanup(func() { AirURL, SensorCommunityURL = origAir, origSC })

	om := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"current": map[string]any{"time": "2026-12-15T06:00", "european_aqi": 0, "pm2_5": 0, "pm10": 0, "ozone": 0},
			"hourly": map[string]any{
				"time":         []string{"2026-12-15T06:00"},
				"european_aqi": []float64{0},
				"pm2_5":        []float64{0},
				"pm10":         []float64{0},
				"ozone":        []float64{0},
			},
		})
	}))
	defer om.Close()

	AirURL = om.URL
	SensorCommunityURL = ""

	a, err := New("test").Air(context.Background(), 44.78, 17.21)
	if err != nil {
		t.Fatal(err)
	}
	if a.Now.AQI != nil || a.Now.PM25 != nil {
		t.Fatalf("expected nil AQI/PM25 on all-zero outage, got aqi=%v pm25=%v", a.Now.AQI, a.Now.PM25)
	}
	if aqi, _ := a.DayMax("2026-12-15"); aqi != nil {
		t.Fatalf("expected nil DayMax on all-zero outage, got %v", *aqi)
	}
}

func TestAirSensorCommunityEnrichmentAndFiltering(t *testing.T) {
	origAir, origSC := AirURL, SensorCommunityURL
	t.Cleanup(func() { AirURL, SensorCommunityURL = origAir, origSC })

	om := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"current": map[string]any{"time": "2026-12-15T06:00", "european_aqi": 25, "pm2_5": 8.0, "pm10": 10.0, "ozone": 40.0},
			"hourly": map[string]any{
				"time":         []string{"2026-12-15T06:00", "2026-12-15T07:00"},
				"european_aqi": []float64{25, 22},
				"pm2_5":        []float64{8.0, 6.0},
				"pm10":         []float64{10.0, 8.0},
				"ozone":        []float64{40.0, 42.0},
			},
		})
	}))
	defer om.Close()

	nowTS := time.Now().UTC().Format("2006-01-02 15:04:05")
	oldTS := time.Now().UTC().Add(-5 * time.Hour).Format("2006-01-02 15:04:05")
	sc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			// Valid outdoor sensor 1 (two readings averaged -> PM2.5=40, PM10=60)
			{"timestamp": nowTS, "sensor": map[string]any{"id": 1}, "location": map[string]any{"indoor": 0}, "sensordatavalues": []map[string]any{
				{"value_type": "P2", "value": "38.0"}, {"value_type": "P1", "value": "58.0"},
			}},
			{"timestamp": nowTS, "sensor": map[string]any{"id": 1}, "location": map[string]any{"indoor": 0}, "sensordatavalues": []map[string]any{
				{"value_type": "P2", "value": "42.0"}, {"value_type": "P1", "value": "62.0"},
			}},
			// Valid outdoor sensor 2 (PM2.5=50, PM10=70)
			{"timestamp": nowTS, "sensor": map[string]any{"id": 2}, "location": map[string]any{"indoor": 0}, "sensordatavalues": []map[string]any{
				{"value_type": "P2", "value": "50.0"}, {"value_type": "P1", "value": "70.0"},
			}},
			// Valid outdoor sensor 3 (PM2.5=44, PM10=66) -> median across [40, 44, 50] = 44
			{"timestamp": nowTS, "sensor": map[string]any{"id": 3}, "location": map[string]any{"indoor": 0}, "sensordatavalues": []map[string]any{
				{"value_type": "P2", "value": "44.0"}, {"value_type": "P1", "value": "66.0"},
			}},
			// Indoor sensor -> must be ignored
			{"timestamp": nowTS, "sensor": map[string]any{"id": 4}, "location": map[string]any{"indoor": 1}, "sensordatavalues": []map[string]any{
				{"value_type": "P2", "value": "3.0"}, {"value_type": "P1", "value": "4.0"},
			}},
			// Stale sensor -> must be ignored
			{"timestamp": oldTS, "sensor": map[string]any{"id": 5}, "location": map[string]any{"indoor": 0}, "sensordatavalues": []map[string]any{
				{"value_type": "P2", "value": "1.0"}, {"value_type": "P1", "value": "2.0"},
			}},
			// Saturated SDS011 sensor -> must be ignored
			{"timestamp": nowTS, "sensor": map[string]any{"id": 6}, "location": map[string]any{"indoor": 0}, "sensordatavalues": []map[string]any{
				{"value_type": "P2", "value": "999.9"}, {"value_type": "P1", "value": "1999.9"},
			}},
			// Physically impossible (PM10 << PM2.5) -> must be ignored
			{"timestamp": nowTS, "sensor": map[string]any{"id": 7}, "location": map[string]any{"indoor": 0}, "sensordatavalues": []map[string]any{
				{"value_type": "P2", "value": "120.0"}, {"value_type": "P1", "value": "20.0"},
			}},
		})
	}))
	defer sc.Close()

	AirURL = om.URL
	SensorCommunityURL = sc.URL

	a, err := New("test").Air(context.Background(), 44.78, 17.21)
	if err != nil {
		t.Fatal(err)
	}
	if a.Source != "stations" || a.Stations != 3 {
		t.Fatalf("source/stations = %q/%d, want stations/3", a.Source, a.Stations)
	}
	if a.Now.PM25 == nil || *a.Now.PM25 != 44.0 {
		t.Fatalf("Now.PM25 = %v, want 44.0", a.Now.PM25)
	}
	if a.Now.PM10 == nil || *a.Now.PM10 != 66.0 {
		t.Fatalf("Now.PM10 = %v, want 66.0", a.Now.PM10)
	}
	// PM2.5=44 -> 40 + (44-15)/(50-15)*20 = 56.57 -> 57
	if a.Now.AQI == nil || *a.Now.AQI != 57 {
		t.Fatalf("Now.AQI = %v, want 57", a.Now.AQI)
	}
	// Current hour in Hours and DayMax should also reflect the ground reading.
	if a.Hours[0].AQI == nil || *a.Hours[0].AQI != 57 {
		t.Fatalf("Hours[0].AQI = %v, want 57", a.Hours[0].AQI)
	}
	if aqi, _ := a.DayMax("2026-12-15"); aqi == nil || *aqi != 57 {
		t.Fatalf("DayMax = %v, want 57", aqi)
	}
}
