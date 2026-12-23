"""Hidden grading tests. Copied into the worktree only after the agent finishes.

Each test class maps to one edit task in tasks.json; the grader runs only the
class named by that task's checks, so unrelated unimplemented features do not
fail a task.
"""

import unittest
from datetime import date

from shop.inventory import Inventory, InsufficientStock
from shop.orders import Order, OrderService
from shop.search import search


class InventoryOversellTests(unittest.TestCase):
    def test_second_reservation_cannot_oversell(self):
        inventory = Inventory({"KB-100": 5})
        inventory.reserve("KB-100", 4)
        with self.assertRaises(InsufficientStock):
            inventory.reserve("KB-100", 2)
        self.assertEqual(inventory.available("KB-100"), 1)

    def test_unknown_sku_cannot_be_reserved(self):
        inventory = Inventory({})
        with self.assertRaises(InsufficientStock):
            inventory.reserve("NOPE-1", 1)


class OrderCancelTests(unittest.TestCase):
    def test_cancel_releases_reservation_exactly_once(self):
        service = OrderService(Inventory({"KB-100": 2}))
        service.place(Order("o1", {"KB-100": 2}, 80.0))
        self.assertEqual(service.inventory.available("KB-100"), 0)
        service.cancel("o1")
        self.assertEqual(service.inventory.available("KB-100"), 2)
        service.cancel("o1")  # idempotent: must not release twice
        self.assertEqual(service.inventory.available("KB-100"), 2)

    def test_shipped_order_cannot_be_cancelled(self):
        service = OrderService(Inventory({"KB-100": 1}))
        service.place(Order("o1", {"KB-100": 1}, 80.0))
        service.ship("o1")
        with self.assertRaises(ValueError):
            service.cancel("o1")


class CouponTests(unittest.TestCase):
    def test_percentage_coupon_applies_after_bulk_discount(self):
        from shop.pricing import apply_coupon

        # subtotal 100 -> 10% bulk = 90 -> 10% coupon = 81, free shipping, 21% tax
        self.assertEqual(apply_coupon(100.0, "SAVE10", today=date(2026, 12, 1)), 98.01)

    def test_expired_and_unknown_coupons_are_rejected(self):
        from shop.pricing import apply_coupon

        with self.assertRaises(ValueError):
            apply_coupon(100.0, "OLD5", today=date(2026, 12, 1))
        with self.assertRaises(ValueError):
            apply_coupon(100.0, "NOPE", today=date(2026, 12, 1))

    def test_fixed_coupon_never_makes_total_negative(self):
        from shop.pricing import apply_coupon

        self.assertGreaterEqual(apply_coupon(5.0, "FLAT20", today=date(2026, 12, 1)), 0.0)


class SearchRankingTests(unittest.TestCase):
    def test_name_match_ranks_above_tag_match(self):
        results = search("keyboard")
        self.assertEqual(results[0]["sku"], "KB-100")

    def test_exact_sku_ranks_first(self):
        results = search("CB-100")
        self.assertTrue(results)
        self.assertEqual(results[0]["sku"], "CB-100")


class ReturnsTests(unittest.TestCase):
    def test_return_restocks_and_records_history(self):
        service = OrderService(Inventory({"KB-100": 1}))
        service.place(Order("o1", {"KB-100": 1}, 80.0))
        service.ship("o1")
        order = service.return_order("o1")
        self.assertEqual(order.status, "returned")
        self.assertEqual(service.inventory.stock["KB-100"], 1)
        self.assertIn("returned", order.history)

    def test_unshipped_order_cannot_be_returned(self):
        service = OrderService(Inventory({"KB-100": 1}))
        service.place(Order("o1", {"KB-100": 1}, 80.0))
        with self.assertRaises(ValueError):
            service.return_order("o1")


if __name__ == "__main__":
    unittest.main()
