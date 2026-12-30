#!/usr/bin/env python3
"""Scrape, archive, and analyze LiveBench benchmark datasets.

Fetches the static assets powering livebench.ai (LiveBench 2.0 and historical v1 releases),
computes overall rankings, category breakdowns, and cost metrics, and stores raw and
normalized artifacts for post-hoc analysis.

Usage:
  python3 scripts/scrape-livebench.py [--release-label LABEL] [--all-releases] [--out-dir DIR] [--summary]

LiveBench serves its LiveBench 2.0 assets from one versioned slug and revises that slug
in place: new models appear and existing rows are re-scored without a new slug. The
release label names the local snapshot directory, so a refresh is archived beside the
earlier snapshot rather than overwriting it.
"""

import argparse
import csv
import io
import json
import os
from pathlib import Path
import shutil
import sys
import urllib.error
import urllib.request

BASE_URL = os.environ.get("LIVEBENCH_BASE_URL", "https://livebench.ai").rstrip("/")

# Known historical and current release dates
RELEASES_V1 = [
    "2024-06-24", "2024-07-26", "2024-08-31", "2024-11-25",
    "2025-04-02", "2025-04-25", "2025-05-30", "2025-11-25",
    "2025-12-23", "2026-01-08", "2026-06-25",
]
# Default snapshot label for the LiveBench 2.0 dataset. The site's own release date is
# 2026-10-14, but it revises the 2026_09_02 slug in place, so each archive is labeled
# with the date it was captured.
RELEASE_V2 = "2026-10-18"
V2_DATA_SLUG = "2026_09_02"


def fetch_url(url: str, timeout: int = 20) -> bytes:
    """Fetch raw bytes from a URL with timeout and error handling."""
    req = urllib.request.Request(
        url,
        headers={"User-Agent": "llm-usage-scraper/1.0 (+https://github.com/mschulkind-oss)"}
    )
    with urllib.request.urlopen(req, timeout=timeout) as response:
        return response.read()


def scrape_release_v2(dest_dir: Path, release_label: str = RELEASE_V2) -> dict:
    """Scrape LiveBench 2.0 release assets and compute derived tables."""
    dest_dir.mkdir(parents=True, exist_ok=True)
    slug = V2_DATA_SLUG
    files = {
        "table": f"{BASE_URL}/table_{slug}.csv",
        "categories": f"{BASE_URL}/categories_{slug}.json",
        "cost": f"{BASE_URL}/cost_{slug}.csv",
        "breakdown": f"{BASE_URL}/breakdown_{slug}.json",
        "notes": f"{BASE_URL}/notes_{slug}.json",
    }

    downloaded = {}
    for name, url in files.items():
        try:
            content = fetch_url(url)
            ext = ".csv" if "csv" in url else ".json"
            target_path = dest_dir / f"{name}_{slug}{ext}"
            with open(target_path, "wb") as f:
                f.write(content)
            downloaded[name] = target_path
        except urllib.error.URLError as e:
            print(f"Warning: Failed to fetch {url}: {e}", file=sys.stderr)

    missing_required = [req for req in ("table", "categories") if req not in downloaded]
    if missing_required:
        raise RuntimeError(f"Missing required LiveBench 2.0 assets: {', '.join(missing_required)}")

    # Process and compute normalized summary
    table_csv = downloaded["table"].read_text(encoding="utf-8")
    categories_json = json.loads(downloaded["categories"].read_text(encoding="utf-8"))
    cost_csv = downloaded["cost"].read_text(encoding="utf-8") if "cost" in downloaded else None
    breakdown_json = json.loads(downloaded["breakdown"].read_text(encoding="utf-8")) if "breakdown" in downloaded else None

    # Parse table CSV
    reader = csv.DictReader(io.StringIO(table_csv))
    models_data = []

    cost_map = {}
    if cost_csv:
        cost_reader = csv.DictReader(io.StringIO(cost_csv))
        for row in cost_reader:
            cost_map[row["model"]] = row

    for row in reader:
        m = row["model"]
        suite_scores = {}
        valid_scores = []
        for col, val in row.items():
            if col == "model":
                continue
            try:
                score = float(val)
                suite_scores[col] = score
                valid_scores.append(score)
            except (ValueError, TypeError):
                suite_scores[col] = None

        overall = sum(valid_scores) / len(valid_scores) if valid_scores else 0.0

        model_entry = {
            "model": m,
            "overall": round(overall, 1),
            "suite_scores": suite_scores,
            "valid_suites": len(valid_scores),
        }

        if m in cost_map:
            c = cost_map[m]
            try:
                in_p = float(c.get("input_price_per_million", 0))
                out_p = float(c.get("output_price_per_million", 0))
                # compute total cost across suites
                suite_costs = []
                task_counts = []
                for suite_key in ["design_layout", "research", "browser", "coding", "long_horizon", "data_analysis", "reasoning"]:
                    if suite_key in c and c[suite_key]:
                        suite_costs.append(float(c[suite_key]))
                        task_counts.append(int(float(c.get(f"nq_{suite_key}", 0))))

                total_cost = sum(suite_costs)
                total_tasks = sum(task_counts)
                cost_per_task = total_cost / total_tasks if total_tasks else 0.0
                cost_per_success = (cost_per_task / overall) * 100 if overall > 0 else 0.0

                model_entry["pricing"] = {
                    "input_per_million": in_p,
                    "output_per_million": out_p,
                    "total_cost": round(total_cost, 2),
                    "total_tasks": total_tasks,
                    "cost_per_task": round(cost_per_task, 4),
                    "cost_per_successful_task": round(cost_per_success, 3),
                }
            except (ValueError, TypeError):
                pass

        models_data.append(model_entry)

    models_data.sort(key=lambda x: x["overall"], reverse=True)
    for idx, item in enumerate(models_data, start=1):
        item["rank"] = idx

    summary_file = dest_dir / "leaderboard.json"
    with open(summary_file, "w", encoding="utf-8") as f:
        json.dump(models_data, f, indent=2)

    return {
        "release": release_label,
        "models_count": len(models_data),
        "files": {k: str(v) for k, v in downloaded.items()},
        "leaderboard_summary": str(summary_file),
    }


def scrape_release_v1(release_date: str, dest_dir: Path) -> dict:
    """Scrape a historical LiveBench v1 release."""
    slug = release_date.replace("-", "_")
    target_dir = dest_dir / f"v1_{slug}"
    target_dir.mkdir(parents=True, exist_ok=True)

    files = {
        "table": f"{BASE_URL}/v1/table_{slug}.csv",
        "categories": f"{BASE_URL}/v1/categories_{slug}.json",
        "cost": f"{BASE_URL}/v1/cost_{slug}.csv",
    }
    downloaded = {}
    for name, url in files.items():
        try:
            content = fetch_url(url)
            ext = ".csv" if "csv" in url else ".json"
            p = target_dir / f"{name}_{slug}{ext}"
            with open(p, "wb") as f:
                f.write(content)
            downloaded[name] = str(p)
        except urllib.error.URLError:
            pass

    return {"release": release_date, "files": downloaded}


def print_summary_table(dest_dir: Path):
    """Print an ASCII summary of the latest scraped LiveBench 2.0 leaderboard."""
    summary_file = dest_dir / "leaderboard.json"
    if not summary_file.exists():
        print(f"Error: {summary_file} does not exist", file=sys.stderr)
        return

    with open(summary_file, encoding="utf-8") as f:
        data = json.load(f)

    header = f"{'Rank':<4} | {'Model':<24} | {'Overall':<7} | {'Agentic':<7} | {'Reasoning':<9} | {'Coding':<7} | {'Cost/Succ':<9}"
    print(header)
    print("-" * len(header))
    for m in data:
        suites = m["suite_scores"]
        agentic = suites.get("long_horizon")
        reasoning = suites.get("reasoning")
        coding = suites.get("coding")
        cost = m.get("pricing", {}).get("cost_per_successful_task")

        ag_str = f"{agentic:>7.1f}" if agentic is not None else "    n/a"
        re_str = f"{reasoning:>9.1f}" if reasoning is not None else "      n/a"
        cd_str = f"{coding:>7.1f}" if coding is not None else "    n/a"
        cost_str = f"${cost:>8.3f}" if cost is not None else "      n/a"

        print(f"{m['rank']:<4} | {m['model']:<24} | {m['overall']:>7.1f} | {ag_str} | {re_str} | {cd_str} | {cost_str}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--release-label", default=RELEASE_V2,
                        help=f"Local snapshot directory label for the LiveBench 2.0 assets (default: {RELEASE_V2})")
    parser.add_argument("--all-releases", action="store_true", help="Scrape all historical v1 releases in addition to 2.0")
    parser.add_argument("--out-dir", default=str(Path(__file__).resolve().parents[1] / "data" / "livebench"), help="Output directory")
    parser.add_argument("--summary", action="store_true", help="Print summary table after scraping")
    args = parser.parse_args()

    out_base = Path(args.out_dir).resolve()
    v2_dir = out_base / args.release_label
    print(f"Scraping LiveBench 2.0 into {v2_dir}...")
    try:
        v2_res = scrape_release_v2(v2_dir, args.release_label)
    except RuntimeError as e:
        print(f"Error: {e}", file=sys.stderr)
        sys.exit(1)
    print(f"Scraped {v2_res['models_count']} models. Leaderboard saved to: {v2_res['leaderboard_summary']}")

    # Create/update relative symlink latest
    latest_symlink = out_base / "latest"
    if latest_symlink.is_symlink() or latest_symlink.exists():
        if latest_symlink.is_dir() and not latest_symlink.is_symlink():
            shutil.rmtree(latest_symlink)
        else:
            latest_symlink.unlink()
    latest_symlink.symlink_to(args.release_label, target_is_directory=True)

    if args.all_releases:
        print(f"Scraping {len(RELEASES_V1)} historical v1 releases...")
        v1_base = out_base / "historical_v1"
        for rel in RELEASES_V1:
            r = scrape_release_v1(rel, v1_base)
            print(f"  {rel}: {len(r['files'])} files saved")

    if args.summary:
        print("\n=== LiveBench 2.0 Leaderboard Summary ===")
        print_summary_table(v2_dir)


if __name__ == "__main__":
    main()
