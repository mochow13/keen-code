from collections import Counter


def sales_report(service):
    counts, by_sku = Counter(), Counter()
    reserved_units = committed_units = 0
    gross = payable = returned = 0.0
    for order in service.orders.values():
        if order.status not in ("placed", "shipped", "cancelled", "returned"):
            raise ValueError("unknown order status")
        counts[order.status] += 1
        if order.status == "placed":
            reserved_units += sum(order.items.values())
        elif order.status == "shipped":
            committed_units += sum(order.items.values())
            gross += order.subtotal
            payable += order.total
            by_sku.update(order.items)
        elif order.status == "returned":
            returned += order.subtotal
    return {"counts": dict(counts), "reserved_units": reserved_units, "committed_units": committed_units,
            "gross_subtotal": round(gross, 2), "payable_total": round(payable, 2),
            "returned_subtotal": round(returned, 2), "by_sku": dict(sorted(by_sku.items()))}
