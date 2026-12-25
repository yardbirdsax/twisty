# twisty

`twisty` is a web app for finding and scoring curvy roads using OpenStreetMap data and building routes through them. It fetches road geometry from the Overpass API, scores segments based on curvature, and lets you build and export routes on an interactive map. Run it with `twisty build`; the other subcommands manage the local data services it depends on.

Heavily influenced by the amazing [Curvature](https://roadcurvature.com/) project; please go donate and support it!`

## Subcommands

- `twisty build` — run the web app: build a route on a map with live curvature scoring
- `twisty overpass` — manage a local Overpass API instance running in Docker
- `twisty valhalla` — manage a local Valhalla routing server running in Docker
- `twisty update` — refresh the local Overpass and Valhalla data for the loaded regions from Geofabrik

## Installation

### Prerequisites

- Go 1.21 or later
- macOS (the build reads the Google API key from the macOS Keychain)
- A Google API key stored in the Keychain under `twisty/build/google/api-key` (injected at link time; reserved for a future feature)

### Build and install

```bash
make install
```

This compiles `twisty` and installs it to your Go bin directory (`$GOPATH/bin` or `$GOBIN`). The Google Routes API key is injected at link time from the macOS Keychain — no runtime credentials are needed.

If `$GOPATH/bin` is already on your `PATH` (standard Go setup), the `twisty` command will be available immediately after install.

To just build a local binary without installing:

```bash
make build
# produces bin/twisty
```

## User docs

The user-facing docs published at `/docs/` on the hosted site (for example https://twisty.feiermanfamily.com/docs/) are Markdown files in `internal/routebuild/docs/`, embedded in the binary and rendered at startup. To add a page, add a file named `NN-slug.md` (NN sets the navigation order, `slug` is the URL, and the first line must be a `# ` title). Update these pages whenever a user-visible feature changes; this README, `CONTEXT.md` and `deploy/helm/README.md` are for developers and operators only.

## twisty build

Starts a local web server with an interactive map for building routes by clicking waypoints, with live curvature scoring as you place them.

```
twisty build --address <address> [flags]
```

### Required flags

| Flag | Description |
|------|-------------|
| `--address string` | Center address for the initial map view |

### Optional flags

| Flag | Default | Description |
|------|---------|-------------|
| `--port int` | `8080` | Port for the local web server |
| `--overpass-url string` | `https://overpass-api.de/api/interpreter` | Overpass API endpoint |
| `--cache-dir string` | `~/.twisty/cache/overpass/` | Overpass tile cache directory |
| `--tile-size float` | `0.1` | Tile size in degrees |
| `--fetch-delay string` | `1s` | Delay between tile fetches (e.g. `500ms`, `2s`) |
| `--nominatim-url string` | `https://nominatim.openstreetmap.org` | Nominatim geocoding API. Requests are limited to about 1/s and cached for 10 minutes |
| `--nominatim-contact string` | | Contact address added to the Nominatim User-Agent (the public instance's usage policy asks for one) |
| `--geocode-bounds string` | | Restrict address search to `minLon,minLat,maxLon,maxLat`. With `--hosted` the default is Pennsylvania |
| `--tile-url string` | OpenStreetMap | Map tile URL template with `{z}`, `{x}`, `{y}` and optionally `{s}` |
| `--tile-attribution string` | OpenStreetMap contributors | Attribution (HTML) shown on the map |
| `--v` | false | Verbose logging to stderr |

### Example

```bash
twisty build --address "Asheville, NC" --port 8080
```

Then open `http://localhost:8080` in your browser. Click the map to add waypoints; each leg is routed via Valhalla and scored for curvature. Export the finished route as GPX or KML, or open it in Google Maps (limited to 11 stops: origin, destination and 9 in between), using the buttons in the UI.

### How it works

- Clicking the map adds a waypoint. Each new waypoint triggers a Valhalla routing call for the leg between it and the previous waypoint.
- Road curvature data is fetched from Overpass on demand (cached on disk). Tiles are fetched in the background as you pan; the score updates automatically when they arrive.
- The "Refresh score" button re-requests scores for the current viewport; the server decides whether cached tiles are reused.
- Routes and waypoints are saved to `localStorage` automatically so your work survives a page refresh.
- The **Save / Load** buttons let you persist routes as `.twisty.json` files to share between sessions or machines.
- Toggle between **Way view** (segments colored by curvature tier) and **Road view** (segments colored by aggregate road score) using the button in the stats panel.

### Shared route links (hosted)

In hosted mode, signed-in users can click **Copy link** to get a `/r/<id>` link to their route. The ID is random and opaque. The same user sharing the same route again gets the same link. Opening a link goes through the normal invite-only sign-in. End-user instructions are in the docs at `/docs/share-a-route`.

Sharing is off until both `--routes-bucket` (S3 bucket holding the route bodies) and `--routes-table` (DynamoDB table of links, keyed by `id`, with an `owner-content-hash` index on `owner` and `content_hash`) are set; until then `/api/share` and `/r/<id>` answer 503. AWS credentials come from the standard AWS environment: static keys in `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY`, or web identity via `AWS_ROLE_ARN` and `AWS_WEB_IDENTITY_TOKEN_FILE`. Routes over 1 MB compressed are rejected, and each account is limited to 10 shares per minute. For the Helm values (`routes.bucket`, `routes.table`, `routes.region`, `routes.webIdentity.*`) see [deploy/helm/README.md](deploy/helm/README.md#shared-routes).

### Using with local instances

For the best experience, run local Overpass and Valhalla instances together. Overpass serves tile data as you pan the map; Valhalla handles routing when you click waypoints. Both use the same Geofabrik region paths so you only need to specify them once per service.

```bash
# Start a local Overpass instance for tile data
twisty overpass start \
  --regions north-america/us/north-carolina,north-america/us/tennessee \
  --port 8080

# Start a local Valhalla instance for routing
twisty valhalla start \
  --regions north-america/us/north-carolina,north-america/us/tennessee \
  --port 8002

# Launch the build UI pointed at both local instances
twisty build \
  --address "Asheville, NC" \
  --port 9090 \
  --overpass-url http://localhost:8080/api/interpreter \
  --valhalla-url http://localhost:8002
```

This is especially worthwhile when building routes across state or country boundaries, where the tile set is large and repeated routing calls would hit the public APIs. See [twisty overpass start](#twisty-overpass-start) and [twisty valhalla start](#twisty-valhalla-start) for details on region management.

## twisty overpass

Manages a local [Overpass API](https://github.com/wiktorn/Overpass-API) instance running in Docker. Useful for running `twisty build` against a local instance instead of the public API — helpful for large regions or high-volume queries.

The local instance is backed by OSM data downloaded from [Geofabrik](https://download.geofabrik.de/) and stored in a local data directory (default: `~/.twisty/overpass/`).

### Subcommands

| Subcommand | Description |
|-----------|-------------|
| `start` | Download data, convert it, and start the Overpass container |
| `stop` | Stop the running container |
| `status` | Print whether the container is running |
| `logs` | Stream live logs from the container |
| `clean` | Stop the container and delete all local data |
| `build` | Build the Docker image from source (arm64-compatible) |

### twisty overpass start

Downloads PBF data for the specified regions, converts each to a cached OSM XML file, streams the merged XML straight into Overpass's `update_database` in a one-shot container, and starts the serving container on the finished database. No compressed archive is built. The merge happens inside `twisty`, so `osmium` is not required on the host or in the image; only Docker is.

The import goes into `<data-dir>/db.importing` and replaces `<data-dir>/db` only when it succeeds. If either the merge or `update_database` fails, the command fails and the existing database is left untouched and not marked as imported. Re-running `start` with unchanged regions skips the import; adding regions re-imports with the full set.

```
twisty overpass start --regions <region>[,<region>...] [flags]
```

#### Required flags

| Flag | Description |
|------|-------------|
| `--regions string` | Comma-separated Geofabrik region paths (e.g. `north-america/us/new-york`) |

#### Optional flags

| Flag | Default | Description |
|------|---------|-------------|
| `--port int` | `8080` | Host port to expose the Overpass API on |
| `--data-dir string` | `~/.twisty/overpass` | Directory for downloaded PBF files and the Overpass database |
| `--flush-size int` | Overpass default | Overpass import flush size, passed to `update_database` as `--flush-size` and to the container as `OVERPASS_FLUSH_SIZE`. Lower values use less memory but make the import slower. Must be positive. |

Once the container is ready the endpoint is printed:

```
Overpass API is ready: http://localhost:8080/api/interpreter
```

Pass this URL to `twisty build` via `--overpass-url`.

#### Example

```bash
twisty overpass start \
  --regions north-america/us/north-carolina,north-america/us/tennessee \
  --port 8080

# Then run the web app against the local instance:
twisty build \
  --address "Asheville, NC" \
  --overpass-url http://localhost:8080/api/interpreter
```

#### Region management

Regions are cumulative. If you run `start` again with additional regions, twisty detects the change, re-downloads any missing PBF files, rebuilds the merged data file, and re-imports the database. Regions that were already downloaded are reused from the local cache.

### twisty overpass stop

Stops the running container (data is preserved).

```
twisty overpass stop
```

### twisty overpass status

Prints whether the Overpass container is currently running.

```
twisty overpass status
```

### twisty overpass logs

Streams live logs from the container (equivalent to `docker logs -f`).

```
twisty overpass logs [--lines <n>]
```

#### Optional flags

| Flag | Default | Description |
|------|---------|-------------|
| `--lines int` | `0` | Number of log lines to show (0 = stream all) |

### twisty overpass clean

Stops the container and removes the entire data directory.

```
twisty overpass clean [--data-dir <dir>]
```

### twisty overpass build

Builds the Overpass Docker image from source. Run this if the pre-built image is not available for your architecture (e.g. Apple Silicon). `start` calls this automatically when needed.

```
twisty overpass build [--src-dir <dir>]
```

#### Optional flags

| Flag | Default | Description |
|------|---------|-------------|
| `--src-dir string` | — | Source directory for the Docker build |

### Docker image

twisty uses the [`wiktorn/overpass-api`](https://github.com/wiktorn/Overpass-API) image. On arm64 hosts (Apple Silicon) the image is built locally from source because no official arm64 image is published. The build is triggered automatically by `start` if needed, or can be triggered manually with `build`.

## twisty valhalla

Manages a local [Valhalla](https://github.com/valhalla/valhalla) routing server running in Docker. Useful for running `twisty build` or `twisty random` against a local instance instead of the public API — helpful for repeated sessions, offline use, or areas where the public API is slow.

The local instance is backed by OSM data downloaded from [Geofabrik](https://download.geofabrik.de/) and stored in a local data directory (default: `~/.twisty/valhalla/`). Routing tile data is built from PBF extracts using the official Valhalla Docker image.

### Subcommands

| Subcommand | Description |
|-----------|-------------|
| `start` | Download PBF data, build routing tiles, and start the Valhalla container |
| `stop` | Stop the running container |
| `status` | Print whether the container is running |
| `logs` | Stream live logs from the container |
| `clean` | Stop the container and delete all local data |

### twisty valhalla start

Downloads PBF data for the specified regions, builds Valhalla routing tiles, and starts the container. If multiple regions are specified they are merged into a single PBF using osmium before tile-building (required to avoid corrupted output).

```
twisty valhalla start --regions <region>[,<region>...] [flags]
```

#### Required flags

| Flag | Description |
|------|-------------|
| `--regions string` | Comma-separated Geofabrik region paths (e.g. `north-america/us/tennessee`) |

#### Optional flags

| Flag | Default | Description |
|------|---------|-------------|
| `--port int` | `8002` | Host port to expose the Valhalla API on |
| `--data-dir string` | `~/.twisty/valhalla` | Directory for downloaded PBF files and built routing tiles |

Once the container is ready the endpoint is printed:

```
Valhalla routing server is ready: http://localhost:8002
```

Pass this URL to `twisty build` or `twisty random` via `--valhalla-url`.

#### Example

```bash
twisty valhalla start \
  --regions north-america/us/north-carolina,north-america/us/tennessee \
  --port 8002

# Then run the web app against the local instance:
twisty build \
  --address "Asheville, NC" \
  --valhalla-url http://localhost:8002
```

#### Region management

Regions are cumulative. If you run `start` again with additional regions, twisty detects the change, downloads any missing PBF files, rebuilds the merged data file, and re-imports tiles. Regions that were already downloaded are reused from the local cache. The region set is stamped to disk before tile-building so that a crash or OOM kill does not cause a full restart from scratch on the next invocation.

### twisty valhalla stop

Stops the running container (data is preserved).

```
twisty valhalla stop
```

### twisty valhalla status

Prints whether the Valhalla container is currently running and the endpoint URL.

```
twisty valhalla status [--port <n>]
```

#### Optional flags

| Flag | Default | Description |
|------|---------|-------------|
| `--port int` | `8002` | Port the Valhalla server is running on |

### twisty valhalla logs

Streams live logs from the container (equivalent to `docker logs -f`).

```
twisty valhalla logs [--lines <n>]
```

#### Optional flags

| Flag | Default | Description |
|------|---------|-------------|
| `--lines int` | `0` | Number of log lines to show (0 = stream all) |

### twisty valhalla clean

Stops the container and removes the entire data directory, including all downloaded PBF files and built routing tiles.

```
twisty valhalla clean [--data-dir <dir>]
```

### Docker images

`twisty valhalla` uses two Docker images:

- [`ghcr.io/valhalla/valhalla:latest`](https://github.com/valhalla/valhalla) — the Valhalla routing engine, used for both tile-building and serving.
- [`iboates/osmium`](https://hub.docker.com/r/iboates/osmium) — used to merge multiple PBF files before tile-building when more than one region is requested.

Both images are pulled automatically on first use.

## twisty update

Refreshes the local Overpass and Valhalla data from Geofabrik with minimal disruption. The old instances keep serving while the new data is built in a staging location, the swap is a short stop-and-start, and nothing live is deleted until the replacement answers its readiness probe.

```
twisty update [--only overpass|valhalla] [--force] [--dry-run] [--in-place] [--data-dir DIR] [--cache-dir DIR]
twisty update backfill-stamps [--data-dir DIR]
```

### Which regions are refreshed

`update` refreshes only the regions that are already loaded, read from each service's `.regions` file (`~/.twisty/overpass/.regions`, `~/.twisty/valhalla/.regions`). It never adds a region. To add regions, use `twisty overpass start --regions ...` or `twisty valhalla start --regions ...`; to remove them, use `clean`.

### Flags

| Flag | Effect |
|---|---|
| `--only overpass\|valhalla` | Refresh just one service. |
| `--force` | Treat every loaded region as changed, skipping the upstream comparison (for example to rebuild after a corrupt import). |
| `--dry-run` | Report what would happen and modify nothing: changed and unchanged regions, the age of the data you hold (the PBF header's `osmosis_replication_timestamp`), the disk estimate against free space, and what would be reclaimed. Takes no lock. |
| `--in-place` | Overpass only. Stop the container, wipe the database and re-import, instead of importing into a staging copy. Full downtime for the import (hours), but needs no second copy of the database. Opt-in only. |
| `--data-dir` | Base directory holding the service data: Overpass under `<dir>/overpass`, Valhalla under `<dir>/valhalla` (default `~/.twisty`). Use the same locations you gave the `start` commands via their `--data-dir`. The shared PBF directory and the lock stay under `~/.twisty/pbf`, as for `start`. Also accepted by `backfill-stamps`. |
| `--cache-dir` | Overpass tile cache directory to clear after an Overpass refresh (default `~/.twisty/cache/overpass`, as for `build --cache-dir`). The score cache is cleared from its sibling `scores` directory. |

### What it does

1. **Staleness check.** Each loaded region gets a HEAD request to Geofabrik. Its `Last-Modified` is compared with the stamp each service recorded for the version it holds (`~/.twisty/pbf/<region>-latest.osm.pbf.upstream.valhalla` and `.overpass`; a service with no stamp of its own uses the `<region>-latest.osm.pbf.upstream` written by `start` downloads). A region with no stamp counts as changed, so the failure mode is refreshing too much, never missing an update. If nothing changed and `--force` is not set, `update` exits without touching anything.
2. **Disk preflight.** The estimate is the current Overpass database size plus a 15% margin, the exact `Content-Length` of the changed downloads, and the intermediate files (the Overpass merged archive, the Valhalla merged PBF and staging tiles). With `--in-place` the database term is dropped.
3. **Reclaim, only if needed.** If the estimate does not fit in free space, derived data is deleted in this order until it does: the per-tile Overpass cache and the score cache, the old Overpass merged archive, the old Valhalla merged PBF, then the per-region conversion caches of regions that changed. The live database, live tiles and the individual region PBFs are never touched. If it still does not fit, `update` aborts before changing anything, prints the exact shortfall in bytes, and suggests `--in-place` when Overpass is among the services being refreshed. With `--in-place` a shortfall is reported as a warning and the run continues.
4. **Valhalla first, then Overpass.** The quick service finishes before the heavy one starts, so the two builds never compete for Docker. A failure in one service does not stop the other from being attempted.
5. **Valhalla.** Changed regions are downloaded, tiles are built into `tiles.staging` while the old container serves, then the container is stopped, removed and started against the new tiles. The old tiles are deleted only after `/status` answers.
6. **Overpass.** Changed regions are downloaded and re-converted (unchanged regions reuse their conversion cache), and the new database is imported by a temporary staging container on port 8081 while the live container keeps serving. Then the live container is stopped, the database directories are swapped, and the container is started against the new database. The old database is deleted only after the readiness probe passes. Overpass is always fully re-imported; there is no partial or diff-based update.
7. **Rollback.** A failed download, build, import or readiness probe discards the staging data, restores the old data and container, and reports which service and stage failed.
8. **Cache clearing.** After a successful Overpass swap, the per-tile Overpass cache (`~/.twisty/cache/overpass`) and the score cache (`~/.twisty/cache/scores`) are cleared entirely, because tiles are not tracked by region, and what was removed from which cache is printed. Caches reclaimed earlier by the disk preflight are listed there by name. A Valhalla-only update leaves them alone. Failing to delete the old data or clear the caches after the new container passed its probe is reported as a warning: the service still counts as `updated` and is stamped.
9. **Stamps.** Each service is stamped separately, after it was refreshed, with the upstream version of every region it was built from. A service that failed keeps its old stamp and is retried on the next run; a service that succeeded is not rebuilt just because the other failed or because `--only` limited the run.

The run ends with a summary listing each service as `updated`, `unchanged` or `failed`. The exit code is non-zero if any service failed.

### Lock

`update` holds a lock file (`~/.twisty/pbf/update.lock`, containing its PID) for its whole run. A second `update` fails immediately, and `overpass start`, `overpass clean`, `valhalla start` and `valhalla clean` refuse to run with a message naming the owning PID. A lock whose process is no longer alive is stale and is ignored, so a crash never locks you out.

### Existing installs: backfill the stamps

Installs that predate `update` have no stamps, so the first run would treat every region as changed. Run the one-off migration first:

```
twisty update backfill-stamps
```

It seeds each loaded region's stamp from its PBF file's modification time (always later than the upstream `Last-Modified` of that version, so it is safe) and never overwrites an existing stamp. After that, the first `update` skips regions that are already current. New downloads from `start` record their stamp automatically.

Caveat: backfill only seeds stamps that are missing, and trusts the PBF files on disk. After an interrupted `update`, newer PBFs can sit beside stamps for the old data; backfill leaves those stamps alone (so the next `update` still refreshes, the safe direction), but it cannot tell a PBF that was never built into a service from one that was. If you deleted stamps by hand after an interrupted update, run `update --force` instead of backfilling.

### Scheduling with launchd

Scheduling is not built in; `twisty update` is a manual command. To run it automatically on macOS, use `launchd`. Save this as `~/Library/LaunchAgents/com.example.twisty-update.plist`, adjusting the binary path and username:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.example.twisty-update</string>
  <key>ProgramArguments</key>
  <array>
    <string>/usr/local/bin/twisty</string>
    <string>update</string>
  </array>
  <!-- Every Sunday at 03:00 -->
  <key>StartCalendarInterval</key>
  <dict>
    <key>Weekday</key>
    <integer>0</integer>
    <key>Hour</key>
    <integer>3</integer>
    <key>Minute</key>
    <integer>0</integer>
  </dict>
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key>
    <string>/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin</string>
  </dict>
  <key>StandardOutPath</key>
  <string>/Users/you/.twisty/update.log</string>
  <key>StandardErrorPath</key>
  <string>/Users/you/.twisty/update.log</string>
</dict>
</plist>
```

Load it with `launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.example.twisty-update.plist`. The `PATH` entry matters because `update` shells out to `docker`, which launchd's minimal environment would not otherwise find. Docker must be running when the job fires. Because `update` exits early when nothing changed, running it frequently is cheap; because the preflight refuses when space is short, an unattended run cannot fill the disk.
