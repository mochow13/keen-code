from copy import deepcopy
from .orders import Order


class BatchService:
    def __init__(self, service):
        self.service = service
        self.seen = {}

    def apply(self, events):
        results = []
        for event in events:
            event_id = event.get("event_id")
            if event_id in self.seen:
                old, result = self.seen[event_id]
                if old == event:
                    results.append(deepcopy(result))
                else:
                    results.append({"event_id": event_id, "status": "error", "error": "ValueError"})
                continue
            try:
                if not isinstance(event_id, str) or not event_id.strip():
                    raise ValueError("missing event id")
                op = event["op"]
                if op == "place":
                    order = self.service.place(Order(event["order_id"], event["items"], event["subtotal"]))
                elif op in ("ship", "cancel", "return"):
                    method = "return_order" if op == "return" else op
                    order = getattr(self.service, method)(event["order_id"])
                else:
                    raise ValueError("invalid operation")
                result = {"event_id": event_id, "status": "ok", "order_id": order.order_id, "order_status": order.status}
            except (ValueError, KeyError) as exc:
                result = {"event_id": event_id, "status": "error", "error": type(exc).__name__}
            except Exception as exc:
                from .inventory import InsufficientStock
                if not isinstance(exc, InsufficientStock):
                    raise
                result = {"event_id": event_id, "status": "error", "error": "InsufficientStock"}
            if isinstance(event_id, str) and event_id.strip():
                self.seen[event_id] = (deepcopy(event), deepcopy(result))
            results.append(result)
        return results
