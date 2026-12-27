from math import isfinite
from .inventory import InsufficientStock


def amend_order(service, order_id, new_items, new_subtotal):
    order = service.orders[order_id]
    if order.status != "placed" or not new_items or not isfinite(new_subtotal) or new_subtotal < 0:
        raise ValueError("invalid amendment")
    for sku, quantity in new_items.items():
        if type(quantity) is not int or quantity <= 0:
            raise ValueError("invalid quantity")
        if quantity > service.inventory.available(sku) + order.items.get(sku, 0):
            raise InsufficientStock(sku)
    if order.items == new_items and order.subtotal == new_subtotal:
        return order
    for sku, quantity in order.items.items():
        service.inventory.release(sku, quantity)
    for sku, quantity in new_items.items():
        service.inventory.reserve(sku, quantity)
    order.items = dict(new_items)
    order.subtotal = new_subtotal
    order.history.append("amended")
    return order
