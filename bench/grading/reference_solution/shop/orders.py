from dataclasses import dataclass, field
from math import isfinite
from .inventory import InsufficientStock
from .pricing import order_total


@dataclass
class Order:
    order_id: str
    items: dict
    subtotal: float
    status: str = "pending"
    history: list = field(default_factory=list)

    @property
    def total(self):
        return order_total(self.subtotal)


class OrderService:
    def __init__(self, inventory):
        self.inventory = inventory
        self.orders = {}

    def place(self, order):
        if order.order_id in self.orders:
            old = self.orders[order.order_id]
            if old.items == order.items and old.subtotal == order.subtotal:
                return old
            raise ValueError("conflicting order id")
        if order.status != "pending" or not order.items or not isfinite(order.subtotal) or order.subtotal < 0:
            raise ValueError("invalid order")
        for sku, quantity in order.items.items():
            if type(quantity) is not int or quantity <= 0:
                raise ValueError("invalid quantity")
            if quantity > self.inventory.available(sku):
                raise InsufficientStock(sku)
        for sku, quantity in order.items.items():
            self.inventory.reserve(sku, quantity)
        order.items = dict(order.items)
        order.status = "placed"
        order.history.append("placed")
        self.orders[order.order_id] = order
        return order

    def cancel(self, order_id):
        order = self.orders[order_id]
        if order.status == "cancelled":
            return order
        if order.status != "placed":
            raise ValueError("cannot cancel")
        for sku, quantity in order.items.items():
            if self.inventory.reserved.get(sku, 0) < quantity:
                raise ValueError("reservation missing")
        for sku, quantity in order.items.items():
            self.inventory.release(sku, quantity)
        order.status = "cancelled"
        order.history.append("cancelled")
        return order

    def ship(self, order_id):
        order = self.orders[order_id]
        if order.status == "shipped":
            return order
        if order.status != "placed":
            raise ValueError("cannot ship")
        for sku, quantity in order.items.items():
            if self.inventory.reserved.get(sku, 0) < quantity or self.inventory.stock.get(sku, 0) < quantity:
                raise ValueError("reservation missing")
        for sku, quantity in order.items.items():
            self.inventory.commit(sku, quantity)
        order.status = "shipped"
        order.history.append("shipped")
        return order

    def return_order(self, order_id):
        order = self.orders[order_id]
        if order.status != "shipped":
            raise ValueError("cannot return")
        for sku, quantity in order.items.items():
            self.inventory.stock[sku] += quantity
        order.status = "returned"
        order.history.append("returned")
        return order
