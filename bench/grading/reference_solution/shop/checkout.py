from copy import deepcopy
from .catalog import normalize
from .orders import Order
from .pricing import quote


class CheckoutService:
    def __init__(self, service, catalog):
        self.service = service
        self.catalog = {p["sku"]: p for p in normalize(catalog)}
        self.receipts = {}

    def quote(self, items, *, coupon=None, today=None):
        if not items or any(type(q) is not int or q <= 0 for q in items.values()):
            raise ValueError("invalid items")
        try:
            subtotal = round(sum(self.catalog[s]["price"] * q for s, q in items.items()), 2)
        except KeyError as exc:
            raise ValueError("unknown product") from exc
        return quote(subtotal, coupon=coupon, today=today)

    def place(self, order_id, items, *, coupon=None, today=None):
        payload = (dict(items), coupon)
        if order_id in self.receipts:
            old, receipt = self.receipts[order_id]
            if payload != old:
                raise ValueError("conflicting checkout")
            return deepcopy(receipt)
        if order_id in self.service.orders:
            raise ValueError("existing order")
        pricing = self.quote(items, coupon=coupon, today=today)
        self.service.place(Order(order_id, dict(items), pricing["subtotal"]))
        receipt = {"order_id": order_id, "items": dict(items), "quote": pricing, "status": "placed"}
        self.receipts[order_id] = (deepcopy(payload), deepcopy(receipt))
        return receipt

    def receipt(self, order_id):
        result = deepcopy(self.receipts[order_id][1])
        result["status"] = self.service.orders[order_id].status
        return result
