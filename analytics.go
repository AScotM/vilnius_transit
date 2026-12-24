// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Location is a WGS84 coordinate, expressed in decimal degrees.
type Location struct {
	Latitude  float64
	Longitude float64
}

func validCoordinates(latitude, longitude float64) bool {
	return !math.IsNaN(latitude) && !math.IsNaN(longitude) &&
		!math.IsInf(latitude, 0) && !math.IsInf(longitude, 0) &&
		latitude >= -90 && latitude <= 90 &&
		longitude >= -180 && longitude <= 180
}

func parseLocation(raw string) (Location, error) {
	parts := strings.Split(raw, ",")
	if len(parts) != 2 {
		return Location{}, errors.New("location must be latitude,longitude")
	}
	latitude, err := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	if err != nil {
		return Location{}, errors.New("invalid latitude")
	}
	longitude, err := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if err != nil || !validCoordinates(latitude, longitude) {
		return Location{}, errors.New("invalid longitude or out-of-range coordinates")
	}
	return Location{Latitude: latitude, Longitude: longitude}, nil
}

// distanceKM estimates the great-circle distance between two reported points.
// It is not a road distance or the actual distance travelled by a vehicle.
func distanceKM(a, b Location) float64 {
	const earthRadiusKM = 6371.0088
	const radians = math.Pi / 180

	latitudeDelta := (b.Latitude - a.Latitude) * radians
	longitudeDelta := (b.Longitude - a.Longitude) * radians
	latitudeA := a.Latitude * radians
	latitudeB := b.Latitude * radians

	h := math.Pow(math.Sin(latitudeDelta/2), 2) +
		math.Cos(latitudeA)*math.Cos(latitudeB)*
			math.Pow(math.Sin(longitudeDelta/2), 2)

	// Roundoff can put h slightly outside its mathematical range.
	h = math.Max(0, math.Min(1, h))
	return 2 * earthRadiusKM * math.Asin(math.Sqrt(h))
}

func vehicleLocation(vehicle Vehicle) Location {
	return Location{Latitude: vehicle.Latitude, Longitude: vehicle.Longitude}
}

// VehicleKey avoids delimiter collisions and preserves leading zeros in IDs.
type VehicleKey struct {
	Mode string
	ID   string
}

func vehicleKey(vehicle Vehicle) VehicleKey {
	return VehicleKey{Mode: vehicle.Mode, ID: vehicle.VehicleID}
}

// NumericStats explicitly distinguishes unavailable values from zero.
type NumericStats struct {
	Known   int      `json:"known"`
	Missing int      `json:"missing"`
	Minimum *int     `json:"minimum"`
	Maximum *int     `json:"maximum"`
	Mean    *float64 `json:"mean"`
	Median  *float64 `json:"median"`
}

func numericStats(values []int, missing int) NumericStats {
	result := NumericStats{Known: len(values), Missing: missing}
	if len(values) == 0 {
		return result
	}
	sorted := append([]int(nil), values...)
	sort.Ints(sorted)

	minimum, maximum := sorted[0], sorted[len(sorted)-1]
	var sum float64
	for _, value := range sorted {
		sum += float64(value)
	}
	mean := sum / float64(len(sorted))
	middle := len(sorted) / 2
	median := float64(sorted[middle])
	if len(sorted)%2 == 0 {
		median = (float64(sorted[middle-1]) + float64(sorted[middle])) / 2
	}

	result.Minimum = &minimum
	result.Maximum = &maximum
	result.Mean = &mean
	result.Median = &median
	return result
}

// SpeedDistribution bins known speeds, without treating missing values as zero.
type SpeedDistribution struct {
	Stationary int `json:"stationary"`
	From1To19  int `json:"1_to_19_kph"`
	From20To39 int `json:"20_to_39_kph"`
	From40To59 int `json:"40_to_59_kph"`
	AtLeast60  int `json:"60_plus_kph"`
	Unknown    int `json:"unknown"`
}

func describeSpeeds(vehicles []Vehicle) (NumericStats, SpeedDistribution) {
	speeds := make([]int, 0, len(vehicles))
	var bins SpeedDistribution
	for _, vehicle := range vehicles {
		if vehicle.SpeedKPH == nil {
			bins.Unknown++
			continue
		}
		speed := *vehicle.SpeedKPH
		speeds = append(speeds, speed)
		switch {
		case speed == 0:
			bins.Stationary++
		case speed < 20:
			bins.From1To19++
		case speed < 40:
			bins.From20To39++
		case speed < 60:
			bins.From40To59++
		default:
			bins.AtLeast60++
		}
	}
	return numericStats(speeds, bins.Unknown), bins
}

func describeDeviations(vehicles []Vehicle) NumericStats {
	values := make([]int, 0, len(vehicles))
	for _, vehicle := range vehicles {
		if vehicle.DeviationSeconds != nil {
			values = append(values, *vehicle.DeviationSeconds)
		}
	}
	return numericStats(values, len(vehicles)-len(values))
}

// RouteSummary groups vehicle reports by transport mode and route label.
// The sign of schedule deviation is preserved, rather than relabelled.
type RouteSummary struct {
	Mode          string       `json:"mode"`
	Route         string       `json:"route"`
	Vehicles      int          `json:"vehicles"`
	Moving        int          `json:"moving"`
	Stationary    int          `json:"stationary"`
	UnknownSpeed  int          `json:"unknown_speed"`
	SpeedKPH      NumericStats `json:"speed_kph"`
	DeviationSecs NumericStats `json:"schedule_deviation_seconds"`
}

type routeKey struct {
	Mode  string
	Route string
}

func summarizeRoutes(vehicles []Vehicle) []RouteSummary {
	groups := make(map[routeKey][]Vehicle)
	for _, vehicle := range vehicles {
		key := routeKey{Mode: vehicle.Mode, Route: strings.ToUpper(vehicle.Route)}
		groups[key] = append(groups[key], vehicle)
	}

	summaries := make([]RouteSummary, 0, len(groups))
	for key, group := range groups {
		speed, bins := describeSpeeds(group)
		summaries = append(summaries, RouteSummary{
			Mode: key.Mode,
			Route: key.Route,
			Vehicles: len(group),
			Moving: speed.Known - bins.Stationary,
			Stationary: bins.Stationary,
			UnknownSpeed: bins.Unknown,
			SpeedKPH: speed,
			DeviationSecs: describeDeviations(group),
		})
	}
	sort.Slice(summaries, func(i, j int) bool {
		if summaries[i].Mode != summaries[j].Mode {
			return summaries[i].Mode < summaries[j].Mode
		}
		return summaries[i].Route < summaries[j].Route
	})
	return summaries
}

func validateDistance(value float64, name string, minimum, maximum float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < minimum || value > maximum {
		return fmt.Errorf("%s must be between %g and %g km", name, minimum, maximum)
	}
	return nil
}
