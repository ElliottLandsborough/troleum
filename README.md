# Troleum

[![codecov](https://codecov.io/gh/ElliottLandsborough/troleum/graph/badge.svg?token=47IRCCVJQ0)](https://codecov.io/gh/ElliottLandsborough/troleum)
[![codacy](https://app.codacy.com/project/badge/Grade/5d5601b2c81243a5bb4e579b5341379f)](https://app.codacy.com/gh/ElliottLandsborough/troleum/dashboard?utm_source=gh&utm_medium=referral&utm_content=&utm_campaign=Badge_grade)
[![Maintainability](https://qlty.sh/gh/ElliottLandsborough/projects/troleum/maintainability.svg)](https://qlty.sh/gh/ElliottLandsborough/projects/troleum)

Troleum is a UK fuel price comparison website: a map of petrol stations with their current prices, sorted by distance or by the price of the fuel you choose.

Live site: https://troleum.org

[Buy me a coffee](https://buymeacoffee.com/elliottlan)

## What It Does

- Shows the stations in the current map view, with their prices, address, phone number and a link to directions
- Sorts by distance, or by the price of a chosen fuel, colouring the pins from cheapest to dearest (with a colour key)
- Shows how long ago each price was updated; prices over 30 days old are flagged and are not ranked against up-to-date ones
- Shows whether each station is open now (in UK time), its weekly opening hours, facilities, and whether it is motorway services or a supermarket
- Hides stations the data marks as closed, and can hide motorway services
- Shows the driving route and distance to a station

## How It Works

The data comes from the UK government [Fuel Finder](https://www.gov.uk/government/collections/fuel-finder) API, which returns stations and prices in pages and allows 100 requests a minute, one at a time.

- Two background workers page through the **prices** feed (again 5 minutes after each pass) and the **stations** feed (every 3 hours). Together with a retry worker for failed pages, they make at most one request every 3 seconds, and back off when the API keeps failing.
- Fetched pages are held in memory. Once an hour the station and price stores are rebuilt from them, which also drops stations that are no longer in the feed.
- Station coordinates are checked against a UK outline (`app/uk_land_osm.json`). Coordinates with the latitude and longitude swapped, or a sign flipped, are corrected; stations still outside the UK are dropped.
- The browser asks `/api/stations` for the stations in the visible map area. The server returns at most 100, spread across the view and preferring the cheapest up-to-date price for the selected fuel.
- Page files: with `PAGE_FILES_ENABLED` on, fetched pages are also saved to `json/` and loaded at startup, so a restart has data before the first fetch. Production does this too, in `~/troleum/json` on the host.

## Stack

- Go backend, standard library only
- Static HTML, CSS and JavaScript frontend, with Google Maps
- Docker locally; in production a rootless Podman container behind Cloudflare

## Local Development

### Prerequisites

- Go 1.27
- Docker (to run the app in a container, and to build images)
- Node 22 or later (only for the frontend tests)
- Python 3 (only for `make run-local-data`)
- A `.env` file: copy `.env.example` and fill it in

### Environment Variables

| Variable | Required | Meaning |
|---|---|---|
| `OAUTH_CLIENT_ID` | yes | Fuel Finder API client ID |
| `OAUTH_CLIENT_SECRET` | yes | Fuel Finder API client secret |
| `GOVAPI_ENABLED` | yes | `1` to fetch from the API; `0` to serve only pages already saved in `json/` (the OAuth variables must still be set, but can be placeholders) |
| `PAGE_FILES_ENABLED` | no, default `1` | `0` keeps fetched pages in memory only, without saving them to `json/` or loading them at startup |

Boolean values accept `1`/`0`, `true`/`false`, `yes`/`no` or `on`/`off`.

### Run Locally

In Docker, the way production runs it (read-only, with the production memory limit), at http://localhost:8080:

```bash
make run
make logs    # follow the logs
make stop
```

`make run` mounts `json/` so page files survive restarts. `make restart` rebuilds and runs again, and `make clean` also removes the local image.

#### Browsing saved data without the API

To try the site without calling the Fuel Finder API, run it on the pages already saved in `json/`:

```bash
make run-local-data
```

This updates all the prices in `json/` to recent times, then runs the app on just those saved pages, with fetching turned off whatever `.env` says. Saved prices are usually weeks or months old, which would make every price show as out of date (grey pins, "8 months ago"). The script moves every price timestamp forward by the same amount, so the newest price reads "just now" and the others keep their ages relative to it. Nothing else in the files changes.

- The first run copies the real data to `json.original/`. To go back, delete `json/` and rename `json.original/` to `json/`.
- Run it again whenever the prices start going grey.
- It needs some saved pages to start from. To get them, run `make run` once with `GOVAPI_ENABLED=1` (page files are on by default) until the logs show both feeds have completed a cycle (about two minutes), then set it back to `0`.

#### Running without Docker

Or run the Go binary directly, from the repository root (it reads `static/`, `assets/` and `json/` relative to the working directory):

```bash
source load_env.sh
go run ./app
```

Run this way, `index.html` is not stamped with an asset version, so the browser caches `main.js` and `main.css` for a year. Use a hard reload after changing them.

## Testing

```bash
make test       # Go tests: go test ./app -count=1 -race
make test-js    # frontend tests: node --test 'tests/frontend/*.test.mjs'
```

The frontend tests cover the logic in `static/main.js` (opening hours, price age, price ranking, HTML escaping) and need no packages. CI runs both on every push to `main` and on pull requests, and uploads Go coverage to Codecov and qlty.

`load_test.sh` sends rising numbers of concurrent requests to the live site for a minute each. Use it with care.

## API

All responses are JSON and are not cached.

### `GET /api/stations`

At most 100 open stations. Closed stations are never included.

| Parameter | Meaning |
|---|---|
| `bbox=minLat,minLng,maxLat,maxLng` | Only stations inside the box. When more than 100 match, a spread across the box is returned, preferring the cheapest up-to-date price (for `fuel_type` if given). |
| `lat=…&lng=…` | Sort by distance from this point and include `distance` in miles. |
| `fuel_type=E10` | Only stations selling this fuel (1–16 characters: `A-Z`, `0-9`, `_`). |
| `exclude_motorway=true` | Leave out motorway services (`true`/`1` or `false`/`0`). |

Each station has `id`, `name`, `lat`, `lng`, `address`, `distance`, `prices` (each with `fuel_type`, `price` in pence and, when known, `updated_at`), and when present `phone`, `phone_uri`, `motorway`, `supermarket`, `amenities` and `opening_hours`. `opening_hours.days` lists Monday to Sunday, each as `"24h"`, `"closed"`, `"HH:MM-HH:MM"` (`24:00` is midnight; a close before the open time is after midnight) or `""` if not known, plus `bank_holiday` when it differs from the usual hours.

### `GET /api/stats`

Health and operational stats: data freshness, store sizes (including closed stations, open stations without prices and prices over 30 days old), Fuel Finder API usage, how long the last cycle of each feed took, and memory. `health.status` is `warn`, with reasons, when data is stale or the API is failing often. `prod_stats_example.json` is an example response.

## Production Deploy

```bash
make deploy-to-production
```

This runs the Go tests, then:

1. Builds the production image for `linux/amd64` (with `GOAMD64=v3`), stamping a new asset version into `index.html`.
2. Copies the image and `.env.prod` (as `.env`, mode 600) to `deploy@golf4deploy:~/troleum`.
3. Stops the systemd user service (`container-troleum_app.service`), loads the image and replaces the `troleum_app` container with Podman, then sets the service up again so it restarts the container if it stops.
4. Deletes the image tar locally and on the host.
5. Waits up to 4 minutes for https://troleum.org to serve the new asset version with a healthy `/api/stats`, and fails the deploy if it does not (`make verify-remote`).

The container runs read-only as a non-root user, with a 96 MB memory limit, `GOMEMLIMIT=72MiB` and no swap. Its one writable path is the page files folder, `~/troleum/json` on the host, owned by the container's user and mounted at `/app/json`; a restart loads the last pages from it, so the map is never empty while the feeds are fetched again. The host settings (`REMOTE_HOST`, `REMOTE_SSH_USER`, `REMOTE_PAGE_FILES_ENABLED`, `MEMORY_LIMIT` and others) are Makefile variables and can be overridden, e.g. `make deploy-to-production REMOTE_HOST=other-host`. `make help` lists the targets and settings.

- `make deploy-testing-to-production` deploys with your local `.env` instead of `.env.prod`.
- `make remote-logs` follows the production logs.
- `make verify-remote` checks the live site is up and healthy.

### Monitoring

`.github/workflows/health.yml` runs `scripts/check_site.sh` every 15 minutes. It fails if https://troleum.org or `/api/stats` does not load, health is not `ok`, or no stations or prices are loaded, retrying for 4 minutes first so a deploy in progress does not count. GitHub emails a failed scheduled run to whoever last changed its schedule. It also pauses schedules after 60 days without activity in the repository; re-enable it from the Actions tab if that happens. It can be run by hand from the Actions tab too.

### Caching

- `index.html` is revalidated on every visit (`no-cache`), so a deploy shows up straight away.
- `main.js` and `main.css` are loaded with the asset version in their URL (`?v=…`) and cached for a year; each deploy changes the version.
- Other files are cached for a day; API responses and 404s are not cached.

Cloudflare's Browser Cache TTL should be set to "Respect Existing Headers" so it does not override these.

## Project Layout

- `app/`: the Go application (one `main` package)
  - `main.go`, `config.go`: startup and environment variables
  - `oauth_client.go`: Fuel Finder API client, OAuth tokens and request stats
  - `feed.go`, `retry_queue.go`: the workers that page through the stations and prices feeds, and retry failed pages
  - `page_cache.go`, `store.go`, `enrichment.go`, `disk_cache.go`: in-memory page cache, station and price stores, the hourly rebuild, and page files
  - `stations.go`, `prices.go`, `station_details.go`: station and price records, price normalisation, and opening hours, facilities and price update times
  - `uk_geofence.go`, `uk_land_osm.json`: the UK outline check
  - `web_server.go`, `api_*.go`, `station_selection.go`, `browser_format.go`: HTTP server, API endpoints, and choosing and formatting stations for the browser
- `static/`: the frontend (`index.html`, `main.js`, `main.css`, `404.html`, sitemap and preview image)
- `assets/`: favicons and touch icons
- `tests/frontend/`: frontend tests
- `json/`: saved page files (when `PAGE_FILES_ENABLED` is on; not committed), and `json.original/`, the real data before `make run-local-data` first changed it
- `Dockerfile`, `Makefile`: image build, local runs and deploys
- `load_env.sh`: exports `.env` into your shell for `go run`
- `scripts/freshen_page_files.py`: moves the saved prices in `json/` to recent times (`make run-local-data`)
- `scripts/check_site.sh`: checks the live site is up and healthy (after deploys, and every 15 minutes in GitHub Actions)
