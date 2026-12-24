// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"
)

const version = "2.0.0"

type Options struct {
	Input       string
	Mode        string
	Route       string
	Vehicle     string
	Moving      bool
	MinSpeed    int
	Format      string
	Order       string
	Limit       int
	SummaryOnly bool
	Watch       bool
	Interval    time.Duration
	Timeout     time.Duration
	Near        *Location
	RadiusKM    float64
	Routes      bool
	ComparePath string
	ChangeKM    float64
	CSVRaw      bool
}

type Snapshot struct {
	Version          string              `json:"version"`
	Source           string              `json:"source"`
	SourceURL        string              `json:"source_url"`
	InputKind        string              `json:"input_kind"`
	ReadAt           time.Time           `json:"read_at_utc"`
	Records          int                 `json:"records"`
	Rejected         int                 `json:"rejected_records"`
	Duplicates       int                 `json:"duplicate_records"`
	Warnings         []string            `json:"warnings"`
	TotalVehicles    int                 `json:"total_vehicles"`
	MatchedVehicles  int                 `json:"matched_vehicles"`
	ReturnedVehicles int                 `json:"returned_vehicles"`
	Summary          Summary             `json:"summary"`
	Vehicles         []Vehicle           `json:"vehicles"`
	RouteSummaries   []RouteSummary      `json:"route_summaries"`
	Comparison       *Comparison         `json:"comparison,omitempty"`
	Proximity        *ProximitySelection `json:"proximity,omitempty"`
	ShowRoutes       bool                `json:"-"`
	CSVRaw           bool                `json:"-"`
}

// ProximitySelection describes the optional geographic filter.
type ProximitySelection struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	RadiusKM  float64 `json:"radius_km"`
}

type Summary struct {
	Buses             int               `json:"buses"`
	Trolleybuses      int               `json:"trolleybuses"`
	Other             int               `json:"other"`
	Routes            int               `json:"distinct_mode_routes"`
	Moving            int               `json:"moving"`
	Stationary        int               `json:"stationary"`
	UnknownSpeed      int               `json:"unknown_speed"`
	MeanSpeedKPH      *float64          `json:"mean_speed_kph"`
	MaximumSpeedKPH   *int              `json:"maximum_speed_kph"`
	SpeedKPH          NumericStats      `json:"speed_kph"`
	SpeedDistribution SpeedDistribution `json:"speed_distribution"`
	DeviationSeconds  NumericStats      `json:"schedule_deviation_seconds"`
}

func matches(vehicle Vehicle, opts Options) bool {
	if opts.Mode != "all" && opts.Mode != vehicle.Mode {
		return false
	}
	if opts.Route != "" && !strings.EqualFold(vehicle.Route, opts.Route) {
		return false
	}
	if opts.Vehicle != "" && vehicle.VehicleID != opts.Vehicle {
		return false
	}
	if opts.Moving && (vehicle.SpeedKPH == nil || *vehicle.SpeedKPH == 0) {
		return false
	}
	if opts.MinSpeed > 0 && (vehicle.SpeedKPH == nil || *vehicle.SpeedKPH < opts.MinSpeed) {
		return false
	}
	if opts.Near != nil && distanceKM(*opts.Near, vehicleLocation(vehicle)) > opts.RadiusKM {
		return false
	}
	return true
}

func summarize(vehicles []Vehicle) Summary {
	var summary Summary
	routes := make(map[routeKey]bool)

	for _, vehicle := range vehicles {
		switch vehicle.Mode {
		case "bus":
			summary.Buses++
		case "trolleybus":
			summary.Trolleybuses++
		default:
			summary.Other++
		}
		if vehicle.Route != "" {
			routes[routeKey{Mode: vehicle.Mode, Route: strings.ToUpper(vehicle.Route)}] = true
		}
	}
	summary.Routes = len(routes)
	summary.SpeedKPH, summary.SpeedDistribution = describeSpeeds(vehicles)
	summary.MeanSpeedKPH = summary.SpeedKPH.Mean
	summary.MaximumSpeedKPH = summary.SpeedKPH.Maximum
	summary.Stationary = summary.SpeedDistribution.Stationary
	summary.Moving = summary.SpeedKPH.Known - summary.Stationary
	summary.UnknownSpeed = summary.SpeedKPH.Missing
	summary.DeviationSeconds = describeDeviations(vehicles)
	return summary
}

func orderVehicles(vehicles []Vehicle, order string) {
	sort.SliceStable(vehicles, func(i, j int) bool {
		a, b := vehicles[i], vehicles[j]
		if order == "distance" {
			if a.DistanceKM == nil && b.DistanceKM != nil {
				return false
			}
			if a.DistanceKM != nil && b.DistanceKM == nil {
				return true
			}
			if a.DistanceKM != nil && b.DistanceKM != nil && *a.DistanceKM != *b.DistanceKM {
				return *a.DistanceKM < *b.DistanceKM
			}
		}
		if order == "speed" {
			if a.SpeedKPH == nil && b.SpeedKPH != nil {
				return false
			}
			if a.SpeedKPH != nil && b.SpeedKPH == nil {
				return true
			}
			if a.SpeedKPH != nil && b.SpeedKPH != nil && *a.SpeedKPH != *b.SpeedKPH {
				return *a.SpeedKPH > *b.SpeedKPH
			}
		}
		if order == "vehicle" && a.VehicleID != b.VehicleID {
			return a.VehicleID < b.VehicleID
		}
		if a.Mode != b.Mode {
			return a.Mode < b.Mode
		}
		if a.Route != b.Route {
			return a.Route < b.Route
		}
		return a.VehicleID < b.VehicleID
	})
}

func makeSnapshot(feed ParsedFeed, opts Options, now time.Time) Snapshot {
	vehicles := make([]Vehicle, 0, len(feed.Vehicles))
	for _, v := range feed.Vehicles {
		if matches(v, opts) {
			if opts.Near != nil {
				distance := distanceKM(*opts.Near, vehicleLocation(v))
				v.DistanceKM = &distance
			}
			vehicles = append(vehicles, v)
		}
	}
	// The summary always covers the entire filtered selection, not just
	// the rows retained by -limit.
	summary := summarize(vehicles)
	routes := summarizeRoutes(vehicles)
	matched := len(vehicles)
	orderVehicles(vehicles, opts.Order)
	if opts.Limit > 0 && len(vehicles) > opts.Limit {
		vehicles = vehicles[:opts.Limit]
	}
	if opts.SummaryOnly {
		vehicles = vehicles[:0]
	}
	kind := "live"
	if opts.Input != "" {
		kind = "file"
	}
	var proximity *ProximitySelection
	if opts.Near != nil {
		proximity = &ProximitySelection{
			Latitude: opts.Near.Latitude, Longitude: opts.Near.Longitude,
			RadiusKM: opts.RadiusKM,
		}
	}
	return Snapshot{
		Version: version, Source: sourceName, SourceURL: feedURL,
		InputKind: kind, ReadAt: now.UTC(), Records: feed.Records,
		Rejected: feed.Rejected, Duplicates: feed.Duplicates, Warnings: feed.Warnings,
		TotalVehicles: len(feed.Vehicles), MatchedVehicles: matched,
		ReturnedVehicles: len(vehicles), Summary: summary, Vehicles: vehicles,
		RouteSummaries: routes, ShowRoutes: opts.Routes,
		Proximity: proximity, CSVRaw: opts.CSVRaw,
	}
}

func parseOptions(args []string, stderr io.Writer) (Options, bool, error) {
	var opts Options
	var showVersion bool
	var nearRaw string
	fs := flag.NewFlagSet("vilnius_transit", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&opts.Input, "input", "", "parse a saved GPS CSV file instead of fetching")
	fs.StringVar(&opts.Mode, "type", "all", "all, bus, or trolleybus")
	fs.StringVar(&opts.Route, "route", "", "exact route label, e.g. 1G or 4")
	fs.StringVar(&opts.Vehicle, "vehicle", "", "exact vehicle fleet ID")
	fs.BoolVar(&opts.Moving, "moving", false, "show vehicles with reported speed greater than zero")
	fs.IntVar(&opts.MinSpeed, "min-speed", 0, "minimum reported speed in km/h")
	fs.StringVar(&opts.Format, "format", "table", "table, json, jsonl, csv, or geojson")
	fs.StringVar(&opts.Order, "sort", "route", "route, speed (descending), vehicle, or distance")
	fs.IntVar(&opts.Limit, "limit", 0, "maximum displayed records; 0 means all")
	fs.BoolVar(&opts.SummaryOnly, "summary", false, "show summary without vehicle rows (table/json/jsonl)")
	fs.BoolVar(&opts.Watch, "watch", false, "repeat live table or JSONL snapshots until interrupted")
	fs.DurationVar(&opts.Interval, "interval", 60*time.Second, "watch interval (minimum 30s)")
	fs.DurationVar(&opts.Timeout, "timeout", 15*time.Second, "HTTP request timeout")
	fs.StringVar(&nearRaw, "near", "", "coordinate filter: latitude,longitude")
	fs.Float64Var(&opts.RadiusKM, "radius-km", 1, "radius of -near filter in km")
	fs.BoolVar(&opts.Routes, "routes", false, "show mode/route statistics in the terminal")
	fs.StringVar(&opts.ComparePath, "compare", "", "compare with a complete saved JSON inventory")
	fs.Float64Var(&opts.ChangeKM, "change-km", 0.05, "position-change reporting threshold in km")
	fs.BoolVar(&opts.CSVRaw, "csv-raw", false, "preserve raw CSV text (disables spreadsheet formula mitigation)")
	fs.BoolVar(&showVersion, "version", false, "print version")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "vilnius_transit — Vilnius public transport observatory")
		fmt.Fprintln(stderr, "Usage: vilnius_transit [options]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return opts, false, err
	}
	if showVersion {
		return opts, true, nil
	}
	if fs.NArg() != 0 {
		return opts, false, errors.New("unexpected positional arguments")
	}
	opts.Mode = strings.ToLower(strings.TrimSpace(opts.Mode))
	opts.Route = strings.TrimSpace(opts.Route)
	opts.Vehicle = strings.TrimSpace(opts.Vehicle)
	if opts.Mode != "all" && opts.Mode != "bus" && opts.Mode != "trolleybus" {
		return opts, false, errors.New("-type must be all, bus, or trolleybus")
	}
	switch opts.Format {
	case "table", "json", "jsonl", "csv", "geojson":
	default:
		return opts, false, errors.New("-format must be table, json, jsonl, csv, or geojson")
	}
	switch opts.Order {
	case "route", "speed", "vehicle", "distance":
	default:
		return opts, false, errors.New("-sort must be route, speed, vehicle, or distance")
	}
	if opts.Limit < 0 || opts.MinSpeed < 0 || opts.MinSpeed > 500 {
		return opts, false, errors.New("invalid limit or minimum speed")
	}
	if opts.Timeout <= 0 || opts.Timeout > 5*time.Minute {
		return opts, false, errors.New("-timeout must be positive and at most 5m")
	}
	if opts.Watch && (opts.Interval < 30*time.Second || opts.Input != "" ||
		(opts.Format != "table" && opts.Format != "jsonl")) {
		return opts, false, errors.New("-watch requires live table or JSONL output and an interval >= 30s")
	}
	if opts.SummaryOnly && (opts.Format == "csv" || opts.Format == "geojson") {
		return opts, false, errors.New("-summary requires table, JSON, or JSONL output")
	}
	if err := validateDistance(opts.RadiusKM, "-radius-km", 0, 20020); err != nil {
		return opts, false, err
	}
	if err := validateDistance(opts.ChangeKM, "-change-km", 0, 20020); err != nil {
		return opts, false, err
	}
	if nearRaw != "" {
		location, err := parseLocation(nearRaw)
		if err != nil {
			return opts, false, err
		}
		opts.Near = &location
	}
	if opts.Order == "distance" && opts.Near == nil {
		return opts, false, errors.New("-sort distance requires -near latitude,longitude")
	}
	if opts.Routes && opts.Format != "table" && opts.Format != "json" && opts.Format != "jsonl" {
		return opts, false, errors.New("-routes requires table, JSON, or JSONL output")
	}
	if opts.ComparePath != "" && (opts.Format == "csv" || opts.Format == "geojson") {
		return opts, false, errors.New("-compare requires table, JSON, or JSONL output")
	}
	if opts.CSVRaw && opts.Format != "csv" {
		return opts, false, errors.New("-csv-raw requires CSV output")
	}
	return opts, false, nil
}

func collect(ctx context.Context, opts Options, client *http.Client) (ParsedFeed, error) {
	if opts.Input == "" {
		return fetchFeed(ctx, client, feedURL)
	}
	info, err := os.Stat(opts.Input)
	if err != nil {
		return ParsedFeed{}, err
	}
	if !info.Mode().IsRegular() {
		return ParsedFeed{}, errors.New("input must be a regular CSV file")
	}
	if info.Size() > maxFeedBytes {
		return ParsedFeed{}, errors.New("feed exceeds 8 MiB limit")
	}
	file, err := os.Open(opts.Input)
	if err != nil {
		return ParsedFeed{}, err
	}
	defer file.Close()
	return readBounded(file)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, showVersion, err := parseOptions(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "vilnius_transit:", terminalText(err.Error()))
		return 2
	}
	if showVersion {
		fmt.Fprintln(stdout, "vilnius_transit", version)
		return 0
	}

	var previous *Inventory
	if opts.ComparePath != "" {
		inventory, err := readInventory(opts.ComparePath)
		if err != nil {
			fmt.Fprintln(stderr, "comparison:", terminalText(err.Error()))
			return 1
		}
		previous = &inventory
	}

	client := newHTTPClient(opts.Timeout)
	defer client.CloseIdleConnections()
	consecutiveFailures := 0

	for {
		if ctx.Err() != nil {
			return 0
		}
		delay := opts.Interval
		feed, err := collect(ctx, opts, client)
		if ctx.Err() != nil {
			return 0
		}
		if err != nil {
			fmt.Fprintln(stderr, "vilnius_transit:", terminalText(err.Error()))
			if !opts.Watch || permanentHTTPError(err) {
				return 1
			}
			consecutiveFailures++
			delay = retryDelay(opts.Interval, consecutiveFailures, err)
			fmt.Fprintf(stderr, "retry in %s\n", delay)
		} else {
			consecutiveFailures = 0
			now := time.Now().UTC()
			snapshot := makeSnapshot(feed, opts, now)
			current := Inventory{
				ReadAt: now, Vehicles: feed.Vehicles,
				Rejected: feed.Rejected, Duplicates: feed.Duplicates,
			}
			if previous != nil {
				comparison := compareInventories(*previous, current, opts.ChangeKM)
				snapshot.Comparison = &comparison
			}
			// A failure never replaces the previous successful inventory.
			previous = &current

			for _, warning := range snapshot.Warnings {
				fmt.Fprintln(stderr, "warning:", terminalText(warning))
			}
			if err := writeSnapshot(stdout, snapshot, opts.Format); err != nil {
				fmt.Fprintln(stderr, "output:", terminalText(err.Error()))
				return 1
			}
		}
		if !opts.Watch {
			return 0
		}

		// Delay after a completed attempt to avoid catch-up bursts.
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0
		case <-timer.C:
		}
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
