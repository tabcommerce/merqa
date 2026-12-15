-- name: RecordPublicPriceInterval :execrows
-- A proven public unit interval, not an interpolation between sync events.
INSERT INTO commerce.price_intervals(concrete_id,market,currency,scale,tax_basis,starts_at,ends_at,unit_minor)
SELECT sqlc.arg(concrete_id)::bigint,sqlc.arg(market)::text,sqlc.arg(currency)::text,
       sqlc.arg(scale)::int,sqlc.arg(tax_basis)::bytea,sqlc.arg(starts_at)::timestamptz,sqlc.arg(ends_at)::timestamptz,sqlc.arg(unit_minor)::bigint
FROM public.store_identity st
WHERE st.store_id=sqlc.arg(store_id)
AND sha256(convert_to('native:'||st.store_id::text,'UTF8'))=sqlc.arg(expected_source)::bytea AND sqlc.arg(ends_at)<=statement_timestamp();
