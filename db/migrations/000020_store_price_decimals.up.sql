-- A store set up before this migration named its currency and no number of
-- decimal places: store init wrote the one and not the other. Every reader but
-- the product feed took the missing value as 2; the feed stopped on it.
--
-- Fill it in. A store that already published its markets keeps the places its
-- default market was written with, the value its prices and orders have used.
-- Any other store gets the ISO 4217 places of its currency. A row that names no
-- currency stays as it is: readers price it as USD with two places.
UPDATE commerce.store_settings s
SET price_decimals = coalesce(
        (SELECT (jsonb_path_query_first(m.markets, '$[*] ? (@.primary == true)') ->> 'currency_decimals')::smallint
         FROM public.store_markets m
         WHERE jsonb_typeof(m.markets) = 'array'
           AND jsonb_path_query_first(m.markets, '$[*] ? (@.primary == true)') ->> 'currency' = s.currency
           AND jsonb_typeof(jsonb_path_query_first(m.markets, '$[*] ? (@.primary == true)') -> 'currency_decimals') = 'number'
         LIMIT 1),
        CASE
            WHEN s.currency IN ('BIF','CLP','DJF','GNF','ISK','JPY','KMF','KRW','PYG','RWF','UGX','UYI','VND','VUV','XAF','XOF','XPF') THEN 0
            WHEN s.currency IN ('BHD','IQD','JOD','KWD','LYD','OMR','TND') THEN 3
            WHEN s.currency IN ('CLF','UYW') THEN 4
            ELSE 2
        END),
    version = s.version + 1,
    updated_at = now()
WHERE s.price_decimals IS NULL AND s.currency IS NOT NULL;
