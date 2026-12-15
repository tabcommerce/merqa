-- name: AutomaticMarketDocument :one
SELECT version, markets, fx FROM store_markets
WHERE NOT EXISTS (SELECT FROM store_exit)
  AND markets @> '[{"rate_mode":"automatic"}]'::jsonb;

-- name: WriteMarketRates :one
-- Preserve concurrent shipping edits. A rate change advances the runtime revision.
WITH v AS (
 SELECT @version::bigint AS version, @markets::jsonb AS markets, @fx::jsonb AS fx,
        @rates_changed::boolean AS rates_changed
), locked AS (
  -- The runtime rows first, as a markets save and a shipping change take them: the sync never holds a
  -- document while it waits for one of them.
  SELECT singleton FROM store_runtime FOR UPDATE
), written AS (
  UPDATE store_markets m
  SET markets = (
        -- A market's shipping policy is written by the shipping editor without moving the version
        -- (shipping.md "Shipping source"): the rows keep the policy stored at this moment.
        SELECT COALESCE(jsonb_agg(
                 CASE WHEN o.item #> '{inheritance,shipping}' IS NOT NULL AND jsonb_typeof(n.item -> 'inheritance') = 'object'
                      THEN jsonb_set(n.item, '{inheritance,shipping}', o.item #> '{inheritance,shipping}')
                      ELSE n.item END
                 ORDER BY n.ord), '[]'::jsonb)
        FROM jsonb_array_elements(v.markets) WITH ORDINALITY AS n(item, ord)
        LEFT JOIN jsonb_array_elements(m.markets) AS o(item) ON o.item ->> 'id' = n.item ->> 'id'),
      fx = v.fx, version = m.version + CASE WHEN v.rates_changed THEN 1 ELSE 0 END, updated_at = now()
  FROM v
  WHERE m.version = v.version AND (SELECT count(*) FROM locked) >= 0
  RETURNING v.rates_changed
), moved AS (
  INSERT INTO store_runtime (revision)
  SELECT 1 FROM written w WHERE w.rates_changed
  ON CONFLICT (singleton) DO UPDATE SET revision = store_runtime.revision + 1, changed_at = now(), due_at = now(), failures = 0
  RETURNING singleton
)
SELECT EXISTS(SELECT FROM written) AS applied;
