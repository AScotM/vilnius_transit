# Changelog

## 2.0.0 — 2026-12-24

### Added
- Radius filtering and great-circle distance sorting.
- Fleet speed distribution and descriptive statistics, signed schedule deviation
  statistics, per-mode/route intelligence.
- Complete-inventory comparisons with position, route and reported speed
  changes, new/missing reports, capped details and quality counters.
- Offline comparison fixture and JSONL output.
- Automatic previous-inventory comparison in watch mode.
- HTTP Retry-After handling, bounded backoff and permanent HTTP error detection.
- 22 new regression tests, for 32 in total.

### Changed
- CSV exports mitigate common formula prefixes by default; raw text requires
  `-csv-raw`. A trailing distance column is appended to the CSV schema.
- HTTP client reused across watch polls; comparison imports and raw captures
  must be bounded regular files.
- Typed vehicle identity keys, case-insensitive route-group counts,
  separate route and fleet analytics before display limits.
- Terminal report expanded with opt-in route analytics and comparison tables.
- Retained JSON snapshot fields, original command modes, Go 1.27 and GPLv3-or-later.
