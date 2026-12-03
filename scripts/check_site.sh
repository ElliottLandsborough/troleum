#!/usr/bin/env bash
# Checks that the live site is up and healthy, retrying until a timeout:
# /api/stats must report health "ok" with stations and prices loaded, and,
# with --version, the page must be serving that asset version (so the
# deploy that built it is the one running).
#
# Used after each deploy (make verify-remote) and on a schedule by
# .github/workflows/health.yml. Needs curl and python3.
#
# Usage: scripts/check_site.sh [--url URL] [--version ASSET_VERSION] [--timeout SECONDS]
set -euo pipefail

url="https://troleum.org"
version=""
timeout=180
interval=10

while [ $# -gt 0 ]; do
    case "$1" in
        --url) url="${2%/}"; shift 2 ;;
        --version) version="$2"; shift 2 ;;
        --timeout) timeout="$2"; shift 2 ;;
        *) echo "unknown option: $1" >&2; exit 2 ;;
    esac
done

# Prints what is wrong with the site, or nothing if it is healthy.
problem() {
    if [ -n "$version" ]; then
        local page
        page="$(curl -fsS --max-time 15 "$url/" 2>/dev/null)" || { echo "the page did not load"; return; }
        case "$page" in
            *"main.js?v=$version"*) ;;
            *) echo "the page is not serving version $version yet"; return ;;
        esac
    fi

    local stats
    stats="$(curl -fsS --max-time 15 "$url/api/stats" 2>/dev/null)" || { echo "/api/stats did not load"; return; }
    printf '%s' "$stats" | python3 -I -c '
import json, sys
try:
    data = json.load(sys.stdin)["data"]
    health, memory = data["health"], data["memory"]
except (ValueError, KeyError, TypeError) as err:
    print("/api/stats is not the expected JSON (%s)" % err)
    sys.exit()
stations = memory.get("stations_count")
priced = memory.get("price_stations_count")
if health.get("status") != "ok":
    print("health is %s: %s" % (health.get("status"), ", ".join(health.get("reasons") or [])))
elif not stations or not priced:
    print("no data loaded yet (%s stations, %s with prices)" % (stations, priced))
' || echo "could not read /api/stats"
}

deadline=$(( $(date +%s) + timeout ))
while :; do
    issue="$(problem)"
    if [ -z "$issue" ]; then
        echo "$url is up and healthy${version:+, serving version $version}"
        exit 0
    fi
    if [ "$(date +%s)" -ge "$deadline" ]; then
        echo "$url is not healthy after ${timeout}s: $issue" >&2
        exit 1
    fi
    echo "Waiting: $issue"
    sleep "$interval"
done
