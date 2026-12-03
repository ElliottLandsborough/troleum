#!/usr/bin/env python3
"""Make saved price pages look current, for browsing old data locally.

Shifts every price timestamp in json/prices_page_*.json forward by the same
amount, so the newest price was updated now and every price keeps its age
relative to the others (prices that were over 30 days old still are). Only
the timestamps change. Station pages are left as they are, but their file
times are updated so /api/stats does not report them as stale.

The first run copies the folder to json.original/ so the real data can be
put back; later runs leave that copy alone.

Usage, from the repository root:  python3 scripts/freshen_page_files.py [json-dir]
(make run-local-data runs this, then the app without fetching from the API.)
"""
import glob
import json
import os
import shutil
import sys
from datetime import datetime, timezone

TIMESTAMP_FIELDS = ("price_last_updated", "price_change_effective_timestamp")


def parse(timestamp):
    return datetime.fromisoformat(timestamp.replace("Z", "+00:00"))


def format_timestamp(dt):
    # The feed's own format: milliseconds and a Z.
    return dt.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.") + f"{dt.microsecond // 1000:03d}Z"


def records(page):
    # A page is a bare list of records, or {"data": [...]}.
    return page["data"] if isinstance(page, dict) else page


def timestamps(pages):
    for page in pages:
        for station in records(page):
            for price in station.get("fuel_prices") or []:
                for field in TIMESTAMP_FIELDS:
                    value = price.get(field)
                    if isinstance(value, str) and value:
                        yield price, field, value


def main():
    folder = (sys.argv[1] if len(sys.argv) > 1 else "json").rstrip("/")
    files = sorted(glob.glob(os.path.join(folder, "prices_page_*.json")))
    if not files:
        sys.exit(f"No prices_page_*.json files in {folder}/. Fetch some first (GOVAPI_ENABLED=1 with page files on).")

    pages = {}
    for path in files:
        with open(path) as f:
            pages[path] = json.load(f)

    parsed = []
    for _, _, value in timestamps(pages.values()):
        try:
            parsed.append(parse(value))
        except ValueError:
            pass
    if not parsed:
        sys.exit(f"No price timestamps found in {folder}/prices_page_*.json.")
    shift = datetime.now(timezone.utc) - max(parsed)

    original = f"{folder}.original"
    if not os.path.exists(original):
        shutil.copytree(folder, original)
        print(f"Saved the real data in {original}/")

    for price, field, value in timestamps(pages.values()):
        try:
            price[field] = format_timestamp(parse(value) + shift)
        except ValueError:
            pass  # the app reads an unparseable time as unknown anyway

    for path, page in pages.items():
        tmp = path + ".tmp"
        with open(tmp, "w") as f:
            json.dump(page, f, separators=(",", ":"))
        shutil.copymode(path, tmp)
        os.replace(tmp, path)
    for path in glob.glob(os.path.join(folder, "stations_page_*.json")):
        os.utime(path)

    hours = shift.total_seconds() / 3600
    print(f"Moved the prices in {len(files)} pages forward by {hours / 24:.1f} days ({hours:.1f} hours)")


if __name__ == "__main__":
    main()
