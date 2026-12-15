# CDN and caching

Applies to: Both

## On Merqa Host

Merqa Host serves your store through Merqa CDN by default. There is nothing to set up: pages, theme files and media are cached at the edge close to your shoppers, and the store tells Merqa CDN to refresh as soon as you save a product, a price, a collection, a page, a theme, a market or a language, or change the store's password protection. Shoppers see the change within seconds.

Pages that belong to one shopper are never cached: the cart, checkout, customer accounts, password pages, theme previews and any page that depends on the shopper's own cookies or market choice.

## Self-hosted

A self-hosted store does not need a CDN. It serves shoppers directly, with the caching headers browsers need, and it works the same with or without one. Add a CDN only if you want one, for example because many of your shoppers are far from your server.

### If you put your own CDN in front

The store marks shared storefront pages as cacheable by a CDN for up to an hour (`Cache-Control: public, max-age=0, s-maxage=3600`). On Merqa Host that is safe because the store tells Merqa CDN to refresh when something changes. Your own CDN does not get that signal: if it caches pages, a changed price, a product you took down or a store you put behind its password can keep showing for up to an hour.

So with your own CDN:

- **Do not cache HTML.** Make the CDN pass storefront pages through to the store: bypass the cache for responses with `Content-Type: text/html`, or ignore the store's `s-maxage` on everything outside `/assets/`.
- **Cache static files.** Theme files under `/assets/` carry their content's hash in their address and are sent with `Cache-Control: public, max-age=31536000, immutable`: cache them as long as the CDN likes. Media in your own bucket can be cached the same way at its public address.
- **Never cache private responses.** Respect `Cache-Control: private, no-store`, never cache a response that sets a cookie, and send requests that carry cookies or an `Authorization` header straight to the store.
- **Keep the host.** Forward the original `Host` header, as your reverse proxy does.
- **Cache the storefront only.** The Admin and the APIs on `admin.shop.example.com` send `private, no-store` on every answer; do not put them behind a caching rule.

### Markets and languages

Markets and languages that use their own path (`/de/…`, `/en-us/…`) are separate addresses, so a CDN keeps them apart without any setting. A market or language a shopper chose with a cookie is personal to that shopper, and the store marks those responses `private, no-store`.

Bypass caching on the entire preview origin, including media, redirects and errors. Disable request URL logging there. Preview URLs contain secret session tokens.
