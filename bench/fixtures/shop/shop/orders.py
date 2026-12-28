"""Order lifecycle for the shop fixture."""

from dataclasses import dataclass, field

from .inventory import Inventory
from .pricing import order_total


@dataclass
class Order:
    order_id: str
    items: dict[str, int]
    subtotal: float
    status: str = "pending"
    history: list[str] = field(default_factory=list)

    @property
    def total(self) -> float:
        return order_total(self.subtotal)


class OrderService:
    def __init__(self, inventory: Inventory):
        self.inventory = inventory
        self.orders: dict[str, Order] = {}

    def place(self, order: Order) -> Order:
        for sku, quantity in order.items.items():
            self.inventory.reserve(sku, quantity)
        order.status = "placed"
        order.history.append("placed")
        self.orders[order.order_id] = order
        return order

    def cancel(self, order_id: str) -> Order:
        order = self.orders[order_id]
        if order.status == "cancelled":
            return order
        order.status = "cancelled"
        order.history.append("cancelled")
        return order

    def ship(self, order_id: str) -> Order:
        order = self.orders[order_id]
        if order.status != "placed":
            raise ValueError(f"cannot ship order in status {order.status}")
        for sku, quantity in order.items.items():
            self.inventory.commit(sku, quantity)
        order.status = "shipped"
        order.history.append("shipped")
        return order
