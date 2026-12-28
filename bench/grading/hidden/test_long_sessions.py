"""Checkpoint acceptance tests; injected only between agent processes, then removed."""

from copy import deepcopy
from datetime import date
import json
from pathlib import Path
import tempfile
import unittest

from shop.inventory import Inventory, InsufficientStock
from shop.orders import Order, OrderService


def service():
    return OrderService(Inventory({"A": 8, "B": 5}))


def snapshot(s):
    return deepcopy((s.inventory.stock, s.inventory.reserved, s.orders))


class Atomic1(unittest.TestCase):
    def test_multi_sku_failure_has_no_side_effects(self):
        s = service()
        order = Order("bad", {"A": 2, "B": 6}, 20)
        before = snapshot(s)
        with self.assertRaises(InsufficientStock):
            s.place(order)
        self.assertEqual(snapshot(s), before)
        self.assertEqual((order.status, order.history), ("pending", []))

    def test_reservations_cannot_oversell(self):
        s = service()
        s.place(Order("one", {"A": 7}, 20))
        before = snapshot(s)
        with self.assertRaises(InsufficientStock):
            s.place(Order("two", {"A": 2}, 20))
        self.assertEqual(snapshot(s), before)


class Atomic2(Atomic1):
    def test_place_replay_and_conflict(self):
        s = service()
        first = s.place(Order("one", {"A": 2}, 20))
        self.assertIs(s.place(Order("one", {"A": 2}, 20)), first)
        self.assertEqual(first.history, ["placed"])
        with self.assertRaises(ValueError):
            s.place(Order("one", {"A": 3}, 20))
        self.assertEqual(s.inventory.available("A"), 6)

    def test_cancel_releases_once(self):
        s = service()
        s.place(Order("one", {"A": 2, "B": 3}, 20))
        s.cancel("one")
        before = snapshot(s)
        s.cancel("one")
        self.assertEqual(snapshot(s), before)
        self.assertEqual((s.inventory.available("A"), s.inventory.available("B")), (8, 5))


class Atomic3(Atomic2):
    def test_ship_replay_and_return_once(self):
        s = service()
        s.place(Order("one", {"A": 2, "B": 3}, 20))
        s.ship("one")
        before = snapshot(s)
        s.ship("one")
        self.assertEqual(snapshot(s), before)
        with self.assertRaises(ValueError):
            s.cancel("one")
        order = s.return_order("one")
        self.assertEqual(s.inventory.stock, {"A": 8, "B": 5})
        self.assertEqual(order.history, ["placed", "shipped", "returned"])
        before = snapshot(s)
        with self.assertRaises(ValueError):
            s.return_order("one")
        self.assertEqual(snapshot(s), before)

    def test_broken_second_reservation_does_not_partially_ship(self):
        s = service()
        s.place(Order("one", {"A": 2, "B": 3}, 20))
        s.inventory.reserved["B"] = 0
        before = snapshot(s)
        with self.assertRaises(ValueError):
            s.ship("one")
        self.assertEqual(snapshot(s), before)


class Returns1(unittest.TestCase):
    def make(self):
        from shop.returns import ReturnService
        s = service()
        s.place(Order("one", {"A": 3, "B": 2}, 80))
        s.ship("one")
        return s, ReturnService(s)

    def test_partial_return(self):
        s, r = self.make()
        result = r.apply("one", {"A": 1}, request_id="r1")
        self.assertEqual(result, {"order_id": "one", "items": {"A": 1}, "returned": {"A": 1}, "status": "partially_returned"})
        self.assertEqual(s.inventory.stock, {"A": 6, "B": 3})

    def test_unshipped_return_rejected(self):
        from shop.returns import ReturnService
        s = service()
        s.place(Order("one", {"A": 1}, 20))
        before = snapshot(s)
        with self.assertRaises(ValueError):
            ReturnService(s).apply("one", {"A": 1}, request_id="r")
        self.assertEqual(snapshot(s), before)


class Returns2(Returns1):
    def test_cumulative_return_and_atomic_rejection(self):
        s, r = self.make()
        r.apply("one", {"A": 2}, request_id="r1")
        before = snapshot(s)
        with self.assertRaises(ValueError):
            r.apply("one", {"B": 1, "A": 2}, request_id="bad")
        self.assertEqual(snapshot(s), before)
        result = r.apply("one", {"A": 1, "B": 2}, request_id="r2")
        self.assertEqual(result["status"], "returned")
        self.assertEqual(s.inventory.stock, {"A": 8, "B": 5})

    def test_nonpositive_and_unknown_items_rejected(self):
        for items in ({}, {"A": 0}, {"A": -1}, {"missing": 1}, {"A": True}):
            s, r = self.make()
            before = snapshot(s)
            with self.assertRaises(ValueError):
                r.apply("one", items, request_id="bad")
            self.assertEqual(snapshot(s), before)


class Returns3(Returns2):
    def test_request_id_is_required(self):
        for request_id in ("", " ", None, 1):
            s, r = self.make()
            before = snapshot(s)
            with self.assertRaises(ValueError):
                r.apply("one", {"A": 1}, request_id=request_id)
            self.assertEqual(snapshot(s), before)

    def test_request_replay_is_stable_after_later_returns(self):
        s, r = self.make()
        result = r.apply("one", {"A": 1}, request_id="r1")
        expected = deepcopy(result)
        result["returned"]["A"] = 999
        r.apply("one", {"B": 1}, request_id="r2")
        before = snapshot(s)
        self.assertEqual(r.apply("one", {"A": 1}, request_id="r1"), expected)
        self.assertEqual(snapshot(s), before)

    def test_request_id_conflict_is_atomic(self):
        s, r = self.make()
        r.apply("one", {"A": 1}, request_id="r1")
        before = snapshot(s)
        with self.assertRaises(ValueError):
            r.apply("one", {"B": 1}, request_id="r1")
        self.assertEqual(snapshot(s), before)


class Pricing1(unittest.TestCase):
    def test_quote_has_reconcilable_components(self):
        from shop.pricing import quote
        self.assertEqual(quote(100), {"subtotal": 100, "bulk_discount": 10, "coupon_discount": 0,
                                    "merchandise": 90, "shipping": 0, "tax": 18.9, "total": 108.9})
        self.assertEqual(quote(10)["total"], 18.09)

    def test_custom_tax_and_invalid_subtotal(self):
        from shop.pricing import quote
        self.assertEqual(quote(100, tax_rate=0)["total"], 90)
        for subtotal in (-1, float("nan"), float("inf")):
            with self.assertRaises(ValueError):
                quote(subtotal)


class Pricing2(Pricing1):
    def test_coupon_order_and_shipping_threshold(self):
        from shop.pricing import quote
        self.assertEqual(quote(100, coupon="SAVE10", today=date(2026, 12, 1))["total"], 98.01)
        q = quote(100, coupon="FLAT20", today=date(2026, 12, 1))
        self.assertEqual((q["merchandise"], q["shipping"], q["total"]), (70, 4.95, 90.69))

    def test_expiry_and_coupon_floor(self):
        from shop.pricing import quote
        self.assertEqual(quote(5, coupon="FLAT20", today=date(2027, 1, 31))["total"], 5.99)
        for code, day in (("SAVE10", date(2027, 2, 1)), ("OLD5", date(2026, 1, 1)), ("unknown", date(2026, 1, 1))):
            with self.assertRaises(ValueError):
                quote(100, coupon=code, today=day)


class Pricing3(Pricing2):
    def test_custom_shipping_and_component_rounding(self):
        from shop.pricing import quote
        q = quote(10, shipping_fee=2, free_shipping_threshold=10, tax_rate=.1)
        self.assertEqual((q["shipping"], q["tax"], q["total"]), (0, 1, 11))
        q = quote(10, shipping_fee=2, free_shipping_threshold=11, tax_rate=.1)
        self.assertEqual((q["shipping"], q["tax"], q["total"]), (2, 1.2, 13.2))

    def test_legacy_entrypoints_agree(self):
        from shop.pricing import apply_coupon, order_total, quote
        for amount in (0, 49.99, 50, 100, 200):
            self.assertEqual(order_total(amount), quote(amount)["total"])
            self.assertEqual(apply_coupon(amount, "SAVE10", today=date(2026, 12, 1)),
                             quote(amount, coupon="SAVE10", today=date(2026, 12, 1))["total"])


class Search1(unittest.TestCase):
    def test_sku_and_name_ranking(self):
        from shop.search import search
        self.assertEqual(search("cb-100")[0]["sku"], "CB-100")
        self.assertEqual(search("usb")[0]["sku"], "CB-100")

    def test_page_total_precedes_slicing(self):
        from shop.search import search_page
        page = search_page("usb", offset=1, limit=2)
        self.assertEqual(page["total"], 4)
        self.assertEqual(len(page["items"]), 2)
        self.assertEqual(search_page("absent")["total"], 0)


class Search2(Search1):
    def test_filters_apply_before_pagination(self):
        from shop.search import search_page
        page = search_page("", required_tags=["USB"], excluded_skus=["kb-100"], limit=1)
        self.assertEqual(page["total"], 1)
        self.assertEqual(page["items"][0]["sku"], "MS-100")

    def test_invalid_and_empty_pages(self):
        from shop.search import search_page
        self.assertEqual(search_page("", limit=0), {"total": 5, "items": []})
        self.assertEqual(search_page("", offset=999)["items"], [])
        for options in ({"offset": -1}, {"limit": -1}, {"limit": 1.5}, {"offset": True}):
            with self.assertRaises(ValueError):
                search_page("", **options)


class Search3(Search2):
    def test_results_are_detached(self):
        from shop.search import PRODUCTS, search, search_page
        before = deepcopy(PRODUCTS)
        search("usb")[0]["tags"].append("corruption")
        search_page("")["items"][0]["name"] = "corruption"
        self.assertEqual(PRODUCTS, before)

    def test_all_tokens_and_stable_ties(self):
        from shop.search import PRODUCTS, search
        self.assertEqual([p["sku"] for p in search("usb ergonomic")], ["MS-100"])
        before = deepcopy(PRODUCTS)
        try:
            PRODUCTS[:] = [{"sku": "Z", "name": "same", "tags": []}, {"sku": "A", "name": "Same", "tags": []}]
            self.assertEqual([p["sku"] for p in search("same")], ["A", "Z"])
        finally:
            PRODUCTS[:] = before


def product(sku="A", price=10, stock=3):
    return {"sku": sku, "name": "Product", "category": "keyboard", "price": price, "stock": stock}


class Catalog1(unittest.TestCase):
    def test_real_json_catalog(self):
        from shop.catalog import load_catalog
        rows = load_catalog("data/catalog.json")
        original = json.loads(Path("data/catalog.json").read_text())
        self.assertEqual(len(rows), len(original))
        self.assertEqual([p["sku"] for p in rows], sorted(p["sku"].upper() for p in original))

    def test_invalid_records_and_duplicates(self):
        from shop.catalog import load_catalog
        for rows in ([product("a"), product("A")], [product(price=-1)], [product(stock=1.5)], [product(stock=True)]):
            with tempfile.TemporaryDirectory() as d:
                p = Path(d) / "bad.json"
                p.write_text(json.dumps(rows))
                with self.assertRaises(ValueError):
                    load_catalog(p)


class Catalog2(Catalog1):
    def test_csv_normalization(self):
        from shop.catalog import load_catalog
        with tempfile.TemporaryDirectory() as d:
            p = Path(d) / "rows.csv"
            p.write_text('sku,name,category,price,stock\n b ,Thing,KEYBOARD,12.5,2\na,Other,Mouse,3,0\n')
            rows = load_catalog(p)
            self.assertEqual([r["sku"] for r in rows], ["A", "B"])
            self.assertEqual((rows[1]["category"], rows[1]["price"], rows[1]["stock"]), ("keyboard", 12.5, 2))

    def test_missing_fields_and_fractional_stock(self):
        from shop.catalog import load_catalog
        with tempfile.TemporaryDirectory() as d:
            p = Path(d) / "rows.csv"
            p.write_text("sku,name,category,price,stock\nA,Thing,x,10,1.5\n")
            with self.assertRaises(ValueError):
                load_catalog(p)


class Catalog3(Catalog2):
    def test_merge_is_validated_and_detached(self):
        from shop.catalog import merge_catalog
        base, updates = [product("A")], [product("a", price=20), product("B")]
        before = deepcopy((base, updates))
        merged = merge_catalog(base, updates)
        self.assertEqual([r["sku"] for r in merged], ["A", "B"])
        self.assertEqual(merged[0]["price"], 20)
        merged[0]["name"] = "changed"
        self.assertEqual((base, updates), before)

    def test_diff_distinguishes_changes_from_reordering(self):
        from shop.catalog import diff_catalog
        before = [product("A"), product("B"), product("D")]
        after = [product("C"), product("B"), product("A", price=12)]
        self.assertEqual(diff_catalog(before, after), {"added": ["C"], "removed": ["D"], "changed": ["A"]})
        self.assertEqual(diff_catalog(before, list(reversed(before))), {"added": [], "removed": [], "changed": []})


class Checkout1(unittest.TestCase):
    def make(self):
        from shop.checkout import CheckoutService
        s = service()
        return s, CheckoutService(s, [product("A", price=50), product("B", price=10)])

    def test_quote_is_read_only(self):
        s, checkout = self.make()
        before = snapshot(s)
        self.assertEqual(checkout.quote({"A": 2})["total"], 108.9)
        self.assertEqual(snapshot(s), before)

    def test_place_reserves_and_returns_receipt(self):
        s, checkout = self.make()
        receipt = checkout.place("one", {"A": 2})
        self.assertEqual((receipt["status"], receipt["quote"]["subtotal"]), ("placed", 100))
        self.assertEqual(s.inventory.available("A"), 6)


class Checkout2(Checkout1):
    def test_coupon_receipt_and_replay(self):
        s, checkout = self.make()
        kwargs = {"coupon": "FLAT20", "today": date(2026, 12, 1)}
        receipt = checkout.place("one", {"A": 2}, **kwargs)
        self.assertEqual(receipt["quote"]["total"], 90.69)
        receipt["items"]["A"] = 999
        again = checkout.place("one", {"A": 2}, **kwargs)
        self.assertEqual(again["items"], {"A": 2})
        self.assertEqual(s.inventory.available("A"), 6)

    def test_conflicting_order_id(self):
        s, checkout = self.make()
        checkout.place("one", {"A": 2})
        before = snapshot(s)
        with self.assertRaises(ValueError):
            checkout.place("one", {"A": 1})
        self.assertEqual(snapshot(s), before)


class Checkout3(Checkout2):
    def test_failure_after_valid_first_sku_is_atomic(self):
        s, checkout = self.make()
        before = snapshot(s)
        with self.assertRaises(InsufficientStock):
            checkout.place("bad", {"A": 2, "B": 6})
        self.assertEqual(snapshot(s), before)
        with self.assertRaises(ValueError):
            checkout.place("bad", {"A": 2}, coupon="unknown")
        self.assertEqual(snapshot(s), before)

    def test_live_receipt_status_and_catalog_snapshot(self):
        from shop.checkout import CheckoutService
        rows = [product("A", price=50)]
        s = service()
        checkout = CheckoutService(s, rows)
        rows[0]["price"] = 999
        self.assertEqual(checkout.place("one", {"A": 2})["quote"]["subtotal"], 100)
        s.ship("one")
        self.assertEqual(checkout.receipt("one")["status"], "shipped")


class Adjustments1(unittest.TestCase):
    def make(self):
        from shop.adjustments import AdjustmentService
        inv = Inventory({"A": 8, "B": 5})
        inv.reserve("A", 3)
        return inv, AdjustmentService(inv)

    def test_adjustment_preserves_reservations(self):
        inv, a = self.make()
        a.apply("one", {"A": -2, "C": 4}, reason="stock count")
        self.assertEqual(inv.stock, {"A": 6, "B": 5, "C": 4})
        self.assertEqual(inv.available("A"), 3)

    def test_cannot_adjust_below_reserved(self):
        inv, a = self.make()
        before = deepcopy((inv.stock, inv.reserved))
        with self.assertRaises(ValueError):
            a.apply("bad", {"B": 1, "A": -6}, reason="count")
        self.assertEqual((inv.stock, inv.reserved), before)


class Adjustments2(Adjustments1):
    def test_identifiers_and_reasons_are_required(self):
        for adjustment_id, reason in (("", "count"), ("one", " "), (None, "count")):
            inv, a = self.make()
            before = deepcopy(inv.stock)
            with self.assertRaises(ValueError):
                a.apply(adjustment_id, {"A": 1}, reason=reason)
            self.assertEqual(inv.stock, before)
            self.assertEqual(a.history(), [])

    def test_idempotent_replay_and_conflict(self):
        inv, a = self.make()
        a.apply("one", {"A": 1}, reason="count")
        a.apply("one", {"A": 1}, reason="count")
        self.assertEqual(inv.stock["A"], 9)
        with self.assertRaises(ValueError):
            a.apply("one", {"A": 2}, reason="count")

    def test_invalid_adjustments_leave_no_history(self):
        inv, a = self.make()
        for deltas in ({}, {"A": 0}, {"A": True}, {"A": 1.5}, {"missing": -1}):
            with self.assertRaises(ValueError):
                a.apply("bad", deltas, reason="count")
        self.assertEqual(a.history(), [])


class Adjustments3(Adjustments2):
    def test_history_is_ordered_and_detached(self):
        inv, a = self.make()
        result = a.apply("one", {"A": 1}, reason="count")
        result["deltas"]["A"] = 99
        a.apply("two", {"B": -1}, reason="damage")
        rows = a.history()
        self.assertEqual([r["adjustment_id"] for r in rows], ["one", "two"])
        self.assertEqual(rows[0]["deltas"], {"A": 1})
        rows.clear()
        self.assertEqual(len(a.history()), 2)

    def test_rejected_id_can_be_corrected(self):
        inv, a = self.make()
        with self.assertRaises(ValueError):
            a.apply("retry", {"A": -99}, reason="count")
        a.apply("retry", {"A": -1}, reason="count")
        self.assertEqual(inv.stock["A"], 7)


class Amendments1(unittest.TestCase):
    def make(self):
        s = service()
        s.place(Order("one", {"A": 3}, 80))
        return s

    def test_replace_items_and_subtotal(self):
        from shop.amendments import amend_order
        s = self.make()
        order = amend_order(s, "one", {"A": 1, "B": 2}, 100)
        self.assertEqual((order.items, order.subtotal, order.status), ({"A": 1, "B": 2}, 100, "placed"))
        self.assertEqual((s.inventory.available("A"), s.inventory.available("B")), (7, 3))

    def test_capacity_includes_own_existing_reservation(self):
        from shop.amendments import amend_order
        s = self.make()
        amend_order(s, "one", {"A": 8}, 200)
        self.assertEqual(s.inventory.available("A"), 0)


class Amendments2(Amendments1):
    def test_other_orders_are_protected(self):
        from shop.amendments import amend_order
        s = self.make()
        s.place(Order("other", {"B": 4}, 40))
        before = snapshot(s)
        with self.assertRaises(InsufficientStock):
            amend_order(s, "one", {"A": 2, "B": 2}, 100)
        self.assertEqual(snapshot(s), before)

    def test_invalid_items_are_atomic(self):
        from shop.amendments import amend_order
        for items in ({}, {"A": 0}, {"A": True}, {"A": 1, "B": -1}):
            s = self.make()
            before = snapshot(s)
            with self.assertRaises(ValueError):
                amend_order(s, "one", items, 10)
            self.assertEqual(snapshot(s), before)


class Amendments3(Amendments2):
    def test_noop_history_and_input_isolation(self):
        from shop.amendments import amend_order
        s = self.make()
        order = s.orders["one"]
        amend_order(s, "one", {"A": 3}, 80)
        self.assertEqual(order.history, ["placed"])
        items = {"B": 2}
        amend_order(s, "one", items, 100)
        items["B"] = 99
        self.assertEqual(order.items, {"B": 2})
        self.assertEqual(order.history, ["placed", "amended"])

    def test_ship_and_cancel_use_amended_items(self):
        from shop.amendments import amend_order
        for action in ("ship", "cancel"):
            s = self.make()
            amend_order(s, "one", {"B": 2}, 100)
            getattr(s, action)("one")
            self.assertEqual(s.inventory.available("A"), 8)
            self.assertEqual(s.inventory.available("B"), 3 if action == "ship" else 5)
            with self.assertRaises(ValueError):
                amend_order(s, "one", {"A": 1}, 10)


class Persistence1(unittest.TestCase):
    def test_round_trip_and_detachment(self):
        from shop.persistence import dump_state, load_state
        s = service()
        s.place(Order("one", {"A": 2}, 100))
        restored = load_state(dump_state(s))
        self.assertEqual(snapshot(restored), snapshot(s))
        restored.orders["one"].items["A"] = 9
        self.assertEqual(s.orders["one"].items, {"A": 2})

    def test_versioned_json(self):
        from shop.persistence import dump_state, load_state
        data = json.loads(dump_state(service()))
        self.assertEqual(set(data), {"version", "stock", "reserved", "orders"})
        self.assertEqual(data["version"], 1)
        data["version"] = 2
        with self.assertRaises(ValueError):
            load_state(json.dumps(data))


class Persistence2(Persistence1):
    def test_reject_inconsistent_reservations(self):
        from shop.persistence import dump_state, load_state
        s = service()
        s.place(Order("one", {"A": 2}, 100))
        for reserved in ({"A": 1}, {"A": 99}, {"A": -1}, {"A": True}):
            data = json.loads(dump_state(s))
            data["reserved"] = reserved
            with self.assertRaises(ValueError):
                load_state(json.dumps(data))

    def test_reject_duplicate_and_invalid_orders(self):
        from shop.persistence import dump_state, load_state
        s = service()
        s.place(Order("one", {"A": 2}, 100))
        data = json.loads(dump_state(s))
        data["orders"] *= 2
        with self.assertRaises(ValueError):
            load_state(json.dumps(data))


class Persistence3(Persistence2):
    def test_restore_then_continue_lifecycle(self):
        from shop.persistence import dump_state, load_state
        for action in ("ship", "cancel"):
            s = service()
            s.place(Order("one", {"A": 2, "B": 1}, 100))
            restored = load_state(dump_state(s))
            getattr(restored, action)("one")
            self.assertEqual(restored.inventory.available("A"), 6 if action == "ship" else 8)
            self.assertEqual(s.orders["one"].status, "placed")

    def test_mixed_statuses_and_invalid_json(self):
        from shop.persistence import dump_state, load_state
        s = service()
        for oid in ("p", "s", "c", "r"):
            s.place(Order(oid, {"A": 1}, 10))
        s.ship("s")
        s.cancel("c")
        s.ship("r")
        s.return_order("r")
        self.assertEqual(snapshot(load_state(dump_state(s))), snapshot(s))
        for text in ("{", "{}", "null", "[]"):
            with self.assertRaises(ValueError):
                load_state(text)


class Batch1(unittest.TestCase):
    def make(self):
        from shop.batch import BatchService
        s = service()
        return s, BatchService(s)

    def test_sequential_dispatch(self):
        s, b = self.make()
        result = b.apply([{"event_id": "p", "op": "place", "order_id": "one", "items": {"A": 2}, "subtotal": 100},
                          {"event_id": "s", "op": "ship", "order_id": "one"}])
        self.assertEqual([r["order_status"] for r in result], ["placed", "shipped"])
        self.assertEqual(s.inventory.stock["A"], 6)

    def test_error_does_not_stop_later_events(self):
        s, b = self.make()
        result = b.apply([{"event_id": "x", "op": "ship", "order_id": "absent"},
                          {"event_id": "p", "op": "place", "order_id": "one", "items": {"A": 1}, "subtotal": 10}])
        self.assertEqual(result[0], {"event_id": "x", "status": "error", "error": "KeyError"})
        self.assertEqual(result[1]["status"], "ok")


class Batch2(Batch1):
    def test_replay_across_calls_and_detachment(self):
        s, b = self.make()
        event = {"event_id": "p", "op": "place", "order_id": "one", "items": {"A": 2}, "subtotal": 100}
        first = b.apply([event])[0]
        expected = deepcopy(first)
        first["order_status"] = "corrupt"
        event["items"]["A"] = 99
        replay = dict(event, items={"A": 2})
        self.assertEqual(b.apply([replay])[0], expected)
        self.assertEqual(s.inventory.available("A"), 6)

    def test_conflicting_event_id_is_error(self):
        s, b = self.make()
        b.apply([{"event_id": "x", "op": "unknown"}])
        self.assertEqual(b.apply([{"event_id": "x", "op": "ship", "order_id": "no"}]),
                         [{"event_id": "x", "status": "error", "error": "ValueError"}])


class Batch3(Batch2):
    def test_cancel_and_return_restocks_once(self):
        s, b = self.make()
        events = [{"event_id": "p", "op": "place", "order_id": "one", "items": {"A": 2}, "subtotal": 100},
                  {"event_id": "s", "op": "ship", "order_id": "one"},
                  {"event_id": "r", "op": "return", "order_id": "one"}]
        self.assertTrue(all(r["status"] == "ok" for r in b.apply(events)))
        before = snapshot(s)
        b.apply(events)
        self.assertEqual(snapshot(s), before)
        self.assertEqual(s.inventory.stock["A"], 8)

    def test_failed_placement_is_atomic_and_error_is_replayed(self):
        s, b = self.make()
        event = {"event_id": "bad", "op": "place", "order_id": "one", "items": {"A": 2, "B": 99}, "subtotal": 10}
        before = snapshot(s)
        expected = [{"event_id": "bad", "status": "error", "error": "InsufficientStock"}]
        self.assertEqual(b.apply([event]), expected)
        self.assertEqual(b.apply([event]), expected)
        self.assertEqual(snapshot(s), before)


class Reports1(unittest.TestCase):
    def test_empty_and_placed_orders(self):
        from shop.reports import sales_report
        s = service()
        self.assertEqual(sales_report(s), {"counts": {}, "reserved_units": 0, "committed_units": 0,
                                          "gross_subtotal": 0, "payable_total": 0, "returned_subtotal": 0, "by_sku": {}})
        s.place(Order("one", {"A": 2}, 100))
        report = sales_report(s)
        self.assertEqual((report["counts"], report["reserved_units"], report["payable_total"]), ({"placed": 1}, 2, 0))

    def test_shipped_sales_include_tax_and_bulk_discount(self):
        from shop.reports import sales_report
        s = service()
        s.place(Order("one", {"A": 2, "B": 1}, 100))
        s.ship("one")
        report = sales_report(s)
        self.assertEqual((report["gross_subtotal"], report["payable_total"], report["by_sku"]),
                         (100, 108.9, {"A": 2, "B": 1}))


class Reports2(Reports1):
    def test_cancelled_and_returned_are_not_revenue(self):
        from shop.reports import sales_report
        s = service()
        s.place(Order("c", {"A": 1}, 40))
        s.cancel("c")
        s.place(Order("r", {"A": 2}, 100))
        s.ship("r")
        s.return_order("r")
        report = sales_report(s)
        self.assertEqual((report["returned_subtotal"], report["payable_total"], report["committed_units"]), (100, 0, 0))
        self.assertEqual(report["counts"], {"cancelled": 1, "returned": 1})
        self.assertEqual(s.inventory.available("A"), 8)

    def test_mixed_orders_are_aggregated(self):
        from shop.reports import sales_report
        s = service()
        for oid, items, amount in (("one", {"A": 2}, 100), ("two", {"B": 1}, 10), ("three", {"A": 1}, 20)):
            s.place(Order(oid, items, amount))
        s.ship("one")
        s.ship("two")
        report = sales_report(s)
        self.assertEqual((report["reserved_units"], report["committed_units"], report["payable_total"]), (1, 3, 126.99))


class Reports3(Reports2):
    def test_report_is_read_only_and_updates_after_transitions(self):
        from shop.reports import sales_report
        s = service()
        s.place(Order("one", {"A": 1}, 20))
        before = snapshot(s)
        sales_report(s)["counts"]["placed"] = 999
        self.assertEqual(snapshot(s), before)
        s.ship("one")
        self.assertEqual(sales_report(s)["counts"], {"shipped": 1})

    def test_unknown_status_rejected(self):
        from shop.reports import sales_report
        s = service()
        s.place(Order("one", {"A": 1}, 20))
        s.orders["one"].status = "unrecognized"
        with self.assertRaises(ValueError):
            sales_report(s)


class Diagnostics1(unittest.TestCase):
    def test_catalog_aggregates_and_duplicates(self):
        from shop.diagnostics import analyze_catalog
        rows = [product("A", stock=2), product("B", stock=9), product("A", stock=1)]
        before = deepcopy(rows)
        self.assertEqual(analyze_catalog(rows), {"count": 3, "categories": {"keyboard": 3}, "stock_total": 12,
                                                "low_stock": ["A", "A"], "duplicate_skus": ["A"]})
        self.assertEqual(rows, before)

    def test_empty_catalog(self):
        from shop.diagnostics import analyze_catalog
        self.assertEqual(analyze_catalog([]), {"count": 0, "categories": {}, "stock_total": 0,
                                              "low_stock": [], "duplicate_skus": []})


class Diagnostics2(Diagnostics1):
    def test_logs_distinguish_severity_and_deduplicate_traces(self):
        from shop.diagnostics import analyze_logs
        lines = ["2026-12-01T10:00:00Z ERROR payment gateway timeout provider=p trace=t\n"] * 2
        lines += ["2026-12-01T10:00:01Z WARN payment gateway timeout provider=ignored trace=ignored\n",
                  "2026-12-01T10:00:02Z ERROR circuit breaker opened provider=p failures=2\n", "malformed\n"]
        self.assertEqual(analyze_logs(iter(lines)), {"levels": {"ERROR": 3, "WARN": 1}, "timeout_providers": {"p": 2},
                                                   "timeout_traces": ["t"], "breaker_providers": ["p"], "malformed_lines": 1})

    def test_empty_logs(self):
        from shop.diagnostics import analyze_logs
        self.assertEqual(analyze_logs([]), {"levels": {}, "timeout_providers": {}, "timeout_traces": [],
                                           "breaker_providers": [], "malformed_lines": 0})


class Diagnostics3(Diagnostics2):
    def test_real_repository_audit(self):
        from shop.diagnostics import audit_repository
        rows = json.loads(Path("data/catalog.json").read_text())
        report = audit_repository(Path.cwd())
        self.assertEqual(report["catalog"]["count"], len(rows))
        self.assertEqual(report["catalog"]["stock_total"], sum(p["stock"] for p in rows))
        self.assertEqual(report["catalog"]["low_stock"], sorted(p["sku"] for p in rows if p["stock"] <= 5))
        self.assertEqual(report["logs"]["timeout_traces"], ["trace-431", "trace-432"])
        self.assertEqual(report["logs"]["timeout_providers"], {"pay-example": 2})
        self.assertEqual(report["logs"]["breaker_providers"], ["pay-example"])

    def test_paths_are_relative_to_supplied_root(self):
        from shop.diagnostics import audit_repository
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            (root / "data").mkdir()
            (root / "logs").mkdir()
            (root / "data/catalog.json").write_text("[]")
            (root / "logs/app.log").write_text("")
            report = audit_repository(root)
            self.assertEqual((report["catalog"]["count"], report["logs"]["levels"]), (0, {}))
