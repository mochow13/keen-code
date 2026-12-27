from dataclasses import asdict
import json
from math import isfinite
from .inventory import Inventory
from .orders import Order, OrderService


def dump_state(service):
    return json.dumps({"version": 1, "stock": service.inventory.stock, "reserved": service.inventory.reserved,
                       "orders": [asdict(service.orders[k]) for k in sorted(service.orders)]}, sort_keys=True)


def load_state(text):
    try:
        data = json.loads(text)
        if type(data["version"]) is not int or data["version"] != 1:
            raise ValueError("unsupported version")
        stock, reserved = data["stock"], data["reserved"]
        if not isinstance(stock, dict) or not isinstance(reserved, dict):
            raise ValueError("invalid inventory")
        if any(type(q) is not int or q < 0 for q in list(stock.values()) + list(reserved.values())):
            raise ValueError("invalid quantities")
        if any(q > stock.get(s, 0) for s, q in reserved.items()):
            raise ValueError("over-reserved")
        service = OrderService(Inventory(stock))
        service.inventory.reserved = dict(reserved)
        expected = {}
        for row in data["orders"]:
            order = Order(**row)
            if order.order_id in service.orders or order.status not in ("placed", "shipped", "cancelled", "returned"):
                raise ValueError("invalid order")
            if not order.items or any(type(q) is not int or q <= 0 for q in order.items.values()):
                raise ValueError("invalid items")
            if not isfinite(order.subtotal) or order.subtotal < 0 or not isinstance(order.history, list) or not all(isinstance(s, str) for s in order.history):
                raise ValueError("invalid order data")
            service.orders[order.order_id] = order
            if order.status == "placed":
                for sku, q in order.items.items():
                    expected[sku] = expected.get(sku, 0) + q
        if {s: q for s, q in reserved.items() if q} != expected:
            raise ValueError("reservation mismatch")
        return service
    except (KeyError, TypeError, AttributeError, json.JSONDecodeError) as exc:
        raise ValueError("invalid snapshot") from exc
