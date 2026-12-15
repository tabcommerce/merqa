# Track visits and conversions

Applies to: Both

This page tells you where tracking code goes in Merqa and how to measure checkouts and purchases for Google and Meta without breaking your visitors' consent choices.

A Merqa store has three kinds of places where measurement can happen:

- **Your theme's pages:** home, products, collections, search, cart and your own pages. You can edit their code yourself.
- **Merqa's checkout, payment and thank-you pages.** Their code is Merqa's and you cannot add scripts to them. This keeps the pages that take payment free of code nobody reviewed. Merqa sends the checkout and purchase events for you, as described below.
- **Your store's server**, which can report orders directly to an ad platform or to your own systems. Ad blockers cannot stop that.

## Which option to use

| You want to | Use |
|---|---|
| Measure checkouts and purchases in Google Ads or Google Analytics | [Google Tag Manager](#google-tag-manager) |
| Report purchases to Meta reliably | [Meta Conversions API](#meta-conversions-api) |
| Send orders to another tool from the server | [A webhook](#server-side-conversions-with-webhooks) |
| Verify your domain with Google, Meta, Pinterest or similar | [A verification tag in your theme](#verification-tags-and-other-theme-code) |
| Add another vendor's tag to your theme's pages | [Your theme](#verification-tags-and-other-theme-code), behind the visitor's consent |

## Visitor consent comes first

Each market decides whether visitors are asked before tracking. **Settings › Customer events** shows which markets ask; you change it in **Markets**. Markets that cover the EU and EEA, the United Kingdom or Switzerland ask by default. Other markets do not.

In a market that asks:

- Nothing that tracks runs until the visitor chooses. The banner and the privacy control in the footer and on checkout let visitors allow **analytics** and **marketing** separately, and change their mind later.
- A browser that sends the Global Privacy Control signal counts as a no.
- Events that happened before the visitor said yes are not sent afterwards. The one exception is the purchase still showing on the thank-you page.
- When a visitor withdraws, Merqa removes the Google Tag Manager frame, deletes the identifiers it set for Meta and stops any Meta events still waiting to be sent. Requests that already left the browser cannot be recalled.

In a market that does not ask:

- Analytics and marketing run from the first page: Merqa's own visit reports, Google Tag Manager and Meta. No banner is shown.
- Visitors can turn either off at any time. In the Base theme the control is **Privacy settings** in the footer; checkout, the thank-you page and the account pages have the same control. Their choice takes effect on the page they are on and does not run out: the store remembers it for as long as their browser allows (up to 400 days) and renews it on every visit, in Safari too. They can change it again at any time.
- A browser that sends the Global Privacy Control signal is treated as having turned marketing off, unless the visitor chose otherwise in **Privacy settings**. Analytics still runs.
- Turning tracking off works as in a market that asks: the Google Tag Manager frame is removed, the Meta identifiers are deleted and waiting Meta events are dropped.

Whether you may track without asking depends on the law where your visitors are. If you turn asking off for a market that sells to Europe, getting permission is your responsibility. If your theme is not Base, check that it offers visitors a privacy control.

Google Tag Manager and Meta follow these rules for you. Code you add to your theme has to follow them itself; see [Make theme code wait for consent](#make-theme-code-wait-for-consent).

## Google Tag Manager

Merqa loads your own published Google Tag Manager web container. Your tags, triggers and destinations (Google Ads, Google Analytics and others) stay in your Tag Manager account.

### Set it up

1. In Tag Manager, open your web container and copy its ID, for example `GTM-AB12CD`.
2. In Admin, open **Settings › Customer events › Google Tag Manager**, enter the **Container ID** and save. Clearing the field removes the container.
3. Publish the container in Tag Manager. Merqa always loads the published version.

### How it runs

- The container loads in a hidden frame. It loads only after the visitor allows both analytics and marketing, and it disappears when they withdraw.
- The frame has no access to the page around it. It cannot read the visitor's cookies, the checkout form, addresses or payment details. Your tags see only the events Merqa passes in.
- It runs on your theme's pages, on Merqa's checkout and on the thank-you page. It never loads in theme previews or the theme editor.

### Events your container receives

Merqa pushes these events to the container's `dataLayer`, using Google Analytics 4 ecommerce names. In Tag Manager, fire your tags on a **Custom Event** trigger with the same name.

| Event | When | `ecommerce` contents |
|---|---|---|
| `view_item` | A product page opens | `items` with the product's `item_id` |
| `add_to_cart` | A product is added to the cart | `items` with `item_id` and `quantity` |
| `begin_checkout` | Checkout opens with items in the cart | `currency`, `value`, `items` with `item_id` and `quantity` |
| `purchase` | The thank-you page shows a paid order | `transaction_id` (the order number), `currency`, `value` |

`item_id` is the same product ID your Google product feed uses, so conversions match your Merchant Center catalog.

Merqa sends `purchase` once per order in each browser, even after reloads or with two tabs open. It sends it only within 24 hours of the order, so a receipt opened later from the confirmation email does not count the sale again or on the wrong day. A store whose thank-you page comes from the theme gets the same `purchase` event.

### Limits to know

- The frame keeps no cookies or storage between pages. Tags that rely on their own cookies treat each page as a new visit, and a page view tag in the container sees the frame's address, not the page's. Build your reports on the four events above, not on page views from the container.
- Order details beyond the number, currency and total are not passed in: no line prices, tax, shipping, discount codes or customer contact details.
- Remove any copy of the same Google tag from your theme. Otherwise the theme's copy counts the visits that the frame also counts.

## Meta Conversions API

Merqa reports purchases to Meta from your store's server, through Meta's Conversions API. Ad blockers cannot stop it, and no Meta script runs on checkout.

### Set it up

1. In Meta Events Manager, find your dataset's **Pixel ID** and create an access token for it.
2. In Admin, open **Settings › Customer events › Meta Conversions API**. Enter the **Pixel ID** and the **Access token**, then turn reporting on. Merqa checks both with Meta before saving.
3. To see events arrive in Events Manager's test view, enter its **Test event code**. Remove the code when you are done.

The page shows whether reporting is working. If Meta later refuses the token, the page asks you for a new one. Purchases wait during that time and are sent once a valid token is saved. Browsing and shopping events from that time are dropped.

### What is sent

- **Purchase:** once for each paid order whose shopper had marketing allowed when they ordered: they said yes in a market that asks, or had not turned it off in a market that does not. It carries the order value, currency, the products and the matching details Meta asks for. Contact details are hashed before they leave your store. Meta only accepts purchases from the last 7 days.
- **Browsing and shopping events:** page views, product views, additions to cart and checkout starts. They are on by default and you can switch each one off. They are sent only while marketing is allowed for the visitor.
- **Never sent:** product names, discount codes, order notes or addresses in the clear. Page addresses go without their query string.

If your store sells in a sensitive category (health, for example), keep reporting off. Meta's rules restrict what such stores may share.

Do not also send `Purchase` from a Meta pixel in your theme. Merqa already reports it from the server, and a second copy from the browser would count each sale twice.

## Server-side conversions with webhooks

For any other tool, such as a server-side tag manager, a data warehouse or an ad platform's own server API, subscribe to order events with a webhook. Use `order.paid` for conversions, and `order.refunded` and `order.cancelled` to correct them later. [Connect a server integration](../api/integrations.md) explains API keys, scopes and webhooks.

Tracking consent is not stored on webhook events. If you forward orders to an advertising tool, apply your own privacy policy to what you send.

## Verification tags and other theme code

### Verification tags

Google Search Console, Google Merchant Center, Meta, Pinterest and similar services can verify that you own your domain with a `<meta>` tag in your pages' `<head>`. A verification tag tracks nobody, so it does not need consent.

1. In Admin, open **Themes**, open the menu next to your live theme and choose **Edit code**.
2. Open `layout/theme.liquid` and paste the tag inside `<head>`, just before `{{ content_for_header }}`:

   ```html
   <meta name="google-site-verification" content="your-code">
   ```

3. Save. On a live theme, saving creates a draft copy and never changes the live store. Preview the draft, then publish it.
4. Go back to the service and finish the verification.

If you change themes later, copy the tag into the new theme. Services that also accept a DNS record (a `TXT` record at your domain) keep working after a theme change.

### Other vendors' tags

Use the same place to add other vendors' scripts to your theme's pages. They run on your theme's pages only, never on Merqa's checkout or thank-you page. To measure checkouts and purchases with such a vendor, add its tag to your Google Tag Manager container and fire it on the events above.

### Make theme code wait for consent

Code you add to the theme runs as soon as the page loads. It has to check the visitor's choice itself and load nothing (no script, embed or preconnect) before the visitor allows it. Merqa provides `window.MerqaConsent` for this:

```html
<script>
  function applyConsent() {
    if (window.MerqaConsent?.get().marketing) startVendorTag()
    else stopVendorTag()
  }
  document.addEventListener('merqa:consent-change', applyConsent)
  applyConsent()
</script>
```

`MerqaConsent.get()` returns `{mode, decided, analytics, marketing}`. Check `analytics` for statistics tools and `marketing` for advertising tags; they already hold the right answer for the market, so the same code works where visitors are asked and where they are not. If `MerqaConsent` is missing, treat it as a no.

Running a tag before the visitor agrees, or code written to get around the choice, can break privacy law in the markets that ask. It is your responsibility as the store owner.

## If something does not show up

| What you see | Check |
|---|---|
| No events in Tag Manager's preview | In a market that asks, allow both analytics and marketing in the store's privacy control first. In a market that does not ask, check that you have not turned either off there, and that your browser is not sending Global Privacy Control. Make sure the container is published and your triggers are **Custom Event** triggers with the names above. |
| Purchases missing in Google | The order must be paid and the thank-you page opened within 24 hours, in a browser that allowed both analytics and marketing. A browser that already sent that order does not send it again. |
| Purchases missing in Meta | **Settings › Customer events › Meta Conversions API** must show reporting working. Marketing must have been allowed for the shopper when they ordered. Purchases older than 7 days are refused by Meta. |
| Sales counted twice | Remove the same tag from your theme, or stop sending `Purchase` from a browser Meta pixel. |
