from copy import deepcopy

PRODUCTS = [
    {"sku": "KB-100", "name": "Mechanical keyboard", "tags": ["typing", "usb"]},
    {"sku": "KB-200", "name": "Keyboard wrist rest", "tags": ["ergonomic"]},
    {"sku": "MS-100", "name": "Wireless mouse", "tags": ["usb", "ergonomic"]},
    {"sku": "MN-100", "name": "27 inch monitor", "tags": ["display", "usb-c"]},
    {"sku": "CB-100", "name": "USB-C cable", "tags": ["usb-c", "charging"]},
]


def search(query):
    tokens = query.casefold().split()
    matches = [p for p in PRODUCTS if all(t in (p["sku"] + " " + p["name"] + " " + " ".join(p["tags"])).casefold() for t in tokens)]
    def rank(p):
        return (p["sku"].casefold() != query.strip().casefold(),
                -sum(t in p["name"].casefold() for t in tokens), p["name"].casefold(), p["sku"].casefold())
    return deepcopy(sorted(matches, key=rank))


def search_page(query, *, required_tags=(), excluded_skus=(), offset=0, limit=20):
    if type(offset) is not int or type(limit) is not int or offset < 0 or limit < 0:
        raise ValueError("invalid pagination")
    tags = {t.casefold() for t in required_tags}
    excluded = {s.casefold() for s in excluded_skus}
    items = [p for p in search(query) if tags <= {t.casefold() for t in p["tags"]} and p["sku"].casefold() not in excluded]
    return {"total": len(items), "items": items[offset:offset + limit]}
