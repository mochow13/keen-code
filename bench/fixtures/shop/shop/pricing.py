"""Pricing rules for the shop fixture."""

TAX_RATE = 0.21
FREE_SHIPPING_THRESHOLD = 75.0
SHIPPING_FEE = 4.95


def discount_rate(subtotal: float) -> float:
    """Return the bulk discount rate for a merchandise subtotal."""
    if subtotal >= 200:
        return 0.15
    if subtotal >= 100:
        return 0.10
    if subtotal >= 50:
        return 0.05
    return 0.0


def order_total(subtotal: float, *, tax_rate: float = TAX_RATE) -> float:
    """Return the payable total including bulk discount, shipping and tax."""
    discounted = subtotal * (1 - discount_rate(subtotal))
    shipping = 0.0 if discounted >= FREE_SHIPPING_THRESHOLD else SHIPPING_FEE
    return round((discounted + shipping) * (1 + tax_rate), 2)
