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

func displayFloat(value *float64, precision int) string {
	if value == nil {
		return "-"
	}
	return strconv.FormatFloat(*value, 'f', precision, 64)
}

// csvText mitigates common spreadsheet formula injection prefixes. JSON and
// GeoJSON retain exact text; -csv-raw deliberately opts out of this mitigation.
func csvText(value string, raw bool) string {
	if raw || value == "" {
		return value
	}
	trimmed := strings.TrimLeftFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	})
	if strings.ContainsAny(value[:len(value)-len(trimmed)], "\t\r\n") ||
		(trimmed != "" && strings.ContainsRune("=+-@", rune(trimmed[0]))) {
		return "'" + value
	}
	return value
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
	bins := s.SpeedDistribution
	if _, err := fmt.Fprintf(w,
		"Speed distribution (km/h): 0=%d | 1-19=%d | 20-39=%d | 40-59=%d | 60+=%d | unknown=%d\n"+
			"Median reported speed: %s km/h | median signed deviation: %s s (known: %d)\n",
		bins.Stationary, bins.From1To19, bins.From20To39, bins.From40To59,
		bins.AtLeast60, bins.Unknown, displayFloat(s.SpeedKPH.Median, 1),
		displayFloat(s.DeviationSeconds.Median, 1), s.DeviationSeconds.Known); err != nil {
		return err
	}
	if snapshot.Proximity != nil {
		if _, err := fmt.Fprintf(w, "Proximity: %.6f, %.6f | radius %.3f km\n",
			snapshot.Proximity.Latitude, snapshot.Proximity.Longitude,
			snapshot.Proximity.RadiusKM); err != nil {
			return err
		}
	}
	if snapshot.ShowRoutes {
		if err := renderRouteTable(w, snapshot.RouteSummaries); err != nil {
			return err
		}
	}
	if snapshot.Comparison != nil {
		if err := renderComparison(w, *snapshot.Comparison); err != nil {
			return err
		}
	}
	if len(snapshot.Vehicles) == 0 {
		_, err := fmt.Fprintln(w)
		return err
	}
	if _, err := fmt.Fprintln(w, "\nVEHICLE INVENTORY"); err != nil {
		return err
	}

	table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(table,
		"TYPE\tROUTE\tVEHICLE\tLATITUDE\tLONGITUDE\tKM/H\tHEADING\tDEV(s)\tDIST(km)\tDESTINATION"); err != nil {
		return err
	}
	for _, v := range snapshot.Vehicles {
		if _, err := fmt.Fprintf(table, "%s\t%s\t%s\t%.6f\t%.6f\t%s\t%s\t%s\t%s\t%s\n",
			terminalText(v.Mode), terminalText(v.Route), terminalText(v.VehicleID),
			v.Latitude, v.Longitude, displayInteger(v.SpeedKPH),
			displayInteger(v.HeadingDegrees), displayInteger(v.DeviationSeconds),
			displayFloat(v.DistanceKM, 3), terminalText(v.Destination)); err != nil { return err }
	}
	if err := table.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintln(w)
	return err
}

func renderRouteTable(w io.Writer, routes []RouteSummary) error {
	if _, err := fmt.Fprintln(w, "\nROUTE INTELLIGENCE"); err != nil {
		return err
	}
	if len(routes) == 0 {
		_, err := fmt.Fprintln(w, "No matching route groups.")
		return err
	}
	table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(table,
		"TYPE\tROUTE\tCOUNT\tMOVING\tSTOPPED\tUNKNOWN\tMEAN(km/h)\tMEDIAN(km/h)\tMEDIAN DEV(s)"); err != nil {
		return err
	}
	for _, route := range routes {
		if _, err := fmt.Fprintf(table, "%s\t%s\t%d\t%d\t%d\t%d\t%s\t%s\t%s\n",
			terminalText(route.Mode), terminalText(route.Route), route.Vehicles,
			route.Moving, route.Stationary, route.UnknownSpeed,
			displayFloat(route.SpeedKPH.Mean, 1), displayFloat(route.SpeedKPH.Median, 1),
			displayFloat(route.DeviationSecs.Median, 1)); err != nil {
			return err
		}
	}
	return table.Flush()
}

func renderComparison(w io.Writer, comparison Comparison) error {
	if _, err := fmt.Fprintf(w,
		"\nINVENTORY COMPARISON (complete accepted feeds)\n"+
			"Read times: %s -> %s\n"+
			"Previous: %d | current: %d | shared: %d | newly reported: %d | not reported now: %d\n"+
			"Rejected records: %d -> %d | duplicates: %d -> %d\n"+
			"Changed reports: %d | position: %d (threshold %.3f km) | route: %d | speed: %d\n",
		comparison.PreviousReadAt.Format("2006-01-02 15:04:05 UTC"),
		comparison.CurrentReadAt.Format("2006-01-02 15:04:05 UTC"),
		comparison.PreviousVehicles, comparison.CurrentVehicles, comparison.SharedVehicles,
		comparison.NewlyReported, comparison.NotReportedNow,
		comparison.PreviousRejected, comparison.CurrentRejected,
		comparison.PreviousDuplicates, comparison.CurrentDuplicates,
		comparison.ChangedVehicles,
		comparison.PositionChanged, comparison.ThresholdKM, comparison.RouteChanged,
		comparison.SpeedChanged); err != nil {
		return err
	}
	if len(comparison.Changes) == 0 {
		return nil
	}
	table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(table,
		"TYPE\tVEHICLE\tROUTE BEFORE\tROUTE AFTER\tPOSITION DELTA(km)\tSPEED BEFORE\tSPEED AFTER"); err != nil {
		return err
	}
	for _, change := range comparison.Changes {
		if _, err := fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%.3f\t%s\t%s\n",
			terminalText(change.Mode), terminalText(change.VehicleID),
			terminalText(change.RouteBefore), terminalText(change.RouteAfter),
			change.PositionDeltaKM, displayInteger(change.SpeedBeforeKPH),
			displayInteger(change.SpeedAfterKPH)); err != nil {
			return err
		}
	}
	if err := table.Flush(); err != nil {
		return err
	}
	if comparison.DetailsTruncated {
		_, err := fmt.Fprintf(w, "Showing %d of %d changed reports.\n",
			len(comparison.Changes), comparison.ChangedVehicles)
		return err
	}
	return nil
}

func renderJSON(w io.Writer, snapshot Snapshot) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(snapshot)
}

func renderJSONL(w io.Writer, snapshot Snapshot) error {
	return json.NewEncoder(w).Encode(snapshot)
}

func renderCSV(w io.Writer, snapshot Snapshot) error {
	writer := csv.NewWriter(w)
	header := []string{
		"read_at_utc", "source", "input_kind", "mode", "route", "vehicle_id", "trip_id", "gtfs_trip_id",
		"latitude", "longitude", "speed_kph", "heading_degrees", "schedule_deviation_seconds",
		"measurement_time_raw", "trip_start_minutes", "vehicle_type", "direction", "destination",
		"interval_before_raw", "interval_after_raw", "distance_km",
	}
	if err := writer.Write(header); err != nil {
		return err
	}
	for _, v := range snapshot.Vehicles {
		text := func(value string) string { return csvText(value, snapshot.CSVRaw) }
		distance := ""
		if v.DistanceKM != nil {
			distance = strconv.FormatFloat(*v.DistanceKM, 'f', 6, 64)
		}
		row := []string{
			snapshot.ReadAt.Format("2006-01-02T15:04:05Z"), snapshot.Source, snapshot.InputKind,
			text(v.Mode), text(v.Route), text(v.VehicleID), text(v.TripID), text(v.GTFSTripID),
			strconv.FormatFloat(v.Latitude, 'f', 6, 64),
			strconv.FormatFloat(v.Longitude, 'f', 6, 64),
			integerText(v.SpeedKPH), integerText(v.HeadingDegrees), integerText(v.DeviationSeconds),
			integerText(v.MeasurementRaw), integerText(v.TripStartMinutes),
			text(v.VehicleType), text(v.Direction), text(v.Destination),
			integerText(v.IntervalBeforeRaw), integerText(v.IntervalAfterRaw), distance,
		}
		if err := writer.Write(row); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

type Geometry struct {
	Type        string     `json:"type"`
	Coordinates [2]float64 `json:"coordinates"`
}

type Feature struct {
	Type       string   `json:"type"`
	Geometry   Geometry `json:"geometry"`
	Properties Vehicle  `json:"properties"`
}

type FeatureCollection struct {
	Type             string              `json:"type"`
	Source           string              `json:"source"`
	SourceURL        string              `json:"source_url"`
	ReadAt           string              `json:"read_at_utc"`
	InputKind        string              `json:"input_kind"`
	RejectedRecords  int                 `json:"rejected_records"`
	DuplicateRecords int                 `json:"duplicate_records"`
	Proximity        *ProximitySelection `json:"proximity,omitempty"`
	Features         []Feature           `json:"features"`
}

func renderGeoJSON(w io.Writer, snapshot Snapshot) error {
	collection := FeatureCollection{
		Type: "FeatureCollection", Source: snapshot.Source, SourceURL: snapshot.SourceURL,
		ReadAt: snapshot.ReadAt.Format("2006-01-02T15:04:05Z"), InputKind: snapshot.InputKind,
		RejectedRecords: snapshot.Rejected, DuplicateRecords: snapshot.Duplicates,
		Proximity: snapshot.Proximity,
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
	case "table":
		return renderTable(w, snapshot)
	case "json":
		return renderJSON(w, snapshot)
	case "jsonl":
		return renderJSONL(w, snapshot)
	case "csv":
		return renderCSV(w, snapshot)
	case "geojson":
		return renderGeoJSON(w, snapshot)
	default:
		return fmt.Errorf("unsupported output format %q", format)
	}
}
