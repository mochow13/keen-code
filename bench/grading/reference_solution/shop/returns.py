from copy import deepcopy


class ReturnService:
    def __init__(self, service):
        self.service = service
        self.returned = {}
        self.requests = {}

    def apply(self, order_id, items, *, request_id):
        if not isinstance(request_id, str) or not request_id.strip():
            raise ValueError("invalid request id")
        payload = (order_id, dict(items))
        if request_id in self.requests:
            old, result = self.requests[request_id]
            if old != payload:
                raise ValueError("conflicting request")
            return deepcopy(result)
        order = self.service.orders[order_id]
        old = self.returned.get(order_id, {})
        if order.status not in ("shipped", "partially_returned") or not items:
            raise ValueError("cannot return")
        for sku, quantity in items.items():
            if type(quantity) is not int or quantity <= 0 or quantity + old.get(sku, 0) > order.items.get(sku, 0):
                raise ValueError("invalid return quantity")
        updated = dict(old)
        for sku, quantity in items.items():
            self.service.inventory.stock[sku] += quantity
            updated[sku] = updated.get(sku, 0) + quantity
        self.returned[order_id] = updated
        order.status = "returned" if updated == order.items else "partially_returned"
        order.history.append(order.status)
        result = {"order_id": order_id, "items": dict(items), "returned": dict(updated), "status": order.status}
        self.requests[request_id] = (deepcopy(payload), deepcopy(result))
        return result
