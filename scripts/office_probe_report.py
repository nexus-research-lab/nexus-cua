"""Generate or validate a local, redacted macOS Office control survey."""
import argparse
import json
import platform
import plistlib
import re
from pathlib import Path

APPS = {"PowerPoint": "Microsoft PowerPoint", "Keynote": "Keynote", "Excel": "Microsoft Excel"}
CONTROLS = (
    "chart_type", "legend_position", "chart_menu", "format_popover",
    "chart_title", "data_labels", "axis_title", "gridlines", "fill_color", "font_size",
)
FLAGS = ("complete", "visible", "unique", "action", "readback")
COUNTS = ("elements", "elapsed_ms")


def version(name):
    for base in (Path("/Applications"), Path.home() / "Applications"):
        path = base / (name + ".app") / "Contents/Info.plist"
        if path.is_file():
            with path.open("rb") as file:
                return plistlib.load(file).get("CFBundleShortVersionString")
    return None


def template():
    return {
        "macos": platform.mac_ver()[0],
        "apps": {
            app: {"version": version(name), "controls": {
                key: dict.fromkeys(FLAGS + COUNTS) for key in CONTROLS
            }} for app, name in APPS.items()
        },
    }


def require(condition):
    if not condition:
        raise ValueError("invalid survey")


def route(data):
    require(set(data) == {"version", "controls"})
    require(re.fullmatch(r"[0-9]+(?:\.[0-9]+)*", data["version"]))
    rows = data["controls"]
    require(set(rows) == set(CONTROLS))
    for row in rows.values():
        require(set(row) == set(FLAGS + COUNTS))
        require(all(type(row[key]) is bool for key in FLAGS))
        require(all(type(row[key]) is int and row[key] >= 0 for key in COUNTS))
        require(not row["visible"] or row["elements"] > 0)
        require(not row["unique"] or row["visible"])
        require(not row["action"] or row["unique"])
        require(not row["readback"] or row["action"])
    targets = [rows[key] for key in ("chart_type", "legend_position")]
    if not all(row["unique"] for row in targets):
        return "refine-location"
    if not all(row["readback"] for row in targets):
        return "guidance-only"
    return "semantic"


def report(data):
    require(set(data) == {"macos", "apps"} and set(data["apps"]) == set(APPS))
    require(re.fullmatch(r"[0-9]+(?:\.[0-9]+)*", data["macos"]))
    routes = {app: route(data["apps"][app]) for app in APPS}
    return {"routes": routes, "reconsider_scenario": "semantic" not in routes.values()}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("survey", nargs="?", type=Path)
    args = parser.parse_args()
    try:
        result = template() if not args.survey else report(json.loads(args.survey.read_text()))
    except (ValueError, TypeError, OSError, KeyError):
        parser.error("incomplete or invalid survey; check versions and all 30 rows")
    print(json.dumps(result, indent=2))
