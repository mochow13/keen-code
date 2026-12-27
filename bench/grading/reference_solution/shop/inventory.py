"""Reference behavior for validating the benchmark, never copied to agent workspaces."""


class InsufficientStock(Exception):
    pass


class Inventory:
    def __init__(self, stock):
        self.stock = dict(stock)
        self.reserved = {}

    def available(self, sku):
        return self.stock.get(sku, 0) - self.reserved.get(sku, 0)

    def reserve(self, sku, quantity):
        if type(quantity) is not int or quantity <= 0:
            raise ValueError("quantity must be a positive integer")
        if quantity > self.available(sku):
            raise InsufficientStock(sku)
        self.reserved[sku] = self.reserved.get(sku, 0) + quantity

    def release(self, sku, quantity):
        if type(quantity) is not int or quantity <= 0 or quantity > self.reserved.get(sku, 0):
            raise ValueError("invalid release")
        self.reserved[sku] -= quantity

    def commit(self, sku, quantity):
        self.release(sku, quantity)
        self.stock[sku] -= quantity
