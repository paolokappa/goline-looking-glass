#!/usr/bin/env python3
"""Names of the networks and places of the Internet exchanges, from the public API of PeeringDB.

    python3 tools/peeringdb.py [directory]      (default: data)

Writes net.json {AS number: name} and ixp.json {peering network: [exchange, city, country, latitude, longitude]}. The looking
glass reads them when it starts and once an hour if they changed. Run it once a week at most: PeeringDB limits who asks more,
and its terms of use apply to the data (https://www.peeringdb.com/aup)."""
import json
import math
import os
import sys
import tempfile
import time
import urllib.error
import urllib.request

API = "https://www.peeringdb.com/api/"


def ask(what):
    request = urllib.request.Request(API + what, headers={"User-Agent": "looking-glass-data/1.0", "Accept": "application/json"})
    for attempt in range(3):
        try:
            with urllib.request.urlopen(request, timeout=180) as answer:
                return json.load(answer)["data"]
        except urllib.error.HTTPError as error:
            if error.code != 429 or attempt == 2:
                sys.exit(f"PeeringDB, {what}: {error}")
            print("PeeringDB asks to wait a minute")
            time.sleep(65)
        except (OSError, ValueError) as error:
            sys.exit(f"PeeringDB, {what}: {error}")


def countries():
    names = {}
    try:
        with open("/usr/share/zoneinfo/iso3166.tab", encoding="utf-8") as table:
            names = dict(line.rstrip("\n").split("\t")[:2] for line in table if line[0] != "#")
    except OSError:
        pass  # the code of the country is shown instead
    names.update(GB="United Kingdom", TR="Türkiye")
    return names


def write(directory, name, value):
    """A new file takes the place of the old one in one step, so that nobody reads half of it."""
    handle, temporary = tempfile.mkstemp(dir=directory)
    with os.fdopen(handle, "w", encoding="utf-8") as out:
        json.dump(value, out, ensure_ascii=False, separators=(",", ":"), sort_keys=True)
    os.chmod(temporary, 0o644)
    os.replace(temporary, os.path.join(directory, name))


def main():
    directory = sys.argv[1] if len(sys.argv) > 1 else "data"
    country = countries()
    exchanges = {x["id"]: x for x in ask("ix")}
    buildings = {f["id"]: f for f in ask("fac") if f.get("latitude") is not None and f.get("longitude") is not None}
    where = {}
    for x in ask("ixfac"):
        if x["fac_id"] in buildings:
            f = buildings[x["fac_id"]]
            where.setdefault(x["ix_id"], []).append((float(f["latitude"]), float(f["longitude"]), (f["city"] or "").strip().lower()))
    networks = {}
    for p in ask("ixpfx"):
        x, places = exchanges.get(p["ixlan_id"]), where.get(p["ixlan_id"])  # on PeeringDB the LAN has the number of its exchange
        if not x or not places:
            continue
        city = (x["city"] or "").strip()
        town = city.lower().split(",")[0]
        near = [f for f in places if town and f[2] and (f[2] in city.lower() or town in f[2])] or places  # those in its own city
        lat, lon, _ = min(near, key=lambda f: sum(math.hypot(f[0] - g[0], f[1] - g[1]) for g in near))  # a real one, the most central
        networks[p["prefix"]] = [x["name"][:40], city.split(",")[0].split("/")[0].strip()[:40], country.get(x["country"], x["country"]), round(lat, 2), round(lon, 2)]
    names = {str(n["asn"]): n["name"].strip()[:60] for n in ask("net") if n["name"].strip()}
    if not networks or not names:
        sys.exit("PeeringDB gave nothing: the files are left as they were")
    os.makedirs(directory, exist_ok=True)
    write(directory, "ixp.json", networks)
    write(directory, "net.json", names)
    print(f"{len(names)} networks and {len(networks)} peering networks of exchanges in {directory}")


if __name__ == "__main__":
    main()
