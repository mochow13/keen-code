from copy import deepcopy


class AdjustmentService:
    def __init__(self, inventory):
        self.inventory = inventory
        self.entries = {}

    def apply(self, adjustment_id, deltas, *, reason):
        if not isinstance(adjustment_id, str) or not adjustment_id.strip() or not isinstance(reason, str) or not reason.strip():
            raise ValueError("invalid adjustment")
        entry = {"adjustment_id": adjustment_id, "deltas": dict(deltas), "reason": reason}
        if adjustment_id in self.entries:
            if entry != self.entries[adjustment_id]:
                raise ValueError("conflicting adjustment")
            return deepcopy(entry)
        if not deltas:
            raise ValueError("empty adjustment")
        for sku, delta in deltas.items():
            if type(delta) is not int or delta == 0 or self.inventory.stock.get(sku, 0) + delta < self.inventory.reserved.get(sku, 0):
                raise ValueError("invalid delta")
        for sku, delta in deltas.items():
            self.inventory.stock[sku] = self.inventory.stock.get(sku, 0) + delta
        self.entries[adjustment_id] = deepcopy(entry)
        return entry

    def history(self):
        return deepcopy(list(self.entries.values()))
