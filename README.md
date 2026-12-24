# vilnius_transit

**Vilnius Public Transport Observatory — v2.0.0**

A standalone, terminal-oriented Go application for exploring the publicly
published GPS feed of Vilnius buses and trolleybuses. It provides geographic
filters, route-level statistics, inventory comparisons and portable data
exports without third-party Go modules, an API key, browser or database.

Designed for Fedora, Fedora Rawhide and other Linux distributions.

## Features

- Bus and trolleybus inventory plus unknown-mode records from the JUDU full GPS CSV feed.
- Filtering by transport type, route, fleet ID, reported speed and coordinate radius.
- Great-circle distance calculation and nearest-first sorting.
- Route intelligence: vehicle counts, moving/stationary counts, known/missing speed,
  minimum, maximum, mean and median speed and signed schedule deviation.
- Fleet speed distribution and data-quality diagnostics.
- Comparison of complete accepted inventories, including position, speed and route
  changes; newly reported and no-longer-reported fleet identifiers.
- Repeat monitoring with automatic comparison between successful polls.
- JSON, JSONL, CSV and GeoJSON export (longitude, latitude).
- Spreadsheet formula-prefix mitigation for CSV text, with an explicit raw option.
- Bounded acquisition, HTTP timeout, controlled HTTPS redirects, retry backoff and
  signal-aware cancellation.
- Offline analysis and two synthetic GPS fixtures.
- Standard-library-only implementation, GPLv3-or-later licensing.

## Build

Target **Go 1.27**. No external dependencies.

```bash
go version
go build -trimpath -o vilnius_transit .
./vilnius_transit -version
./vilnius_transit -help
```

On Fedora, use the distribution Go package or your configured Go 1.27 toolchain.

```bash
sudo dnf install golang
make build
```

## Quick start

```bash
./vilnius_transit
./vilnius_transit -summary
./vilnius_transit -type bus -route 1G
./vilnius_transit -type trolleybus -route 4
./vilnius_transit -vehicle 9001
./vilnius_transit -moving -sort speed -limit 15
```

Run directly without building a persistent executable:

```bash
go run . -type trolleybus -route 4
```

## Route intelligence

```bash
# Route groups instead of individual vehicle rows
./vilnius_transit -routes -summary

# Route analytics plus matching vehicle rows
./vilnius_transit -routes -type bus -limit 20
```

Each route group combines records by mode and case-insensitive route label.
An empty route label appears as unassigned in the table; it is not included in
the distinct nonempty route count. The route and fleet summaries always cover
the entire filtered selection, **before** the row limit. JSON and JSONL include
route summaries automatically. The terminal route table is opt-in.

Speed and signed schedule deviation statistics contain known count, missing count,
minimum, maximum, mean and median. A reported speed of zero is stationary;
missing speed remains unknown. Schedule deviation is displayed in seconds with
the provider's sign preserved; it is not relabeled as early or late.

Speed distribution uses known values in bins 0, 1–19, 20–39, 40–59 and 60+
km/h, plus an unknown count.

## Geographic filtering

Supply your own decimal-degree center and radius. The coordinates below are
illustrative and correspond to the synthetic test fixture, not a location lookup.

```bash
./vilnius_transit -near 54.690000,25.280000 -radius-km 2 -sort distance -limit 15
```

Combine spatial and route filters:

```bash
./vilnius_transit -near 54.690000,25.280000 -radius-km 1 \
    -type bus -route 1G -sort distance
```

Radius defaults to 1 km when a center is supplied; it has no effect without
`-near`. Distances use the haversine great-circle approximation over decimal
WGS84 coordinates. They are **not road distances, arrival predictions or travel
times**. The coordinates supplied are not sent as query parameters to the provider.
The center is included in JSON/GeoJSON proximity metadata, so review exports
before sharing if you used a private location.

## Inventory comparisons

Save a full JSON snapshot without filtering, limiting rows or enabling summary
mode, then compare any later feed with it:

```bash
./vilnius_transit -format json > first.json
./vilnius_transit -compare first.json -routes -summary
```

The comparison always uses **complete accepted inventories**, independent of
current terminal filters or limits. The comparison reader validates full inventory
counts, source URL, read timestamp, coordinate ranges, uniqueness and speed ranges;
it accepts complete JSON snapshots from v1.0.0 and v2.0.0. Partial or summary-only
snapshots with omitted vehicles are rejected.

The comparison contains:

- Read time of both inventories, not GPS observation time.
- Shared, newly reported and not currently reported vehicle keys.
- Separately counted position, route and reported speed changes.
- Rejected and duplicate record counts for both samples.
- Up to 25 changed vehicle details, ordered by largest geographic displacement.

A position change is counted at a minimum reported displacement of 0.05 km
(50 metres) by default; configure this with `-change-km`. Route labels are
compared case-insensitively. A speed becoming known or unknown is counted as a
reported speed change, but a numerical delta is provided only if both speeds are
known.

Missing vehicles indicate only that no accepted report was present in the
current feed. A vehicle may be omitted, rejected, offline, out of service or
otherwise unavailable. Position deltas are not actual vehicle travel distances;
successive read times do not establish GPS freshness or a reliable speed.

### Offline comparison without network access

```bash
./vilnius_transit -input testdata/sample.csv -format json > first.json
./vilnius_transit -input testdata/sample-next.csv -compare first.json -routes
```

These files contain three synthetic vehicles each. The second fixture changes a
bus position and speed and replaces one fleet identifier. They are not actual
recorded transit snapshots.

## Repeated monitoring

```bash
./vilnius_transit -watch -interval 60s -summary -routes
./vilnius_transit -watch -interval 60s -format jsonl > observations.jsonl
```

Watch mode polls after each completed attempt (minimum 30 seconds). From the
second successful acquisition onward, it includes a comparison against the last
successful complete accepted inventory. An optional `-compare` establishes an
initial baseline rather than waiting for the second acquisition.

Failures are written to stderr. On transient errors the interval increases
exponentially from the configured normal interval up to five minutes (or the
normal interval if longer), and resets on success. A valid HTTP Retry-After
value can increase the delay, bounded to 24 hours. Non-retryable HTTP client
errors terminate monitoring; HTTP 408 and 429 are retryable. Watch mode does not
publish cached values as a fresh sample. Ctrl+C or SIGTERM cancels monitoring.

Avoid concurrent live polls from many machines sharing one public IP. Collect
once and distribute the snapshot internally if appropriate.

## Exports

```bash
./vilnius_transit -format json > vehicles.json
./vilnius_transit -format jsonl > vehicles.jsonl
./vilnius_transit -format csv > vehicles.csv
./vilnius_transit -format geojson > vehicles.geojson
```

- **JSON**: indented snapshot, quality counters, fleet and route summaries,
  optional comparison, and selected vehicle records.
- **JSONL**: one compact JSON object per successful sample, suitable for append-only
  logs and streaming ingestion. Each line is a separate document.
- **CSV**: selected vehicle records. A new trailing `distance_km` column is
  populated with the proximity filter; otherwise empty. For aggregate data use JSON.
- **GeoJSON**: Point features for each selected vehicle, [longitude, latitude],
  suitable for import into geographic analysis tools.

CSV protects common spreadsheet formula prefixes in untrusted text by adding a
leading apostrophe, including after leading whitespace. This is a mitigation,
not a guarantee for every spreadsheet/import configuration. Import identifiers
and text columns as text to preserve leading zeroes, and do not enable formulas
when importing untrusted data. Prefer JSON for exact strings; `-csv-raw` opts
out of this mitigation for machine-only pipelines.

```bash
./vilnius_transit -format csv -csv-raw > raw-vehicles.csv
```

Compared with v1.0.0, JSON and GeoJSON gain additional optional fields, CSV gains
the trailing distance column, and CSV text mitigation is enabled by default.
The existing vehicle field names and JSON coordinates are preserved.

## Command options

| Option | Default | Description |
|---|---|---|
| `-type` | `all` | `all`, `bus`, `trolleybus` |
| `-route` | none | Case-insensitive exact route label |
| `-vehicle` | none | Exact vehicle identifier |
| `-moving` | false | Require known speed greater than zero |
| `-min-speed` | 0 | Positive minimum reported speed in km/h |
| `-near` | none | Latitude,longitude in decimal degrees |
| `-radius-km` | 1 | Proximity radius, 0 to 20,020 km |
| `-format` | table | table, json, jsonl, csv, geojson |
| `-sort` | route | route (lexical), speed (descending), vehicle, distance (ascending; requires near) |
| `-limit` | 0 | Maximum vehicle rows, zero means all |
| `-summary` | false | Suppress vehicle rows, table/JSON/JSONL only |
| `-routes` | false | Route intelligence table; JSON/JSONL always include summaries |
| `-compare` | none | Complete previous JSON inventory, table/JSON/JSONL only |
| `-change-km` | 0.05 | Minimum reported position displacement (0 counts all nonzero deltas) |
| `-watch` | false | Repeated live table or JSONL output |
| `-interval` | 60s | Watch interval, minimum 30s |
| `-timeout` | 15s | HTTP timeout, maximum 5m |
| `-input` | none | Parse saved raw GPS CSV file rather than fetch |
| `-csv-raw` | false | Disable CSV formula prefix mitigation |
| `-version` | false | Version information |

## Data source and interpretation

Data provider: **JUDU / SĮ Susisiekimo paslaugos**.

- Open data and provider conditions: https://judu.lt/atviri-duomenys/
- GPS feed: https://stops.lt/vilnius/gps_full.txt
- Municipal documentation: https://github.com/vilnius/transportas

The application code is GPLv3-or-later. Transport data remains subject to the
source provider's terms; review those before redistributing snapshots or
publishing a service. Preserve attribution. No real feed is bundled.

The parser follows the existing full GPS CSV schema: transport mode, route,
vehicle ID, longitude, latitude, speed, bearing, schedule deviation and optional
trip metadata. Integer microdegrees are translated to decimal degrees. Optional
missing values appear as `-` in the terminal, null in JSON, and empty fields
in CSV. Raw measurement and interval values are retained without converting
them into absolute timestamps or claiming a documented clock reference.

The UTC read time indicates when the application collected or loaded the file,
not when each vehicle was observed. A vehicle key uses mode and provider fleet
ID; duplicate keys keep the first valid record rather than claiming which
duplicate is newer. Unknown modes appear in the overall inventory.

Malformed records are counted and skipped. Broken CSV syntax, missing essential
headers, an oversized response, or a nonempty feed with no valid records cause
an explicit error. An empty but valid header-only feed is accepted. Unexpected
schema changes may require updating the parser.

Raw feed input is capped at 8 MiB, comparison JSON at 32 MiB. Offline inputs must
be regular files. Resource caps are input bounds, not a strict process RSS limit.
The tool is experimental observability software, not an authoritative journey
planner, service-status feed or safety-critical navigation system.

## Development and tests

```bash
make fmt
go test -v ./...
go test -race ./...
go vet ./...
```

The regression suite covers CSV parsing, malformed data, duplicate identities,
missing values, geographic filters, route grouping, inventory comparison,
JSONL, CSV mitigation, HTTP status and retry handling, CLI validation and signal
context cancellation. It uses synthetic fixtures and local mock HTTP servers,
not the external feed.

## Source layout

```text
vilnius_transit/
├── main.go              CLI, filtering, sorting, snapshot and watch loop
├── feed.go              HTTP client, vehicle model and CSV parser
├── analytics.go         Haversine distance, fleet and route statistics
├── comparison.go        Complete-inventory comparison and validation
├── retry.go             HTTP error and retry policy
├── output.go            Terminal, JSON, JSONL, CSV and GeoJSON renderers
├── main_test.go         Original regression suite
├── analytics_test.go    Additional regression and integration tests
├── testdata/
│   ├── sample.csv       Synthetic first inventory
│   └── sample-next.csv  Synthetic subsequent inventory
├── go.mod
├── Makefile
├── .gitignore
├── CHANGELOG.md
├── README.md
└── LICENSE
```

## Exit codes

- 0: success or user interruption during monitoring.
- 1: collection, comparison or output failure.
- 2: invalid arguments.

## License

GNU General Public License, version 3 or (at your option) any later version.
