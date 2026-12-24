// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCoordinatesValidation(t *testing.T) {
	location, err := parseLocation("54.69, 25.28")
	if err != nil || location.Latitude != 54.69 || location.Longitude != 25.28 {
		t.Fatalf("unexpected location: %+v %v", location, err)
	}

	for _, bad := range []string{"54.69", "91,25", "54,-181", "NaN,25", "54,Inf", "x,25", "0,0,1"} {
		if _, err := parseLocation(bad); err == nil {
			t.Errorf("accepted invalid location %q", bad)
		}
	}
}

func TestHaversine(t *testing.T) {
	origin := Location{Latitude: 0, Longitude: 0}
	if distanceKM(origin, origin) != 0 {
		t.Fatal("identical coordinates should have zero distance")
	}
	east := Location{Latitude: 0, Longitude: 1}
	if got := distanceKM(origin, east); math.Abs(got-111.195) > 0.01 {
		t.Fatalf("unexpected distance: %f", got)
	}
	west := Location{Latitude: 0, Longitude: 179.9}
	across := Location{Latitude: 0, Longitude: -179.9}
	if got := distanceKM(west, across); math.Abs(got-22.239) > 0.01 {
		t.Fatalf("antimeridian distance: %f", got)
	}
}

func TestProximityFilterAndSort(t *testing.T) {
	feed := sampleFeed(t)
	near := Location{Latitude: 54.69, Longitude: 25.28}
	opts := Options{Mode: "all", Near: &near, RadiusKM: 2, Order: "distance"}
	snapshot := makeSnapshot(feed, opts, time.Now())
	if snapshot.MatchedVehicles != 3 || snapshot.Proximity == nil {
		t.Fatalf("unexpected proximity results: %+v", snapshot)
	}
	first := snapshot.Vehicles[0]
	if first.VehicleID != "9001" || first.DistanceKM == nil || *first.DistanceKM != 0 {
		t.Fatalf("expected exact location first: %+v", first)
	}
	for i := 1; i < len(snapshot.Vehicles); i++ {
		if *snapshot.Vehicles[i].DistanceKM < *snapshot.Vehicles[i-1].DistanceKM {
			t.Fatal("distance ordering is not ascending")
		}
	}
	if feed.Vehicles[0].DistanceKM != nil {
		t.Fatal("proximity mutated complete feed")
	}
	opts.RadiusKM = 0.1
	snapshot = makeSnapshot(feed, opts, time.Now())
	if snapshot.MatchedVehicles != 1 {
		t.Fatalf("expected one vehicle, got %d", snapshot.MatchedVehicles)
	}
}

func TestNumericStats(t *testing.T) {
	result := numericStats([]int{120, -20}, 1)
	if result.Known != 2 || result.Missing != 1 ||
		*result.Minimum != -20 || *result.Maximum != 120 ||
		*result.Mean != 50 || *result.Median != 50 {
		t.Fatalf("incorrect numeric stats: %+v", result)
	}
	empty := numericStats(nil, 3)
	if empty.Mean != nil || empty.Median != nil || empty.Missing != 3 {
		t.Fatal("missing values should not become zero")
	}
}

func TestRouteAnalyticsBeforeLimit(t *testing.T) {
	feed := sampleFeed(t)
	snap := makeSnapshot(feed, Options{Mode: "all", Limit: 1}, time.Now())

	if len(snap.RouteSummaries) != 2 || snap.ReturnedVehicles != 1 {
		t.Fatalf("incorrect route groups: %+v", snap.RouteSummaries)
	}
	bus := snap.RouteSummaries[0]
	if bus.Mode != "bus" || bus.Route != "1G" ||
		bus.Vehicles != 2 || bus.Moving != 1 || bus.UnknownSpeed != 1 ||
		*bus.SpeedKPH.Median != 32 {
		t.Fatalf("wrong bus stats: %+v", bus)
	}

	bins := snap.Summary.SpeedDistribution
	if bins.Stationary != 1 || bins.From20To39 != 1 || bins.Unknown != 1 {
		t.Fatalf("wrong speed bins: %+v", bins)
	}
	if snap.Summary.DeviationSeconds.Known != 2 || *snap.Summary.DeviationSeconds.Median != 50 {
		t.Fatalf("wrong deviation stats: %+v", snap.Summary.DeviationSeconds)
	}
}

func TestRouteGroupingCaseAndMode(t *testing.T) {
	feed := sampleFeed(t)
	feed.Vehicles[2].Route = "1g"
	feed.Vehicles[1].Route = "1G"
	snapshot := makeSnapshot(feed, Options{Mode: "all"}, time.Now())
	if snapshot.Summary.Routes != 2 || len(snapshot.RouteSummaries) != 2 {
		t.Fatal("case-equivalent labels should be grouped, but different modes separate")
	}
}

func intPointer(value int) *int { return &value }

func TestInventoryComparison(t *testing.T) {
	feed := sampleFeed(t)
	before := Inventory{ReadAt: time.Unix(100, 0), Vehicles: feed.Vehicles}
	changed := feed.Vehicles[0]
	changed.Latitude += 0.01
	changed.Route = "2G"
	changed.SpeedKPH = intPointer(12)
	unchanged := feed.Vehicles[1]
	newVehicle := feed.Vehicles[2]
	newVehicle.VehicleID = "9010"

	after := Inventory{ReadAt: time.Unix(160, 0), Vehicles: []Vehicle{changed, unchanged, newVehicle}, Rejected: 1}
	result := compareInventories(before, after, 0.05)
	if result.SharedVehicles != 2 || result.NewlyReported != 1 ||
		result.NotReportedNow != 1 || result.ChangedVehicles != 1 ||
		result.PositionChanged != 1 || result.RouteChanged != 1 || result.SpeedChanged != 1 ||
		result.CurrentRejected != 1 {
		t.Fatalf("unexpected comparison: %+v", result)
	}
	change := result.Changes[0]
	if change.VehicleID != "9001" || change.SpeedDeltaKPH == nil ||
		*change.SpeedDeltaKPH != -20 || change.PositionDeltaKM < 1 {
		t.Fatalf("unexpected change: %+v", change)
	}
}

func TestPositionThresholdAndMissingSpeed(t *testing.T) {
	vehicle := sampleFeed(t).Vehicles[0]
	modified := vehicle
	modified.Latitude += 0.00001
	modified.SpeedKPH = nil
	result := compareInventories(
		Inventory{Vehicles: []Vehicle{vehicle}},
		Inventory{Vehicles: []Vehicle{modified}}, 0.05)
	if result.PositionChanged != 0 || result.SpeedChanged != 1 ||
		result.ChangedVehicles != 1 || result.Changes[0].SpeedDeltaKPH != nil {
		t.Fatalf("unexpected threshold/missing-value behavior: %+v", result)
	}
}

func TestComparisonDetailsCap(t *testing.T) {
	before := Inventory{}
	after := Inventory{}
	for i := 0; i < maxChangeDetails+10; i++ {
		vehicle := Vehicle{Mode: "bus", VehicleID: strconv.Itoa(i), Latitude: 54.69, Longitude: 25.28, Route: "1"}
		before.Vehicles = append(before.Vehicles, vehicle)
		vehicle.Route = "2"
		after.Vehicles = append(after.Vehicles, vehicle)
	}
	result := compareInventories(before, after, 0.05)
	if result.ChangedVehicles != maxChangeDetails+10 || !result.DetailsTruncated ||
		len(result.Changes) != maxChangeDetails {
		t.Fatalf("incorrect comparison cap: %+v", result)
	}
}

func writeTestSnapshot(t *testing.T, snapshot Snapshot) string {
	t.Helper()
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadInventoryCompatibility(t *testing.T) {
	snapshot := makeSnapshot(sampleFeed(t), Options{Mode: "all"}, time.Now())
	for _, revision := range []string{"1.0.0", "2.0.0"} {
		snapshot.Version = revision
		path := writeTestSnapshot(t, snapshot)
		result, err := readInventory(path)
		if err != nil || len(result.Vehicles) != 3 {
			t.Fatalf("load %s: %+v %v", revision, result, err)
		}
	}
}

func TestRejectPartialInventory(t *testing.T) {
	feed := sampleFeed(t)
	snapshot := makeSnapshot(feed, Options{Mode: "all", Limit: 1}, time.Now())
	if _, err := readInventory(writeTestSnapshot(t, snapshot)); err == nil {
		t.Fatal("partial snapshot accepted")
	}
	snapshot = makeSnapshot(feed, Options{Mode: "bus"}, time.Now())
	if _, err := readInventory(writeTestSnapshot(t, snapshot)); err == nil {
		t.Fatal("filtered snapshot accepted")
	}
}

func TestRejectDuplicateSnapshotVehicles(t *testing.T) {
	snapshot := makeSnapshot(sampleFeed(t), Options{Mode: "all"}, time.Now())
	snapshot.Vehicles[1] = snapshot.Vehicles[0]
	if _, err := readInventory(writeTestSnapshot(t, snapshot)); err == nil {
		t.Fatal("duplicate snapshot vehicle accepted")
	}
}

func TestCLIComparisonIndependentOfDisplay(t *testing.T) {
	snapshot := makeSnapshot(sampleFeed(t), Options{Mode: "all"}, time.Now())
	previous := writeTestSnapshot(t, snapshot)
	var stdout, stderr bytes.Buffer
	status := run(context.Background(), []string{
		"-input", "testdata/sample.csv", "-compare", previous,
		"-type", "bus", "-limit", "1", "-format", "json",
	}, &stdout, &stderr)
	if status != 0 {
		t.Fatalf("comparison failed: %s", stderr.String())
	}
	var result Snapshot
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.ReturnedVehicles != 1 || result.Comparison == nil ||
		result.Comparison.SharedVehicles != 3 || result.Comparison.NotReportedNow != 0 {
		t.Fatalf("comparison incorrectly used displayed subset: %+v", result)
	}
}

func TestJSONLAndRoutes(t *testing.T) {
	var stdout, stderr bytes.Buffer
	status := run(context.Background(), []string{
		"-input", "testdata/sample.csv", "-format", "jsonl", "-summary", "-routes",
	}, &stdout, &stderr)
	if status != 0 {
		t.Fatalf("jsonl failed: %s", stderr.String())
	}
	if strings.Count(stdout.String(), "\n") != 1 {
		t.Fatal("JSONL snapshot must be exactly one line")
	}
	var snapshot Snapshot
	if err := json.Unmarshal(stdout.Bytes(), &snapshot); err != nil ||
		len(snapshot.RouteSummaries) != 2 || len(snapshot.Vehicles) != 0 {
		t.Fatalf("incorrect JSONL summary: %+v %v", snapshot, err)
	}
	stdout.Reset()
	stderr.Reset()
	status = run(context.Background(), []string{
		"-input", "testdata/sample.csv", "-routes", "-summary",
	}, &stdout, &stderr)
	if status != 0 || !strings.Contains(stdout.String(), "ROUTE INTELLIGENCE") ||
		strings.Contains(stdout.String(), "VEHICLE INVENTORY") {
		t.Fatalf("incorrect route-only dashboard: %s %s", stdout.String(), stderr.String())
	}
}

func TestCSVFormulaMitigation(t *testing.T) {
	for _, raw := range []string{"=1+1", " +1", "-1+2", "@SUM(A1)", "\tformula", "\ntext"} {
		if safe := csvText(raw, false); safe != "'"+raw {
			t.Errorf("unmitigated formula prefix %q", raw)
		}
		if exact := csvText(raw, true); exact != raw {
			t.Errorf("raw CSV altered %q", raw)
		}
	}
	if csvText("001", false) != "001" || csvText("Saulėtekis", false) != "Saulėtekis" {
		t.Fatal("ordinary labels changed")
	}
}

func TestCSVFormulaMitigationIntegration(t *testing.T) {
	feed := sampleFeed(t)
	feed.Vehicles[0].Destination = "=1+1"
	snapshot := makeSnapshot(feed, Options{Mode: "all"}, time.Now())
	for _, raw := range []bool{false, true} {
		snapshot.CSVRaw = raw
		var output bytes.Buffer
		if err := renderCSV(&output, snapshot); err != nil {
			t.Fatal(err)
		}
		rows, err := csv.NewReader(&output).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		want := "'=1+1"
		if raw {
			want = "=1+1"
		}
		if rows[1][17] != want {
			t.Fatalf("CSV raw=%v: %q, want %q", raw, rows[1][17], want)
		}
	}
}

func TestNewOptionsValidation(t *testing.T) {
	for _, args := range [][]string{
		{"-near", "NaN,25"},
		{"-sort", "distance"},
		{"-radius-km", "-1"},
		{"-change-km", "Inf"},
		{"-csv-raw"},
		{"-compare", "test.json", "-format", "csv"},
		{"-watch", "-format", "json"},
		{"-routes", "-format", "geojson"},
	} {
		if _, _, err := parseOptions(args, &bytes.Buffer{}); err == nil {
			t.Errorf("accepted invalid arguments: %v", args)
		}
	}
	_, _, err := parseOptions([]string{"-watch", "-format", "jsonl"}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	if got := parseRetryAfter("120", now); got != 2*time.Minute {
		t.Fatalf("delta retry: %s", got)
	}
	if got := parseRetryAfter(now.Add(3*time.Minute).Format(http.TimeFormat), now); got != 3*time.Minute {
		t.Fatalf("date retry: %s", got)
	}
	if got := parseRetryAfter("garbage", now); got != 0 {
		t.Fatal("invalid header accepted")
	}
	if got := parseRetryAfter("999999999", now); got != 24*time.Hour {
		t.Fatalf("retry cap: %s", got)
	}
}

func TestRetryBackoff(t *testing.T) {
	base := time.Minute
	transient := errors.New("temporary")
	if retryDelay(base, 1, transient) != base ||
		retryDelay(base, 2, transient) != 2*base ||
		retryDelay(base, 100, transient) != 5*base {
		t.Fatal("incorrect bounded exponential delay")
	}
	limited := &feedHTTPError{StatusCode: 429, RetryAfter: 10*base}
	if retryDelay(base, 2, limited) != 10*base ||
		permanentHTTPError(limited) || !permanentHTTPError(&feedHTTPError{StatusCode: 403}) {
		t.Fatal("incorrect HTTP status retry policy")
	}
}

func TestHTTPResponseRetryHeader(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "90")
		http.Error(w, "try later", http.StatusTooManyRequests)
	}))
	defer server.Close()
	_, err := fetchFeed(context.Background(), server.Client(), server.URL)
	var response *feedHTTPError
	if !errors.As(err, &response) || response.StatusCode != 429 ||
		response.RetryAfter != 90*time.Second {
		t.Fatalf("incorrect HTTP error: %v", err)
	}
}

func TestContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var stdout, stderr bytes.Buffer
	status := run(ctx, []string{"-watch"}, &stdout, &stderr)
	if status != 0 || stdout.Len() != 0 {
		t.Fatalf("cancelled run should stop before acquisition: %d %q", status, stdout.String())
	}
}

func TestOfflineComparisonFixtures(t *testing.T) {
	var stdout, stderr bytes.Buffer
	previous := makeSnapshot(sampleFeed(t), Options{Mode: "all"}, time.Now())
	path := writeTestSnapshot(t, previous)
	status := run(context.Background(), []string{
		"-input", "testdata/sample-next.csv", "-compare", path, "-format", "json",
	}, &stdout, &stderr)
	if status != 0 {
		t.Fatalf("fixture comparison failed: %s", stderr.String())
	}
	var snapshot Snapshot
	if err := json.Unmarshal(stdout.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	comparison := snapshot.Comparison
	if comparison == nil || comparison.SharedVehicles != 2 ||
		comparison.NewlyReported != 1 || comparison.NotReportedNow != 1 ||
		comparison.PositionChanged != 1 || comparison.SpeedChanged != 1 {
		t.Fatalf("unexpected fixture comparison: %+v", comparison)
	}
}
