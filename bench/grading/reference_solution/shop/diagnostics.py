from collections import Counter
import json
from pathlib import Path
import re


def analyze_catalog(products):
    rows = list(products)
    counts = Counter(p["sku"] for p in rows)
    return {"count": len(rows), "categories": dict(Counter(p["category"] for p in rows)),
            "stock_total": sum(p["stock"] for p in rows),
            "low_stock": sorted(p["sku"] for p in rows if p["stock"] <= 5),
            "duplicate_skus": sorted(s for s, n in counts.items() if n > 1)}


def analyze_logs(lines):
    levels, providers, traces, breakers = Counter(), Counter(), set(), set()
    malformed = 0
    for line in lines:
        match = re.match(r"^\S+ (INFO|WARN|ERROR) (.*)$", line.rstrip("\n"))
        if not match:
            malformed += 1
            continue
        level, message = match.groups()
        levels[level] += 1
        fields = dict(re.findall(r"(\w+)=([^\s]+)", message))
        if level == "ERROR" and message.startswith("payment gateway timeout"):
            if "provider" in fields:
                providers[fields["provider"]] += 1
            if "trace" in fields:
                traces.add(fields["trace"])
        if level == "ERROR" and message.startswith("circuit breaker opened") and "provider" in fields:
            breakers.add(fields["provider"])
    return {"levels": dict(levels), "timeout_providers": dict(providers), "timeout_traces": sorted(traces),
            "breaker_providers": sorted(breakers), "malformed_lines": malformed}


def audit_repository(root):
    root = Path(root)
    with (root / "data/catalog.json").open() as stream:
        catalog = analyze_catalog(json.load(stream))
    with (root / "logs/app.log").open() as stream:
        logs = analyze_logs(stream)
    return {"catalog": catalog, "logs": logs}
