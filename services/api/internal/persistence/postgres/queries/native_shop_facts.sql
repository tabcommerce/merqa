-- name: NativeShopFacts :one
-- What the Admin's native modules need to know about the shop itself, read from its own settings: money,
-- units, home address, the timezone its days are counted in and the language it is written in (the primary
-- market's first language). A store that never saved settings gets the defaults the settings form shows.
SELECT s.name,
       COALESCE(t.currency, 'USD')::text AS currency,
       COALESCE(t.price_decimals, 2)::int AS price_decimals,
       COALESCE(t.weight_unit, 'kg')::text AS weight_unit,
       COALESCE(t.base_country, '')::text AS base_country,
       COALESCE(t.base_state, '')::text AS base_state,
       COALESCE(NULLIF(t.checkout_settings #>> '{general,timezone}', ''), 'UTC')::text AS timezone,
       COALESCE(NULLIF((SELECT jsonb_path_query_first(m.markets, '$[*] ? (@.primary == true)') #>> '{languages,0}'
                        FROM store_markets m), ''), 'en_US')::text AS locale
FROM stores s
LEFT JOIN commerce.store_settings t ON true
WHERE s.singleton;
