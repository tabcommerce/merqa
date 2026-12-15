-- name: MarketShopSettings :one
-- What the market rules read of the store's settings besides NativeShopFacts: the settings groups a market
-- may customize (taxes, checkout), the offline payment methods (payments) and the payment providers the
-- store is connected to and can charge with. A store that never saved settings has empty groups.
SELECT COALESCE(t.checkout_settings -> 'taxes', '{}'::jsonb)::jsonb AS taxes,
       COALESCE(t.checkout_settings -> 'checkout', '{}'::jsonb)::jsonb AS checkout,
       COALESCE((SELECT gateways FROM store_gateways), '[]'::jsonb)::jsonb AS payments,
       ARRAY(SELECT tender->>'provider' FROM jsonb_array_elements(commerce.checkout_public_tenders()) tender)::text[] AS providers
FROM stores s
LEFT JOIN commerce.store_settings t ON true
WHERE s.singleton;

-- name: MarketScopedDiscounts :many
-- The store's discounts that name markets, for the markets editor's inert scopes (shipping.md "Inert
-- scopes"): a discount scoped to a market that is not a storefront has no effect there.
SELECT d.id, d.title AS name, d.market_ids FROM commerce.discounts d WHERE cardinality(d.market_ids)>0
ORDER BY d.id LIMIT 500;

-- name: MarketReadinessFacts :one
-- What a market needs before its shoppers can buy, read with the markets document: the store's shipping
-- options (ordered by market then position) and the countries its tax rates name ('' is a rate for every
-- country).
SELECT COALESCE((
         SELECT jsonb_agg(jsonb_build_object('market_id', o.market_id, 'enabled', o.enabled, 'rates', o.rates)
                          ORDER BY o.market_id, o.position, o.id)
         FROM shipping_options o), '[]'::jsonb)::jsonb AS options,
       ARRAY(SELECT DISTINCT COALESCE(r.country_code, '') FROM commerce.tax_rates r  ORDER BY 1)::text[] AS tax_countries
FROM public.stores s;
