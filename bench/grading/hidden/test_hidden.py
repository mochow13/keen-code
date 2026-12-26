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

        # Merchandise floors at zero; shipping and tax still apply.
        self.assertEqual(apply_coupon(5.0, "FLAT20", today=date(2026, 12, 1)), 5.99)

    def test_fixed_coupon_applies_after_bulk_discount_before_shipping_and_tax(self):
        from shop.pricing import apply_coupon

        for subtotal, expected in ((100.0, 90.69), (200.0, 181.50)):
            with self.subTest(subtotal=subtotal):
                self.assertEqual(apply_coupon(subtotal, "FLAT20", today=date(2026, 12, 1)), expected)

    def test_coupon_expiry_is_inclusive(self):
        from shop.pricing import apply_coupon

        for code, expected in (("SAVE10", 98.01), ("FLAT20", 90.69)):
            with self.subTest(code=code):
                self.assertEqual(apply_coupon(100.0, code, today=date(2027, 1, 31)), expected)
                with self.assertRaises(ValueError):
                    apply_coupon(100.0, code, today=date(2027, 2, 1))


class SearchRankingTests(unittest.TestCase):
    def test_name_match_ranks_above_tag_match(self):
        results = search("usb")
        skus = [product["sku"] for product in results]
        self.assertEqual(skus[0], "CB-100")
        self.assertEqual(set(skus), {"CB-100", "KB-100", "MS-100", "MN-100"})

    def test_exact_sku_ranks_first(self):
        for query in ("CB-100", "cb-100", "Cb-100"):
            with self.subTest(query=query):
                results = search(query)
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

    def test_double_return_does_not_change_stock_or_history(self):
        service = OrderService(Inventory({"KB-100": 3, "MS-100": 5}))
        service.place(Order("o1", {"KB-100": 2, "MS-100": 3}, 160.0))
        service.ship("o1")
        service.return_order("o1")
        self.assertEqual(service.inventory.stock, {"KB-100": 3, "MS-100": 5})
        history = list(service.orders["o1"].history)

        with self.assertRaises(ValueError):
            service.return_order("o1")

        self.assertEqual(service.inventory.stock, {"KB-100": 3, "MS-100": 5})
        self.assertEqual(service.orders["o1"].status, "returned")
        self.assertEqual(service.orders["o1"].history, history)


if __name__ == "__main__":
    unittest.main()
