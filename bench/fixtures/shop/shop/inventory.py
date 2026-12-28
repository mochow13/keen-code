"""Inventory reservations for the shop fixture."""


class InsufficientStock(Exception):
    pass


class Inventory:
    def __init__(self, stock: dict[str, int]):
        self.stock = dict(stock)
        self.reserved: dict[str, int] = {}

    def available(self, sku: str) -> int:
        return self.stock.get(sku, 0) - self.reserved.get(sku, 0)

    def reserve(self, sku: str, quantity: int) -> None:
        if quantity <= 0:
            raise ValueError("quantity must be positive")
        if quantity > self.stock.get(sku, 0):
            raise InsufficientStock(sku)
        self.reserved[sku] = self.reserved.get(sku, 0) + quantity

    def release(self, sku: str, quantity: int) -> None:
        current = self.reserved.get(sku, 0)
        if quantity > current:
            raise ValueError("cannot release more than reserved")
        self.reserved[sku] = current - quantity

    def commit(self, sku: str, quantity: int) -> None:
        """Convert a reservation into a sale."""
        self.release(sku, quantity)
        self.stock[sku] -= quantity
