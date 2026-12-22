#!/usr/bin/env python3
"""The browser tests of one CI shard, balanced by their minutes.

Playwright's --shard=i/n cuts the spec files, in their order, into n runs of
as many tests each. The slowest specs come early in that order (a11y,
alerts, anomalies, automation), so the first of four shards took 17 to 25
minutes and the others 4 to 15, and WebKit's ran out of its step's 25
(December 22, 2026). This gives each shard whole spec files, the longest
first to the shard with the fewest minutes so far, by the minutes each spec
took in WebKit, the slowest browser (web/e2e/minutes.json). A spec not
listed there counts the median: it moves the balance a little, not the
partition; measure again when the shards drift apart.

    hack/e2e-shard.py 2 4      # Playwright's file filters for shard 2 of 4
    hack/e2e-shard.py --table 4  # every shard's specs and minutes

Each filter is e2e/<spec>: Playwright matches a filter against a spec's
path, and every spec is in web/e2e, so the directory before the name
makes it that one spec. No regular expression's characters: the filters
go through make and the shell (E2E_ARGS).
"""
import json
import statistics
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
E2E = ROOT / "web" / "e2e"


def shards(n, specs, minutes):
    """Whole specs into n shards, the longest first to the shard with the
    fewest minutes; ties go to the lower shard, so it is the same each run."""
    known = [minutes[s] for s in specs if s in minutes]
    default = statistics.median(known) if known else 1.0
    cost = {s: minutes.get(s, default) for s in specs}
    out = [[] for _ in range(n)]
    total = [0.0] * n
    for s in sorted(specs, key=lambda s: (-cost[s], s)):
        i = min(range(n), key=lambda i: (total[i], i))
        out[i].append(s)
        total[i] += cost[s]
    return [sorted(o) for o in out], total


def main(argv):
    specs = sorted(p.name for p in E2E.glob("*.spec.ts"))
    minutes = json.loads((E2E / "minutes.json").read_text())
    if len(argv) == 2 and argv[0] == "--table":
        n = int(argv[1])
        out, total = shards(n, specs, minutes)
        for i, (o, t) in enumerate(zip(out, total), 1):
            print(f"{i}/{n}  {t:5.1f} min  {len(o):3d} specs  {' '.join(o)}")
        return 0
    if len(argv) != 2:
        print(__doc__.strip().splitlines()[0], file=sys.stderr)
        print("usage: hack/e2e-shard.py <shard> <shards>", file=sys.stderr)
        return 2
    i, n = int(argv[0]), int(argv[1])
    if not 1 <= i <= n:
        print(f"shard {i} of {n}: there is no such shard", file=sys.stderr)
        return 2
    out, _ = shards(n, specs, minutes)
    if not out[i - 1]:
        print(f"shard {i} of {n} has no spec", file=sys.stderr)
        return 1
    print(" ".join("e2e/" + s for s in out[i - 1]))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
