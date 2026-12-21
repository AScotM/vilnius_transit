// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func sampleFeed(t *testing.T) ParsedFeed {
	t.Helper()
	f, err := os.Open("testdata/sample.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	feed, err := parseFeed(f)
	if err != nil {
		t.Fatal(err)
	}
	return feed
}

func TestParseRealisticSchema(t *testing.T) {
	feed := sampleFeed(t)
	if len(feed.Vehicles) != 3 || feed.Rejected != 0 {
		t.Fatalf("unexpected result: %+v", feed)
	}
	v := feed.Vehicles[0]
	if v.Mode != "bus" || v.Route != "1G" || v.Latitude != 54.69 || v.Longitude != 25.28 {
		t.Fatalf("unexpected first vehicle: %+v", v)
	}
	if v.SpeedKPH == nil || *v.SpeedKPH != 32 {
		t.Fatal("incorrect speed")
	}
	if feed.Vehicles[1].Destination != "Saulėtekis, žiedas" {
		t.Fatal("quoted destination not parsed")
	}
	if feed.Vehicles[1].IntervalBeforeRaw != nil {
		t.Fatal("sentinel should be null")
	}
	if feed.Vehicles[2].SpeedKPH != nil {
		t.Fatal("unavailable speed treated as known")
	}
}

func TestReorderedHeaderAndBadRows(t *testing.T) {
	data := "\uFEFFMasinosNumeris,Platuma,Marsrutas,Transportas,Ilguma,Greitis\n" +
		"001,54690000,4,Troleibusai,25280000,12\n" +
		"001,54690001,4,Troleibusai,25280000,13\n" +
		"002,not-a-coordinate,4,Troleibusai,25280000,12\n"
	feed, err := parseFeed(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if feed.Records != 3 || feed.Duplicates != 1 || feed.Rejected != 1 || len(feed.Vehicles) != 1 {
		t.Fatalf("bad quality counters: %+v", feed)
	}
	if feed.Vehicles[0].VehicleID != "001" {
		t.Fatal("leading zero lost")
	}
}

func TestInvalidFeeds(t *testing.T) {
	for _, data := range []string{
		"",
		"<html>not a feed</html>",
		"Transportas,Marsrutas,MasinosNumeris,Ilguma,Platuma\nAutobusai,1,1,0,0\n",
		"Transportas,Marsrutas,MasinosNumeris,Ilguma,Platuma\n\"unterminated",
	} {
		if _, err := parseFeed(strings.NewReader(data)); err == nil {
			t.Errorf("accepted invalid feed: %q", data)
		}
	}
}

func TestEmptyInventory(t *testing.T) {
	feed, err := parseFeed(strings.NewReader("Transportas,Marsrutas,MasinosNumeris,Ilguma,Platuma\n"))
	if err != nil || len(feed.Vehicles) != 0 {
		t.Fatalf("%+v %v", feed, err)
	}
}

func TestFilterAndSummary(t *testing.T) {
	feed := sampleFeed(t)
	snap := makeSnapshot(feed, Options{Mode:"bus", Route:"1g", Order:"speed", Limit:1}, time.Now())
	if snap.MatchedVehicles != 2 || snap.ReturnedVehicles != 1 || snap.Summary.UnknownSpeed != 1 {
		t.Fatalf("incorrect summary: %+v", snap)
	}
	if snap.Summary.MeanSpeedKPH == nil || *snap.Summary.MeanSpeedKPH != 32 {
		t.Fatal("mean incorrectly treats missing speed as zero")
	}
	if snap.Vehicles[0].VehicleID != "9001" {
		t.Fatal("speed sort incorrect")
	}
	snap = makeSnapshot(feed, Options{Mode:"all", Moving:true}, time.Now())
	if snap.MatchedVehicles != 1 {
		t.Fatal("moving filter incorrect")
	}
}

func TestOutputFormats(t *testing.T) {
	snap := makeSnapshot(sampleFeed(t), Options{Mode:"all"}, time.Now())
	var out bytes.Buffer
	if err := writeSnapshot(&out, snap, "json"); err != nil {
		t.Fatal(err)
	}
	var decoded Snapshot
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil || len(decoded.Vehicles) != 3 {
		t.Fatalf("invalid JSON: %v", err)
	}
	out.Reset()
	if err := writeSnapshot(&out, snap, "csv"); err != nil {
		t.Fatal(err)
	}
	records, err := csv.NewReader(&out).ReadAll()
	if err != nil || len(records) != 4 {
		t.Fatalf("invalid CSV: %v", err)
	}
	out.Reset()
	if err := writeSnapshot(&out, snap, "geojson"); err != nil {
		t.Fatal(err)
	}
	var collection FeatureCollection
	if err := json.Unmarshal(out.Bytes(), &collection); err != nil {
		t.Fatal(err)
	}
	if collection.Type != "FeatureCollection" || len(collection.Features) != 3 ||
		collection.Features[0].Geometry.Coordinates != ([2]float64{25.28, 54.69}) {
		t.Fatalf("invalid GeoJSON: %+v", collection)
	}
}

func TestHTTP(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/error" {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		if r.Header.Get("User-Agent") != "vilnius_transit/"+version {
			t.Error("unexpected User-Agent")
		}
		data, err := os.ReadFile("testdata/sample.csv")
		if err != nil {
			http.Error(w, "fixture", 500)
			return
		}
		w.Write(data)
	}))
	defer server.Close()
	feed, err := fetchFeed(context.Background(), server.Client(), server.URL)
	if err != nil || len(feed.Vehicles) != 3 {
		t.Fatalf("HTTP: %+v %v", feed, err)
	}
	if _, err := fetchFeed(context.Background(), server.Client(), server.URL+"/error"); err == nil {
		t.Fatal("HTTP failure ignored")
	}
}

func TestBoundedRead(t *testing.T) {
	if _, err := readBounded(strings.NewReader(strings.Repeat("x",maxFeedBytes+1))); err == nil {
		t.Fatal("oversized feed accepted")
	}
}

func TestCLI(t *testing.T) {
	var stdout, stderr bytes.Buffer
	status := run(context.Background(), []string{"-input","testdata/sample.csv","-summary","-format","json"}, &stdout, &stderr)
	if status != 0 {
		t.Fatalf("CLI failed: %s", stderr.String())
	}
	var snap Snapshot
	if err := json.Unmarshal(stdout.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.MatchedVehicles != 3 || len(snap.Vehicles) != 0 || snap.InputKind != "file" {
		t.Fatal("wrong summary")
	}
	if status := run(context.Background(), []string{"-watch","-interval","1s"}, &stdout, &stderr); status != 2 {
		t.Fatal("invalid polling interval accepted")
	}
}

func TestTerminalSanitization(t *testing.T) {
	if strings.ContainsAny(terminalText("x\x1b[2J\ny\t"), "\x1b\n\t") {
		t.Fatal("terminal controls not sanitized")
	}
}
