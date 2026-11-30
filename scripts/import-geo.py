#!/usr/bin/env python3
"""Build an event's geographic inputs for the map charts.

    python3 -I scripts/import-geo.py events/md2026-zhuhai /path/to/site/public/missions.json
    python3 -I scripts/import-geo.py events/md2026-shanghai banner.json --rivers 黄浦江,苏州河,吴淞江 --roads

The second file holds each route's portals, either
  - the mission site's list, joined to the event's missions.json on sourceRouteId, or
  - a Bannergress banner (https://api.bannergress.com/bnrs/<banner id>), joined on mission GUID.
Writes, inside the event directory:
  geo/routes.json     route polylines (WGS-84) keyed by mission GUID
  geo/coastline.json  OpenStreetMap natural=coastline ways around the routes (via Overpass), plus
                      the rivers named with --rivers, for inland events without a coast
  geo/roads.json      with --roads: motorway, trunk, primary and secondary roads around the
                      routes, drawn lightly under the heat

Map data (c) OpenStreetMap contributors, ODbL 1.0.
"""

import argparse
import json
import math
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

OVERPASS_URL = "https://overpass-api.de/api/interpreter"
PAD_DEGREES = 0.04
# Simplification tolerance (~25 m) keeps the coastline small while staying accurate at map scale.
SIMPLIFY_DEGREES = 0.00025
# Roads are drawn in the zoom panel too, so they keep more detail (~15 m).
ROAD_SIMPLIFY_DEGREES = 0.00015
ROAD_CLASSES = ("motorway", "trunk", "primary", "secondary")
# The public Overpass servers answer 502/504 under load; a short wait usually helps.
OVERPASS_ATTEMPTS = 4


def load_routes(event_dir: Path, source_path: Path) -> list[dict]:
    source = json.loads(source_path.read_text(encoding="utf-8"))
    tracked = json.loads((event_dir / "missions.json").read_text(encoding="utf-8"))
    if isinstance(source.get("missions"), dict):
        return bannergress_routes(source, tracked)
    return site_routes(source, tracked)


def bannergress_routes(banner: dict, tracked: dict) -> list[dict]:
    """Bannergress keys missions by position (0-based) and lists each step's portal."""
    by_guid = {m["missionGuid"]: m for m in tracked["missions"]}
    routes = []
    for position, mission in banner["missions"].items():
        match = by_guid.get(mission["id"])
        if match is None:
            raise SystemExit(f"banner mission {mission['id']} ({mission['title']}) is not in missions.json")
        if match["order"] != int(position) + 1:
            raise SystemExit(f"{mission['title']} is #{int(position) + 1} on Bannergress but #{match['order']} in missions.json")
        points = [[s["poi"]["latitude"], s["poi"]["longitude"]] for s in mission.get("steps", [])
                  if s.get("poi") and "latitude" in s["poi"]]
        if len(points) < 2:
            raise SystemExit(f"{mission['title']} has fewer than 2 located portals on Bannergress")
        routes.append({"order": match["order"], "missionGuid": match["missionGuid"],
                       "displayName": match["displayName"], "points": points})
    if len(routes) != len(by_guid):
        raise SystemExit(f"banner has {len(routes)} missions, missions.json has {len(by_guid)}")
    return sorted(routes, key=lambda r: r["order"])


def site_routes(site: dict, tracked: dict) -> list[dict]:
    guid_by_route = {m["sourceRouteId"]: m for m in tracked["missions"]}

    routes = []
    for mission in site["missions"]:
        route_id = mission["sourceRouteId"]
        match = guid_by_route.get(route_id)
        if match is None:
            raise SystemExit(f"route {route_id} ({mission['displayName']}) is not in missions.json")
        points = [[p["lat"], p["lng"]] for p in mission["portals"]]
        if len(points) < 2:
            raise SystemExit(f"route {route_id} has fewer than 2 portals")
        routes.append({
            "order": match["order"],
            "missionGuid": match["missionGuid"],
            "displayName": match["displayName"],
            "points": points,
        })
    if len(routes) != len(guid_by_route):
        raise SystemExit(f"site has {len(routes)} routes, missions.json has {len(guid_by_route)}")
    return sorted(routes, key=lambda r: r["order"])


def bounds(routes: list[dict]) -> tuple[float, float, float, float]:
    lats = [p[0] for r in routes for p in r["points"]]
    lngs = [p[1] for r in routes for p in r["points"]]
    return (min(lats) - PAD_DEGREES, min(lngs) - PAD_DEGREES, max(lats) + PAD_DEGREES, max(lngs) + PAD_DEGREES)


def overpass(query: str) -> list[dict]:
    request = urllib.request.Request(
        OVERPASS_URL,
        data=urllib.parse.urlencode({"data": query}).encode(),
        headers={"User-Agent": "mdtrace-map-import/1.0"},
    )
    for attempt in range(1, OVERPASS_ATTEMPTS + 1):
        try:
            with urllib.request.urlopen(request, timeout=200) as response:
                return json.load(response).get("elements", [])
        except urllib.error.HTTPError as error:
            if error.code not in (429, 502, 503, 504) or attempt == OVERPASS_ATTEMPTS:
                raise SystemExit(f"Overpass failed: HTTP {error.code}") from error
        except (urllib.error.URLError, TimeoutError) as error:
            if attempt == OVERPASS_ATTEMPTS:
                raise SystemExit(f"Overpass failed: {error}") from error
        time.sleep(15 * attempt)
    raise AssertionError("unreachable")


def polyline(element: dict, tolerance: float) -> list[list[float]]:
    line = [[round(g["lat"], 5), round(g["lon"], 5)] for g in element.get("geometry") or []]
    return simplify(line, tolerance)


def area(box: tuple[float, float, float, float]) -> str:
    south, west, north, east = box
    return f"({south},{west},{north},{east})"


def fetch_lines(box: tuple[float, float, float, float], rivers: list[str]) -> list[list[list[float]]]:
    selectors = f'way["natural"="coastline"]{area(box)};'
    for name in rivers:
        selectors += f'way["waterway"="river"]["name"={json.dumps(name, ensure_ascii=False)}]{area(box)};'
    ways = [line for element in overpass(f"[out:json][timeout:90];({selectors});out geom;")
            if len(line := polyline(element, SIMPLIFY_DEGREES)) >= 2]
    if not ways:
        raise SystemExit("Overpass returned no coastline or named river in the route area (try --rivers)")
    return ways


def fetch_roads(box: tuple[float, float, float, float]) -> list[dict]:
    pattern = "|".join(ROAD_CLASSES)
    query = f'[out:json][timeout:120];way["highway"~"^({pattern})$"]{area(box)};out tags geom;'
    roads = [{"class": element["tags"]["highway"], "points": line} for element in overpass(query)
             if len(line := polyline(element, ROAD_SIMPLIFY_DEGREES)) >= 2]
    if not roads:
        raise SystemExit("Overpass returned no major roads in the route area")
    return roads


def simplify(points: list[list[float]], tolerance: float) -> list[list[float]]:
    """Douglas-Peucker line simplification (iterative)."""
    if len(points) < 3:
        return points
    keep = [False] * len(points)
    keep[0] = keep[-1] = True
    stack = [(0, len(points) - 1)]
    while stack:
        start, end = stack.pop()
        (y1, x1), (y2, x2) = points[start], points[end]
        length = math.hypot(x2 - x1, y2 - y1)
        best, best_index = 0.0, -1
        for i in range(start + 1, end):
            y, x = points[i]
            if length == 0:
                distance = math.hypot(x - x1, y - y1)
            else:
                distance = abs((x2 - x1) * (y1 - y) - (x1 - x) * (y2 - y1)) / length
            if distance > best:
                best, best_index = distance, i
        if best > tolerance:
            keep[best_index] = True
            stack.extend([(start, best_index), (best_index, end)])
    return [p for p, k in zip(points, keep) if k]


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("event_dir", type=Path)
    parser.add_argument("routes_source", type=Path, help="mission site list or Bannergress banner JSON")
    parser.add_argument("--rivers", default="", help="comma-separated OpenStreetMap river names to draw")
    parser.add_argument("--roads", action="store_true", help="also save the major roads (geo/roads.json)")
    args = parser.parse_args()
    event_dir = args.event_dir
    if not (event_dir / "event.json").is_file():
        raise SystemExit(f"{event_dir} is not an event directory (no event.json)")
    rivers = [name.strip() for name in args.rivers.split(",") if name.strip()]
    routes = load_routes(event_dir, args.routes_source)
    out = event_dir / "geo"
    out.mkdir(exist_ok=True)
    (out / "routes.json").write_text(json.dumps({"routes": routes}, ensure_ascii=False, indent=1), encoding="utf-8")

    coastline = fetch_lines(bounds(routes), rivers)
    (out / "coastline.json").write_text(
        json.dumps({"attribution": "© OpenStreetMap contributors (ODbL 1.0)", "ways": coastline}),
        encoding="utf-8",
    )
    points = sum(len(w) for w in coastline)
    print(f"wrote {len(routes)} routes and {len(coastline)} coastline/river ways ({points} points) to {out}")
    if args.roads:
        roads = fetch_roads(bounds(routes))
        (out / "roads.json").write_text(
            json.dumps({"attribution": "© OpenStreetMap contributors (ODbL 1.0)", "ways": roads}),
            encoding="utf-8",
        )
        print(f"wrote {len(roads)} road ways ({sum(len(r['points']) for r in roads)} points) to {out}")


if __name__ == "__main__":
    main()
