// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode"
)

func integerText(n *int) string {
	if n == nil {
		return ""
	}
	return strconv.Itoa(*n)
}

func displayInteger(n *int) string {
	if n == nil {
		return "-"
	}
	return strconv.Itoa(*n)
}

// Feed labels are untrusted; do not allow embedded terminal controls,
// newlines or tabs to modify the terminal or disrupt table columns.
func terminalText(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)
	if s == "" {
		return "-"
	}
	return s
}

func renderTable(w io.Writer, snapshot Snapshot) error {
	s := snapshot.Summary
	mean := "-"
	if s.MeanSpeedKPH != nil {
		mean = fmt.Sprintf("%.1f km/h", *s.MeanSpeedKPH)
	}
	if _, err := fmt.Fprintf(w,
		"VILNIUS TRANSIT %s\n"+
		"Source: %s (%s input)\n"+
		"Read at: %s (not GPS observation time)\n"+
		"Vehicles: %d total | %d matched | %d displayed\n"+
		"Records: %d | rejected: %d | duplicates: %d\n"+
		"Bus: %d | trolleybus: %d | other: %d | mode/route pairs: %d\n"+
		"Moving: %d | stationary: %d | speed unavailable: %d\n"+
		"Mean reported speed: %s | max: %s km/h\n\n",
		snapshot.Version, snapshot.Source, snapshot.InputKind,
		snapshot.ReadAt.Format("2006-01-02 15:04:05 UTC"),
		snapshot.TotalVehicles, snapshot.MatchedVehicles, snapshot.ReturnedVehicles,
		snapshot.Records, snapshot.Rejected, snapshot.Duplicates,
		s.Buses, s.Trolleybuses, s.Other, s.Routes,
		s.Moving, s.Stationary, s.UnknownSpeed, mean, displayInteger(s.MaximumSpeedKPH)); err != nil {
		return err
	}
	if len(snapshot.Vehicles) == 0 {
		return nil
	}

	table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(table,
		"TYPE\tROUTE\tVEHICLE\tLATITUDE\tLONGITUDE\tKM/H\tHEADING\tDEV(s)\tDESTINATION"); err != nil {
		return err
	}
	for _, v := range snapshot.Vehicles {
		if _, err := fmt.Fprintf(table, "%s\t%s\t%s\t%.6f\t%.6f\t%s\t%s\t%s\t%s\n",
			terminalText(v.Mode), terminalText(v.Route), terminalText(v.VehicleID),
			v.Latitude, v.Longitude, displayInteger(v.SpeedKPH),
			displayInteger(v.HeadingDegrees), displayInteger(v.DeviationSeconds),
			terminalText(v.Destination)); err != nil { return err }
	}
	if err := table.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintln(w)
	return err
}

func renderJSON(w io.Writer, snapshot Snapshot) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(snapshot)
}

func renderCSV(w io.Writer, snapshot Snapshot) error {
	writer := csv.NewWriter(w)
	header := []string{
		"read_at_utc", "source", "input_kind", "mode", "route", "vehicle_id", "trip_id", "gtfs_trip_id",
		"latitude", "longitude", "speed_kph", "heading_degrees", "schedule_deviation_seconds",
		"measurement_time_raw", "trip_start_minutes", "vehicle_type", "direction", "destination",
		"interval_before_raw", "interval_after_raw",
	}
	if err := writer.Write(header); err != nil {
		return err
	}
	for _, v := range snapshot.Vehicles {
		row := []string{
			snapshot.ReadAt.Format("2006-01-02T15:04:05Z"), snapshot.Source, snapshot.InputKind,
			v.Mode, v.Route, v.VehicleID, v.TripID, v.GTFSTripID,
			strconv.FormatFloat(v.Latitude, 'f', 6, 64),
			strconv.FormatFloat(v.Longitude, 'f', 6, 64),
			integerText(v.SpeedKPH), integerText(v.HeadingDegrees), integerText(v.DeviationSeconds),
			integerText(v.MeasurementRaw), integerText(v.TripStartMinutes),
			v.VehicleType, v.Direction, v.Destination,
			integerText(v.IntervalBeforeRaw), integerText(v.IntervalAfterRaw),
		}
		if err := writer.Write(row); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

type Geometry struct {
	Type string `json:"type"`
	Coordinates [2]float64 `json:"coordinates"`
}

type Feature struct {
	Type string `json:"type"`
	Geometry Geometry `json:"geometry"`
	Properties Vehicle `json:"properties"`
}

type FeatureCollection struct {
	Type string `json:"type"`
	Source string `json:"source"`
	SourceURL string `json:"source_url"`
	ReadAt string `json:"read_at_utc"`
	InputKind string `json:"input_kind"`
	RejectedRecords int `json:"rejected_records"`
	DuplicateRecords int `json:"duplicate_records"`
	Features []Feature `json:"features"`
}

func renderGeoJSON(w io.Writer, snapshot Snapshot) error {
	collection := FeatureCollection{
		Type: "FeatureCollection", Source: snapshot.Source, SourceURL: snapshot.SourceURL,
		ReadAt: snapshot.ReadAt.Format("2006-01-02T15:04:05Z"), InputKind: snapshot.InputKind,
		RejectedRecords: snapshot.Rejected, DuplicateRecords: snapshot.Duplicates,
		Features: make([]Feature, 0, len(snapshot.Vehicles)),
	}
	for _, v := range snapshot.Vehicles {
		collection.Features = append(collection.Features, Feature{
			Type: "Feature", Geometry: Geometry{
				Type: "Point", Coordinates: [2]float64{v.Longitude, v.Latitude},
			}, Properties: v,
		})
	}
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(collection)
}

func writeSnapshot(w io.Writer, snapshot Snapshot, format string) error {
	switch format {
	case "table": return renderTable(w, snapshot)
	case "json": return renderJSON(w, snapshot)
	case "csv": return renderCSV(w, snapshot)
	case "geojson": return renderGeoJSON(w, snapshot)
	default: return fmt.Errorf("unsupported output format %q", format)
	}
}
