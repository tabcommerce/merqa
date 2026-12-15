# Order numbers

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

Every store numbers its orders itself, as Shopify does: `1001`, `1002`, … The number is what shoppers, emails, packing slips, the account center and Admin show. Woo's internal order id stays internal: no shopper-facing address or Storefront answer carries it (order-received-page.md, customer-account-pages.md).

## Drawing a number

- The Bridge keeps one counter per store, the option `merqa_order_number_next` (the next number to issue), and stores each order's number as order meta `_merqa_order_number` (prefix, number and suffix as shown).
- An order takes its number when it first leaves a draft status (`checkout-draft`, `auto-draft`, `draft`) or is created in any other status, in `woocommerce_before_order_object_save`: the same save stores it, so every Woo email, hook and plugin running in that save already sees it. This covers the platform checkout (Woo Store API), the native checkout, wp-admin's new order, Woo REST and ERP integrations. Checkouts left as drafts take no number. Refunds have none.
- The draw is one atomic SQL statement (`UPDATE … SET option_value = LAST_INSERT_ID(option_value) + step`), so concurrent orders never share a number. A save that fails after the draw leaves a gap; a number is never reused.
- Orders the Bridge does not number keep Woo's number, their id: orders from before this feature, and orders that leave draft while numbering is off for them (before publish an order not created through the platform; after publish while the takeover is off: lease lapsed, hosted storefront unpublished, store disconnected; woo-takeover.md).
- The counter stays above every number an order shows: the numbers drawn, and the id of every order without a stored number. It starts at 1001 for a store without orders and otherwise above every order id and every number stored with the current prefix and suffix. After that:
  - an order saved out of draft without a number raises it above its id in the same save (`woocommerce_after_order_object_save`), so the sequence has a gap;
  - numbering turning on again (the takeover flag set, a lapsed lease renewed) and every save of the Checkout settings raise it above the highest id an order without a stored number shows and the highest number stored with the current prefix and suffix. This catches orders written outside Woo's data store and orders placed while the Bridge was inactive;
  - without a prefix or suffix, a draw skips a number that an order without a stored number shows as its id.
- What the counter cannot prevent: an order kept on its id takes the id Woo allocates next, and that id may equal a number drawn earlier (ids grow with every post; the counter is raised only after the save). Orders written straight into the database with an id already drawn are the same case. Such a pair shows one number twice; finding an order by that number then finds neither (below).
- `woocommerce_order_number` returns `_merqa_order_number` when set (priority 5, so a numbering plugin that filters later still wins its display). Woo order search (wp-admin, Woo REST `search`, Admin's order list) also matches it.

## Settings (Settings › Checkout › Order numbers)

Four fields of the `checkout` commerce group (commerce-settings.md):

| Field | Meaning |
|---|---|
| `order_number_format` | `sequential` (default): each order takes the next number. `private`: each order adds a random step of 1–9, so two numbers do not tell how many orders came between them; numbers have gaps and cannot serve as invoice numbers. |
| `order_number_prefix`, `order_number_suffix` | Up to 10 letters, digits or hyphens, shown before and after the number (`MQ-1001`). Woo adds its own `#` where it shows one. |
| `order_number_next` | The next number: the counter, or what the rules above raise it to. It may only be raised, never set below that (the save is refused), and is at most 9,999,999. |

Changes apply to orders placed afterwards; a number already shown never changes.

## Finding an order by its number

An order is named by the number the store shows for it (`get_order_number()`): the stored number, the id of an order without one, or the number a numbering plugin shows when it filters `woocommerce_order_number` after the Bridge (priority 5). A number is 1–40 letters, digits or hyphens; the Storefront's account routes also require at most 10 letters, digits or hyphens on either side of the digits. A plugin number outside that shape (`2026/001`) cannot be named: the order still lists in the account center but does not open from it.

**The exact match.** Among the orders in scope, the candidates are:

1. the orders whose stored number equals it, letters regardless of case;
2. when it is only digits: an order without a stored number whose id it is and which shows that id;
3. when another plugin filters `woocommerce_order_number`: the orders that show it, letters regardless of case. They are looked up by exact value in the meta keys numbering plugins keep their number in: the keys registered for Woo's order search (`woocommerce_shop_order_search_fields`, `woocommerce_order_table_search_query_meta_keys`), plus `_order_number`, `_order_number_formatted`, `_alg_wc_full_custom_order_number` and `_wcj_order_number`. A hit counts only when the order shows the number. When no key gives one, the 50 newest orders in scope are checked the same way (plugins that compute the number). A shown number is never read as an id.

One candidate is the order. More than one finds nothing: two orders that show the same number (see "Drawing a number") are never told apart by guessing.

**A shopper who is not signed in** names an order by the number they were shown plus its billing email: the review link request (product-reviews.md). The Bridge (`OrderNumbers::buyer_order`) reads the typed number this way:

- Surrounding spaces and one leading `#` are ignored; what remains must be a number as above. Letters match regardless of case.
- Only orders whose billing email is the given address count. In this order:
  1. the exact match (`MQ-1001`, `mq-1001`, `#MQ-1001`; an order from before this feature by its id; a plugin's number);
  2. when it is only digits: the order whose stored number is those digits with the store's current prefix and suffix (`1001` finds `MQ-1001`);
  3. when it is only digits: the order whose stored number contains them as a whole run of digits (after a prefix change, `1001` still finds `OLD-1001`).
- A step with more than one candidate finds nothing and ends the search; so does an order whose stored number differs from its id when typed as the id.

**A signed-in customer's order** is found among their own orders only (`customer_order`, the account center's addresses, its service requests and its review entry): the exact match, else, when the number is only digits, their order with that id (an older address that carried the id; customer-account-pages.md). A number one of their orders shows therefore always wins over an id, and more than one exact candidate finds nothing.
