// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	feedURL = "https://stops.lt/vilnius/gps_full.txt"
	maxFeedBytes = 8 * 1024 * 1024
	sourceName = "JUDU / SĮ Susisiekimo paslaugos"
)

// Vehicle describes one reported position, not a predicted position.
// Nil optional values mean unavailable, not zero.
type Vehicle struct {
	Mode              string   `json:"mode"`
	Route             string   `json:"route"`
	VehicleID         string   `json:"vehicle_id"`
	TripID            string   `json:"trip_id,omitempty"`
	GTFSTripID        string   `json:"gtfs_trip_id,omitempty"`
	Latitude          float64  `json:"latitude"`
	Longitude         float64  `json:"longitude"`
	SpeedKPH          *int     `json:"speed_kph"`
	HeadingDegrees    *int     `json:"heading_degrees"`
	DeviationSeconds  *int     `json:"schedule_deviation_seconds"`
	MeasurementRaw    *int     `json:"measurement_time_raw"`
	TripStartMinutes  *int     `json:"trip_start_minutes"`
	VehicleType       string   `json:"vehicle_type,omitempty"`
	Direction         string   `json:"direction,omitempty"`
	Destination       string   `json:"destination,omitempty"`
	IntervalBeforeRaw *int     `json:"interval_before_raw"`
	IntervalAfterRaw  *int     `json:"interval_after_raw"`
	DistanceKM        *float64 `json:"distance_km,omitempty"`
}

// ParsedFeed retains record-quality counters for transparent diagnostics.
type ParsedFeed struct {
	Vehicles   []Vehicle
	Records    int
	Rejected   int
	Duplicates int
	Warnings   []string
}

type feedColumn map[string]int

func normalizeHeader(s string) string {
	s = strings.TrimSpace(strings.TrimPrefix(s, "\uFEFF"))
	return strings.ToLower(s)
}

func newColumns(header []string) (feedColumn, error) {
	columns := make(feedColumn)
	for i, field := range header {
		name := normalizeHeader(field)
		// The provider currently ends its header with an extra comma.
		if name == "" {
			continue
		}
		if _, exists := columns[name]; exists {
			return nil, fmt.Errorf("duplicate feed column %q", field)
		}
		columns[name] = i
	}
	for _, name := range []string{"transportas", "marsrutas", "masinosnumeris", "ilguma", "platuma"} {
		if _, exists := columns[name]; !exists {
			return nil, fmt.Errorf("missing required feed column %q", name)
		}
	}
	return columns, nil
}

func (columns feedColumn) get(row []string, name string) string {
	index, exists := columns[name]
	if !exists || index >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[index])
}

func normalizeMode(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "autobusai", "autobusas", "bus":
		return "bus"
	case "troleibusai", "troleibusas", "trolleybus":
		return "trolleybus"
	default:
		return strings.ToLower(strings.TrimSpace(s))
	}
}

// Coordinates in JUDU's full GPS feed are integer microdegrees.
// For example, 54755238 means 54.755238 degrees.
func coordinate(raw string, max float64) (float64, error) {
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid coordinate %q", raw)
	}
	degrees := float64(n) / 1e6
	if math.Abs(degrees) > max {
		return 0, fmt.Errorf("coordinate out of range: %q", raw)
	}
	return degrees, nil
}

func optionalInt(raw string, min, max int) (*int, error) {
	if raw == "" {
		return nil, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < min || n > max {
		return nil, fmt.Errorf("invalid numeric field %q", raw)
	}
	return &n, nil
}

func optionalNonnegative(raw string, max int) (*int, error) {
	// Negative-one is used by the source for unavailable interval values.
	if raw == "-1" {
		return nil, nil
	}
	return optionalInt(raw, 0, max)
}

func parseVehicle(columns feedColumn, row []string) (Vehicle, error) {
	get := func(name string) string { return columns.get(row, name) }
	var vehicle Vehicle
	vehicle.Mode = normalizeMode(get("transportas"))
	vehicle.Route = get("marsrutas")
	vehicle.VehicleID = get("masinosnumeris")
	if vehicle.Mode == "" || vehicle.VehicleID == "" {
		return vehicle, errors.New("missing mode or vehicle ID")
	}

	var err error
	vehicle.Longitude, err = coordinate(get("ilguma"), 180)
	if err != nil {
		return vehicle, err
	}
	vehicle.Latitude, err = coordinate(get("platuma"), 90)
	if err != nil {
		return vehicle, err
	}
	if vehicle.Latitude == 0 && vehicle.Longitude == 0 {
		return vehicle, errors.New("zero GPS position")
	}

	vehicle.SpeedKPH, err = optionalNonnegative(get("greitis"), 500)
	if err != nil {
		return vehicle, fmt.Errorf("speed: %w", err)
	}
	vehicle.HeadingDegrees, err = optionalNonnegative(get("azimutas"), 360)
	if err != nil {
		return vehicle, fmt.Errorf("heading: %w", err)
	}
	vehicle.DeviationSeconds, err = optionalInt(get("nuokrypissekundemis"), -172800, 172800)
	if err != nil {
		return vehicle, fmt.Errorf("deviation: %w", err)
	}
	vehicle.MeasurementRaw, err = optionalNonnegative(get("matavimolaikas"), 2147483647)
	if err != nil {
		return vehicle, fmt.Errorf("measurement: %w", err)
	}
	vehicle.TripStartMinutes, err = optionalNonnegative(get("reisopradziaminutemis"), 10080)
	if err != nil {
		return vehicle, fmt.Errorf("trip start: %w", err)
	}
	vehicle.IntervalBeforeRaw, err = optionalNonnegative(get("intervalaspries"), 172800)
	if err != nil {
		return vehicle, fmt.Errorf("previous interval: %w", err)
	}
	vehicle.IntervalAfterRaw, err = optionalNonnegative(get("intervalaspaskui"), 172800)
	if err != nil {
		return vehicle, fmt.Errorf("next interval: %w", err)
	}

	vehicle.TripID = get("reisoid")
	vehicle.GTFSTripID = get("reisoidgtfs")
	vehicle.VehicleType = get("masinostipas")
	vehicle.Direction = get("kryptiestipas")
	vehicle.Destination = get("kryptiespavadinimas")
	return vehicle, nil
}

func parseFeed(r io.Reader) (ParsedFeed, error) {
	result := ParsedFeed{Vehicles: make([]Vehicle, 0), Warnings: make([]string, 0)}
	reader := csv.NewReader(r)
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true

	header, err := reader.Read()
	if err != nil {
		return result, fmt.Errorf("read feed header: %w", err)
	}
	columns, err := newColumns(header)
	if err != nil {
		return result, err
	}

	seen := make(map[VehicleKey]bool)
	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			// A broken quote can swallow multiple lines. Fail rather than
			// silently publishing an untrustworthy partial CSV document.
			return result, fmt.Errorf("CSV syntax: %w", err)
		}
		if len(row) == 1 && strings.TrimSpace(row[0]) == "" {
			continue
		}
		result.Records++
		vehicle, err := parseVehicle(columns, row)
		if err != nil {
			result.Rejected++
			if len(result.Warnings) < 10 {
				result.Warnings = append(result.Warnings,
					fmt.Sprintf("record %d: %v", result.Records, err))
			}
			continue
		}
		key := vehicleKey(vehicle)
		if seen[key] {
			result.Duplicates++
			continue
		}
		seen[key] = true
		result.Vehicles = append(result.Vehicles, vehicle)
	}
	if result.Records > 0 && len(result.Vehicles) == 0 {
		return result, errors.New("feed contains records but none are valid")
	}
	return result, nil
}

func readBounded(r io.Reader) (ParsedFeed, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxFeedBytes+1))
	if err != nil { return ParsedFeed{}, fmt.Errorf("read feed: %w", err) }
	if len(body) > maxFeedBytes { return ParsedFeed{}, errors.New("feed exceeds 8 MiB limit") }
	return parseFeed(bytes.NewReader(body))
}

func fetchFeed(ctx context.Context, client *http.Client, url string) (ParsedFeed, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil { return ParsedFeed{}, err }
	req.Header.Set("User-Agent", "vilnius_transit/" + version)
	req.Header.Set("Accept", "text/plain, text/csv, */*;q=0.1")
	resp, err := client.Do(req)
	if err != nil { return ParsedFeed{}, fmt.Errorf("fetch feed: %w", err) }
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ParsedFeed{}, &feedHTTPError{
			StatusCode: resp.StatusCode,
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()),
		}
	}
	if resp.ContentLength > maxFeedBytes {
		return ParsedFeed{}, errors.New("feed exceeds 8 MiB limit")
	}
	return readBounded(resp.Body)
}

func newHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || req.URL.Scheme != "https" ||
				(req.URL.Hostname() != "stops.lt" && req.URL.Hostname() != "www.stops.lt") ||
				(req.URL.Port() != "" && req.URL.Port() != "443") || req.URL.User != nil {
				return errors.New("unexpected feed redirect")
			}
			return nil
		},
	}
}
