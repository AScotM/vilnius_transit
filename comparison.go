// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"
)

const (
	maxSnapshotBytes = 32 * 1024 * 1024
	maxChangeDetails = 25
)

// Inventory represents the complete accepted feed, not the displayed subset.
type Inventory struct {
	ReadAt     time.Time
	Vehicles   []Vehicle
	Rejected   int
	Duplicates int
}

type VehicleChange struct {
	Mode            string  `json:"mode"`
	VehicleID       string  `json:"vehicle_id"`
	RouteBefore     string  `json:"route_before"`
	RouteAfter      string  `json:"route_after"`
	PositionDeltaKM float64 `json:"position_delta_km"`
	PositionChanged bool    `json:"position_changed"`
	RouteChanged    bool    `json:"route_changed"`
	SpeedChanged    bool    `json:"reported_speed_changed"`
	SpeedBeforeKPH  *int    `json:"speed_before_kph"`
	SpeedAfterKPH   *int    `json:"speed_after_kph"`
	SpeedDeltaKPH   *int    `json:"speed_delta_kph"`
}

type Comparison struct {
	PreviousReadAt     time.Time       `json:"previous_read_at_utc"`
	CurrentReadAt      time.Time       `json:"current_read_at_utc"`
	Scope              string          `json:"scope"`
	ThresholdKM        float64         `json:"position_threshold_km"`
	PreviousVehicles   int             `json:"previous_vehicles"`
	CurrentVehicles    int             `json:"current_vehicles"`
	PreviousRejected   int             `json:"previous_rejected_records"`
	CurrentRejected    int             `json:"current_rejected_records"`
	PreviousDuplicates int             `json:"previous_duplicate_records"`
	CurrentDuplicates  int             `json:"current_duplicate_records"`
	SharedVehicles     int             `json:"shared_vehicles"`
	NewlyReported      int             `json:"newly_reported"`
	NotReportedNow     int             `json:"not_reported_now"`
	PositionChanged    int             `json:"position_changed"`
	RouteChanged       int             `json:"route_changed"`
	SpeedChanged       int             `json:"reported_speed_changed"`
	ChangedVehicles    int             `json:"changed_vehicles"`
	DetailsTruncated   bool            `json:"details_truncated"`
	Changes            []VehicleChange `json:"changes"`
}

func indexInventory(vehicles []Vehicle) map[VehicleKey]Vehicle {
	index := make(map[VehicleKey]Vehicle, len(vehicles))
	for _, vehicle := range vehicles {
		index[vehicleKey(vehicle)] = vehicle
	}
	return index
}

func changedSpeed(before, after *int) bool {
	if before == nil || after == nil {
		return (before == nil) != (after == nil)
	}
	return *before != *after
}

func compareInventories(previous, current Inventory, thresholdKM float64) Comparison {
	before := indexInventory(previous.Vehicles)
	after := indexInventory(current.Vehicles)
	result := Comparison{
		PreviousReadAt: previous.ReadAt.UTC(),
		CurrentReadAt: current.ReadAt.UTC(),
		Scope: "complete accepted inventories; no display filters",
		ThresholdKM: thresholdKM,
		PreviousVehicles: len(before),
		CurrentVehicles: len(after),
		PreviousRejected: previous.Rejected,
		CurrentRejected: current.Rejected,
		PreviousDuplicates: previous.Duplicates,
		CurrentDuplicates: current.Duplicates,
		Changes: make([]VehicleChange, 0),
	}

	for key, vehicle := range after {
		old, found := before[key]
		if !found {
			result.NewlyReported++
			continue
		}
		result.SharedVehicles++
		delta := distanceKM(vehicleLocation(old), vehicleLocation(vehicle))
		positionChanged := delta >= thresholdKM && delta > 0
		routeChanged := !strings.EqualFold(old.Route, vehicle.Route)
		speedChanged := changedSpeed(old.SpeedKPH, vehicle.SpeedKPH)

		if positionChanged {
			result.PositionChanged++
		}
		if routeChanged {
			result.RouteChanged++
		}
		if speedChanged {
			result.SpeedChanged++
		}
		if !positionChanged && !routeChanged && !speedChanged {
			continue
		}

		change := VehicleChange{
			Mode: key.Mode,
			VehicleID: key.ID,
			RouteBefore: old.Route,
			RouteAfter: vehicle.Route,
			PositionDeltaKM: delta,
			PositionChanged: positionChanged,
			RouteChanged: routeChanged,
			SpeedChanged: speedChanged,
			SpeedBeforeKPH: old.SpeedKPH,
			SpeedAfterKPH: vehicle.SpeedKPH,
		}
		if old.SpeedKPH != nil && vehicle.SpeedKPH != nil {
			difference := *vehicle.SpeedKPH - *old.SpeedKPH
			change.SpeedDeltaKPH = &difference
		}
		result.Changes = append(result.Changes, change)
	}

	for key := range before {
		if _, found := after[key]; !found {
			result.NotReportedNow++
		}
	}

	// Stable order makes repeated JSON analyses easier to compare.
	sort.Slice(result.Changes, func(i, j int) bool {
		a, b := result.Changes[i], result.Changes[j]
		if a.PositionDeltaKM != b.PositionDeltaKM {
			return a.PositionDeltaKM > b.PositionDeltaKM
		}
		if a.Mode != b.Mode {
			return a.Mode < b.Mode
		}
		return a.VehicleID < b.VehicleID
	})
	result.ChangedVehicles = len(result.Changes)
	if len(result.Changes) > maxChangeDetails {
		result.DetailsTruncated = true
		result.Changes = result.Changes[:maxChangeDetails]
	}
	return result
}

// readInventory accepts a complete JSON snapshot from v1 or v2. Partial
// inventories are refused so a display filter cannot masquerade as fleet churn.
func readInventory(path string) (Inventory, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Inventory{}, err
	}
	if !info.Mode().IsRegular() {
		return Inventory{}, errors.New("comparison snapshot must be a regular file")
	}
	if info.Size() > maxSnapshotBytes {
		return Inventory{}, errors.New("comparison snapshot exceeds 32 MiB")
	}
	file, err := os.Open(path)
	if err != nil {
		return Inventory{}, err
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxSnapshotBytes+1))
	if err != nil {
		return Inventory{}, err
	}
	if len(data) > maxSnapshotBytes {
		return Inventory{}, errors.New("comparison snapshot exceeds 32 MiB")
	}

	var snapshot Snapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return Inventory{}, fmt.Errorf("decode comparison snapshot: %w", err)
	}
	if snapshot.Version != "1.0.0" && snapshot.Version != version {
		return Inventory{}, errors.New("unsupported comparison snapshot version")
	}
	if snapshot.SourceURL != feedURL || snapshot.ReadAt.IsZero() {
		return Inventory{}, errors.New("invalid comparison source or read time")
	}
	if snapshot.Vehicles == nil ||
		snapshot.TotalVehicles != len(snapshot.Vehicles) ||
		snapshot.MatchedVehicles != len(snapshot.Vehicles) ||
		snapshot.ReturnedVehicles != len(snapshot.Vehicles) {
		return Inventory{}, errors.New("comparison requires a complete JSON inventory")
	}
	if snapshot.Records < 0 || snapshot.Rejected < 0 || snapshot.Duplicates < 0 ||
		snapshot.Rejected > snapshot.Records || snapshot.Duplicates > snapshot.Records-snapshot.Rejected ||
		snapshot.Records-snapshot.Rejected-snapshot.Duplicates != len(snapshot.Vehicles) {
		return Inventory{}, errors.New("invalid comparison snapshot record counts")
	}
	seen := make(map[VehicleKey]bool, len(snapshot.Vehicles))
	for _, vehicle := range snapshot.Vehicles {
		key := vehicleKey(vehicle)
		if vehicle.Mode == "" || vehicle.VehicleID == "" || seen[key] ||
			!validCoordinates(vehicle.Latitude, vehicle.Longitude) ||
			(vehicle.Latitude == 0 && vehicle.Longitude == 0) {
			return Inventory{}, errors.New("invalid or duplicate vehicle in comparison snapshot")
		}
		if vehicle.SpeedKPH != nil && (*vehicle.SpeedKPH < 0 || *vehicle.SpeedKPH > 500) {
			return Inventory{}, errors.New("invalid speed in comparison snapshot")
		}
		seen[key] = true
	}
	return Inventory{
		ReadAt: snapshot.ReadAt.UTC(), Vehicles: snapshot.Vehicles,
		Rejected: snapshot.Rejected, Duplicates: snapshot.Duplicates,
	}, nil
}
