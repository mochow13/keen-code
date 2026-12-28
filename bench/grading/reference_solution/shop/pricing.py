from datetime import date
from math import isfinite

TAX_RATE = .21
FREE_SHIPPING_THRESHOLD = 75.0
SHIPPING_FEE = 4.95


def discount_rate(subtotal):
    return .15 if subtotal >= 200 else .10 if subtotal >= 100 else .05 if subtotal >= 50 else 0.0


def quote(subtotal, *, coupon=None, today=None, tax_rate=TAX_RATE,
          shipping_fee=SHIPPING_FEE, free_shipping_threshold=FREE_SHIPPING_THRESHOLD):
    for value in (subtotal, tax_rate, shipping_fee, free_shipping_threshold):
        if not isfinite(value) or value < 0:
            raise ValueError("invalid pricing input")
    subtotal = round(subtotal, 2)
    bulk = round(subtotal * discount_rate(subtotal), 2)
    merchandise = round(subtotal - bulk, 2)
    reduction = 0.0
    if coupon is not None:
        expiry = date(2020, 1, 1) if coupon == "OLD5" else date(2027, 1, 31)
        if coupon not in ("SAVE10", "FLAT20", "OLD5") or (today or date.today()) > expiry:
            raise ValueError("invalid coupon")
        reduction = round(min(merchandise, merchandise * .10 if coupon == "SAVE10" else 20.0 if coupon == "FLAT20" else 5.0), 2)
        merchandise = round(merchandise - reduction, 2)
    shipping = 0.0 if merchandise >= free_shipping_threshold else shipping_fee
    shipping = round(shipping, 2)
    tax = round((merchandise + shipping) * tax_rate, 2)
    return dict(subtotal=subtotal, bulk_discount=bulk, coupon_discount=reduction,
                merchandise=merchandise, shipping=shipping, tax=tax,
                total=round(merchandise + shipping + tax, 2))


def order_total(subtotal, *, tax_rate=TAX_RATE):
    return quote(subtotal, tax_rate=tax_rate)["total"]


def apply_coupon(subtotal, code, *, today=None):
    return quote(subtotal, coupon=code, today=today)["total"]
