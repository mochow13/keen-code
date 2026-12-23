"""Catalogue search for the shop fixture."""

PRODUCTS = [
    {"sku": "KB-100", "name": "Mechanical keyboard", "tags": ["typing", "usb"]},
    {"sku": "KB-200", "name": "Keyboard wrist rest", "tags": ["ergonomic"]},
    {"sku": "MS-100", "name": "Wireless mouse", "tags": ["usb", "ergonomic"]},
    {"sku": "MN-100", "name": "27 inch monitor", "tags": ["display", "usb-c"]},
    {"sku": "CB-100", "name": "USB-C cable", "tags": ["usb-c", "charging"]},
]


def search(query: str) -> list[dict]:
    """Return products whose name or tags contain every query token."""
    tokens = query.lower().split()
    matches = []
    for product in PRODUCTS:
        haystack = (product["name"] + " " + " ".join(product["tags"])).lower()
        if all(token in haystack for token in tokens):
            matches.append(product)
    return sorted(matches, key=lambda product: product["name"])
