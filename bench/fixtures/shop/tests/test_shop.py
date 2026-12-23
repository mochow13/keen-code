import unittest

from shop.inventory import Inventory, InsufficientStock
from shop.orders import Order, OrderService
from shop.pricing import discount_rate, order_total
from shop.search import search


class PricingTests(unittest.TestCase):
    def test_discount_tiers(self):
        self.assertEqual(discount_rate(49), 0.0)
        self.assertEqual(discount_rate(50), 0.05)
        self.assertEqual(discount_rate(100), 0.10)
        self.assertEqual(discount_rate(200), 0.15)

    def test_total_includes_shipping_below_threshold(self):
        self.assertGreater(order_total(10), 10)


class InventoryTests(unittest.TestCase):
    def test_reserve_and_release(self):
        inventory = Inventory({"KB-100": 3})
        inventory.reserve("KB-100", 2)
        self.assertEqual(inventory.available("KB-100"), 1)
        inventory.release("KB-100", 1)
        self.assertEqual(inventory.available("KB-100"), 2)

    def test_reserve_more_than_stock_fails(self):
        inventory = Inventory({"KB-100": 1})
        with self.assertRaises(InsufficientStock):
            inventory.reserve("KB-100", 2)


class OrderTests(unittest.TestCase):
    def test_place_and_ship(self):
        service = OrderService(Inventory({"KB-100": 2}))
        order = service.place(Order("o1", {"KB-100": 1}, 80.0))
        self.assertEqual(order.status, "placed")
        service.ship("o1")
        self.assertEqual(order.status, "shipped")
        self.assertEqual(service.inventory.stock["KB-100"], 1)


class SearchTests(unittest.TestCase):
    def test_search_matches_tags(self):
        results = search("ergonomic")
        self.assertEqual({item["sku"] for item in results}, {"KB-200", "MS-100"})


if __name__ == "__main__":
    unittest.main()
