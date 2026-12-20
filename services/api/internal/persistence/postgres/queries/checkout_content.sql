-- name: CheckoutOverrides :many
SELECT field, locale, value, revision, source_digest
FROM commerce.translation_fields
WHERE object_type = 'checkout' AND object_id = 1 AND market_id = ''
  AND locale IN (@source_locale::text, @target_locale::text)
ORDER BY locale, field;

-- name: CheckoutNoticeSource :one
SELECT COALESCE((SELECT checkout_settings #>> '{privacy,checkout_notice}' FROM commerce.store_settings FOR SHARE), '')::text AS notice;

-- name: CheckoutContentTheme :one
SELECT id, version FROM themes WHERE role = 'main' FOR SHARE;

-- name: LockCheckoutLanguages :exec
SELECT singleton FROM store_markets FOR SHARE;
