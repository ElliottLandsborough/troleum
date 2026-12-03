# Troleum

[![codecov](https://codecov.io/gh/ElliottLandsborough/troleum/graph/badge.svg?token=47IRCCVJQ0)](https://codecov.io/gh/ElliottLandsborough/troleum)
[![codacy](https://app.codacy.com/project/badge/Grade/5d5601b2c81243a5bb4e579b5341379f)](https://app.codacy.com/gh/ElliottLandsborough/troleum/dashboard?utm_source=gh&utm_medium=referral&utm_content=&utm_campaign=Badge_grade)
[![Maintainability](https://qlty.sh/gh/ElliottLandsborough/projects/troleum/maintainability.svg)](https://qlty.sh/gh/ElliottLandsborough/projects/troleum)

Troleum is a UK fuel price comparison website that shows petrol station locations, current fuel prices, and distance-based results on an interactive map.

[Buy me a coffee](https://buymeacoffee.com/elliottlan)

Live site: https://troleum.org

The application pulls station and price data from the UK government Fuel Finder service, stores cached page responses locally, and serves a lightweight frontend for browsing nearby stations by map view, distance, and fuel type.

## What It Does

- Fetches station and fuel price data from the UK Fuel Finder API
- Caches API responses locally so startup is faster and external API usage stays lower
- Shows nearby stations on a map with station details and fuel prices
- Shows whether each station is open now, its weekly opening hours and facilities, and whether it is motorway services or a supermarket
- Shows how long ago each price was updated, and leaves prices over 30 days old out of the cheapest-to-dearest colouring
- Hides stations the data marks as closed
- Supports filtering by fuel type, hiding motorway services, and sorting by distance or selected fuel price
- Calculates route-aware distance in the frontend when a station is selected

## Stack

- Go backend
- Static HTML, CSS, and JavaScript frontend
- Docker-based local and production runtime
- OAuth client credentials flow for Fuel Finder API access

## Data Source

Troleum uses data from the UK government Fuel Finder collection:

- https://www.gov.uk/government/collections/fuel-finder

## Local Development

### Prerequisites

- Go installed locally
- Docker available locally
- A `.env` file containing the required OAuth credentials for local development

Required environment variables:

- `GOVAPI_ENABLED`
- `OAUTH_CLIENT_ID`
- `OAUTH_CLIENT_SECRET`

Optional:

- `PAGE_FILES_ENABLED` (default `1`): set to `0` to keep fetched pages in memory only, without saving them to `json/` or loading them at startup. Production deploys set it to `0`.

### Run Locally

```bash
make run
```

Local container runs load `.env` through `docker run --env-file`. The app itself now expects runtime environment variables to already be present.

If you want to run the Go binary directly on your host instead of through Docker, you can still source the env file first:

```bash
source load_env.sh
go run ./app
```

Useful commands:

- `make test` runs the app test suite
- `make test-js` runs the frontend tests
- `make logs-app` tails the app container logs
- `make stop` stops local services
- `make clean` removes local containers and build artifacts

## Testing

Run the application tests with:

```bash
make test
```

This currently runs:

```bash
go test ./app -count=1 -race
```

The frontend logic (opening hours, price age, price ranking, HTML escaping) has its own tests, which need Node 22 or later and no packages:

```bash
make test-js
```

## Production Deploy

Production deploys are handled through the Makefile, run tests before packaging, and use a host-side env file rather than baking secrets into the image.

```bash
make deploy-to-production
```

This deploy flow builds an image tar locally with Docker, copies both the image tar and `.env.prod` to the remote host, then runs the container there with Podman using `--env-file`.

The production image build also stamps a fresh static asset version into the HTML so CSS and JavaScript URLs are cache-busted on each deploy.

## Project Layout

- `app/` contains the Go application code (a single `main` package):
  - `main.go`, `config.go`: startup and environment configuration
  - `oauth_client.go`: authenticated Fuel Finder API client and request stats
  - `feed.go`, `retry_queue.go`: background workers that page through the stations and prices feeds, and retry failed pages
  - `page_cache.go`, `store.go`, `enrichment.go`, `disk_cache.go`: in-memory page cache, station/price stores, hourly rebuild, and on-disk page files
  - `stations.go`, `prices.go`, `uk_geofence.go`: data types, price normalisation, and UK coordinate checks
  - `station_details.go`: opening hours, amenities and price update times, decoded compactly
  - `web_server.go`, `api_*.go`, `station_selection.go`, `browser_format.go`: HTTP server, API endpoints, and shaping station data for the frontend
- `static/` contains the frontend assets served by the app
- `tests/frontend/` contains tests for the frontend logic (`make test-js`, Node 22 or later)
- `json/` contains cached API response pages used for local persistence and startup reloads

## Notes

- The app is designed around API rate limits and local caching
- Price and station data are refreshed on different intervals because their change frequency differs
- The frontend fetches stations based on the current map bounds and selected UI state
