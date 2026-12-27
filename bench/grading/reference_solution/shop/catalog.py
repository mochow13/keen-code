import csv
import json
from math import isfinite


def normalize(records):
    result = {}
    for row in records:
        try:
            sku = row["sku"].strip().upper()
            name, category = row["name"].strip(), row["category"].strip().lower()
            price = float(row["price"])
            raw_stock = row["stock"]
            if isinstance(raw_stock, bool) or not isinstance(raw_stock, (int, str)):
                raise ValueError("invalid stock")
            stock = int(raw_stock)
            if not sku or not name or not category or not isfinite(price) or price < 0 or stock < 0 or sku in result:
                raise ValueError("invalid product")
        except (KeyError, TypeError, AttributeError) as exc:
            raise ValueError("invalid product") from exc
        result[sku] = dict(sku=sku, name=name, category=category, price=price, stock=stock)
    return [result[k] for k in sorted(result)]


def load_catalog(path):
    with open(path) as stream:
        return normalize(list(csv.DictReader(stream)) if str(path).lower().endswith(".csv") else json.load(stream))


def merge_catalog(base, updates):
    rows = {r["sku"]: r for r in normalize(base)}
    rows.update({r["sku"]: r for r in normalize(updates)})
    return [rows[k] for k in sorted(rows)]


def diff_catalog(before, after):
    a = {r["sku"]: r for r in normalize(before)}
    b = {r["sku"]: r for r in normalize(after)}
    return {"added": sorted(b.keys() - a.keys()), "removed": sorted(a.keys() - b.keys()),
            "changed": sorted(k for k in a.keys() & b.keys() if a[k] != b[k])}
