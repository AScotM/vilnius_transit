# vilnius_transit

**Vilnius Public Transport Observatory — v1.0.0**

A standalone, terminal-oriented Go application for exploring the publicly published real-time GPS feed of Vilnius buses and trolleybuses. Designed for Fedora and other Linux distributions, without third-party Go modules, an API key, a browser or a database.

## Features

- Live vehicle positions from the JUDU full GPS CSV feed.
- Bus and trolleybus inventory, route and vehicle filtering.
- Reported speed, heading, schedule deviation and destination.
- Summary counts, moving/stationary vehicle counts, mean and maximum reported speed.
- Sorting by route, fleet ID or descending speed; optional result limit.
- Repeating snapshots at a conservative, configurable polling interval.
- JSON, CSV and GeoJSON export (longitude, latitude).
- Offline parsing of saved raw feeds; synthetic test fixture.
- HTTP timeout, bounded response size, controlled redirects and signal-aware cancellation.
- CSV header-based parsing, invalid-record diagnostics and duplicate counting.

## Build

Target: **Go 1.27**. No external dependencies.

```bash
go version
go build -trimpath -o vilnius_transit .
./vilnius_transit -help
./vilnius_transit
```

Or run directly:

```bash
go run . -type trolleybus -route 4
```

## Usage

```bash
# Summary of all reported vehicles
./vilnius_transit -summary

# Buses on a particular route
./vilnius_transit -type bus -route 1G

# Trolleybuses on route 4
./vilnius_transit -type trolleybus -route 4

# Fleet identifier (exact text, including any leading zero)
./vilnius_transit -vehicle 9001

# Fastest 15 moving vehicles
./vilnius_transit -moving -sort speed -limit 15

# Repeat live observations once per minute
./vilnius_transit -watch -interval 60s -summary

# Machine-readable snapshot
./vilnius_transit -format json > vehicles.json

# CSV export (import string columns as text in spreadsheet tools)
./vilnius_transit -format csv > vehicles.csv

# Geographic export, suitable for QGIS
./vilnius_transit -format geojson > vehicles.geojson

# Parse the included synthetic data without making a network request
./vilnius_transit -input testdata/sample.csv
```

| Option | Default | Description |
|---|---|---|
| `-type` | `all` | `all`, `bus`, `trolleybus` |
| `-route` | none | Case-insensitive exact route label |
| `-vehicle` | none | Exact vehicle identifier |
| `-moving` | false | Require known speed greater than zero |
| `-min-speed` | 0 | Positive minimum speed in km/h |
| `-format` | `table` | `table`, `json`, `csv`, `geojson` |
| `-sort` | `route` | Lexical route, descending speed, or vehicle ID |
| `-limit` | 0 | Maximum rows; zero means unlimited |
| `-summary` | false | Suppress vehicle rows, table/JSON only |
| `-watch` | false | Repeated live table snapshots |
| `-interval` | 60s | Watch interval, minimum 30s |
| `-timeout` | 15s | HTTP timeout, maximum 5m |
| `-input` | none | Read raw GPS CSV file instead of fetching |
| `-version` | false | Version information |

The polling delay begins after each completed request. Watch mode retries after transient failures and stops on Ctrl+C; it does not display stale cached values as live results. JSON output contains snapshot metadata and quality counts; CSV contains only vehicle records with source and read-time fields. Use JSON for processing aggregate counts.

## Data source and interpretation

Data provider: **JUDU / SĮ Susisiekimo paslaugos**.

- Open data and provider conditions: https://judu.lt/atviri-duomenys/
- GPS feed: https://stops.lt/vilnius/gps_full.txt
- Municipal documentation: https://github.com/vilnius/transportas

The application code is GPLv3-or-later. The transport data remains subject to the source provider's terms; review those before redistributing snapshots or publishing a service. Preserve attribution. No real feed is bundled with the project; the test fixture is synthetic.

Current GPS schema includes transport mode, route, vehicle ID, longitude, latitude, speed, bearing, schedule deviation and optional trip metadata. Coordinates are translated from integer microdegrees to decimal degrees. GeoJSON uses longitude first.

A speed of zero is a reported stationary observation, not a missing value. Optional missing values appear as `-` in the terminal, null in JSON, and empty fields in CSV. The raw measurement marker and intervals are retained without converting them into absolute timestamps or claiming a documented clock reference. The signed schedule deviation is displayed as supplied; its sign is not relabeled as early or late. The UTC read time indicates when the application collected or loaded the file, not when each vehicle was observed.

The summary describes only the vehicles matching the filters, before the output limit. The mean is over known speeds, including zero. A vehicle is identified by its mode and provider fleet ID; repeated keys keep the first valid feed record rather than claiming which duplicate is newer. Unknown transport modes appear in the overall inventory.

Malformed individual records are counted and skipped; malformed CSV syntax, missing essential headers, an oversized response or a nonempty feed with no valid records cause an explicit error. An empty but valid header-only feed is accepted. Reported speed, heading and other optional numbers are validated conservatively. Unexpected format changes may require updating the parser.

This is an experimental monitoring utility, not a journey planner or an authoritative service-status feed. It does not derive arrival predictions or assert that positions are current. Do not rely on the feed for safety-critical decisions. If many machines share one public IP, avoid running concurrent polling sessions; collect once and share the snapshot internally.

## Tests

```bash
gofmt -w *.go
go test -v ./...
go test -race ./...
go vet ./...
```

Tests cover schema changes, coordinate scaling, missing values, malformed records, duplicate detection, filters, summaries, export formats, terminal sanitization and mock HTTP responses. The tests use no external service.

## Source layout

```text
vilnius_transit/
├── main.go         CLI, filtering, sorting and watch loop
├── feed.go         HTTP client, data model and CSV parser
├── output.go       Table, JSON, CSV and GeoJSON renderers
├── main_test.go    Offline unit and HTTP tests
├── testdata/
│   └── sample.csv  Synthetic vehicle positions
├── go.mod
├── Makefile
├── .gitignore
├── README.md
└── LICENSE
```

## Exit codes

- 0: success or user interruption during monitoring.
- 1: collection or output failure.
- 2: invalid arguments.

## License

GNU General Public License, version 3 or (at your option) any later version.
